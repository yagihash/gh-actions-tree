// Package dockerref parses Docker image references. It is the one place that decides
// what a reference means, for every location that can hold one (a step, a
// container, a service, a composite step, runs.image).
package dockerref

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/yagihash/gh-actions-tree/internal/output"
)

// DefaultRegistry is the registry of a reference that names none.
const DefaultRegistry = "docker.io"

// Scheme is the prefix that a step uses: and runs.image need and that container and
// services.<id>.image must not have.
const Scheme = "docker://"

// Reason says why a reference was rejected.
type Reason string

const (
	ReasonEmpty         Reason = "empty reference"
	ReasonBadCharacter  Reason = "contains whitespace or a control character"
	ReasonBadDigest     Reason = "the digest must be sha256:<64 hex characters>"
	ReasonEmptyTag      Reason = "empty tag"
	ReasonEmptyName     Reason = "empty image name"
	ReasonEmptySegment  Reason = "empty path segment in the image name"
	ReasonBadName       Reason = "the image name must be lowercase path components, with an optional registry host and port"
	ReasonMissingScheme Reason = "missing docker:// prefix"
)

// Error is the typed error of every rejected reference.
type Error struct {
	Input  string // the reference as given, cleaned of control characters
	Reason Reason
}

func (e *Error) Error() string {
	return fmt.Sprintf("invalid docker image reference %q: %s", e.Input, e.Reason)
}

// Image is a parsed reference. An expression (`${{`) cannot be resolved, so it is
// kept as Dynamic and the other fields stay empty.
type Image struct {
	Raw      string // the reference as given, without the docker:// prefix
	Registry string
	Name     string // registry, path and image, without tag and digest
	Tag      string
	Digest   string // sha256:<64 hex>
	Dynamic  bool
}

var (
	componentRE = regexp.MustCompile(`^[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*$`)
	hostRE      = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?)*(?::[0-9]+)?$`)
)

// Parse parses a reference that has no docker:// prefix (container, services).
func Parse(s string) (Image, error) {
	if s == "" {
		return Image{}, &Error{Input: s, Reason: ReasonEmpty}
	}
	if strings.Contains(s, "${{") {
		return Image{Raw: output.Clean(s), Dynamic: true}, nil
	}
	if strings.ContainsAny(s, " \t\r\n") || output.Clean(s) != s {
		return Image{}, &Error{Input: output.Clean(s), Reason: ReasonBadCharacter}
	}
	rest, digest := s, ""
	if i := strings.LastIndex(rest, "@"); i >= 0 {
		rest, digest = rest[:i], rest[i+1:]
		if !validDigest(digest) {
			return Image{}, &Error{Input: s, Reason: ReasonBadDigest}
		}
	}
	name, tag := rest, ""
	if i := strings.LastIndex(rest, ":"); i > strings.LastIndex(rest, "/") {
		name, tag = rest[:i], rest[i+1:]
		if tag == "" {
			return Image{}, &Error{Input: s, Reason: ReasonEmptyTag}
		}
	}
	if name == "" {
		return Image{}, &Error{Input: s, Reason: ReasonEmptyName}
	}
	segments := strings.Split(name, "/")
	for _, seg := range segments {
		if seg == "" {
			return Image{}, &Error{Input: s, Reason: ReasonEmptySegment}
		}
	}
	registry := DefaultRegistry
	if first := segments[0]; len(segments) > 1 && (strings.ContainsAny(first, ".:") || first == "localhost") {
		registry = first
		segments = segments[1:]
		if !hostRE.MatchString(registry) {
			return Image{}, &Error{Input: s, Reason: ReasonBadName}
		}
	}
	for _, seg := range segments {
		if !componentRE.MatchString(seg) {
			return Image{}, &Error{Input: s, Reason: ReasonBadName}
		}
	}
	return Image{Raw: s, Registry: registry, Name: name, Tag: tag, Digest: digest}, nil
}

// ParseUses parses a reference that must start with docker:// (a step's uses:,
// runs.image).
func ParseUses(s string) (Image, error) {
	rest, ok := strings.CutPrefix(s, Scheme)
	if !ok {
		return Image{}, &Error{Input: output.Clean(s), Reason: ReasonMissingScheme}
	}
	return Parse(rest)
}

// Pin says how the reference is pinned: digest, tag, or none (the implicit latest).
// A dynamic reference cannot be pinned.
func (i Image) Pin() output.Pin {
	switch {
	case i.Digest != "":
		return output.PinDigest
	case i.Tag != "":
		return output.PinTag
	}
	return output.PinNone
}

func validDigest(d string) bool {
	hex, ok := strings.CutPrefix(d, "sha256:")
	if !ok || len(hex) != 64 {
		return false
	}
	return strings.IndexFunc(hex, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f')
	}) < 0
}
