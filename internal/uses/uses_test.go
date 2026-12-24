package uses

import (
	"errors"
	"strings"
	"testing"

	"github.com/yagihash/gh-actions-tree/internal/dockerref"
)

const sha = "1000000000000000000000000000000000000001"

func TestParse(t *testing.T) {
	tests := []struct {
		in   string
		want Uses
	}{
		{"actions/checkout@v4", Uses{Owner: "actions", Repo: "checkout", Ref: "v4"}},
		{"Actions/Checkout@v4", Uses{Owner: "Actions", Repo: "Checkout", Ref: "v4"}},
		{"actions/checkout@" + sha, Uses{Owner: "actions", Repo: "checkout", Ref: sha, RefKind: RefSHA}},
		{"actions/checkout@main", Uses{Owner: "actions", Repo: "checkout", Ref: "main"}},
		{"actions/checkout@release/v1", Uses{Owner: "actions", Repo: "checkout", Ref: "release/v1"}},
		{"actions/checkout@feature/x", Uses{Owner: "actions", Repo: "checkout", Ref: "feature/x"}},
		{"actions/checkout@abc1234", Uses{Owner: "actions", Repo: "checkout", Ref: "abc1234"}},
		{"actions/checkout@" + strings.Repeat("A", 40), Uses{Owner: "actions", Repo: "checkout", Ref: strings.Repeat("A", 40)}},
		{"actions/checkout@refs/tags/v4", Uses{Owner: "actions", Repo: "checkout", Ref: "refs/tags/v4", RefKind: RefTag}},
		{"actions/checkout@refs/heads/main", Uses{Owner: "actions", Repo: "checkout", Ref: "refs/heads/main", RefKind: RefBranch}},
		{"o/r/sub/dir@v1", Uses{Owner: "o", Repo: "r", Path: "sub/dir", Ref: "v1"}},
		{"o/r/.github/workflows/w.yml@v1", Uses{Owner: "o", Repo: "r", Path: ".github/workflows/w.yml", Ref: "v1"}},
		{"./", Uses{Kind: Local, Root: Workspace, Path: "."}},
		{"./.github/actions/x", Uses{Kind: Local, Root: Workspace, Path: ".github/actions/x"}},
		{"./a/", Uses{Kind: Local, Root: Workspace, Path: "a"}},
		{"$/a/b", Uses{Kind: Local, Root: Repo, Path: "a/b"}},
		{"$/", Uses{Kind: Local, Root: Repo, Path: "."}},
		// An @ in a ./ path is part of a directory name.
		{"./.github/actions/@scope/setup", Uses{Kind: Local, Root: Workspace, Path: ".github/actions/@scope/setup"}},
		{"./a@v1", Uses{Kind: Local, Root: Workspace, Path: "a@v1"}},
		{"o/.r@v1", Uses{Owner: "o", Repo: ".r", Ref: "v1"}},
		{"o/r./x@v1", Uses{Owner: "o", Repo: "r.", Path: "x", Ref: "v1"}},
	}
	for _, tt := range tests {
		got, err := Parse(tt.in)
		if err != nil {
			t.Errorf("Parse(%q): %v", tt.in, err)
			continue
		}
		if got != tt.want {
			t.Errorf("Parse(%q) = %+v, want %+v", tt.in, got, tt.want)
		}
	}
}

func TestParseDocker(t *testing.T) {
	got, err := Parse("docker://ghcr.io/o/img:1")
	if err != nil || got.Kind != Docker || got.Image.Name != "ghcr.io/o/img" || got.Image.Tag != "1" {
		t.Fatalf("got %+v, %v", got, err)
	}
	got, err = Parse("docker://img:${{matrix.v}}")
	if err != nil || got.Kind != Docker || !got.Image.Dynamic {
		t.Fatalf("an expression in an image is not an error: got %+v, %v", got, err)
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		in     string
		reason Reason
	}{
		{"", ReasonEmpty},
		{"actions/checkout", ReasonMissingRef},
		{"actions/checkout@", ReasonEmptyRef},
		{"actions/checkout@refs/tags/", ReasonEmptyRef},
		{"actions/checkout@refs/heads/", ReasonEmptyRef},
		{"o/r@a..b", ReasonBadRef},
		{"o/r@a?", ReasonBadRef},
		{"o/r@a*", ReasonBadRef},
		{"o/r@a[b", ReasonBadRef},
		{"o/r@a\\b", ReasonBadRef},
		{"o/r@a~1", ReasonBadRef},
		{"o/r@a^", ReasonBadRef},
		{"o/r@a:b", ReasonBadRef},
		{"o/r@a@b", ReasonBadRef},
		{"o/r@a#b", ReasonBadRef},
		{"o/r@a%20b", ReasonBadRef},
		{"o/r@x.lock", ReasonBadRef},
		{"o/r@a/x.lock", ReasonBadRef},
		{"o/r@a/", ReasonBadRef},
		{"o/r@/a", ReasonBadRef},
		{"o/r@a//b", ReasonBadRef},
		{"o/r@a/.b", ReasonBadRef},
		{"o/r@a.", ReasonBadRef},
		{"o/r@a@{b", ReasonBadRef},
		{"o/r@refs/tags/a..b", ReasonBadRef},
		{"checkout@v4", ReasonBadRepository},
		{"/checkout@v4", ReasonBadRepository},
		{"a b/c@v1", ReasonBadCharacter},
		{"o/r@v1 # c", ReasonBadCharacter},
		{"o/r@v1\x1b", ReasonBadCharacter},
		{"o/r/../x@v1", ReasonBadPath},
		{"o/r//x@v1", ReasonBadPath},
		{"o/r/x/@v1", ReasonBadPath},
		{"o/r@${{ github.sha }}", ReasonExpression},
		{"o/r@${{github.sha}}", ReasonExpression},
		{"./${{github.x}}", ReasonExpression},
		{"./a/../b", ReasonBadPath},
		{"$/a@v1", ReasonLocalRef},
		{"$/@scope/a", ReasonLocalRef},
		{"$/a/..", ReasonBadPath},
		{"./a@v1/../b", ReasonBadPath},
		// "." and ".." would leave /repos/{owner}/{repo} in the path of an API request.
		{"../..@v1", ReasonBadRepository},
		{"../user/x@v1", ReasonBadRepository},
		{"o/..@v1", ReasonBadRepository},
		{"o/./x@v1", ReasonBadRepository},
		{".o/.@v1", ReasonBadRepository},
		{"o/ r@v1", ReasonBadCharacter},
		{"o/r?@v1", ReasonBadRepository},
	}
	for _, tt := range tests {
		_, err := Parse(tt.in)
		var e *Error
		if !errors.As(err, &e) || e.Reason != tt.reason {
			t.Errorf("Parse(%q) error = %v, want reason %q", tt.in, err, tt.reason)
		}
	}
}

func TestParseDockerError(t *testing.T) {
	_, err := Parse("docker://alpine@sha256:abc")
	var e *Error
	if !errors.As(err, &e) || e.Docker == nil {
		t.Fatalf("error = %v, want a docker error", err)
	}
	if !strings.Contains(err.Error(), "alpine@sha256:abc") {
		t.Errorf("error %q does not name the reference", err)
	}
}

func TestRefName(t *testing.T) {
	for in, want := range map[string]string{
		"o/r@refs/tags/v1":   "v1",
		"o/r@refs/heads/a/b": "a/b",
		"o/r@v1":             "v1",
		"o/r@" + sha:         sha,
	} {
		u, err := Parse(in)
		if err != nil || u.RefName() != want {
			t.Errorf("Parse(%q).RefName() = %q, %v; want %q", in, u.RefName(), err, want)
		}
	}
}

func TestVersionComment(t *testing.T) {
	tests := map[string]string{
		"# v4.1.0":           "v4.1.0",
		"#v4.1.0":            "v4.1.0",
		"# 1.2":              "1.2",
		"# v4 pinned by bot": "v4",
		"# needed for X":     "",
		"# version":          "",
		"# v":                "",
		"":                   "",
		"#":                  "",
		"# \x1bv1":           "v1",
		"# release 1.2":      "",
	}
	for in, want := range tests {
		if got := VersionComment(in); got != want {
			t.Errorf("VersionComment(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAsWritten(t *testing.T) {
	if got := AsWritten("a/b@"+sha, "# v1.0\x1b"); got != "a/b@"+sha+" # v1.0" {
		t.Errorf("got %q", got)
	}
	if got := AsWritten("a/b@v1", ""); got != "a/b@v1" {
		t.Errorf("got %q", got)
	}
}

func TestDockerErrorHasItsOwnReason(t *testing.T) {
	_, err := Parse("docker://alpine@sha256:abc")
	var e *Error
	if !errors.As(err, &e) || e.Reason != ReasonDockerImage {
		t.Fatalf("error = %v", err)
	}
	var d *dockerref.Error
	if !errors.As(err, &d) || d.Reason != dockerref.ReasonBadDigest {
		t.Errorf("the docker cause must stay available: %v", err)
	}
}
