package cli

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"regexp"
	"strings"

	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/cli/go-gh/v2/pkg/repository"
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

func newClient(env Env, host string) (*api.RESTClient, error) {
	opts := api.ClientOptions{Host: host}
	if env.Transport != nil {
		opts.Transport = env.Transport
		opts.AuthToken = "dummy-token"
	}
	return api.NewRESTClient(opts)
}

// get fetches path into out. A 404 or 422 is errNotFound; any other failure is
// reported as not being a problem of the dependencies.
func get(c *api.RESTClient, path string, out any) error {
	err := c.Get(path, out)
	var he *api.HTTPError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &he) && (he.StatusCode == http.StatusNotFound || he.StatusCode == http.StatusUnprocessableEntity):
		return errNotFound
	default:
		return output.CleanError(fmt.Errorf("GitHub API error (not a problem of the dependencies): %w", err))
	}
}

func commitOf(c *api.RESTClient, repo, ref string) (string, error) {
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

// resolveTarget decides which commit to read. Without --repo and --ref that is the
// local HEAD; with --repo only, the default branch; with --ref, that ref.
func resolveTarget(c *api.RESTClient, dir string, r repository.Repository, explicitRepo bool, ref string) (Target, error) {
	name := r.Owner + "/" + r.Name
	if output.HasUnsafe(name) {
		return Target{}, fmt.Errorf("invalid repository %q", name)
	}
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
		return Target{}, fmt.Errorf("%s: ref %q not found", name, ref)
	}
	if err != nil {
		return Target{}, err
	}
	return Target{Repo: name, Ref: ref, Commit: sha}, nil
}

func repoErr(name string, err error) error {
	if errors.Is(err, errNotFound) {
		return fmt.Errorf("repository %s not found", name)
	}
	return err
}

// localHead reads HEAD of the git repository in dir. It is the only local read.
func localHead(c *api.RESTClient, dir, name string) (Target, error) {
	sha, err := git(dir, "rev-parse", "HEAD")
	if err != nil || !sha40.MatchString(sha) {
		return Target{}, fmt.Errorf("cannot read the local HEAD (is %s a git repository?): %v", dir, err)
	}
	ref, err := git(dir, "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil || ref == "" || output.HasUnsafe(ref) {
		ref = sha // detached
	}
	if _, err := commitOf(c, name, sha); errors.Is(err, errNotFound) {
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
