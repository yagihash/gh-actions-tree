package output

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

func encodeString(t *testing.T, d Document) string {
	t.Helper()
	var b bytes.Buffer
	if err := Encode(&b, d); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// The encoder reproduces the golden file byte for byte: field names, order, indentation.
func TestEncodeMatchesGoldenFile(t *testing.T) {
	const sha = "1000000000000000000000000000000000000001"
	doc := Document{
		Repository: "example/app", Ref: "main", Commit: "2000000000000000000000000000000000000001",
		Workflows: []Workflow{{Path: ".github/workflows/ci.yml", Jobs: []Job{{ID: "build", Dependencies: []Dependency{{
			Kind: KindAction, Source: SourceStep,
			Uses: "actions/checkout@" + sha + " # v4.1.0", Name: "actions/checkout", Ref: sha,
			VersionComment: "v4.1.0", Commit: sha, Pin: PinSHA,
		}}}}}},
	}
	want, err := os.ReadFile("../../testdata/cases/pin-sha-version-comment/expected.json")
	if err != nil {
		t.Fatal(err)
	}
	if got := encodeString(t, doc); got != string(want) {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestReusableWorkflowHasJobsAndOtherKindsDoNot(t *testing.T) {
	doc := Document{Workflows: []Workflow{{Path: "a.yml", Jobs: []Job{{ID: "call", Dependencies: []Dependency{
		{Kind: KindReusableWorkflow, Source: SourceJob, Uses: "o/r/.github/workflows/w.yml@v1", Pin: PinTag,
			Jobs: []Job{{ID: "inner"}}},
		{Kind: KindDockerImage, Source: SourceContainer, Uses: "alpine", Pin: PinNone},
	}}}}}}
	got := encodeString(t, doc)
	for _, s := range []string{`"jobs": [`, `"id": "inner"`, `"dependencies": []`, `"children": []`, `"pinned": false`} {
		if !strings.Contains(got, s) {
			t.Errorf("output lacks %s:\n%s", s, got)
		}
	}
	if strings.Count(got, `"jobs"`) != 2 { // the workflow's job list and the callee's
		t.Errorf("want jobs twice:\n%s", got)
	}
}

func TestPinnedFollowsPin(t *testing.T) {
	for p, want := range map[Pin]bool{PinSHA: true, PinLockfile: true, PinDigest: true, PinLocal: true, PinTag: false, PinBranch: false, PinNone: false} {
		if p.Pinned() != want {
			t.Errorf("%s.Pinned() = %v", p, !want)
		}
	}
}

func TestEncodeEscapesQuotesWithoutHTMLEscaping(t *testing.T) {
	doc := Document{Repository: "o/r", Workflows: []Workflow{{Path: "a.yml", Jobs: []Job{{ID: "j", Dependencies: []Dependency{{
		Kind: KindAction, Source: SourceStep, Uses: "a/b@v1 # \"q\" <b>", Name: "a/b", Ref: "v1", Pin: PinSHA,
	}}}}}}}
	if got := encodeString(t, doc); !strings.Contains(got, `\"q\" <b>`) {
		t.Errorf("output: %s", got)
	}
}

const dirty = "a\x1b[31m\u202eb\u200bc\u0085d\x7fe\nf\tg\u2028h"
const clean = "a[31mbcde f gh"

func TestSanitizeCleansEveryStringField(t *testing.T) {
	d := func(uses string) Dependency {
		return Dependency{Kind: KindAction, Source: SourceStep, Pin: PinTag,
			Uses: uses, Name: dirty, Ref: dirty, VersionComment: dirty, Commit: dirty, LockedRef: dirty, Digest: dirty}
	}
	child := d(dirty)
	inner := Job{ID: dirty, Dependencies: []Dependency{d(dirty)}}
	parent := d(dirty)
	parent.Kind = KindReusableWorkflow
	parent.Children = []Dependency{child}
	parent.Jobs = []Job{inner}
	in := Document{Repository: dirty, Ref: dirty, Commit: dirty,
		Workflows: []Workflow{{Path: dirty, Jobs: []Job{{ID: dirty, Dependencies: []Dependency{parent}}}}}}
	got := Sanitize(in)

	check := func(field, v string) {
		t.Helper()
		if v != clean {
			t.Errorf("%s = %q, want %q", field, v, clean)
		}
	}
	check("repository", got.Repository)
	check("ref", got.Ref)
	check("commit", got.Commit)
	w := got.Workflows[0]
	check("path", w.Path)
	check("job id", w.Jobs[0].ID)
	for _, p := range []Dependency{w.Jobs[0].Dependencies[0], w.Jobs[0].Dependencies[0].Children[0], w.Jobs[0].Dependencies[0].Jobs[0].Dependencies[0]} {
		check("uses", p.Uses)
		check("name", p.Name)
		check("dep ref", p.Ref)
		check("version_comment", p.VersionComment)
		check("dep commit", p.Commit)
		check("locked_ref", p.LockedRef)
		check("digest", p.Digest)
	}
	check("callee job id", w.Jobs[0].Dependencies[0].Jobs[0].ID)
	if in.Workflows[0].Path != dirty {
		t.Error("the input was changed")
	}
}

func TestSanitizeKeepsNilAndEmptyLists(t *testing.T) {
	got := Sanitize(Document{Workflows: []Workflow{{Jobs: []Job{{Dependencies: []Dependency{{Pin: PinTag}}}}}}})
	d := got.Workflows[0].Jobs[0].Dependencies[0]
	if d.Children != nil || d.Jobs != nil {
		t.Errorf("nil lists changed: %+v", d)
	}
}

// A job id written with a YAML escape (the file has no raw control character) is a
// right-to-left override; it does not reach the JSON.
func TestEscapedBidiJobIDIsNotInTheJSON(t *testing.T) {
	doc := Sanitize(Document{Repository: "o/r", Workflows: []Workflow{{Path: "a.yml", Jobs: []Job{{ID: "a\u202eb"}}}}})
	got := encodeString(t, doc)
	if !strings.Contains(got, `"id": "ab"`) || strings.Contains(got, "202") || strings.ContainsRune(got, '\u202e') {
		t.Errorf("output:\n%s", got)
	}
}

func TestUnsafeAndClean(t *testing.T) {
	for _, r := range []rune{0, 0x1f, 0x7f, 0x85, 0x9f, 0x202e, 0x2066, 0x200b, 0x2029, 0xfeff} {
		if !Unsafe(r) {
			t.Errorf("%U is safe", r)
		}
	}
	for _, r := range []rune{' ', 'a', 0xa0, 0xe9, 'Ω'} {
		if Unsafe(r) {
			t.Errorf("%U is unsafe", r)
		}
	}
	if !HasUnsafe("v1\u0085") || HasUnsafe("v1") {
		t.Error("HasUnsafe")
	}
	if got := Clean("a\u202eb\nc\td\x1b"); got != "ab\nc\td" {
		t.Errorf("Clean = %q", got)
	}
}

func TestInvalidEnumsAreRejected(t *testing.T) {
	bad := []Dependency{
		{Kind: "job", Source: SourceStep, Pin: PinTag},
		{Kind: KindAction, Source: "x", Pin: PinTag},
		{Kind: KindAction, Source: SourceStep, Pin: "pinned"},
		{Kind: KindAction, Source: SourceStep, Pin: PinTag, Jobs: []Job{}},
	}
	for _, d := range bad {
		doc := Document{Workflows: []Workflow{{Jobs: []Job{{Dependencies: []Dependency{d}}}}}}
		if err := Encode(&bytes.Buffer{}, doc); err == nil {
			t.Errorf("%+v was accepted", d)
		}
	}
}

func TestEncodeIsDeterministic(t *testing.T) {
	doc := Document{Repository: "o/r"}
	if a, b := encodeString(t, doc), encodeString(t, doc); a != b || !strings.Contains(a, `"schema_version": 1`) || !strings.Contains(a, `"workflows": []`) {
		t.Errorf("a=%s b=%s", a, b)
	}
}

func TestCleanErrorKeepsTheCauseAndDropsControlCharacters(t *testing.T) {
	cause := errors.New("bad \x1b[31m name\n")
	got := CleanError(fmt.Errorf("wrapped: %w", cause))
	if got.Error() != "wrapped: bad [31m name\n" || !errors.Is(got, cause) {
		t.Errorf("got %q", got)
	}
}
