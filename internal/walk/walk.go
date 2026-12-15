// Package walk reads the dependencies of a repository at one commit: its workflows,
// their jobs, and what the jobs use. Every failure to follow a dependency is
// collected with its location instead of stopping the walk; a failure of the API
// itself (rate limit, 5xx, network) stops it.
package walk

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"

	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/yagihash/gh-actions-tree/internal/fetch"
	"github.com/yagihash/gh-actions-tree/internal/gate"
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
// Independent branches of the walk run at the same time, with at most gate.MaxInFlight
// requests in flight; what each branch finds is merged in source order, so the result
// is the one a sequential walk gives.
type Walker struct {
	c     *gate.Gate
	res   *refs.Resolver
	files fetch.Memo[fileKey, file]
	locks fetch.Memo[string, lockResult]
}

type fileKey struct{ repo, commit, path string }

// fileState is what reading a path as a file gave.
type fileState int

const (
	fileFound    fileState = iota
	fileMissing            // 404
	fileTooLarge           // the contents API does not return files over 1 MB
	fileNotFile            // a directory, a symlink or a submodule
	fileFailed             // the API failed; the failure is in rep
)

// why says what is wrong with a file that was not read.
func (s fileState) why() string {
	switch s {
	case fileTooLarge:
		return "too large to read (over 1 MB)"
	case fileNotFile:
		return "not a regular file"
	}
	return "not found"
}

type file struct {
	data  []byte
	state fileState
	err   error // a failure of the API, set with fileFailed
}

// lockResult is what reading a lockfile gave: the lockfile, or why it is unusable.
type lockResult struct {
	lock     *lockfile.Lockfile
	err      error // a failure of the API
	parseErr error // the file is not a lockfile
}

// New returns a Walker that reads through c.
func New(c Getter) *Walker {
	g := gate.New(c)
	return &Walker{c: g, res: refs.New(g)}
}

// Walk reads the workflows of repo ("owner/name") at commit. ref is only reported.
func (w *Walker) Walk(repo, ref, commit string) Result {
	doc := output.Document{Repository: repo, Ref: ref, Commit: commit, Workflows: []output.Workflow{}}
	rep := &report{}
	lock := w.lockfileOf(rep, repo, commit)
	paths := w.workflowPaths(rep, repo, commit)
	if rep.err == nil {
		doc.Workflows = fanOut(rep, len(paths), func(i int, rep *report) output.Workflow {
			return w.workflow(rep, repo, commit, paths[i], lock)
		})
	}
	return Result{Document: doc, Problems: rep.problems(), Err: rep.err}
}

// scope is where a file being read lives, and which lockfile applies to it.
type scope struct {
	repo, commit string
	lock         pin.Lock
	remote       bool      // inside a followed remote action: ./ is the caller's workspace and cannot be read
	stack        []fileKey // the action and reusable workflow files being followed, outermost first
}

// maxDepth is how many actions and reusable workflows may be nested, as GitHub limits it.
const maxDepth = 10

func (w *Walker) workflowPaths(rep *report, repo, commit string) []string {
	var raw json.RawMessage
	if !w.get(rep, contentsPath(repo, commit, ".github/workflows"), &raw) {
		return nil // no workflows directory
	}
	var list []struct {
		Type, Path string
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		rep.problem(".github/workflows", "not a directory")
		return nil
	}
	var out []string
	for _, e := range list {
		if e.Type != "file" || !(strings.HasSuffix(e.Path, ".yml") || strings.HasSuffix(e.Path, ".yaml")) {
			continue
		}
		if output.Clean(e.Path) != e.Path {
			rep.problem("workflow "+e.Path, "the file name contains a control character")
			continue
		}
		out = append(out, e.Path)
	}
	sort.Strings(out)
	return out
}

func (w *Walker) workflow(rep *report, repo, commit, p string, lock *lockfile.Lockfile) output.Workflow {
	out := output.Workflow{Path: p, Jobs: []output.Job{}}
	data, st := w.fetch(rep, repo, commit, p)
	if st != fileFound {
		if st != fileFailed {
			rep.problem(p, "workflow file %s", st.why())
		}
		return out
	}
	wf, err := workflow.ParseWorkflow(data)
	if err != nil {
		rep.problem(p, "%v", err)
		return out
	}
	sc := scope{repo: repo, commit: commit, lock: pin.Lock{File: lock, Workflow: p}}
	out.Jobs = w.jobList(rep, p+", job ", sc, wf.Jobs)
	return out
}

// jobList walks the jobs at the same time. A job is located by prefix and its ID.
func (w *Walker) jobList(rep *report, prefix string, sc scope, js []workflow.Job) []output.Job {
	return fanOut(rep, len(js), func(i int, rep *report) output.Job {
		return output.Job{ID: js[i].ID, Dependencies: w.job(rep, prefix+js[i].ID, sc, js[i])}
	})
}

// job lists the dependencies of a job in the order they are used: the container,
// the services, then the steps.
func (w *Walker) job(rep *report, where string, sc scope, j workflow.Job) []output.Dependency {
	deps := []output.Dependency{}
	add := func(d output.Dependency, ok bool) {
		if ok {
			deps = append(deps, d)
		}
	}
	if j.Uses != nil {
		add(w.reusable(rep, where, sc, j.Uses))
		return deps // a job that calls a workflow has no steps, container or services
	}
	if j.Container != nil {
		add(w.image(rep, where+", container", j.Container, output.SourceContainer))
	}
	for _, s := range j.Services {
		if s.Image != nil {
			add(w.image(rep, where+", service "+s.ID, s.Image, output.SourceService))
		}
	}
	var steps []int
	for i, s := range j.Steps {
		if s.Uses != nil {
			steps = append(steps, i)
		}
	}
	nodes := fanOut(rep, len(steps), func(k int, rep *report) node {
		i := steps[k]
		return nodeOf(w.use(rep, fmt.Sprintf("%s, step %d", where, i+1), sc, j.Steps[i].Uses, output.SourceStep))
	})
	return append(deps, found(nodes)...)
}

// node is a dependency that may not have been found.
type node struct {
	dep output.Dependency
	ok  bool
}

func nodeOf(d output.Dependency, ok bool) node { return node{d, ok} }

// found keeps the nodes that were found, in order.
func found(nodes []node) []output.Dependency {
	var out []output.Dependency
	for _, n := range nodes {
		if n.ok {
			out = append(out, n.dep)
		}
	}
	return out
}

// use turns a `uses:` value into a dependency node. ok is false when it cannot be followed.
func (w *Walker) use(rep *report, where string, sc scope, u *workflow.Use, src output.Source) (output.Dependency, bool) {
	if u.Err != nil {
		rep.problem(where, "%s: %v", u.Written, u.Err)
		return output.Dependency{}, false
	}
	switch u.Uses.Kind {
	case uses.Docker:
		return w.image(rep, where, &workflow.Image{Written: u.Written, VersionComment: u.VersionComment, Image: u.Uses.Image}, src)
	case uses.Local:
		name := strings.Fields(u.Written)[0]
		dep := output.Dependency{Kind: output.KindLocalAction, Source: src, Uses: u.Written, Name: name, Pin: output.PinLocal}
		if u.Uses.Root == uses.Workspace && sc.remote {
			return dep, true // the caller's workspace
		}
		dep.Children = w.follow(rep, where, sc, sc.repo, sc.commit, u.Uses.Path, u.Written)
		return dep, true
	}
	r := u.Uses
	d, err := pin.Decide(w.res, sc.lock, r)
	if err != nil {
		var re *refs.Error
		if errors.As(err, &re) {
			rep.problem(where, "%s: %v", u.Written, err)
		} else {
			w.failRun(rep, err)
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
	dep.Children = w.follow(rep, where, child, child.repo, d.Commit, r.Path, u.Written)
	return dep, true
}

// follow reads the action in dir of repo at commit and returns what it uses.
func (w *Walker) follow(rep *report, where string, sc scope, repo, commit, dir, written string) []output.Dependency {
	var data []byte
	var p string
	for _, name := range []string{"action.yml", "action.yaml"} {
		p = path.Join(dir, name)
		var st fileState
		data, st = w.fetch(rep, repo, commit, p)
		if st == fileFailed {
			return nil // the failure is reported; "no action.yml" would be wrong
		}
		if st == fileFound {
			break
		}
		data = nil
		if st != fileMissing {
			rep.problem(where, "%s: %s is %s", written, p, st.why())
			return nil
		}
	}
	if data == nil {
		rep.problem(where, "%s: no action.yml or action.yaml in %s", written, strings.TrimPrefix(path.Join(repo+"@"+commit, dir), "/"))
		return nil
	}
	sc, ok := w.enter(rep, where, sc, fileKey{strings.ToLower(repo), commit, p}, written)
	if !ok {
		return nil
	}
	a, err := workflow.ParseAction(data)
	if err != nil {
		rep.problem(where, "%s: %s: %v", written, p, err)
		return nil
	}
	var kids []output.Dependency
	switch a.Using {
	case "composite":
		var steps []int
		for i, s := range a.Steps {
			if s.Uses != nil {
				steps = append(steps, i)
			}
		}
		kids = found(fanOut(rep, len(steps), func(k int, rep *report) node {
			i := steps[k]
			return nodeOf(w.use(rep, fmt.Sprintf("%s -> %s step %d", where, written, i+1), sc, a.Steps[i].Uses, output.SourceStep))
		}))
	case "docker":
		if a.Image != nil {
			if d, ok := w.image(rep, where+" -> "+written, a.Image, output.SourceRunsImage); ok {
				kids = append(kids, d)
			}
		}
	}
	return kids
}

// image turns an image reference into a dependency node.
func (w *Walker) image(rep *report, where string, img *workflow.Image, src output.Source) (output.Dependency, bool) {
	if img.Err != nil {
		rep.problem(where, "%s: %v", img.Written, img.Err)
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
// A branch that uses an unusable lockfile reports it; the merge keeps the first report.
func (w *Walker) lockfileOf(rep *report, repo, commit string) *lockfile.Lockfile {
	key := strings.ToLower(repo) + "@" + commit
	res := w.locks.Do(key, func() lockResult {
		f := w.file(repo, commit, lockfile.Path)
		switch f.state {
		case fileFound:
		case fileMissing, fileFailed:
			return lockResult{err: f.err}
		default:
			return lockResult{parseErr: fmt.Errorf("the lockfile is %s", f.state.why())}
		}
		l, err := lockfile.Parse(f.data)
		return lockResult{lock: l, parseErr: err}
	})
	if res.err != nil {
		rep.fail(res.err)
	}
	if res.parseErr != nil {
		rep.onceProblem(key, repo+" "+lockfile.Path, "%v", res.parseErr)
		return nil
	}
	return res.lock
}

// fetch reads one file at a commit (cached). A failure of the API is reported in rep.
func (w *Walker) fetch(rep *report, repo, commit, p string) ([]byte, fileState) {
	f := w.file(repo, commit, p)
	if f.state == fileFailed {
		rep.fail(f.err)
	}
	return f.data, f.state
}

func (w *Walker) file(repo, commit, p string) file {
	return w.files.Do(fileKey{strings.ToLower(repo), commit, p}, func() file {
		var raw json.RawMessage
		ok, err := w.read(contentsPath(repo, commit, p), &raw)
		if err != nil {
			return file{state: fileFailed, err: err}
		}
		if !ok {
			return file{state: fileMissing}
		}
		var r struct {
			Type, Encoding, Content string
		}
		if json.Unmarshal(raw, &r) != nil || r.Type != "file" { // a directory is a JSON array
			return file{state: fileNotFile}
		}
		switch r.Encoding {
		case "base64":
			b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(r.Content, "\n", ""))
			if err != nil {
				return file{state: fileFailed, err: fmt.Errorf("GitHub sent unreadable contents for %s: %w", p, err)}
			}
			return file{data: b, state: fileFound}
		case "none":
			return file{state: fileTooLarge}
		}
		return file{state: fileFailed, err: fmt.Errorf("GitHub sent contents of %s in the unknown encoding %q", p, r.Encoding)}
	})
}

func contentsPath(repo, commit, p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return fmt.Sprintf("repos/%s/contents/%s?ref=%s", strings.ToLower(repo), path.Join(segs...), commit)
}

// read reads path into out. It is false on a 404 (or 422); any other failure of the API is the error.
func (w *Walker) read(p string, out any) (bool, error) {
	err := w.c.Get(p, out)
	var he *api.HTTPError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &he) && (he.StatusCode == http.StatusNotFound || he.StatusCode == http.StatusUnprocessableEntity):
		return false, nil
	}
	w.c.Stop()
	return false, err
}

// get is read, with a failure of the API reported in rep.
func (w *Walker) get(rep *report, p string, out any) bool {
	ok, err := w.read(p, out)
	if err != nil {
		rep.fail(err)
	}
	return ok
}

// enter adds the file k to the files being followed. It is false (and reported) when
// the file is already being followed (a cycle) or the nesting is too deep.
func (w *Walker) enter(rep *report, where string, sc scope, k fileKey, written string) (scope, bool) {
	for _, f := range sc.stack {
		if f == k {
			rep.problem(where, "%s: cycle: %s/%s uses itself again", written, f.repo, f.path)
			return sc, false
		}
	}
	if len(sc.stack) >= maxDepth {
		rep.problem(where, "%s: depth limit of %d exceeded (nested too deep)", written, maxDepth)
		return sc, false
	}
	sc.stack = append(sc.stack[:len(sc.stack):len(sc.stack)], k)
	return sc, true
}

// reusable turns a job-level `uses:` into a node whose Jobs are the jobs of the called
// workflow. The call itself is never pinned by a lockfile: the dependencies of the
// callee are covered by the lockfile of the repository that holds it.
func (w *Walker) reusable(rep *report, where string, sc scope, u *workflow.Use) (output.Dependency, bool) {
	if u.Err != nil {
		rep.problem(where, "%s: %v", u.Written, u.Err)
		return output.Dependency{}, false
	}
	r := u.Uses
	if r.Kind == uses.Docker {
		rep.problem(where, "%s: a job cannot use a docker image", u.Written)
		return output.Dependency{}, false
	}
	dep := output.Dependency{Kind: output.KindLocalReusableWorkflow, Source: output.SourceJob, Uses: u.Written,
		Name: strings.Fields(u.Written)[0], Pin: output.PinLocal, Jobs: []output.Job{}}
	repo, commit := sc.repo, sc.commit
	if r.Kind == uses.Remote {
		if r.Path == "" {
			rep.problem(where, "%s: invalid reusable workflow reference: it needs the path of a workflow file (owner/repo/path/to/workflow.yml@ref)", u.Written)
			return output.Dependency{}, false
		}
		call := pin.Lock{File: sc.lock.File, Parent: &lockfile.Entry{}} // strict, never a hit
		d, err := pin.Decide(w.res, call, r)
		if err != nil {
			var re *refs.Error
			if errors.As(err, &re) {
				rep.problem(where, "%s: %v", u.Written, err)
			} else {
				w.failRun(rep, err)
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
	data, st := w.fetch(rep, repo, commit, r.Path)
	if st != fileFound {
		if st != fileFailed {
			rep.problem(where, "%s: workflow file %s %s in %s@%s", u.Written, r.Path, st.why(), repo, commit)
		}
		return output.Dependency{}, false
	}
	callee, ok := w.enter(rep, where, sc, fileKey{strings.ToLower(repo), commit, r.Path}, u.Written)
	if !ok {
		return output.Dependency{}, false
	}
	wf, err := workflow.ParseWorkflow(data)
	if err != nil {
		rep.problem(where, "%s: %s: %v", u.Written, r.Path, err)
		return output.Dependency{}, false
	}
	callee.repo, callee.commit, callee.remote = repo, commit, repo != sc.repo || commit != sc.commit || sc.remote
	callee.lock = pin.Lock{File: w.lockfileOf(rep, repo, commit), Workflow: r.Path}
	dep.Jobs = append(dep.Jobs, w.jobList(rep, where+" -> ", callee, wf.Jobs)...)
	return dep, true
}

// failRun reports a failure of the API met outside read, and stops the requests that have not been sent.
func (w *Walker) failRun(rep *report, err error) {
	w.c.Stop()
	rep.fail(err)
}
