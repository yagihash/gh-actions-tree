// Package workflow parses workflow files and action.yml files into the parts that
// matter for dependencies: jobs, steps, containers, services and the uses values
// (with their trailing comments). Everything is checked here, once; later code
// trusts the types.
package workflow

import (
	"fmt"
	"sort"
	"strings"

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
	Name           string // what is used, without its ref: owner/repo[/path], or a local path as written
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

// Step is a step that has a uses. A step that runs a command is not a dependency, so it
// is not kept.
type Step struct {
	Number int // the place of the step in its list, from 1
	Uses   *Use
}

// parser reads one document. What a node gives is remembered by the node, so a node is
// read once however many aliases point at it: a file cannot multiply the work of reading
// it, or the memory for it, by repeating itself through aliases. This holds for the values
// (uses, refs, ids) as well as for what they are in, because a value can be most of the
// file. What comes out is shared by all that alias it and must not be changed.
type parser struct {
	jobs     map[*yaml.Node]*Job
	services map[*yaml.Node][]Service
	images   map[*yaml.Node]*Image
	lists    map[*yaml.Node][]Step
	steps    map[*yaml.Node]*Use
	uses     map[*yaml.Node]*Use   // by the value of uses
	refs     map[*yaml.Node]*Image // by the image reference
	ids      map[*yaml.Node]string // by the key
}

func newParser() *parser {
	return &parser{
		jobs:     map[*yaml.Node]*Job{},
		services: map[*yaml.Node][]Service{},
		images:   map[*yaml.Node]*Image{},
		lists:    map[*yaml.Node][]Step{},
		steps:    map[*yaml.Node]*Use{},
		uses:     map[*yaml.Node]*Use{},
		refs:     map[*yaml.Node]*Image{},
		ids:      map[*yaml.Node]string{},
	}
}

// once returns what read gave for n the first time, and calls read only then. A failure
// is not remembered: the first one ends the reading of the file.
func once[V any](m map[*yaml.Node]V, n *yaml.Node, read func() (V, error)) (V, error) {
	if v, ok := m[n]; ok {
		return v, nil
	}
	v, err := read()
	if err == nil {
		m[n] = v
	}
	return v, err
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
		return nil, &Error{Kind: Syntax, Msg: output.Line(err.Error())}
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

// pair is one key and its value (both dereferenced) of a mapping.
type pair struct{ key, value *yaml.Node }

// entries returns the pairs of a mapping. A key written twice keeps its first value.
// Merge keys never get here: root rejects them.
func entries(m *yaml.Node) []pair {
	var out []pair
	seen := map[string]bool{}
	for i := 0; i+1 < len(m.Content); i += 2 {
		k := deref(m.Content[i])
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

// get returns the value of key in a mapping, or nil. A key written twice gives its first
// value, as entries does. A key that is an alias is read as the scalar it points at.
func get(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if k := deref(m.Content[i]); k.Kind == yaml.ScalarNode && k.Value == key {
			return deref(m.Content[i+1])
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

// use reads the value of a uses.
func (p *parser) use(n *yaml.Node) (*Use, error) {
	return once(p.uses, n, func() (*Use, error) {
		sc, err := scalar(n, "uses")
		if err != nil {
			return nil, err
		}
		u, err := uses.Parse(sc.Value)
		name := output.Line(sc.Value)
		if u.Kind == uses.Remote {
			name = u.Owner + "/" + u.Repo
			if u.Path != "" {
				name += "/" + u.Path
			}
		}
		return &Use{Name: name, Written: uses.AsWritten(sc.Value, sc.LineComment),
			VersionComment: uses.VersionComment(sc.LineComment), Line: sc.Line, Uses: u, Err: err}, nil
	})
}

// newImage reads an image value. ref is the reference in it: the value without a
// docker:// prefix.
func newImage(n *yaml.Node, ref string) *Image {
	img, err := dockerref.Parse(ref)
	return &Image{Written: uses.AsWritten(n.Value, n.LineComment), VersionComment: uses.VersionComment(n.LineComment), Line: n.Line, Image: img, Err: err}
}

// job reads a job. Jobs that alias one mapping share what it gave.
func (p *parser) job(id string, n *yaml.Node) (Job, error) {
	if n.Kind != yaml.MappingNode {
		return Job{}, structure(n, "job %q must be a mapping", id)
	}
	j, err := once(p.jobs, n, func() (*Job, error) {
		j := &Job{}
		var err error
		if v := get(n, "uses"); v != nil {
			if j.Uses, err = p.use(v); err != nil {
				return nil, err
			}
		}
		if v := get(n, "container"); v != nil {
			if j.Container, err = p.image(v, "container"); err != nil {
				return nil, err
			}
		}
		if v := get(n, "services"); v != nil {
			if j.Services, err = p.serviceList(v); err != nil {
				return nil, err
			}
		}
		if j.Steps, err = p.stepList(get(n, "steps")); err != nil {
			return nil, err
		}
		return j, nil
	})
	if err != nil {
		return Job{}, err
	}
	out := *j
	out.ID = id
	return out, nil
}

func (p *parser) serviceList(n *yaml.Node) ([]Service, error) {
	if n.Kind != yaml.MappingNode {
		return nil, structure(n, "services must be a mapping")
	}
	return once(p.services, n, func() ([]Service, error) {
		var out []Service
		for _, e := range entries(n) {
			id, _ := once(p.ids, e.key, func() (string, error) { return output.Line(e.key.Value), nil })
			img, err := p.image(e.value, "service %q", id)
			if err != nil {
				return nil, err
			}
			out = append(out, Service{ID: id, Image: img})
		}
		sort.SliceStable(out, func(a, b int) bool { return out[a].ID < out[b].ID })
		return out, nil
	})
}

// image reads the short form (a string) or the long form (a mapping with image) of a
// container or a service; what and args name it in an error. It gives nil when there is no
// image: a long form without one, or an empty one, which GitHub reads as no container.
// GitHub takes a docker:// prefix off the image here (and only this spelling of it), so
// the reference is what follows it.
func (p *parser) image(n *yaml.Node, what string, args ...any) (*Image, error) {
	return once(p.images, n, func() (*Image, error) {
		v := n
		if n.Kind == yaml.MappingNode {
			if v = get(n, "image"); v == nil {
				return nil, nil
			}
		}
		if v.Kind != yaml.ScalarNode {
			return nil, structure(v, what+" image must be a string", args...)
		}
		return once(p.refs, v, func() (*Image, error) {
			ref := strings.TrimPrefix(v.Value, dockerref.Scheme)
			if ref == "" {
				return nil, nil
			}
			return newImage(v, ref), nil
		})
	})
}

// stepList reads a list of steps and keeps the ones that have a uses.
func (p *parser) stepList(n *yaml.Node) ([]Step, error) {
	if n == nil {
		return nil, nil
	}
	if n.Kind != yaml.SequenceNode {
		return nil, structure(n, "steps must be a list")
	}
	return once(p.lists, n, func() ([]Step, error) {
		var out []Step
		for i, item := range n.Content {
			item = deref(item)
			if item.Kind != yaml.MappingNode {
				return nil, structure(item, "a step must be a mapping")
			}
			u, err := once(p.steps, item, func() (*Use, error) {
				v := get(item, "uses")
				if v == nil {
					return nil, nil
				}
				return p.use(v)
			})
			if err != nil {
				return nil, err
			}
			if u != nil {
				out = append(out, Step{Number: i + 1, Uses: u})
			}
		}
		return out, nil
	})
}
