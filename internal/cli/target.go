package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/cli/go-gh/v2/pkg/repository"
	"github.com/yagihash/gh-actions-tree/internal/apierr"
	"github.com/yagihash/gh-actions-tree/internal/gate"
	"github.com/yagihash/gh-actions-tree/internal/output"
	"github.com/yagihash/gh-actions-tree/internal/refs"
)

// Target is what is read: a repository at one commit.
type Target struct {
	Repo   string // owner/name
	Ref    string // branch name, tag, or the commit when HEAD is detached
	Commit string // full SHA; every later read uses it
}

var sha40 = regexp.MustCompile(`^[0-9a-f]{40}$`)

// errNotFound means GitHub answered 404 (or 422 for a commit it does not know).
var errNotFound = errors.New("not found")

// requestTimeout is how long one request may take, the reading of its answer included.
// Without it a connection that stays open and sends nothing would hold the run for ever.
var requestTimeout = 30 * time.Second

func newClient(env Env, host string) (*api.RESTClient, error) {
	opts := api.ClientOptions{Host: host, Timeout: requestTimeout}
	if env.Transport != nil {
		opts.Transport = env.Transport
		opts.AuthToken = "dummy-token"
	}
	return api.NewRESTClient(opts)
}

// get fetches path into out. A 404 or 422 is errNotFound; any other failure is
// reported as not being a problem of the dependencies.
func get(c gate.Getter, path string, out any) error {
	err := c.Get(path, out)
	switch {
	case err == nil:
		return nil
	case apierr.Missing(err):
		return errNotFound
	default:
		return apierr.Wrap(err)
	}
}

func commitOf(c gate.Getter, repo, ref string) (string, error) {
	var r struct {
		SHA string `json:"sha"`
	}
	if err := get(c, fmt.Sprintf("repos/%s/commits/%s", repo, refs.Escape(ref)), &r); err != nil {
		return "", err
	}
	if !sha40.MatchString(r.SHA) {
		return "", fmt.Errorf("GitHub returned %q as a commit SHA", r.SHA)
	}
	return r.SHA, nil
}

// ghName is a GitHub owner or repository name: letters, digits, '-', '_' and '.'.
var ghName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// checkRepo is where a repository named by the user (--repo, GH_REPO, the git
// remote) is checked. Everything after it trusts the owner and the name.
func checkRepo(r repository.Repository) error {
	for _, part := range []string{r.Owner, r.Name} {
		if !ghName.MatchString(part) || part == "." || part == ".." {
			return fmt.Errorf("invalid repository %q", r.Owner+"/"+r.Name)
		}
	}
	return nil
}

// resolveTarget decides which commit to read. Without --repo and --ref that is the
// local HEAD; with --repo only, the default branch; with --ref, that ref.
func resolveTarget(c gate.Getter, dir string, r repository.Repository, explicitRepo bool, ref string) (Target, error) {
	name := r.Owner + "/" + r.Name
	if ref != "" && (strings.HasPrefix(ref, "-") || !refs.ValidName(ref)) {
		return Target{}, fmt.Errorf("invalid --ref %q", ref)
	}
	switch {
	case ref == "" && !explicitRepo:
		return localHead(c, dir, name)
	case ref == "":
		var info struct {
			DefaultBranch string `json:"default_branch"`
		}
		if err := get(c, "repos/"+name, &info); err != nil {
			return Target{}, repoErr(name, err)
		}
		if !refs.ValidName(info.DefaultBranch) {
			return Target{}, fmt.Errorf("%s has no usable default branch", name)
		}
		ref = info.DefaultBranch
	}
	sha, err := commitOf(c, name, ref)
	if errors.Is(err, errNotFound) {
		if err := checkReadable(c, name); err != nil {
			return Target{}, err
		}
		return Target{}, fmt.Errorf("%s: ref %q not found", name, ref)
	}
	if err != nil {
		return Target{}, err
	}
	return Target{Repo: name, Ref: ref, Commit: sha}, nil
}

func repoErr(name string, err error) error {
	if errors.Is(err, errNotFound) {
		return fmt.Errorf("repository %s not found (it does not exist, or the token cannot read it)", name)
	}
	return err
}

// checkReadable asks for the repository itself. It is called when GitHub did not find a
// commit: GitHub answers the same for a repository that is not there or that the token
// cannot read, and then the commit is not what is wrong.
func checkReadable(c gate.Getter, name string) error {
	var info struct{}
	if err := get(c, "repos/"+name, &info); err != nil {
		return repoErr(name, err)
	}
	return nil
}

// localHead reads HEAD of the git repository in dir. It is the only local read.
func localHead(c gate.Getter, dir, name string) (Target, error) {
	sha, err := git(dir, "rev-parse", "HEAD")
	if err != nil {
		return Target{}, fmt.Errorf("cannot read the local HEAD (is %s a git repository with a commit?): %v", dir, err)
	}
	if !sha40.MatchString(sha) {
		return Target{}, fmt.Errorf("cannot use the local HEAD %q: it is not a 40-character commit SHA; pass --repo or --ref", sha)
	}
	ref, err := git(dir, "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil || ref == "" || output.HasUnsafe(ref) {
		ref = sha // detached
	}
	if _, err := commitOf(c, name, sha); errors.Is(err, errNotFound) {
		if err := checkReadable(c, name); err != nil {
			return Target{}, err
		}
		return Target{}, fmt.Errorf("commit %s is not on GitHub; push it or pass --ref", sha)
	} else if err != nil {
		return Target{}, err
	}
	return Target{Repo: name, Ref: ref, Commit: sha}, nil
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return strings.TrimSpace(out.String()), err
}
