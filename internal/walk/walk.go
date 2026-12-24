// Package walk reads the dependencies of a repository at one commit: its workflows,
// their jobs, and what the jobs use. Every failure to follow a dependency is
// collected with its location instead of stopping the walk; a failure of the API
// itself (rate limit, 5xx, network) stops it, and so does a tree that is too large.
package walk

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/yagihash/gh-actions-tree/internal/apierr"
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

// The size a tree may have. A file can use another many times, and that one others, so a
// few small files can describe a tree of any size; and one long text (a comment, a job id)
// can be used by every node of it. The limits keep the time and the memory of a walk, and
// of printing what it found, within bounds. They are far above what the workflows of a
// repository use.
const (
	MaxNodes = 1_000_000 // jobs and dependencies
	MaxText  = 256 << 20 // bytes of text in them, or in the problems
)

// ErrTooLarge is the failure of a walk whose tree is over MaxNodes or MaxText.
var ErrTooLarge = errors.New("the dependency tree is too large")

// Result is what a walk found.
type Result struct {
	Document output.Document
	// Problems are the dependencies that cannot be followed, each with its location.
	Problems []string
	// Notes are the local actions that are not in the commit, each with its location. They
	// are in the Document as not pinned, and what they use is not known.
	Notes []string
	// Err is a failure that is not a problem of the dependencies: a failure of the GitHub
	// API, or ErrTooLarge. When it is set, the rest of the result is incomplete.
	Err error
}

// Walker follows dependencies, for one walk. A (repository, commit, path) is fetched and
// parsed once for each way it is read (as a workflow, as an action, as a lockfile), and
// only what the parsing gives is kept. Independent branches of the walk run at the same
// time, with at most gate.MaxInFlight requests in flight; what each branch finds is merged
// in source order, so the result is the one a sequential walk gives.
type Walker struct {
	c     *gate.Gate
	res   *refs.Resolver
	pool  pool
	nodes atomic.Int64 // how many jobs and dependencies the tree has so far

	maxNodes int64
	maxText  int64

	reading chan struct{} // holds a place for every file that is being fetched or parsed
	parsing sync.Mutex    // held while a file is parsed

	workflows fetch.Memo[fileKey, parsed[*workflow.Workflow]]
	actions   fetch.Memo[fileKey, parsed[*workflow.Action]]
	present   fetch.Memo[fileKey, file] // files that are only looked for, not read
	locks     fetch.Memo[string, lockResult]
}

type fileKey struct{ repo, commit, path string }

// fileState is what reading a path as a file gave.
type fileState int

const (
	fileFound       fileState = iota
	fileMissing               // 404
	fileTooLarge              // the contents API does not return files over 1 MB
	fileNotFile               // a directory, a symlink or a submodule
	fileUnavailable           // GitHub does not serve the repository
	fileFailed                // the API failed
)

// file is how the reading of a path went.
type file struct {
	state  fileState
	detail string // GitHub's words, with fileUnavailable
	apiErr error  // the failure of the API, with fileFailed
}

// why says what is wrong with a file that was not read, in words that follow "is".
func (f file) why() string {
	switch f.state {
	case fileTooLarge:
		return "too large to read (over 1 MB)"
	case fileNotFile:
		return "not a regular file"
	case fileUnavailable:
		return "not readable: GitHub does not serve the repository (" + f.detail + ")"
	}
	return "not found"
}

// parsed is a file and, when it was found, what parsing it gave.
type parsed[T any] struct {
	file
	val      T
	parseErr error // why the file is not what it is read as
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
	return &Walker{c: g, res: refs.New(g), pool: make(pool, maxGoroutines), maxNodes: MaxNodes, maxText: MaxText,
		reading: make(chan struct{}, gate.MaxInFlight)}
}

// Walk reads the workflows of repo ("owner/name") at commit. ref is only reported.
func (w *Walker) Walk(repo, ref, commit string) Result {
	doc := output.Document{Repository: repo, Ref: ref, Commit: commit, Workflows: []output.Workflow{}}
	rep := &report{}
	lock := w.lockfileOf(rep, repo, commit)
	paths := w.workflowPaths(rep, repo, commit)
	if rep.err == nil {
		doc.Workflows = fanOut(w.pool, rep, len(paths), func(i int, rep *report) output.Workflow {
			return w.workflow(rep, repo, commit, paths[i], lock)
		})
	}
	// Over maxNodes the walk ended early, so what it found is only a part of the truth.
	if w.nodes.Load() <= w.maxNodes {
		problems, ok := texts(rep.probs, w.maxText)
		notes, okNotes := texts(rep.notes, w.maxText)
		// Without a problem, the document is what gets printed.
		if ok && okNotes && (rep.err != nil || len(problems) > 0 || doc.TextSize() <= w.maxText) {
			return Result{Document: doc, Problems: problems, Notes: notes, Err: rep.err}
		}
	}
	doc.Workflows = []output.Workflow{}
	return Result{Document: doc, Err: fmt.Errorf("%w: more than %d jobs and dependencies, or more than %d MB of text in them",
		ErrTooLarge, w.maxNodes, w.maxText>>20)}
}

// spend counts n more jobs or dependencies, before they are made. It is false when the
// tree has too many; then nothing more is followed, and no more requests are sent.
func (w *Walker) spend(n int) bool {
	if w.nodes.Add(int64(n)) > w.maxNodes {
		w.c.Stop()
		return false
	}
	return true
}

// scope is where a file being read lives, and which lockfile applies to it.
type scope struct {
	repo, commit string
	lock         pin.Lock
	remote       bool // inside a followed remote action: ./ is the caller's workspace and cannot be read
	// stack holds the files being followed, outermost first: the reusable workflows and
	// then the actions, because an action cannot call a workflow.
	stack     []fileKey
	workflows int // how many files of stack are reusable workflows
}

// How deep files may be nested. GitHub counts the two kinds apart: a workflow can have
// up to nine levels of reusable workflows below it, and the runner takes ten levels of
// actions in a job. The walk is never stricter than GitHub: what is nested deeper than
// this does not run there either, and is reported.
const (
	maxWorkflowDepth = 10
	maxActionDepth   = 10
)

// listingLimit is how many entries of a directory the contents API lists at most.
const listingLimit = 1000

func (w *Walker) workflowPaths(rep *report, repo, commit string) []string {
	const dir = ".github/workflows"
	where := at(dir)
	var raw json.RawMessage
	f := w.read(contentsPath(repo, commit, dir), &raw)
	switch f.state {
	case fileFound:
	case fileFailed:
		rep.fail(f.apiErr)
		return nil
	case fileUnavailable:
		rep.problem(where, "the directory is %s", f.why())
		return nil
	default:
		return nil // no workflows directory
	}
	var list []struct {
		Type, Path string
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		rep.problem(where, "not a directory")
		return nil
	}
	if len(list) >= listingLimit {
		// With a full list, nothing says whether the directory holds more.
		rep.problem(where, "the directory has %d entries or more, and GitHub lists only the first %d: workflows may be missing", listingLimit, listingLimit)
		return nil
	}
	var out []string
	for _, e := range list {
		if e.Type != "file" || !(strings.HasSuffix(e.Path, ".yml") || strings.HasSuffix(e.Path, ".yaml")) {
			continue
		}
		if output.HasUnsafe(e.Path) {
			rep.problem(at("workflow ", e.Path), "the file name contains a control character")
			continue
		}
		out = append(out, e.Path)
	}
	sort.Strings(out)
	return out
}

func (w *Walker) workflow(rep *report, repo, commit, p string, lock *lockfile.Lockfile) output.Workflow {
	out := output.Workflow{Path: p, Jobs: []output.Job{}}
	wf := load(w, &w.workflows, rep, repo, commit, p, workflow.ParseWorkflow)
	switch {
	case wf.state == fileFailed:
		return out // the failure is reported
	case wf.state != fileFound:
		rep.problem(at(p), "the workflow file is %s", wf.why())
		return out
	case wf.parseErr != nil:
		rep.problem(at(p), "%v", wf.parseErr)
		return out
	}
	sc := scope{repo: repo, commit: commit, lock: pin.Lock{File: lock, Workflow: p}}
	out.Jobs = w.jobList(rep, at(p, ", job "), sc, wf.val.Jobs)
	return out
}

// jobList walks the jobs at the same time. A job is located by prefix and its ID.
func (w *Walker) jobList(rep *report, prefix *place, sc scope, js []workflow.Job) []output.Job {
	if !w.spend(len(js)) {
		return []output.Job{}
	}
	return fanOut(w.pool, rep, len(js), func(i int, rep *report) output.Job {
		return output.Job{ID: js[i].ID, Dependencies: w.job(rep, prefix.in(js[i].ID), sc, js[i])}
	})
}

// job lists the dependencies of a job in the order they are used: the container,
// the services, then the steps.
func (w *Walker) job(rep *report, where *place, sc scope, j workflow.Job) []output.Dependency {
	deps := []output.Dependency{}
	add := func(d output.Dependency, ok bool) {
		if ok {
			deps = append(deps, d)
		}
	}
	if j.Uses != nil {
		if w.spend(1) {
			add(w.reusable(rep, where, sc, j.Uses))
		}
		return deps // a job that calls a workflow has no steps, container or services
	}
	n := len(j.Steps)
	if j.Container != nil {
		n++
	}
	for _, s := range j.Services {
		if s.Image != nil {
			n++
		}
	}
	if !w.spend(n) {
		return deps
	}
	if j.Container != nil {
		add(w.image(rep, where.in(", container"), j.Container, output.SourceContainer))
	}
	for _, s := range j.Services {
		if s.Image != nil {
			add(w.image(rep, where.in(", service ", s.ID), s.Image, output.SourceService))
		}
	}
	nodes := fanOut(w.pool, rep, len(j.Steps), func(i int, rep *report) node {
		s := j.Steps[i]
		return nodeOf(w.use(rep, where.in(", step ", strconv.Itoa(s.Number)), sc, s.Uses, output.SourceStep))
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
func (w *Walker) use(rep *report, where *place, sc scope, u *workflow.Use, src output.Source) (output.Dependency, bool) {
	if u.Err != nil {
		rep.problem(where, "%s: %v", u.Written, u.Err)
		return output.Dependency{}, false
	}
	switch u.Uses.Kind {
	case uses.Docker:
		return w.image(rep, where, &workflow.Image{Written: u.Written, VersionComment: u.VersionComment, Image: u.Uses.Image}, src)
	case uses.Local:
		dep := output.Dependency{Kind: output.KindLocalAction, Source: src, Uses: u.Written, Name: u.Name, Pin: output.PinLocal}
		if u.Uses.Root == uses.Workspace && sc.remote {
			return dep, true // the caller's workspace
		}
		children, there := w.follow(rep, where, sc, sc.repo, sc.commit, u.Uses.Path, u.Written)
		dep.Children = children
		if !there {
			if u.Uses.Root != uses.Workspace {
				noAction(rep.problem, where, sc.repo, sc.commit, u)
				return output.Dependency{}, false
			}
			// ./ is the workspace, and an earlier step can put an action there that the
			// commit does not have (a checkout of another repository, a build). Nothing
			// says what it is, so it is not pinned.
			noAction(rep.note, where, sc.repo, sc.commit, u)
			dep.Pin = output.PinNone
		}
		return dep, true
	}
	r := u.Uses
	d, err := pin.Decide(w.res, sc.lock, r)
	if err != nil {
		w.refFailed(rep, where, u, err)
		return output.Dependency{}, false
	}
	dep := output.Dependency{Kind: output.KindAction, Source: src, Uses: u.Written, Name: u.Name, Ref: r.Ref,
		Commit: d.Commit, LockedRef: d.LockedRef, Pin: d.Pin}
	if d.Pin == output.PinSHA {
		dep.VersionComment = u.VersionComment
	}
	entry, _ := sc.lock.Entry(r) // empty when nothing locks it: its children stay unlocked
	child := scope{repo: r.Owner + "/" + r.Repo, commit: d.Commit, remote: true, stack: sc.stack, workflows: sc.workflows,
		lock: pin.Lock{File: sc.lock.File, Workflow: sc.lock.Workflow, Parent: &entry}}
	if sc.lock.File == nil {
		child.lock = pin.Lock{}
	}
	children, there := w.follow(rep, where, child, child.repo, d.Commit, r.Path, u.Written)
	if !there {
		noAction(rep.problem, where, child.repo, d.Commit, u)
		return output.Dependency{}, false
	}
	dep.Children = children
	return dep, true
}

// refFailed reports why the ref of u was not resolved: a problem of the dependency when
// the failure is about the ref, a failure of the run when it is not.
func (w *Walker) refFailed(rep *report, where *place, u *workflow.Use, err error) {
	var re *refs.Error
	if errors.As(err, &re) {
		rep.problem(where, "%s: %v", u.Written, err)
		return
	}
	w.c.Stop()
	rep.fail(err)
}

// noAction tells through say (the problem or the note of a report) that the directory that
// u names has no action.
func noAction(say func(*place, string, ...any), where *place, repo, commit string, u *workflow.Use) {
	say(where, "%s: no action.yml, action.yaml or Dockerfile in %s", u.Written, strings.TrimPrefix(path.Join(repo+"@"+commit, u.Uses.Path), "/"))
}

// follow reads the action in dir of repo at commit and returns what it uses. there is
// false when dir has no action, which the caller reports; whatever else is wrong is
// reported here.
func (w *Walker) follow(rep *report, where *place, sc scope, repo, commit, dir, written string) (children []output.Dependency, there bool) {
	var act parsed[*workflow.Action]
	var p string
	for _, name := range []string{"action.yml", "action.yaml"} {
		p = path.Join(dir, name)
		if act = load(w, &w.actions, rep, repo, commit, p, workflow.ParseAction); act.state != fileMissing {
			break
		}
	}
	switch act.state {
	case fileFound:
	case fileFailed:
		return nil, true // the failure is reported; "no action.yml" would be wrong
	case fileMissing:
		return nil, w.dockerfileAction(rep, where, sc, repo, commit, dir, written)
	default:
		rep.problem(where, "%s: %s is %s", written, p, act.why())
		return nil, true
	}
	sc, ok := w.enter(rep, where, sc, fileKey{strings.ToLower(repo), commit, p}, written, false)
	if !ok {
		return nil, true
	}
	if act.parseErr != nil {
		rep.problem(where, "%s: %s: %v", written, p, act.parseErr)
		return nil, true
	}
	a := act.val
	switch a.Using {
	case workflow.UsingComposite:
		if !w.spend(len(a.Steps)) {
			return nil, true
		}
		inside := where.in(" -> ", written)
		return found(fanOut(w.pool, rep, len(a.Steps), func(i int, rep *report) node {
			s := a.Steps[i]
			return nodeOf(w.use(rep, inside.in(" step ", strconv.Itoa(s.Number)), sc, s.Uses, output.SourceStep))
		})), true
	case workflow.UsingDocker:
		if a.Image != nil && w.spend(1) {
			if d, ok := w.image(rep, where.in(" -> ", written), a.Image, output.SourceRunsImage); ok {
				return []output.Dependency{d}, true
			}
		}
	}
	return nil, true
}

// dockerfileAction handles a directory that has no action.yml and no action.yaml. GitHub
// then takes a Dockerfile in it (or a dockerfile) as a docker action; it has nothing the
// walk can follow. It is false for a directory without one, which is not an action.
func (w *Walker) dockerfileAction(rep *report, where *place, sc scope, repo, commit, dir, written string) bool {
	for _, name := range []string{"Dockerfile", "dockerfile"} {
		p := path.Join(dir, name)
		k := fileKey{strings.ToLower(repo), commit, p}
		f := w.present.Do(k, func() file {
			_, f := w.readFile(repo, commit, p)
			return f
		})
		switch f.state {
		case fileFound, fileTooLarge:
			w.enter(rep, where, sc, k, written, false) // it counts for the depth like any action
			return true
		case fileFailed:
			rep.fail(f.apiErr)
			return true
		case fileUnavailable:
			rep.problem(where, "%s: %s is %s", written, p, f.why())
			return true
		}
	}
	return false
}

// image turns an image reference into a dependency node.
func (w *Walker) image(rep *report, where *place, img *workflow.Image, src output.Source) (output.Dependency, bool) {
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
	res := w.locks.Do(key, func() (out lockResult) {
		f := w.parseFile(repo, commit, lockfile.Path, func(data []byte) { out.lock, out.parseErr = lockfile.Parse(data) })
		switch f.state {
		case fileFound, fileMissing:
		case fileFailed:
			out.err = f.apiErr
		default:
			out.parseErr = fmt.Errorf("the lockfile is %s", f.why())
		}
		return out
	})
	if res.err != nil {
		rep.fail(res.err)
	}
	if res.parseErr != nil {
		rep.onceProblem(key, at(repo, " ", lockfile.Path), "%v", res.parseErr)
		return nil
	}
	return res.lock
}

// load reads the file p of repo at commit and parses it, once for all the uses of the
// file: m remembers what parse gave, not the text. A failure of the API is reported in rep.
func load[T any](w *Walker, m *fetch.Memo[fileKey, parsed[T]], rep *report, repo, commit, p string, parse func([]byte) (T, error)) parsed[T] {
	f := m.Do(fileKey{strings.ToLower(repo), commit, p}, func() (out parsed[T]) {
		out.file = w.parseFile(repo, commit, p, func(data []byte) { out.val, out.parseErr = parse(data) })
		return out
	})
	if f.state == fileFailed {
		rep.fail(f.apiErr)
	}
	return f
}

// parseFile reads one file at a commit and, when it is found, calls parse with its text.
// While a file is parsed it takes about a hundred times its size in memory, so one is parsed
// at a time, and no more are fetched meanwhile than there can be requests in flight.
func (w *Walker) parseFile(repo, commit, p string, parse func(data []byte)) file {
	w.reading <- struct{}{}
	defer func() { <-w.reading }()
	data, f := w.readFile(repo, commit, p)
	if f.state == fileFound {
		w.parsing.Lock()
		defer w.parsing.Unlock()
		parse(data)
	}
	return f
}

// readFile reads one file at a commit. The data is set only with fileFound.
func (w *Walker) readFile(repo, commit, p string) ([]byte, file) {
	var raw json.RawMessage
	if f := w.read(contentsPath(repo, commit, p), &raw); f.state != fileFound {
		return nil, f
	}
	var r struct {
		Type, Encoding, Content string
	}
	if json.Unmarshal(raw, &r) != nil || r.Type != "file" { // a directory is a JSON array
		return nil, file{state: fileNotFile}
	}
	switch r.Encoding {
	case "base64":
		b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(r.Content, "\n", ""))
		if err != nil {
			w.c.Stop()
			return nil, file{state: fileFailed, apiErr: fmt.Errorf("GitHub sent unreadable contents for %s: %w", p, err)}
		}
		return b, file{state: fileFound}
	case "none":
		return nil, file{state: fileTooLarge}
	}
	w.c.Stop()
	return nil, file{state: fileFailed, apiErr: fmt.Errorf("GitHub sent contents of %s in the unknown encoding %q", p, r.Encoding)}
}

func contentsPath(repo, commit, p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return fmt.Sprintf("repos/%s/contents/%s?ref=%s", strings.ToLower(repo), path.Join(segs...), commit)
}

// read reads path into out and says how that went, as far as the answer alone tells:
// found, missing, unavailable or failed. A failure of the API stops the requests not yet sent.
func (w *Walker) read(p string, out any) file {
	err := w.c.Get(p, out)
	switch {
	case err == nil:
		return file{state: fileFound}
	case apierr.Missing(err):
		return file{state: fileMissing}
	}
	if why, ok := apierr.Unavailable(err); ok {
		return file{state: fileUnavailable, detail: why}
	}
	w.c.Stop()
	return file{state: fileFailed, apiErr: err}
}

// enter adds the file k to the files being followed; isWorkflow tells a reusable workflow
// from an action. It is false (and reported) when the file is already being followed (a
// cycle) or when files of its kind are nested too deep.
func (w *Walker) enter(rep *report, where *place, sc scope, k fileKey, written string, isWorkflow bool) (scope, bool) {
	for _, f := range sc.stack {
		if f == k {
			rep.problem(where, "%s: cycle: %s/%s uses itself again", written, f.repo, f.path)
			return sc, false
		}
	}
	depth, limit, what := len(sc.stack)-sc.workflows, maxActionDepth, "actions"
	if isWorkflow {
		depth, limit, what = sc.workflows, maxWorkflowDepth, "reusable workflows"
	}
	if depth >= limit {
		rep.problem(where, "%s: depth limit exceeded: more than %d %s are nested", written, limit, what)
		return sc, false
	}
	sc.stack = append(sc.stack[:len(sc.stack):len(sc.stack)], k)
	if isWorkflow {
		sc.workflows++
	}
	return sc, true
}

// reusable turns a job-level `uses:` into a node whose Jobs are the jobs of the called
// workflow. The call itself is never pinned by a lockfile: the dependencies of the
// callee are covered by the lockfile of the repository that holds it.
func (w *Walker) reusable(rep *report, where *place, sc scope, u *workflow.Use) (output.Dependency, bool) {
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
		Name: u.Name, Pin: output.PinLocal, Jobs: []output.Job{}}
	repo, commit := sc.repo, sc.commit
	if r.Kind == uses.Remote {
		if r.Path == "" {
			rep.problem(where, "%s: invalid reusable workflow reference: it needs the path of a workflow file (owner/repo/path/to/workflow.yml@ref)", u.Written)
			return output.Dependency{}, false
		}
		call := pin.Lock{File: sc.lock.File, Parent: &lockfile.Entry{}} // strict, never a hit
		d, err := pin.Decide(w.res, call, r)
		if err != nil {
			w.refFailed(rep, where, u, err)
			return output.Dependency{}, false
		}
		repo, commit = r.Owner+"/"+r.Repo, d.Commit
		dep.Kind, dep.Name, dep.Ref, dep.Commit, dep.Pin = output.KindReusableWorkflow, repo+"/"+r.Path, r.Ref, d.Commit, d.Pin
		if d.Pin == output.PinSHA {
			dep.VersionComment = u.VersionComment
		}
	}
	wf := load(w, &w.workflows, rep, repo, commit, r.Path, workflow.ParseWorkflow)
	switch {
	case wf.state == fileFailed:
		return output.Dependency{}, false // the failure is reported
	case wf.state != fileFound:
		rep.problem(where, "%s: workflow file %s of %s@%s is %s", u.Written, r.Path, repo, commit, wf.why())
		return output.Dependency{}, false
	}
	callee, ok := w.enter(rep, where, sc, fileKey{strings.ToLower(repo), commit, r.Path}, u.Written, true)
	if !ok {
		return output.Dependency{}, false
	}
	if wf.parseErr != nil {
		rep.problem(where, "%s: %s: %v", u.Written, r.Path, wf.parseErr)
		return output.Dependency{}, false
	}
	callee.repo, callee.commit, callee.remote = repo, commit, repo != sc.repo || commit != sc.commit || sc.remote
	callee.lock = pin.Lock{File: w.lockfileOf(rep, repo, commit), Workflow: r.Path}
	dep.Jobs = append(dep.Jobs, w.jobList(rep, where.in(" -> "), callee, wf.val.Jobs)...)
	return dep, true
}
