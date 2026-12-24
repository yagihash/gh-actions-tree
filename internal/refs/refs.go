// Package refs resolves the ref of a `uses:` reference to a commit. It is the one
// place that looks tags and branches up. It uses git/ref/tags and git/ref/heads
// (not commits/{ref}, which prefers the branch when both exist) and follows
// annotated tags to the commit. Every (repository, kind, name) is fetched once.
package refs

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/yagihash/gh-actions-tree/internal/apierr"
	"github.com/yagihash/gh-actions-tree/internal/fetch"
	"github.com/yagihash/gh-actions-tree/internal/output"
	"github.com/yagihash/gh-actions-tree/internal/uses"
)

// Getter is the part of go-gh's REST client that the resolver uses.
type Getter interface {
	Get(path string, out any) error
}

// Kind says what a ref names.
type Kind int

const (
	Tag Kind = iota
	Branch
)

func (k Kind) String() string {
	if k == Tag {
		return "tag"
	}
	return "branch"
}

// Resolved is a ref found on GitHub.
type Resolved struct {
	Kind   Kind
	Commit string // 40 hex characters
}

// Reason says why a ref cannot be followed.
type Reason string

const (
	ReasonMissing   Reason = "no such tag or branch"
	ReasonAmbiguous Reason = "is both a tag and a branch (GitHub Actions refuses such a ref when the repository has an actions.lock)"
	ReasonBadName   Reason = "is not a valid ref name"
	ReasonNotCommit Reason = "does not point to a commit"
	// ReasonUnavailable is for a repository that GitHub does not serve at all (it is
	// blocked, or empty). Detail holds GitHub's words.
	ReasonUnavailable Reason = "cannot be looked up: GitHub does not serve the repository"
)

// Error is the typed error of a ref that cannot be followed. Other failures of the
// API (rate limit, 5xx, network) are returned as they are: they are not a problem of
// the dependencies.
type Error struct {
	Repo, Ref string
	Reason    Reason
	Detail    string // more about the reason, or ""
}

func (e *Error) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("%s: ref %q %s (%s)", e.Repo, e.Ref, e.Reason, e.Detail)
	}
	return fmt.Sprintf("%s: ref %q %s", e.Repo, e.Ref, e.Reason)
}

var sha40 = regexp.MustCompile(`^[0-9a-f]{40}$`)

type key struct {
	repo string
	kind Kind
	name string
}

type result struct {
	commit string // "" when the ref does not exist
	err    error
}

// Resolver looks refs up and remembers every answer. It is safe for concurrent use:
// concurrent lookups of one ref share one fetch.
type Resolver struct {
	c     Getter
	cache fetch.Memo[key, result]
}

// New returns a Resolver that reads through c.
func New(c Getter) *Resolver { return &Resolver{c: c} }

// Resolve finds what name (a bare name, as u.RefName() gives it) in repo
// ("owner/name") refers to. qual says how it was written: RefName looks for a tag and
// then a branch; RefTag and RefBranch look only there, and are never ambiguous.
//
// With strict, a bare name that is both a tag and a branch is an *Error with
// ReasonAmbiguous; without it a tag wins and the branch is not looked up.
func (r *Resolver) Resolve(repo, name string, qual uses.RefKind, strict bool) (Resolved, error) {
	repo = strings.ToLower(repo)
	if qual == uses.RefSHA {
		return Resolved{}, fmt.Errorf("refs: %s@%s is a commit SHA and is not looked up", repo, name)
	}
	if !ValidName(name) {
		return Resolved{}, &Error{Repo: repo, Ref: output.Line(name), Reason: ReasonBadName}
	}
	miss := &Error{Repo: repo, Ref: name, Reason: ReasonMissing}
	switch qual {
	case uses.RefTag:
		c, err := r.lookup(key{repo, Tag, name})
		return found(Tag, c, err, miss)
	case uses.RefBranch:
		c, err := r.lookup(key{repo, Branch, name})
		return found(Branch, c, err, miss)
	}
	tag, err := r.lookup(key{repo, Tag, name})
	if err != nil {
		return Resolved{}, err
	}
	if tag != "" && !strict {
		return Resolved{Tag, tag}, nil
	}
	head, err := r.lookup(key{repo, Branch, name})
	switch {
	case err != nil:
		return Resolved{}, err
	case tag != "" && head != "":
		return Resolved{}, &Error{Repo: repo, Ref: name, Reason: ReasonAmbiguous}
	case tag != "":
		return Resolved{Tag, tag}, nil
	}
	return found(Branch, head, nil, miss)
}

func found(k Kind, commit string, err error, miss *Error) (Resolved, error) {
	switch {
	case err != nil:
		return Resolved{}, err
	case commit == "":
		return Resolved{}, miss
	}
	return Resolved{k, commit}, nil
}

func (r *Resolver) lookup(k key) (string, error) {
	res := r.cache.Do(k, func() result {
		c, err := r.fetch(k)
		return result{c, err}
	})
	return res.commit, res.err
}

type object struct {
	Type string `json:"type"`
	SHA  string `json:"sha"`
}

// maxDeref bounds a chain of annotated tags that point at tags.
const maxDeref = 5

func (r *Resolver) fetch(k key) (string, error) {
	dir := "tags"
	if k.kind == Branch {
		dir = "heads"
	}
	var ref struct {
		Object object `json:"object"`
	}
	ok, err := r.get(k, fmt.Sprintf("repos/%s/git/ref/%s/%s", k.repo, dir, Escape(k.name)), &ref)
	if err != nil || !ok {
		return "", err
	}
	obj := ref.Object
	for i := 0; obj.Type == "tag" && i < maxDeref; i++ {
		var t struct {
			Object object `json:"object"`
		}
		if !sha40.MatchString(obj.SHA) {
			break
		}
		ok, err := r.get(k, fmt.Sprintf("repos/%s/git/tags/%s", k.repo, obj.SHA), &t)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", &Error{Repo: k.repo, Ref: k.name, Reason: ReasonNotCommit}
		}
		obj = t.Object
	}
	if obj.Type != "commit" || !sha40.MatchString(obj.SHA) {
		return "", &Error{Repo: k.repo, Ref: k.name, Reason: ReasonNotCommit}
	}
	return obj.SHA, nil
}

// get reports a 404 (or 422) as ok=false. A repository that GitHub does not serve is an
// *Error about the ref k. Any other failure is not about the ref, and is returned as it is.
func (r *Resolver) get(k key, path string, out any) (bool, error) {
	err := r.c.Get(path, out)
	switch {
	case err == nil:
		return true, nil
	case apierr.Missing(err):
		return false, nil
	}
	if why, ok := apierr.Unavailable(err); ok {
		return false, &Error{Repo: k.repo, Ref: k.name, Reason: ReasonUnavailable, Detail: why}
	}
	return false, err
}

// ValidName rejects what cannot be a ref name before it goes into a URL.
func ValidName(n string) bool {
	if n == "" || output.HasUnsafe(n) {
		return false
	}
	for _, seg := range strings.Split(n, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// Escape escapes each segment of a ref name for a URL path.
func Escape(name string) string {
	segs := strings.Split(name, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}
