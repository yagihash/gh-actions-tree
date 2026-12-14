// Package output holds the JSON document that `gh actions-tree --json` prints, and
// its encoder. Field names and order are part of the output format.
package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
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
		{"uses", Clean(d.Uses), false},
		{"name", Clean(d.Name), false},
		{"ref", Clean(d.Ref), false},
		{"version_comment", Clean(d.VersionComment), d.VersionComment == ""},
		{"commit", Clean(d.Commit), d.Commit == ""},
		{"locked_ref", Clean(d.LockedRef), d.LockedRef == ""},
		{"digest", Clean(d.Digest), d.Digest == ""},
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

// Clean removes the control characters of text that comes from outside (a comment,
// a ref name), except newline and tab, so it is safe on a terminal.
func Clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return -1
		}
		return r
	}, s)
}

// Encode writes the document as indented JSON (two spaces) and a final newline.
// A nil workflows or jobs list is written as [].
func Encode(w io.Writer, d Document) error {
	out := struct {
		SchemaVersion int `json:"schema_version"`
		Document
	}{SchemaVersion, d}
	out.Repository, out.Ref, out.Commit = Clean(d.Repository), Clean(d.Ref), Clean(d.Commit)
	out.Workflows = append([]Workflow{}, d.Workflows...)
	for i := range out.Workflows {
		out.Workflows[i].Path = Clean(out.Workflows[i].Path)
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

// fixJobs cleans job ids and turns nil lists into empty ones, without changing the input.
func fixJobs(jobs []Job) []Job {
	out := make([]Job, len(jobs))
	for i, j := range jobs {
		j.ID = Clean(j.ID)
		if j.Dependencies == nil {
			j.Dependencies = []Dependency{}
		}
		out[i] = j
	}
	return out
}
