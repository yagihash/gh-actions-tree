// Package uses parses the value of a `uses:` key. It is the one place that decides
// what a `uses:` string means: a docker image, a local path, or an action or
// reusable workflow in a repository.
package uses

import (
	"fmt"
	"strings"

	"github.com/yagihash/gh-actions-tree/internal/dockerref"
	"github.com/yagihash/gh-actions-tree/internal/output"
)

// Kind is what a `uses:` value points to.
type Kind int

const (
	Remote Kind = iota // owner/repo[/path]@ref
	Local              // ./path or $/path
	Docker             // docker://image
)

// RefKind says how the ref of a remote reference is written.
type RefKind int

const (
	RefName   RefKind = iota // a tag or a branch name, to be looked up
	RefSHA                   // a full 40-character commit SHA
	RefTag                   // refs/tags/<name>
	RefBranch                // refs/heads/<name>
)

// Root says what a local path is relative to.
type Root int

const (
	Workspace Root = iota // ./path: the caller's workspace
	Repo                  // $/path: the repository (and commit) that holds the file
)

// Reason says why a value was rejected.
type Reason string

const (
	ReasonEmpty         Reason = "empty value"
	ReasonBadCharacter  Reason = "contains whitespace or a control character"
	ReasonExpression    Reason = "an expression (${{ }}) is not allowed in uses"
	ReasonMissingRef    Reason = "missing @ref"
	ReasonEmptyRef      Reason = "empty ref"
	ReasonBadRepository Reason = "expected owner/repo[/path]@ref"
	ReasonBadPath       Reason = "the path must not be empty, absolute, or contain .. or empty segments"
	ReasonLocalRef      Reason = "a $/ path cannot have an @ref"
	ReasonBadRef        Reason = "the ref is not a valid git ref name"
	ReasonDockerImage   Reason = "invalid docker image reference"
)

// Error is the typed error of every rejected value.
type Error struct {
	Input  string // the value as given, cleaned of control characters
	Reason Reason
	Docker *dockerref.Error // the cause when Reason is ReasonDockerImage
}

func (e *Error) Error() string {
	if e.Docker != nil {
		return e.Docker.Error()
	}
	return fmt.Sprintf("invalid uses %q: %s", e.Input, e.Reason)
}

func (e *Error) Unwrap() error {
	if e.Docker != nil {
		return e.Docker
	}
	return nil
}

// Uses is a parsed value.
type Uses struct {
	Kind Kind
	// Remote: Owner and Repo as written (compare them case-folded), Path is the
	// subdirectory or workflow file ("" for the repository root), Ref and RefKind.
	Owner, Repo, Path string
	Ref               string // as written, including refs/tags/ or refs/heads/
	RefKind           RefKind
	// Local: Root and Path (relative to it; "." for the root itself).
	Root Root
	// Docker.
	Image dockerref.Image
}

// RefName is the name a qualified ref points to (refs/tags/v1 gives v1); for the
// other kinds it is Ref.
func (u Uses) RefName() string {
	switch u.RefKind {
	case RefTag:
		return strings.TrimPrefix(u.Ref, "refs/tags/")
	case RefBranch:
		return strings.TrimPrefix(u.Ref, "refs/heads/")
	}
	return u.Ref
}

// Parse parses a `uses:` value (without its trailing comment).
func Parse(s string) (Uses, error) {
	clean := output.Line(s)
	switch {
	case s == "":
		return Uses{}, &Error{Input: clean, Reason: ReasonEmpty}
	case strings.HasPrefix(s, dockerref.Scheme):
		img, err := dockerref.ParseUses(s)
		if err != nil {
			return Uses{}, &Error{Input: clean, Reason: ReasonDockerImage, Docker: err.(*dockerref.Error)}
		}
		return Uses{Kind: Docker, Image: img}, nil
	case strings.Contains(s, "${{"):
		return Uses{}, &Error{Input: clean, Reason: ReasonExpression}
	case strings.Contains(s, " ") || output.HasUnsafe(s):
		return Uses{}, &Error{Input: clean, Reason: ReasonBadCharacter}
	case strings.HasPrefix(s, "./") || strings.HasPrefix(s, "$/") || s == "." || s == "$":
		return parseLocal(s)
	}
	return parseRemote(s)
}

func parseLocal(s string) (Uses, error) {
	root := Workspace
	if s[0] == '$' {
		root = Repo
	}
	// GitHub refuses an @ only in a $/ path. A ./ path is taken as it is written, so an @ in
	// it is part of a directory name (./.github/actions/@scope/setup).
	if root == Repo && strings.Contains(s, "@") {
		return Uses{}, &Error{Input: s, Reason: ReasonLocalRef}
	}
	rest := strings.TrimSuffix(strings.TrimPrefix(s[1:], "/"), "/")
	if rest == "" {
		return Uses{Kind: Local, Root: root, Path: "."}, nil
	}
	if !validPath(rest) {
		return Uses{}, &Error{Input: s, Reason: ReasonBadPath}
	}
	return Uses{Kind: Local, Root: root, Path: rest}, nil
}

func parseRemote(s string) (Uses, error) {
	repoPart, ref, ok := strings.Cut(s, "@")
	if !ok {
		return Uses{}, &Error{Input: s, Reason: ReasonMissingRef}
	}
	if ref == "" {
		return Uses{}, &Error{Input: s, Reason: ReasonEmptyRef}
	}
	parts := strings.SplitN(repoPart, "/", 3)
	if len(parts) < 2 || !validName(parts[0]) || !validName(parts[1]) {
		return Uses{}, &Error{Input: s, Reason: ReasonBadRepository}
	}
	u := Uses{Kind: Remote, Owner: parts[0], Repo: parts[1], Ref: ref}
	if len(parts) == 3 {
		if !validPath(parts[2]) {
			return Uses{}, &Error{Input: s, Reason: ReasonBadPath}
		}
		u.Path = parts[2]
	}
	name, kind := qualified(ref)
	if name == "" {
		return Uses{}, &Error{Input: s, Reason: ReasonEmptyRef}
	}
	if !validRef(ref) {
		return Uses{}, &Error{Input: s, Reason: ReasonBadRef}
	}
	switch {
	case kind != RefName:
		u.RefKind = kind
	case isSHA(ref):
		u.RefKind = RefSHA
	}
	return u, nil
}

func qualified(ref string) (string, RefKind) {
	if n, ok := strings.CutPrefix(ref, "refs/tags/"); ok {
		return n, RefTag
	}
	if n, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
		return n, RefBranch
	}
	return ref, RefName
}

// validRef applies the rules of git check-ref-format, and also rejects # and %, so
// that the ref is safe in an API URL path. It also rejects @, which git allows
// except as "@{" or alone: a second @ in a uses: value is almost always a typo, and
// no ref worth following needs it, so the stricter rule keeps one @ meaning "here
// starts the ref".
func validRef(ref string) bool {
	if strings.HasPrefix(ref, "/") || strings.HasSuffix(ref, "/") || strings.HasSuffix(ref, ".") ||
		strings.Contains(ref, "..") || strings.Contains(ref, "@{") {
		return false
	}
	for _, r := range ref {
		if r <= ' ' || r == 0x7f || strings.ContainsRune(`?*[\~^:@#%`, r) {
			return false
		}
	}
	for _, comp := range strings.Split(ref, "/") {
		if comp == "" || strings.HasPrefix(comp, ".") || strings.HasSuffix(comp, ".lock") {
			return false
		}
	}
	return true
}

func isSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// validName reports whether s can be the name of an owner or a repository. "." and ".."
// are not names: in the path of an API request they would point at another endpoint.
func validName(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

func validPath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == ".." {
			return false
		}
	}
	return true
}

// VersionComment returns the version that a trailing line comment (as yaml.v3 gives
// it, starting with "#") names, or "" when it names none. A version is a first token
// that starts with v or a digit and contains a digit (# v4.1.0, # 1.2).
func VersionComment(comment string) string {
	c := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(output.Line(comment)), "#"))
	fields := strings.Fields(c)
	if len(fields) == 0 {
		return ""
	}
	tok := fields[0]
	if !(tok[0] == 'v' || tok[0] >= '0' && tok[0] <= '9') || !strings.ContainsAny(tok, "0123456789") {
		return ""
	}
	return tok
}

// AsWritten is the `uses` string of the output: the value, then the trailing comment
// as written (cleaned of control characters) when there is one.
func AsWritten(value, comment string) string {
	c := strings.TrimSpace(output.Line(comment))
	if c == "" {
		return output.Line(value)
	}
	return output.Line(value) + " " + c
}
