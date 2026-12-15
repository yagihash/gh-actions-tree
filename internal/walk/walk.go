// Package walk reads the dependencies of a repository at one commit: its workflows,
// their jobs, and what the jobs use. Every failure to follow a dependency is
// collected with its location instead of stopping the walk; a failure of the API
// itself (rate limit, 5xx, network) stops it.
package walk

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"

	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/yagihash/gh-actions-tree/internal/lockfile"
	"github.com/yagihash/gh-actions-tree/internal/output"
	"github.com/yagihash/gh-actions-tree/internal/pin"
	"github.com/yagihash/gh-actions-tree/internal/refs"
	"github.com/yagihash/gh-actions-tree/internal/uses"
	"github.com/yagihash/gh-actions-tree/internal/workflow"
)

// Getter is the part of go-gh's REST client that the walker uses.
type Getter interface {
	Get(path string, out any) error
}

// Result is what a walk found.
type Result struct {
	Document output.Document
	// Problems are the dependencies that cannot be followed, each with its location.
	Problems []string
	// Err is a failure of the GitHub API that is not a problem of the dependencies.
	// When it is set, the rest of the result is incomplete.
	Err error
}

// Walker follows dependencies. Every (repository, commit, path) is fetched once.
type Walker struct {
	c     Getter
	res   *refs.Resolver
	files map[fileKey]file
	locks map[string]*lockfile.Lockfile
	probs []string
	fatal error
}

type fileKey struct{ repo, commit, path string }

type file struct {
	data  []byte
	found bool
}

// New returns a Walker that reads through c.
func New(c Getter) *Walker {
	return &Walker{c: c, res: refs.New(c), files: map[fileKey]file{}, locks: map[string]*lockfile.Lockfile{}}
}

// Walk reads the workflows of repo ("owner/name") at commit. ref is only reported.
func (w *Walker) Walk(repo, ref, commit string) Result {
	doc := output.Document{Repository: repo, Ref: ref, Commit: commit, Workflows: []output.Workflow{}}
	lock := w.lockfileOf(repo, commit)
	for _, p := range w.workflowPaths(repo, commit) {
		if w.fatal != nil {
			break
		}
		doc.Workflows = append(doc.Workflows, w.workflow(repo, commit, p, lock))
	}
	return Result{Document: doc, Problems: w.probs, Err: w.fatal}
}

// scope is where a file being read lives, and which lockfile applies to it.
type scope struct {
	repo, commit string
	lock         pin.Lock
	remote       bool      // inside a followed remote action: ./ is the caller's workspace and cannot be read
	stack        []fileKey // the action files being followed, outermost first
}

// maxDepth is how many actions may be nested, as GitHub limits it.
const maxDepth = 10

func (w *Walker) problem(where, format string, args ...any) {
	w.probs = append(w.probs, output.Clean(where+": "+fmt.Sprintf(format, args...)))
}

func (w *Walker) workflowPaths(repo, commit string) []string {
	var list []struct {
		Type, Path string
	}
	if !w.get(contentsPath(repo, commit, ".github/workflows"), &list) {
		return nil // no workflows directory
	}
	var out []string
	for _, e := range list {
		if e.Type != "file" || !(strings.HasSuffix(e.Path, ".yml") || strings.HasSuffix(e.Path, ".yaml")) {
			continue
		}
		if output.Clean(e.Path) != e.Path {
			w.problem("workflow "+e.Path, "the file name contains a control character")
			continue
		}
		out = append(out, e.Path)
	}
	sort.Strings(out)
	return out
}

func (w *Walker) workflow(repo, commit, p string, lock *lockfile.Lockfile) output.Workflow {
	out := output.Workflow{Path: p, Jobs: []output.Job{}}
	data, ok := w.fetch(repo, commit, p)
	if !ok {
		w.problem(p, "workflow file not found")
		return out
	}
	wf, err := workflow.ParseWorkflow(data)
	if err != nil {
		w.problem(p, "%v", err)
		return out
	}
	sc := scope{repo: repo, commit: commit, lock: pin.Lock{File: lock, Workflow: p}}
	for _, j := range wf.Jobs {
		out.Jobs = append(out.Jobs, output.Job{ID: j.ID, Dependencies: w.job(p+", job "+j.ID, sc, j)})
	}
	return out
}

// job lists the dependencies of a job in the order they are used: the container,
// the services, then the steps.
func (w *Walker) job(where string, sc scope, j workflow.Job) []output.Dependency {
	deps := []output.Dependency{}
	add := func(d output.Dependency, ok bool) {
		if ok {
			deps = append(deps, d)
		}
	}
	if j.Uses != nil {
		add(w.reusable(where, sc, j.Uses))
		return deps // a job that calls a workflow has no steps, container or services
	}
	if j.Container != nil {
		add(w.image(where+", container", j.Container, output.SourceContainer))
	}
	for _, s := range j.Services {
		if s.Image != nil {
			add(w.image(where+", service "+s.ID, s.Image, output.SourceService))
		}
	}
	for i, s := range j.Steps {
		if s.Uses != nil {
			add(w.use(fmt.Sprintf("%s, step %d", where, i+1), sc, s.Uses, output.SourceStep))
		}
	}
	return deps
}

// use turns a `uses:` value into a dependency node. ok is false when it cannot be followed.
func (w *Walker) use(where string, sc scope, u *workflow.Use, src output.Source) (output.Dependency, bool) {
	if u.Err != nil {
		w.problem(where, "%s: %v", u.Written, u.Err)
		return output.Dependency{}, false
	}
	switch u.Uses.Kind {
	case uses.Docker:
		return w.image(where, &workflow.Image{Written: u.Written, VersionComment: u.VersionComment, Image: u.Uses.Image}, src)
	case uses.Local:
		name := strings.Fields(u.Written)[0]
		dep := output.Dependency{Kind: output.KindLocalAction, Source: src, Uses: u.Written, Name: name, Pin: output.PinLocal}
		if u.Uses.Root == uses.Workspace && sc.remote {
			return dep, true // the caller's workspace
		}
		dep.Children = w.follow(where, sc, sc.repo, sc.commit, u.Uses.Path, u.Written)
		return dep, true
	}
	r := u.Uses
	d, err := pin.Decide(w.res, sc.lock, r)
	if err != nil {
		var re *refs.Error
		if errors.As(err, &re) {
			w.problem(where, "%s: %v", u.Written, err)
		} else {
			w.fail(err)
		}
		return output.Dependency{}, false
	}
	name := r.Owner + "/" + r.Repo
	if r.Path != "" {
		name += "/" + r.Path
	}
	dep := output.Dependency{Kind: output.KindAction, Source: src, Uses: u.Written, Name: name, Ref: r.Ref,
		Commit: d.Commit, LockedRef: d.LockedRef, Pin: d.Pin}
	if d.Pin == output.PinSHA {
		dep.VersionComment = u.VersionComment
	}
	entry, _ := sc.lock.Entry(r) // empty when nothing locks it: its children stay unlocked
	child := scope{repo: r.Owner + "/" + r.Repo, commit: d.Commit, remote: true, stack: sc.stack,
		lock: pin.Lock{File: sc.lock.File, Workflow: sc.lock.Workflow, Parent: &entry}}
	if sc.lock.File == nil {
		child.lock = pin.Lock{}
	}
	dep.Children = w.follow(where, child, child.repo, d.Commit, r.Path, u.Written)
	return dep, true
}

// follow reads the action in dir of repo at commit and returns what it uses.
func (w *Walker) follow(where string, sc scope, repo, commit, dir, written string) []output.Dependency {
	var data []byte
	var p string
	for _, name := range []string{"action.yml", "action.yaml"} {
		p = path.Join(dir, name)
		var ok bool
		if data, ok = w.fetch(repo, commit, p); ok {
			break
		}
		data = nil
	}
	if data == nil {
		w.problem(where, "%s: no action.yml or action.yaml in %s", written, strings.TrimPrefix(path.Join(repo+"@"+commit, dir), "/"))
		return nil
	}
	sc, ok := w.enter(where, sc, fileKey{strings.ToLower(repo), commit, p}, written)
	if !ok {
		return nil
	}
	a, err := workflow.ParseAction(data)
	if err != nil {
		w.problem(where, "%s: %s: %v", written, p, err)
		return nil
	}
	var kids []output.Dependency
	switch a.Using {
	case "composite":
		for i, s := range a.Steps {
			if s.Uses == nil {
				continue
			}
			if d, ok := w.use(fmt.Sprintf("%s -> %s step %d", where, written, i+1), sc, s.Uses, output.SourceStep); ok {
				kids = append(kids, d)
			}
		}
	case "docker":
		if a.Image != nil {
			if d, ok := w.image(where+" -> "+written, a.Image, output.SourceRunsImage); ok {
				kids = append(kids, d)
			}
		}
	}
	return kids
}

// image turns an image reference into a dependency node.
func (w *Walker) image(where string, img *workflow.Image, src output.Source) (output.Dependency, bool) {
	if img.Err != nil {
		w.problem(where, "%s: %v", img.Written, img.Err)
		return output.Dependency{}, false
	}
	i := img.Image
	dep := output.Dependency{Kind: output.KindDockerImage, Source: src, Uses: img.Written, Name: i.Name, Ref: i.Tag,
		Digest: i.Digest, Pin: i.Pin()}
	if i.Dynamic {
		dep.Name, dep.Pin = i.Raw, output.PinNone
	}
	if dep.Pin == output.PinDigest {
		dep.VersionComment = img.VersionComment
	}
	return dep, true
}

// lockfileOf reads the actions.lock of repo at commit; nil means there is none (or it is unusable, which is reported).
func (w *Walker) lockfileOf(repo, commit string) *lockfile.Lockfile {
	k := strings.ToLower(repo) + "@" + commit
	if l, ok := w.locks[k]; ok {
		return l
	}
	var l *lockfile.Lockfile
	if data, ok := w.fetch(repo, commit, lockfile.Path); ok {
		var err error
		if l, err = lockfile.Parse(data); err != nil {
			w.problem(repo+" "+lockfile.Path, "%v", err)
			l = nil
		}
	}
	w.locks[k] = l
	return l
}

// fetch reads one file at a commit (cached). ok is false when it does not exist.
func (w *Walker) fetch(repo, commit, p string) ([]byte, bool) {
	k := fileKey{strings.ToLower(repo), commit, p}
	if f, ok := w.files[k]; ok {
		return f.data, f.found
	}
	var r struct {
		Type, Encoding, Content string
	}
	f := file{}
	if w.get(contentsPath(repo, commit, p), &r) && r.Type == "file" && r.Encoding == "base64" {
		if b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(r.Content, "\n", "")); err == nil {
			f = file{b, true}
		}
	}
	w.files[k] = f
	return f.data, f.found
}

func contentsPath(repo, commit, p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return fmt.Sprintf("repos/%s/contents/%s?ref=%s", strings.ToLower(repo), path.Join(segs...), commit)
}

// get reads path into out. It is false on a 404 (or 422) and after an API failure,
// which is kept in w.fatal and stops the walk.
func (w *Walker) get(p string, out any) bool {
	if w.fatal != nil {
		return false
	}
	err := w.c.Get(p, out)
	var he *api.HTTPError
	switch {
	case err == nil:
		return true
	case errors.As(err, &he) && (he.StatusCode == http.StatusNotFound || he.StatusCode == http.StatusUnprocessableEntity):
	default:
		w.fail(err)
	}
	return false
}

func (w *Walker) fail(err error) {
	if w.fatal == nil {
		w.fatal = fmt.Errorf("GitHub API error (not a problem of the dependencies): %w", err)
	}
}

// enter adds the file k to the files being followed. It is false (and reported) when
// the file is already being followed (a cycle) or the nesting is too deep.
func (w *Walker) enter(where string, sc scope, k fileKey, written string) (scope, bool) {
	for _, f := range sc.stack {
		if f == k {
			w.problem(where, "%s: cycle: %s/%s uses itself again", written, f.repo, f.path)
			return sc, false
		}
	}
	if len(sc.stack) >= maxDepth {
		w.problem(where, "%s: depth limit of %d exceeded (nested too deep)", written, maxDepth)
		return sc, false
	}
	sc.stack = append(sc.stack[:len(sc.stack):len(sc.stack)], k)
	return sc, true
}

// reusable turns a job-level `uses:` into a node whose Jobs are the jobs of the called
// workflow. The call itself is never pinned by a lockfile: the dependencies of the
// callee are covered by the lockfile of the repository that holds it.
func (w *Walker) reusable(where string, sc scope, u *workflow.Use) (output.Dependency, bool) {
	if u.Err != nil {
		w.problem(where, "%s: %v", u.Written, u.Err)
		return output.Dependency{}, false
	}
	r := u.Uses
	if r.Kind == uses.Docker {
		w.problem(where, "%s: a job cannot use a docker image", u.Written)
		return output.Dependency{}, false
	}
	dep := output.Dependency{Kind: output.KindLocalReusableWorkflow, Source: output.SourceJob, Uses: u.Written,
		Name: strings.Fields(u.Written)[0], Pin: output.PinLocal, Jobs: []output.Job{}}
	repo, commit := sc.repo, sc.commit
	if r.Kind == uses.Remote {
		call := pin.Lock{File: sc.lock.File, Parent: &lockfile.Entry{}} // strict, never a hit
		d, err := pin.Decide(w.res, call, r)
		if err != nil {
			var re *refs.Error
			if errors.As(err, &re) {
				w.problem(where, "%s: %v", u.Written, err)
			} else {
				w.fail(err)
			}
			return output.Dependency{}, false
		}
		repo, commit = r.Owner+"/"+r.Repo, d.Commit
		dep.Kind, dep.Name, dep.Ref, dep.Commit, dep.Pin = output.KindReusableWorkflow, repo+"/"+r.Path, r.Ref, d.Commit, d.Pin
		if d.Pin == output.PinSHA {
			dep.VersionComment = u.VersionComment
		}
	} else if r.Root == uses.Workspace && sc.remote {
		return dep, true // the caller's workspace cannot be read
	}
	data, ok := w.fetch(repo, commit, r.Path)
	if !ok {
		w.problem(where, "%s: workflow file %s not found in %s@%s", u.Written, r.Path, repo, commit)
		return output.Dependency{}, false
	}
	callee, ok := w.enter(where, sc, fileKey{strings.ToLower(repo), commit, r.Path}, u.Written)
	if !ok {
		return output.Dependency{}, false
	}
	wf, err := workflow.ParseWorkflow(data)
	if err != nil {
		w.problem(where, "%s: %s: %v", u.Written, r.Path, err)
		return output.Dependency{}, false
	}
	callee.repo, callee.commit, callee.remote = repo, commit, repo != sc.repo || commit != sc.commit || sc.remote
	callee.lock = pin.Lock{File: w.lockfileOf(repo, commit), Workflow: r.Path}
	for _, j := range wf.Jobs {
		dep.Jobs = append(dep.Jobs, output.Job{ID: j.ID, Dependencies: w.job(where+" -> "+j.ID, callee, j)})
	}
	return dep, true
}
