// Package workflow parses workflow files and action.yml files into the parts that
// matter for dependencies: jobs, steps, containers, services and the uses values
// (with their trailing comments). Everything is checked here, once; later code
// trusts the types.
package workflow

import (
	"fmt"

	"github.com/yagihash/gh-actions-tree/internal/dockerref"
	"github.com/yagihash/gh-actions-tree/internal/output"
	"github.com/yagihash/gh-actions-tree/internal/uses"
	"gopkg.in/yaml.v3"
)

// ErrorKind says what is wrong with a file.
type ErrorKind int

const (
	Syntax    ErrorKind = iota // not valid YAML
	Structure                  // valid YAML, but not the shape of a workflow or action
)

// Error is the typed error of a file that cannot be read as a workflow or an action.
type Error struct {
	Kind ErrorKind
	Line int // 0 when unknown
	Msg  string
}

func (e *Error) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("line %d: %s", e.Line, e.Msg)
	}
	return e.Msg
}

// Use is one `uses:` value. A value that does not parse does not fail the file: it
// is kept with Err so that the caller can report it with its location and still
// report the other dependencies.
type Use struct {
	Written        string // the value as written, with its trailing comment
	VersionComment string // the version the comment names, or ""
	Line           int
	Uses           uses.Uses // valid only when Err is nil
	Err            error
}

// Image is an image reference (container, services.<id>.image, runs.image).
type Image struct {
	Written        string
	VersionComment string
	Line           int
	Image          dockerref.Image // valid only when Err is nil
	Err            error
}

// Step is a step; Uses is nil when the step runs a command.
type Step struct {
	Uses *Use
}

func structure(n *yaml.Node, format string, args ...any) *Error {
	e := &Error{Kind: Structure, Msg: fmt.Sprintf(format, args...)}
	if n != nil {
		e.Line = n.Line
	}
	return e
}

// root parses the document and returns its top-level mapping.
func root(data []byte) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, &Error{Kind: Syntax, Msg: output.Clean(err.Error())}
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil, &Error{Kind: Structure, Msg: "empty document"}
	}
	n := deref(doc.Content[0])
	if n.Kind != yaml.MappingNode {
		return nil, structure(n, "the top level must be a mapping")
	}
	return n, nil
}

func deref(n *yaml.Node) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	return n
}

// pair is one key and its value (dereferenced) of a mapping.
type pair struct{ key, value *yaml.Node }

// entries returns the pairs of a mapping, following YAML merge keys (<<: *anchor, or
// a list of them). A key written in the mapping itself wins over a merged one, and
// an earlier merged mapping wins over a later one.
func entries(m *yaml.Node) []pair {
	c := &collector{seen: map[string]bool{}, visited: map[*yaml.Node]bool{}}
	c.add(m)
	return c.out
}

// collector gathers pairs in one entries call. A mapping is visited once, however
// many merges refer to it: merging it again adds nothing, and visiting it again would
// make the work grow with the number of references, not with the size of the file.
type collector struct {
	out     []pair
	seen    map[string]bool
	visited map[*yaml.Node]bool
}

func (c *collector) add(m *yaml.Node) {
	if c.visited[m] {
		return
	}
	c.visited[m] = true
	var merged []*yaml.Node
	var own []pair
	for i := 0; i+1 < len(m.Content); i += 2 {
		k, v := m.Content[i], deref(m.Content[i+1])
		if k.Tag == "!!merge" && k.Kind == yaml.ScalarNode {
			if v.Kind == yaml.SequenceNode {
				for _, e := range v.Content {
					merged = append(merged, deref(e))
				}
			} else {
				merged = append(merged, v)
			}
			continue
		}
		own = append(own, pair{k, v})
	}
	for _, p := range own {
		if !c.seen[p.key.Value] {
			c.seen[p.key.Value] = true
			c.out = append(c.out, p)
		}
	}
	for _, mm := range merged {
		if mm != nil && mm.Kind == yaml.MappingNode {
			c.add(mm)
		}
	}
}

// get returns the value of key in a mapping (following merge keys), or nil.
func get(m *yaml.Node, key string) *yaml.Node {
	for _, p := range entries(m) {
		if p.key.Value == key {
			return p.value
		}
	}
	return nil
}

func scalar(n *yaml.Node, what string) (*yaml.Node, error) {
	if n.Kind != yaml.ScalarNode {
		return nil, structure(n, "%s must be a string", what)
	}
	return n, nil
}

func newUse(n *yaml.Node) *Use {
	u, err := uses.Parse(n.Value)
	return &Use{Written: uses.AsWritten(n.Value, n.LineComment), VersionComment: uses.VersionComment(n.LineComment), Line: n.Line, Uses: u, Err: err}
}

// newImage reads an image value. withScheme says that it must start with docker://.
func newImage(n *yaml.Node, withScheme bool) *Image {
	parse := dockerref.Parse
	if withScheme {
		parse = dockerref.ParseUses
	}
	img, err := parse(n.Value)
	return &Image{Written: uses.AsWritten(n.Value, n.LineComment), VersionComment: uses.VersionComment(n.LineComment), Line: n.Line, Image: img, Err: err}
}

func steps(n *yaml.Node) ([]Step, error) {
	if n == nil {
		return nil, nil
	}
	if n.Kind != yaml.SequenceNode {
		return nil, structure(n, "steps must be a list")
	}
	var out []Step
	for _, item := range n.Content {
		item = deref(item)
		if item.Kind != yaml.MappingNode {
			return nil, structure(item, "a step must be a mapping")
		}
		var s Step
		if v := get(item, "uses"); v != nil {
			sc, err := scalar(v, "uses")
			if err != nil {
				return nil, err
			}
			s.Uses = newUse(sc)
		}
		out = append(out, s)
	}
	return out, nil
}
