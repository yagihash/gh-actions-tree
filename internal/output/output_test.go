package output

import (
	"bytes"
	"encoding/json"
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

func TestUnsafe(t *testing.T) {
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
}

func TestInvalidEnumsAreRejected(t *testing.T) {
	bad := []Dependency{
		{Kind: "job", Source: SourceStep, Pin: PinTag},
		{Kind: KindAction, Source: "x", Pin: PinTag},
		{Kind: KindAction, Source: SourceStep, Pin: "pinned"},
		{Kind: KindAction, Source: SourceStep, Pin: PinTag, Jobs: []Job{}},
	}
	for _, d := range bad {
		good := Dependency{Kind: KindReusableWorkflow, Source: SourceJob, Pin: PinTag}
		inChildren, inJobs := good, good
		inChildren.Children = []Dependency{good, d}
		inJobs.Jobs = []Job{{}, {Dependencies: []Dependency{d}}}
		for _, dep := range []Dependency{d, inChildren, inJobs} {
			doc := Document{Workflows: []Workflow{{}, {Jobs: []Job{{Dependencies: []Dependency{good, dep}}}}}}
			var b bytes.Buffer
			// A part of a document would look like the output of a run that went well.
			if err := Encode(&b, doc); err == nil || b.Len() != 0 {
				t.Errorf("%+v: err = %v, %d bytes written", dep, err, b.Len())
			}
		}
	}
}

func TestEncodeReportsAFailedWrite(t *testing.T) {
	if err := Encode(failing{}, Document{Repository: "o/r"}); err == nil {
		t.Error("the failure was lost")
	}
}

func TestTextSizeCountsEveryStringEachTimeItIsUsed(t *testing.T) {
	dep := func() Dependency {
		return Dependency{Uses: "1", Name: "22", Ref: "333", VersionComment: "4444", Commit: "55555", LockedRef: "666666", Digest: "7777777"}
	}
	const one = 1 + 2 + 3 + 4 + 5 + 6 + 7
	d := dep()
	d.Children = []Dependency{dep(), dep()}
	d.Jobs = []Job{{ID: "88888888", Dependencies: []Dependency{dep()}}}
	doc := Document{Repository: "a", Ref: "bb", Commit: "ccc", Workflows: []Workflow{{Path: "dddd", Jobs: []Job{{ID: "eeeee", Dependencies: []Dependency{d}}}}, {Path: "ffffff"}}}
	if got, want := doc.TextSize(), int64(1+2+3+4+5+6+4*one+8); got != want {
		t.Errorf("TextSize = %d, want %d", got, want)
	}
}

func TestEncodeIsDeterministic(t *testing.T) {
	doc := Document{Repository: "o/r"}
	if a, b := encodeString(t, doc), encodeString(t, doc); a != b || !strings.Contains(a, `"schema_version": 1`) || !strings.Contains(a, `"workflows": []`) {
		t.Errorf("a=%s b=%s", a, b)
	}
}

func TestLineErrorKeepsTheCauseAndIsOneSafeLine(t *testing.T) {
	cause := errors.New("bad \x1b[31m name\nsecond line\t\u2028end\n")
	got := LineError(fmt.Errorf("wrapped: %w", cause))
	if got.Error() != "wrapped: bad [31m name second line end" || !errors.Is(got, cause) {
		t.Errorf("got %q", got)
	}
	if LineError(nil) != nil {
		t.Error("nil must stay nil")
	}
}

func TestLineIsOneLine(t *testing.T) {
	if got := Line("a\nb\tc\r\x1b\u2029d"); got != "a b cd" {
		t.Errorf("Line = %q", got)
	}
}

// chunks writes s to w in pieces of n bytes.
func chunks(t *testing.T, w interface{ Write([]byte) (int, error) }, s string, n int) {
	t.Helper()
	for b := []byte(s); len(b) > 0; {
		k := min(n, len(b))
		if got, err := w.Write(b[:k]); got != k || err != nil {
			t.Fatalf("Write(%q) = %d, %v", b[:k], got, err)
		}
		b = b[k:]
	}
}

// Whatever is written and however it is cut into writes, no workflow command of the
// older syntax comes out, and nothing else changes.
func TestBreakCommands(t *testing.T) {
	for in, want := range map[string]string{
		"":                              "",
		"plain [text] # one hash [x]":   "plain [text] # one hash [x]",
		"##[error]x":                    "## [error]x",
		"a ##[add-mask]s3cret":          "a ## [add-mask]s3cret",
		"###[group]":                    "### [group]",
		"#####[x":                       "##### [x",
		"##[[":                          "## [[",
		"##[a]##[b]":                    "## [a]## [b]",
		"## [already]":                  "## [already]",
		"##\n[next line]":               "##\n[next line]",
		"#\x1b[0m#[":                    "#\x1b[0m#[",
		"uses: o/r@v1 # ##[warning]ｗ ✓": "uses: o/r@v1 # ## [warning]ｗ ✓",
		"##":                            "##",
		"[##[":                          "[## [",
	} {
		for n := 1; n <= len(in)+1; n++ {
			var b bytes.Buffer
			chunks(t, BreakCommands(&b), in, n)
			if b.String() != want {
				t.Errorf("%q in pieces of %d = %q, want %q", in, n, b.String(), want)
			}
			if strings.Contains(b.String(), "##[") {
				t.Errorf("%q in pieces of %d still holds the mark: %q", in, n, b.String())
			}
		}
	}
}

type failing struct{}

func (failing) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestBreakCommandsReportsAFailedWrite(t *testing.T) {
	if n, err := BreakCommands(failing{}).Write([]byte("x")); n != 0 || err == nil {
		t.Errorf("Write = %d, %v", n, err)
	}
}

// The JSON never holds a workflow command, and a JSON parser still reads every value
// exactly as it was.
func TestEncodeNeverWritesAWorkflowCommandAndLosesNothing(t *testing.T) {
	values := []string{
		"o/r@v1 # ##[add-mask]x", "##[error]", "###[", "####[x]##[y]", `\##[`, `\\##[`, `"##["`,
		"##", "#[", "## [", `\u0023#[`, "a##[b##[c",
	}
	for _, v := range values {
		doc := Document{Repository: v, Ref: v, Commit: v, Workflows: []Workflow{{Path: v, Jobs: []Job{{ID: v, Dependencies: []Dependency{{
			Kind: KindAction, Source: SourceStep, Pin: PinTag,
			Uses: v, Name: v, Ref: v, VersionComment: v, Commit: v, LockedRef: v, Digest: v,
			Children: []Dependency{{Kind: KindDockerImage, Source: SourceRunsImage, Pin: PinNone, Uses: v, Name: v}},
		}}}}}}}
		got := encodeString(t, doc)
		if strings.Contains(got, "##[") {
			t.Errorf("%q: the output holds the mark:\n%s", v, got)
		}
		var back struct {
			Repository, Ref, Commit string
			Workflows               []struct {
				Path string
				Jobs []struct {
					ID           string
					Dependencies []struct {
						Uses, Name, Ref, Commit, Digest string
						VersionComment                  string `json:"version_comment"`
						LockedRef                       string `json:"locked_ref"`
						Children                        []struct{ Uses, Name string }
					}
				}
			}
		}
		if err := json.Unmarshal([]byte(got), &back); err != nil {
			t.Fatalf("%q: the output is not JSON: %v\n%s", v, err, got)
		}
		d := back.Workflows[0].Jobs[0].Dependencies[0]
		for _, s := range []string{back.Repository, back.Ref, back.Commit, back.Workflows[0].Path, back.Workflows[0].Jobs[0].ID,
			d.Uses, d.Name, d.Ref, d.Commit, d.Digest, d.VersionComment, d.LockedRef, d.Children[0].Uses, d.Children[0].Name} {
			if s != v {
				t.Errorf("a value read back as %q, want %q", s, v)
			}
		}
	}
	// A document without the mark is written as before.
	plain := encodeString(t, Document{Repository: "o/r # [x]"})
	if !strings.Contains(plain, `"repository": "o/r # [x]"`) {
		t.Errorf("output:\n%s", plain)
	}
}
