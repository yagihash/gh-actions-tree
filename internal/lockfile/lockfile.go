// Package lockfile parses .github/workflows/actions.lock (GitHub's workflow dependency
// lockfile) and answers one question: which entry, if any, pins a dependency. The file
// is input from outside, so it is parsed strictly and turned into a type here.
package lockfile

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/yagihash/gh-actions-tree/internal/output"
	"github.com/yagihash/gh-actions-tree/internal/uses"
	"gopkg.in/yaml.v3"
)

// Path is where the lockfile lives, relative to the repository root.
const Path = ".github/workflows/actions.lock"

// Reason says why a lockfile was rejected.
type Reason string

const (
	ReasonSyntax  Reason = "not valid YAML, or has an unknown key"
	ReasonVersion Reason = "unsupported version"
	ReasonCommit  Reason = "commit must be sha1-<40 hex characters>"
	ReasonRef     Reason = "ref is missing"
	ReasonControl Reason = "ref contains a control character"
	ReasonKey     Reason = "key must be a remote uses string (owner/repo[/path]@ref)"
)

// Error is the typed error of a lockfile that cannot be used. A corrupt or
// future-version file is never ignored: that would misreport pins.
type Error struct {
	Reason Reason
	Detail string
}

func (e *Error) Error() string {
	return fmt.Sprintf("invalid %s: %s: %s", Path, e.Reason, e.Detail)
}

// Entry is one locked dependency.
type Entry struct {
	Key    string   // the uses string as written (owner and repo case-folded)
	Ref    string   // the ref the commit was locked for
	Commit string   // 40 hex characters, without the sha1- prefix
	Uses   []string // keys of the transitive dependencies
}

// Lockfile is a parsed lockfile.
type Lockfile struct {
	workflows map[string]map[string]bool
	deps      map[string]Entry
}

type rawFile struct {
	Version      string              `yaml:"version"`
	Workflows    map[string][]string `yaml:"workflows"`
	Dependencies map[string]struct {
		Ref     string   `yaml:"ref"`
		Commit  string   `yaml:"commit"`
		OwnerID int64    `yaml:"owner_id"`
		RepoID  int64    `yaml:"repo_id"`
		Uses    []string `yaml:"uses"`
	} `yaml:"dependencies"`
}

var (
	versionRE = regexp.MustCompile(`^v0\.0\.[0-9]+$`)
	commitRE  = regexp.MustCompile(`^sha1-([0-9a-f]{40})$`)
)

// Parse parses the contents of an actions.lock.
func Parse(data []byte) (*Lockfile, error) {
	var raw rawFile
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&raw); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, &Error{Reason: ReasonSyntax, Detail: "empty file"}
		}
		return nil, &Error{Reason: ReasonSyntax, Detail: output.Clean(err.Error())}
	}
	if !versionRE.MatchString(raw.Version) {
		return nil, &Error{Reason: ReasonVersion, Detail: fmt.Sprintf("%q (supported: v0.0.*)", output.Clean(raw.Version))}
	}
	l := &Lockfile{workflows: map[string]map[string]bool{}, deps: map[string]Entry{}}
	for key, d := range raw.Dependencies {
		m := commitRE.FindStringSubmatch(d.Commit)
		if m == nil {
			return nil, &Error{Reason: ReasonCommit, Detail: fmt.Sprintf("%s: %q", output.Clean(key), output.Clean(d.Commit))}
		}
		if d.Ref == "" {
			return nil, &Error{Reason: ReasonRef, Detail: output.Clean(key)}
		}
		if output.Clean(d.Ref) != d.Ref {
			return nil, &Error{Reason: ReasonControl, Detail: output.Clean(key)}
		}
		for _, k := range append([]string{key}, d.Uses...) {
			if err := checkKey(k); err != nil {
				return nil, err
			}
		}
		l.deps[key] = Entry{Key: key, Ref: d.Ref, Commit: m[1], Uses: d.Uses}
	}
	for wf, keys := range raw.Workflows {
		set := map[string]bool{}
		for _, k := range keys {
			if err := checkKey(k); err != nil {
				return nil, err
			}
			set[k] = true
		}
		l.workflows[wf] = set
	}
	return l, nil
}

// checkKey checks that k is a remote uses string.
func checkKey(k string) error {
	if u, err := uses.Parse(k); err != nil || u.Kind != uses.Remote {
		return &Error{Reason: ReasonKey, Detail: output.Clean(k)}
	}
	return nil
}

// Key is the lockfile key of a remote dependency, as gh actions-lock writes it: the
// repository and the ref, without any sub path, so actions/cache/restore@v4 and
// actions/cache/save@v4 share the key actions/cache@v4. The owner and repository are
// case-folded; the ref stays case-sensitive.
//
// A file key that carries a sub path is accepted by Parse but can never match a
// lookup, so it is ignored: it cannot make a dependency look pinned.
func Key(u uses.Uses) string {
	return strings.ToLower(u.Owner) + "/" + strings.ToLower(u.Repo) + "@" + u.Ref
}

// Lookup finds the entry that pins u when it is written in the workflow at path
// (relative to the repository root). It needs both the workflow's list and the entry;
// nothing is guessed (a workflow's @v3 does not match an entry for @v3.1.0). It is
// the one place that decides this for dependencies of workflows.
func (l *Lockfile) Lookup(workflowPath string, u uses.Uses) (Entry, bool) {
	if u.Kind != uses.Remote {
		return Entry{}, false
	}
	key := Key(u)
	if !l.workflows[workflowPath][key] {
		return Entry{}, false
	}
	e, ok := l.deps[key]
	return e, ok
}

// LookupChild finds the entry that pins u when it is written inside the action that
// parent locks: the key has to be in the parent's uses and have its own entry.
func (l *Lockfile) LookupChild(parent Entry, u uses.Uses) (Entry, bool) {
	if u.Kind != uses.Remote {
		return Entry{}, false
	}
	key := Key(u)
	for _, k := range parent.Uses {
		if k == key {
			e, ok := l.deps[key]
			return e, ok
		}
	}
	return Entry{}, false
}
