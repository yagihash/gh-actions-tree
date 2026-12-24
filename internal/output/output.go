// Package output holds the JSON document that `gh actions-tree --json` prints, and
// its encoder. Field names and order are part of the output format.
package output

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SchemaVersion is the value of the top-level schema_version field.
const SchemaVersion = 1

// Kind is what a dependency is.
type Kind string

const (
	KindAction                Kind = "action"
	KindLocalAction           Kind = "local_action"
	KindReusableWorkflow      Kind = "reusable_workflow"
	KindLocalReusableWorkflow Kind = "local_reusable_workflow"
	KindDockerImage           Kind = "docker_image"
)

// Source is where a dependency was written.
type Source string

const (
	SourceStep      Source = "step"
	SourceJob       Source = "job" // a job-level uses:
	SourceContainer Source = "container"
	SourceService   Source = "service"
	SourceRunsImage Source = "runs_image"
)

// Pin says how a dependency is pinned.
type Pin string

const (
	PinSHA      Pin = "sha"
	PinLockfile Pin = "lockfile"
	PinDigest   Pin = "digest"
	PinLocal    Pin = "local"
	PinTag      Pin = "tag"
	PinBranch   Pin = "branch"
	PinNone     Pin = "none"
)

// Pinned reports whether the pin fixes the code. It is the one place that decides
// the "pinned" field, so it cannot disagree with "pin".
func (p Pin) Pinned() bool {
	switch p {
	case PinSHA, PinLockfile, PinDigest, PinLocal:
		return true
	}
	return false
}

func (k Kind) valid() bool {
	switch k {
	case KindAction, KindLocalAction, KindReusableWorkflow, KindLocalReusableWorkflow, KindDockerImage:
		return true
	}
	return false
}

func (s Source) valid() bool {
	switch s {
	case SourceStep, SourceJob, SourceContainer, SourceService, SourceRunsImage:
		return true
	}
	return false
}

func (p Pin) valid() bool {
	switch p {
	case PinSHA, PinLockfile, PinDigest, PinLocal, PinTag, PinBranch, PinNone:
		return true
	}
	return false
}

// Document is the whole output.
type Document struct {
	Repository string
	Ref        string
	Commit     string
	Workflows  []Workflow
}

// TextSize is how many bytes of text d holds. Parts of d can share one text; it counts for
// each of them, because it is printed for each.
func (d Document) TextSize() int64 {
	n := int64(len(d.Repository) + len(d.Ref) + len(d.Commit))
	for _, w := range d.Workflows {
		n += int64(len(w.Path)) + jobsText(w.Jobs)
	}
	return n
}

func jobsText(jobs []Job) int64 {
	n := int64(0)
	for _, j := range jobs {
		n += int64(len(j.ID)) + depsText(j.Dependencies)
	}
	return n
}

func depsText(deps []Dependency) int64 {
	n := int64(0)
	for _, d := range deps {
		for _, s := range []string{d.Uses, d.Name, d.Ref, d.VersionComment, d.Commit, d.LockedRef, d.Digest} {
			n += int64(len(s))
		}
		n += depsText(d.Children) + jobsText(d.Jobs)
	}
	return n
}

// Workflow is one workflow file.
type Workflow struct {
	Path string
	Jobs []Job
}

// Job is one job and its direct dependencies, in the order they are used.
type Job struct {
	ID           string
	Dependencies []Dependency
}

// Dependency is an action, reusable workflow or Docker image.
type Dependency struct {
	Kind           Kind
	Source         Source
	Uses           string // exactly as written, including a trailing comment
	Name           string
	Ref            string
	VersionComment string // only when set
	Commit         string // only when set
	LockedRef      string // only when set
	Digest         string // only when set
	Pin            Pin
	Children       []Dependency
	// Jobs is the jobs of a reusable workflow. It is nil for every other kind and
	// then not printed.
	Jobs []Job
}

// check reports the first dependency from d down that cannot be printed.
func (d Dependency) check() error {
	if !d.Kind.valid() || !d.Source.valid() || !d.Pin.valid() {
		return fmt.Errorf("invalid dependency %q: kind %q, source %q, pin %q", d.Uses, d.Kind, d.Source, d.Pin)
	}
	if d.Jobs != nil && d.Kind != KindReusableWorkflow && d.Kind != KindLocalReusableWorkflow {
		return fmt.Errorf("invalid dependency %q: only a reusable workflow has jobs", d.Uses)
	}
	for _, c := range d.Children {
		if err := c.check(); err != nil {
			return err
		}
	}
	return checkJobs(d.Jobs)
}

func checkJobs(jobs []Job) error {
	for _, j := range jobs {
		for _, d := range j.Dependencies {
			if err := d.check(); err != nil {
				return err
			}
		}
	}
	return nil
}

// Unsafe reports whether r must not reach a terminal: C0 and C1 controls, and the
// invisible format characters (bidi controls, zero-width characters, line and
// paragraph separators) that can reorder or hide text. It is the one predicate
// for every check of text from outside.
func Unsafe(r rune) bool {
	if r < utf8.RuneSelf {
		return r < 0x20 || r == 0x7f
	}
	return r <= 0x9f || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
}

// HasUnsafe reports whether s contains an unsafe character.
func HasUnsafe(s string) bool { return strings.ContainsFunc(s, Unsafe) }

// Line makes text one safe line: unsafe characters are removed, newline and tab become a
// space. Text that comes from outside (a value of a file, a ref name, the message of an
// error) goes through it where it is read, and a Document as a whole through Sanitize. So
// such a text cannot begin a line of its own in the output: a line that looks like one of
// the program's, or one that begins with "::", which GitHub Actions reads as a workflow
// command in the output of a step.
func Line(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return ' '
		case Unsafe(r):
			return -1
		}
		return r
	}, s)
}

// lineError is an error whose message has been made one safe line; it still unwraps to
// the original.
type lineError struct {
	msg string
	err error
}

func (e lineError) Error() string { return e.msg }
func (e lineError) Unwrap() error { return e.err }

// LineError returns err with its message made one safe line (see Line). It is for an
// error built from text that comes from outside, where the error is made.
func LineError(err error) error {
	if err == nil {
		return nil
	}
	return lineError{strings.TrimSpace(Line(err.Error())), err}
}

// commandMark begins a workflow command in the older syntax of GitHub Actions
// ("##[error]text"). The runner looks for it anywhere in a line that a step prints, and
// text from outside (the comment after a uses, a job id, a file name) can hold it. So the
// program never prints it: BreakCommands is for the text that people read, and Encode
// writes it another way.
const commandMark = "##["

// BreakCommands returns a writer that writes to w with a space put between "##" and a
// "[" that follows it, so that nothing written is a workflow command (see commandMark).
// It is for text that people read; it would change the values of a JSON document.
func BreakCommands(w io.Writer) io.Writer { return &commandBreaker{w: w} }

type commandBreaker struct {
	w      io.Writer
	hashes int // how many '#' end what was written so far, at most 2
}

// Write keeps what it needs between calls, so the mark is found also when it comes in pieces.
func (c *commandBreaker) Write(p []byte) (int, error) {
	out := make([]byte, 0, len(p)+1)
	for _, b := range p {
		switch {
		case b == '#':
			c.hashes = min(c.hashes+1, 2)
		case b == '[' && c.hashes == 2:
			out = append(out, ' ')
			c.hashes = 0
		default:
			c.hashes = 0
		}
		out = append(out, b)
	}
	if _, err := c.w.Write(out); err != nil {
		return 0, err
	}
	return len(p), nil
}

// escapedMark is commandMark as Encode writes it: its first character as a JSON escape. A
// JSON parser reads the same string back, so the values stay as they are written.
const escapedMark = `\u0023#[`

// Sanitize returns a copy of d whose every string is safe to print on a terminal
// and fits on one line. It is called once, where the Document enters the program;
// the encoder and renderers trust it and do not clean again.
func Sanitize(d Document) Document {
	d.Repository, d.Ref, d.Commit = Line(d.Repository), Line(d.Ref), Line(d.Commit)
	if d.Workflows != nil {
		ws := make([]Workflow, len(d.Workflows))
		for i, w := range d.Workflows {
			ws[i] = Workflow{Path: Line(w.Path), Jobs: sanitizeJobs(w.Jobs)}
		}
		d.Workflows = ws
	}
	return d
}

func sanitizeJobs(jobs []Job) []Job {
	if jobs == nil {
		return nil
	}
	out := make([]Job, len(jobs))
	for i, j := range jobs {
		out[i] = Job{ID: Line(j.ID), Dependencies: sanitizeDeps(j.Dependencies)}
	}
	return out
}

func sanitizeDeps(deps []Dependency) []Dependency {
	if deps == nil {
		return nil
	}
	out := make([]Dependency, len(deps))
	for i, d := range deps {
		d.Uses, d.Name, d.Ref = Line(d.Uses), Line(d.Name), Line(d.Ref)
		d.VersionComment, d.Commit = Line(d.VersionComment), Line(d.Commit)
		d.LockedRef, d.Digest = Line(d.LockedRef), Line(d.Digest)
		d.Children = sanitizeDeps(d.Children)
		d.Jobs = sanitizeJobs(d.Jobs)
		out[i] = d
	}
	return out
}

// Encode writes the document as indented JSON (two spaces) and a final newline. An empty
// list is written as [], also when it is nil. The Document must have gone through
// Sanitize: Encode does not clean it again. A "##[" in a value is written as
// "\u0023#[" (see commandMark). Nothing is written for a document that is not valid.
func Encode(w io.Writer, d Document) error {
	for _, wf := range d.Workflows {
		if err := checkJobs(wf.Jobs); err != nil {
			return err
		}
	}
	e := newEncoder(w)
	e.nest('{', '}', func() {
		e.raw("schema_version", strconv.Itoa(SchemaVersion))
		e.text("repository", d.Repository)
		e.text("ref", d.Ref)
		e.text("commit", d.Commit)
		list(e, "workflows", d.Workflows, func(wf Workflow) {
			e.text("path", wf.Path)
			e.jobs(wf.Jobs)
		})
	})
	e.w.WriteByte('\n')
	return e.w.Flush()
}

// encoder writes indented JSON, laid out as json.Indent does it. It writes piece by piece:
// a document can be large, and its JSON is many times larger than the tree in memory.
type encoder struct {
	w     *bufio.Writer // it remembers a failed write, and Flush returns it
	depth int
	empty bool // the innermost object or list has no member yet

	str     bytes.Buffer // what strings gives for one string
	strings *json.Encoder
}

func newEncoder(w io.Writer) *encoder {
	e := &encoder{w: bufio.NewWriter(w)}
	e.strings = json.NewEncoder(&e.str)
	e.strings.SetEscapeHTML(false)
	return e
}

// nest writes an object or a list; fn writes its members.
func (e *encoder) nest(open, end byte, fn func()) {
	e.w.WriteByte(open)
	e.depth, e.empty = e.depth+1, true
	fn()
	e.depth--
	if !e.empty {
		e.line()
	}
	e.empty = false
	e.w.WriteByte(end)
}

// member starts the next member of the innermost object or list.
func (e *encoder) member() {
	if !e.empty {
		e.w.WriteByte(',')
	}
	e.empty = false
	e.line()
}

func (e *encoder) line() {
	e.w.WriteByte('\n')
	for range e.depth {
		e.w.WriteString("  ")
	}
}

// raw writes a member of an object whose value is JSON already.
func (e *encoder) raw(name, value string) {
	e.member()
	e.w.WriteString(`"` + name + `": ` + value)
}

// text writes a member of an object whose value is a string.
func (e *encoder) text(name, value string) {
	e.raw(name, "")
	e.str.Reset()
	e.strings.Encode(value) // a string always has a JSON form
	s := bytes.TrimSuffix(e.str.Bytes(), []byte("\n"))
	e.w.Write(bytes.ReplaceAll(s, []byte(commandMark), []byte(escapedMark)))
}

// list writes a member of an object that is a list of objects; fn writes the members of one.
func list[T any](e *encoder, name string, items []T, fn func(T)) {
	e.raw(name, "")
	e.nest('[', ']', func() {
		for _, it := range items {
			e.member()
			e.nest('{', '}', func() { fn(it) })
		}
	})
}

func (e *encoder) jobs(jobs []Job) {
	list(e, "jobs", jobs, func(j Job) {
		e.text("id", j.ID)
		list(e, "dependencies", j.Dependencies, e.dependency)
	})
}

// dependency writes the fields of d in the documented order. "pinned" comes from Pin.
func (e *encoder) dependency(d Dependency) {
	e.text("kind", string(d.Kind))
	e.text("source", string(d.Source))
	e.text("uses", d.Uses)
	e.text("name", d.Name)
	e.text("ref", d.Ref)
	for _, f := range []struct{ name, value string }{
		{"version_comment", d.VersionComment}, {"commit", d.Commit}, {"locked_ref", d.LockedRef}, {"digest", d.Digest},
	} {
		if f.value != "" {
			e.text(f.name, f.value)
		}
	}
	e.raw("pinned", strconv.FormatBool(d.Pin.Pinned()))
	e.text("pin", string(d.Pin))
	list(e, "children", d.Children, e.dependency)
	if d.Jobs != nil {
		e.jobs(d.Jobs)
	}
}
