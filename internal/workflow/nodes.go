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
	if err := rejectMergeKeys(&doc); err != nil {
		return nil, err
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

// entries returns the pairs of a mapping. A key written twice keeps its first value.
// Merge keys never get here: root rejects them.
func entries(m *yaml.Node) []pair {
	var out []pair
	seen := map[string]bool{}
	for i := 0; i+1 < len(m.Content); i += 2 {
		k := m.Content[i]
		if !seen[k.Value] {
			seen[k.Value] = true
			out = append(out, pair{k, deref(m.Content[i+1])})
		}
	}
	return out
}

// rejectMergeKeys fails on the first merge key (<<) in the document. GitHub Actions
// supports YAML anchors and aliases but not merge keys, so a file with one does not run
// as written, and what comes through a merge is not a dependency. Aliases are not
// followed: an anchored node is in the document once.
func rejectMergeKeys(n *yaml.Node) error {
	if n == nil || n.Kind == yaml.AliasNode {
		return nil
	}
	for i, c := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 0 && c.Kind == yaml.ScalarNode && c.Tag == "!!merge" {
			return structure(c, "merge keys (<<) are not supported by GitHub Actions")
		}
		if err := rejectMergeKeys(c); err != nil {
			return err
		}
	}
	return nil
}

// get returns the value of key in a mapping, or nil.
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
