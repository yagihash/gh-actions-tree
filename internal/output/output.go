// Package output holds the JSON document that `gh actions-tree --json` prints, and
// its encoder. Field names and order are part of the output format.
package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode"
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
	Repository string     `json:"repository"`
	Ref        string     `json:"ref"`
	Commit     string     `json:"commit"`
	Workflows  []Workflow `json:"workflows"`
}

// Workflow is one workflow file.
type Workflow struct {
	Path string `json:"path"`
	Jobs []Job  `json:"jobs"`
}

// Job is one job and its direct dependencies, in the order they are used.
type Job struct {
	ID           string       `json:"id"`
	Dependencies []Dependency `json:"dependencies"`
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

// MarshalJSON writes the fields in the documented order. "pinned" comes from Pin.
func (d Dependency) MarshalJSON() ([]byte, error) {
	if !d.Kind.valid() || !d.Source.valid() || !d.Pin.valid() {
		return nil, fmt.Errorf("invalid dependency %q: kind %q, source %q, pin %q", d.Uses, d.Kind, d.Source, d.Pin)
	}
	if d.Jobs != nil && d.Kind != KindReusableWorkflow && d.Kind != KindLocalReusableWorkflow {
		return nil, fmt.Errorf("invalid dependency %q: only a reusable workflow has jobs", d.Uses)
	}
	var b bytes.Buffer
	b.WriteByte('{')
	first := true
	field := func(name string, v any) error {
		raw, err := encode(v)
		if err != nil {
			return err
		}
		if !first {
			b.WriteByte(',')
		}
		first = false
		fmt.Fprintf(&b, "%q:%s", name, raw)
		return nil
	}
	children := d.Children
	if children == nil {
		children = []Dependency{}
	}
	steps := []struct {
		name string
		val  any
		skip bool
	}{
		{"kind", d.Kind, false},
		{"source", d.Source, false},
		{"uses", d.Uses, false},
		{"name", d.Name, false},
		{"ref", d.Ref, false},
		{"version_comment", d.VersionComment, d.VersionComment == ""},
		{"commit", d.Commit, d.Commit == ""},
		{"locked_ref", d.LockedRef, d.LockedRef == ""},
		{"digest", d.Digest, d.Digest == ""},
		{"pinned", d.Pin.Pinned(), false},
		{"pin", d.Pin, false},
		{"children", children, false},
		{"jobs", fixJobs(d.Jobs), d.Jobs == nil},
	}
	for _, s := range steps {
		if s.skip {
			continue
		}
		if err := field(s.name, s.val); err != nil {
			return nil, err
		}
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// encode is json.Marshal without HTML escaping.
func encode(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

// Unsafe reports whether r must not reach a terminal: C0 and C1 controls, and the
// invisible format characters (bidi controls, zero-width characters, line and
// paragraph separators) that can reorder or hide text. It is the one predicate
// for every check of text from outside.
func Unsafe(r rune) bool {
	return r < 0x20 || (r >= 0x7f && r <= 0x9f) ||
		unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
}

// HasUnsafe reports whether s contains an unsafe character.
func HasUnsafe(s string) bool { return strings.ContainsFunc(s, Unsafe) }

// Clean removes the unsafe characters of text that comes from outside (an error
// message, a ref name), except newline and tab. Use Sanitize for a Document.
func Clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && Unsafe(r) {
			return -1
		}
		return r
	}, s)
}

// cleanError is an error whose message has been cleaned; it still unwraps to the original.
type cleanError struct {
	msg string
	err error
}

func (e cleanError) Error() string { return e.msg }
func (e cleanError) Unwrap() error { return e.err }

// CleanError returns err with the unsafe characters removed from its message. It
// is for an error built from text that comes from outside, where the error is made.
func CleanError(err error) error {
	if err == nil {
		return nil
	}
	return cleanError{Clean(err.Error()), err}
}

// text makes one line of text safe: unsafe characters are removed, newline and
// tab become a space.
func text(s string) string {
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

// Sanitize returns a copy of d whose every string is safe to print on a terminal
// and fits on one line. It is called once, where the Document enters the program;
// the encoder and renderers trust it and do not clean again.
func Sanitize(d Document) Document {
	d.Repository, d.Ref, d.Commit = text(d.Repository), text(d.Ref), text(d.Commit)
	if d.Workflows != nil {
		ws := make([]Workflow, len(d.Workflows))
		for i, w := range d.Workflows {
			ws[i] = Workflow{Path: text(w.Path), Jobs: sanitizeJobs(w.Jobs)}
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
		out[i] = Job{ID: text(j.ID), Dependencies: sanitizeDeps(j.Dependencies)}
	}
	return out
}

func sanitizeDeps(deps []Dependency) []Dependency {
	if deps == nil {
		return nil
	}
	out := make([]Dependency, len(deps))
	for i, d := range deps {
		d.Uses, d.Name, d.Ref = text(d.Uses), text(d.Name), text(d.Ref)
		d.VersionComment, d.Commit = text(d.VersionComment), text(d.Commit)
		d.LockedRef, d.Digest = text(d.LockedRef), text(d.Digest)
		d.Children = sanitizeDeps(d.Children)
		d.Jobs = sanitizeJobs(d.Jobs)
		out[i] = d
	}
	return out
}

// Encode writes the document as indented JSON (two spaces) and a final newline.
// A nil workflows or jobs list is written as []. The Document must have gone through
// Sanitize: Encode does not clean it again.
func Encode(w io.Writer, d Document) error {
	out := struct {
		SchemaVersion int `json:"schema_version"`
		Document
	}{SchemaVersion, d}
	out.Workflows = append([]Workflow{}, d.Workflows...)
	for i := range out.Workflows {
		out.Workflows[i].Jobs = fixJobs(out.Workflows[i].Jobs)
	}
	raw, err := encode(out)
	if err != nil {
		return err
	}
	var ind bytes.Buffer
	if err := json.Indent(&ind, raw, "", "  "); err != nil {
		return err
	}
	ind.WriteByte('\n')
	_, err = w.Write(ind.Bytes())
	return err
}

// fixJobs turns nil lists into empty ones, without changing the input.
func fixJobs(jobs []Job) []Job {
	out := make([]Job, len(jobs))
	for i, j := range jobs {
		if j.Dependencies == nil {
			j.Dependencies = []Dependency{}
		}
		out[i] = j
	}
	return out
}
