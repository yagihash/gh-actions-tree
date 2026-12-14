package output

import (
	"bytes"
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

func TestEscapingAndControlCharacters(t *testing.T) {
	doc := Document{Repository: "o/r", Ref: "x\x1b[31m\ty", Workflows: []Workflow{{Path: "a.yml", Jobs: []Job{{ID: "j", Dependencies: []Dependency{{
		Kind: KindAction, Source: SourceStep, Uses: "a/b@v1 # \"q\" <b> \x07", Name: "a/b", Ref: "v1",
		VersionComment: "v1\x00", Pin: PinSHA,
	}}}}}}}
	got := encodeString(t, doc)
	if strings.ContainsAny(got, "\x1b\x07\x00") {
		t.Errorf("control characters in output: %q", got)
	}
	for _, s := range []string{`"ref": "x[31m\ty"`, `\"q\" <b> `, `"version_comment": "v1"`} {
		if !strings.Contains(got, s) {
			t.Errorf("output lacks %s:\n%s", s, got)
		}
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
