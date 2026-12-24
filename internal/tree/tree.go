// Package tree renders a Document as a text tree and prunes it to the unpinned
// dependencies. It trusts the Document: it must have gone through output.Sanitize,
// so every node is one line.
package tree

import (
	"bufio"
	"fmt"
	"io"

	"github.com/yagihash/gh-actions-tree/internal/output"
)

// Options are the choices of the renderer.
type Options struct {
	// ASCII draws the tree with |--, `-- and | instead of box-drawing characters.
	ASCII bool
	// Color paints the output with the 8 basic ANSI colors. Removing the escape
	// sequences gives the same text as without it.
	Color bool
	// Empty is the line printed when there are no workflows.
	Empty EmptyMessage
}

// EmptyMessage is the line printed when there are no workflows to show. The zero
// value is NoWorkflows.
type EmptyMessage string

const (
	NoWorkflows         EmptyMessage = "(no workflows)"
	NoUnpinnedWorkflows EmptyMessage = "no unpinned dependencies"
)

// painter wraps text in ANSI escape sequences, or leaves it alone when off.
type painter bool

const reset = "\x1b[0m"

func (p painter) paint(code, text string) string {
	if !p || text == "" {
		return text
	}
	return "\x1b[" + code + "m" + text + reset
}

func (p painter) bold(s string) string  { return p.paint("1", s) }
func (p painter) dim(s string) string   { return p.paint("2", s) }
func (p painter) red(s string) string   { return p.paint("31", s) }
func (p painter) green(s string) string { return p.paint("32", s) }
func (p painter) cyan(s string) string  { return p.paint("36", s) }

type glyphs struct{ branch, last, pipe, blank string }

var (
	unicodeGlyphs = glyphs{"├── ", "└── ", "│   ", "    "}
	asciiGlyphs   = glyphs{"|-- ", "`-- ", "|   ", "    "}
)

// Render writes the header and the tree of d to w.
func Render(w io.Writer, d output.Document, o Options) error {
	r := &renderer{w: bufio.NewWriter(w), g: unicodeGlyphs, p: painter(o.Color)}
	if o.ASCII {
		r.g = asciiGlyphs
	}
	commit := []rune(d.Commit)
	if len(commit) > 7 {
		commit = commit[:7]
	}
	r.w.WriteString(r.p.bold(fmt.Sprintf("%s @ %s (%s)", d.Repository, d.Ref, string(commit))) + "\n")
	if len(d.Workflows) == 0 {
		empty := o.Empty
		if empty == "" {
			empty = NoWorkflows
		}
		r.w.WriteString(string(empty) + "\n")
	}
	for i, wf := range d.Workflows {
		r.jobs(r.line("", r.p.bold(wf.Path), i == len(d.Workflows)-1), wf.Jobs)
	}
	return r.w.Flush()
}

// renderer writes the tree line by line.
type renderer struct {
	w *bufio.Writer // it remembers a failed write, and Flush returns it
	g glyphs
	p painter
}

// line writes one line of the tree and returns the prefix of the lines that hang under it.
// last tells that nothing follows it at its level.
func (r *renderer) line(prefix, text string, last bool) string {
	lead, cont := r.g.branch, r.g.pipe
	if last {
		lead, cont = r.g.last, r.g.blank
	}
	r.w.WriteString(r.p.dim(prefix + lead))
	r.w.WriteString(text)
	r.w.WriteByte('\n')
	return prefix + cont
}

func (r *renderer) jobs(prefix string, jobs []output.Job) {
	for i, j := range jobs {
		r.deps(r.line(prefix, r.p.cyan("job "+j.ID), i == len(jobs)-1), j.Dependencies, false)
	}
}

// deps writes dependencies and what hangs under them. more tells that something follows
// the last of them at their level.
func (r *renderer) deps(prefix string, deps []output.Dependency, more bool) {
	for i, d := range deps {
		below := r.line(prefix, r.dep(d), i == len(deps)-1 && !more)
		r.deps(below, d.Children, len(d.Jobs) > 0)
		r.jobs(below, d.Jobs)
	}
}

func (r *renderer) dep(d output.Dependency) string {
	label := "[" + string(d.Pin) + "]"
	if d.Pin == output.PinLockfile {
		label = "[lockfile: " + d.LockedRef + "]"
	}
	if d.Pin.Pinned() {
		return d.Uses + "  " + r.p.green(label)
	}
	return r.p.paint("1;31", "!") + r.p.red(" "+d.Uses+"  "+label)
}

// Prune keeps the unpinned dependencies and the workflows, jobs and pinned
// dependencies that lead to them. The input is not changed.
func Prune(d output.Document) output.Document {
	out := d
	out.Workflows = []output.Workflow{}
	for _, wf := range d.Workflows {
		if jobs := pruneJobs(wf.Jobs); len(jobs) > 0 {
			out.Workflows = append(out.Workflows, output.Workflow{Path: wf.Path, Jobs: jobs})
		}
	}
	return out
}

func pruneJobs(jobs []output.Job) []output.Job {
	var out []output.Job
	for _, j := range jobs {
		if deps := pruneDeps(j.Dependencies); len(deps) > 0 {
			out = append(out, output.Job{ID: j.ID, Dependencies: deps})
		}
	}
	return out
}

func pruneDeps(deps []output.Dependency) []output.Dependency {
	var out []output.Dependency
	for _, d := range deps {
		c := d
		c.Children = pruneDeps(d.Children)
		c.Jobs = pruneJobs(d.Jobs)
		if !d.Pin.Pinned() || len(c.Children) > 0 || len(c.Jobs) > 0 {
			if d.Jobs != nil && c.Jobs == nil {
				c.Jobs = []output.Job{}
			}
			out = append(out, c)
		}
	}
	return out
}
