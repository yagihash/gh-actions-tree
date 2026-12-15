// Package tree renders a Document as a text tree and prunes it to the unpinned
// dependencies. It trusts the Document: it must have gone through output.Sanitize,
// so every node is one line.
package tree

import (
	"fmt"
	"io"
	"strings"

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

// node is one line of the tree and what hangs under it.
type node struct {
	text     string
	children []node
}

// Render writes the header and the tree of d to w.
func Render(w io.Writer, d output.Document, o Options) error {
	p := painter(o.Color)
	g := unicodeGlyphs
	if o.ASCII {
		g = asciiGlyphs
	}
	var b strings.Builder
	commit := []rune(d.Commit)
	if len(commit) > 7 {
		commit = commit[:7]
	}
	b.WriteString(p.bold(fmt.Sprintf("%s @ %s (%s)", d.Repository, d.Ref, string(commit))) + "\n")
	if len(d.Workflows) == 0 {
		empty := o.Empty
		if empty == "" {
			empty = NoWorkflows
		}
		b.WriteString(string(empty) + "\n")
	}
	var roots []node
	for _, wf := range d.Workflows {
		roots = append(roots, node{p.bold(wf.Path), jobNodes(wf.Jobs, p)})
	}
	write(&b, roots, "", g, p)
	_, err := io.WriteString(w, b.String())
	return err
}

func write(b *strings.Builder, nodes []node, prefix string, g glyphs, p painter) {
	for i, n := range nodes {
		last := i == len(nodes)-1
		cont := g.pipe
		lead := g.branch
		if last {
			lead, cont = g.last, g.blank
		}
		b.WriteString(p.dim(prefix + lead))
		b.WriteString(n.text)
		b.WriteByte('\n')
		write(b, n.children, prefix+cont, g, p)
	}
}

func jobNodes(jobs []output.Job, p painter) []node {
	var ns []node
	for _, j := range jobs {
		n := node{text: p.cyan("job " + j.ID)}
		for _, d := range j.Dependencies {
			n.children = append(n.children, depNode(d, p))
		}
		ns = append(ns, n)
	}
	return ns
}

func depNode(d output.Dependency, p painter) node {
	label := "[" + string(d.Pin) + "]"
	if d.Pin == output.PinLockfile {
		label = "[lockfile: " + d.LockedRef + "]"
	}
	var text string
	if d.Pin.Pinned() {
		text = d.Uses + "  " + p.green(label)
	} else {
		text = p.paint("1;31", "!") + p.red(" "+d.Uses+"  "+label)
	}
	n := node{text: text}
	for _, c := range d.Children {
		n.children = append(n.children, depNode(c, p))
	}
	n.children = append(n.children, jobNodes(d.Jobs, p)...)
	return n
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
