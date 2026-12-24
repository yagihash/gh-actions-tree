package tree_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/yagihash/gh-actions-tree/internal/fakeapi"
	"github.com/yagihash/gh-actions-tree/internal/output"
	"github.com/yagihash/gh-actions-tree/internal/tree"
	"github.com/yagihash/gh-actions-tree/internal/walk"
)

func dep(uses string, p output.Pin, kids ...output.Dependency) output.Dependency {
	return output.Dependency{Kind: output.KindAction, Source: output.SourceStep, Uses: uses, Pin: p, Children: kids}
}

func sample() output.Document {
	callee := dep("o/r/.github/workflows/w.yml@v1", output.PinTag)
	callee.Kind = output.KindReusableWorkflow
	callee.Jobs = []output.Job{{ID: "inner", Dependencies: []output.Dependency{dep("a/b@v1", output.PinTag)}}}
	lock := dep("actions/checkout@v4", output.PinLockfile)
	lock.LockedRef = "v4.1.0"
	return output.Document{Repository: "example/app", Ref: "main", Commit: "2000000000000000000000000000000000000001",
		Workflows: []output.Workflow{
			{Path: ".github/workflows/ci.yml", Jobs: []output.Job{
				{ID: "build", Dependencies: []output.Dependency{
					lock,
					dep("x/y@v5", output.PinTag),
					dep("e/c@main", output.PinBranch, dep("actions/cache@"+strings.Repeat("a", 40), output.PinSHA)),
				}},
				{ID: "empty"},
			}},
			{Path: ".github/workflows/rel.yml", Jobs: []output.Job{{ID: "call", Dependencies: []output.Dependency{callee}}}},
		}}
}

func render(t *testing.T, d output.Document, ascii bool) string {
	t.Helper()
	var b bytes.Buffer
	if err := tree.Render(&b, d, tree.Options{ASCII: ascii}); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestRenderUnicode(t *testing.T) {
	want := `example/app @ main (2000000)
├── .github/workflows/ci.yml
│   ├── job build
│   │   ├── actions/checkout@v4  [lockfile: v4.1.0]
│   │   ├── ! x/y@v5  [tag]
│   │   └── ! e/c@main  [branch]
│   │       └── actions/cache@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa  [sha]
│   └── job empty
└── .github/workflows/rel.yml
    └── job call
        └── ! o/r/.github/workflows/w.yml@v1  [tag]
            └── job inner
                └── ! a/b@v1  [tag]
`
	if got := render(t, sample(), false); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderASCII(t *testing.T) {
	got := render(t, sample(), true)
	for _, s := range []string{"|-- .github/workflows/ci.yml\n", "|   |-- job build\n", "|   `-- job empty\n", "    `-- job call\n"} {
		if !strings.Contains(got, s) {
			t.Errorf("missing %q in:\n%s", s, got)
		}
	}
	if strings.ContainsAny(got, "├└│─") {
		t.Errorf("non-ASCII output:\n%s", got)
	}
}

func TestRenderNoWorkflowsAndTwice(t *testing.T) {
	d := output.Document{Repository: "o/r", Ref: "main", Commit: "abc"}
	if got := render(t, d, false); got != "o/r @ main (abc)\n(no workflows)\n" {
		t.Errorf("got %q", got)
	}
	if render(t, sample(), false) != render(t, sample(), false) {
		t.Error("two renders differ")
	}
}

type failing struct{}

func (failing) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestRenderReportsAFailedWrite(t *testing.T) {
	if err := tree.Render(failing{}, sample(), tree.Options{}); err == nil {
		t.Error("the failure was lost")
	}
}

func TestPruneKeepsUnpinnedAndTheirAncestors(t *testing.T) {
	got := render(t, tree.Prune(sample()), false)
	want := `example/app @ main (2000000)
├── .github/workflows/ci.yml
│   └── job build
│       ├── ! x/y@v5  [tag]
│       └── ! e/c@main  [branch]
└── .github/workflows/rel.yml
    └── job call
        └── ! o/r/.github/workflows/w.yml@v1  [tag]
            └── job inner
                └── ! a/b@v1  [tag]
`
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestPruneKeepsPinnedAncestorOfUnpinned(t *testing.T) {
	d := output.Document{Workflows: []output.Workflow{{Path: "a.yml", Jobs: []output.Job{{ID: "j", Dependencies: []output.Dependency{
		dep("p/q@"+strings.Repeat("b", 40), output.PinSHA, dep("u/v@v1", output.PinTag)),
		dep("p/r@"+strings.Repeat("b", 40), output.PinSHA),
	}}}}}}
	in := render(t, d, false)
	got := render(t, tree.Prune(d), false)
	if !strings.Contains(got, "p/q@") || !strings.Contains(got, "! u/v@v1") || strings.Contains(got, "p/r@") {
		t.Errorf("got:\n%s", got)
	}
	if render(t, d, false) != in {
		t.Error("Prune changed its input")
	}
}

func TestPruneAllPinnedIsEmpty(t *testing.T) {
	d := output.Document{Repository: "o/r", Workflows: []output.Workflow{{Path: "a.yml", Jobs: []output.Job{{ID: "j",
		Dependencies: []output.Dependency{dep("p/q@"+strings.Repeat("b", 40), output.PinSHA)}}}}}}
	if got := tree.Prune(d); got.Workflows == nil || len(got.Workflows) != 0 {
		t.Errorf("workflows = %#v", got.Workflows)
	}
}

// Every case that ends in JSON is walked through the fake transport. The tree has one
// dependency line per dependency of the JSON, and pruning leaves only paths to unpinned ones.
func TestCaseDocuments(t *testing.T) {
	const testdata = "../../testdata"
	cases, err := fakeapi.LoadCases(testdata)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if c.Expect != "json" {
			continue
		}
		t.Run(c.Name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(c.Dir, "expected.json"))
			if err != nil {
				t.Fatal(err)
			}
			var exp struct{ Repository, Ref, Commit string }
			lower := map[string]string{}
			var m map[string]any
			json.Unmarshal(raw, &m)
			for k, v := range m {
				lower[k], _ = v.(string)
			}
			exp.Repository, exp.Ref, exp.Commit = lower["repository"], lower["ref"], lower["commit"]
			client, err := api.NewRESTClient(api.ClientOptions{Host: "github.com", AuthToken: "dummy-token", Transport: fakeapi.New(c.Layers(testdata)...)})
			if err != nil {
				t.Fatal(err)
			}
			res := walk.New(client).Walk(exp.Repository, exp.Ref, exp.Commit)
			if res.Err != nil || len(res.Problems) > 0 {
				t.Fatalf("walk: %v %v", res.Err, res.Problems)
			}
			doc := output.Sanitize(res.Document)
			text := render(t, doc, false)
			deps := strings.Count(string(raw), `"uses":`)
			lines := 0
			for _, l := range strings.Split(text, "\n") {
				if strings.HasSuffix(l, "]") && strings.Contains(l, "  [") {
					lines++
				}
			}
			if lines != deps {
				t.Errorf("%d dependency lines, %d dependencies in JSON\n%s", lines, deps, text)
			}
			pruned := tree.Prune(doc)
			if render(t, tree.Prune(pruned), false) != render(t, pruned, false) {
				t.Error("Prune is not idempotent")
			}
			if ansi.ReplaceAllString(renderColor(t, doc, false), "") != text {
				t.Error("stripped color output differs from plain output")
			}
			if strings.Contains(text, "\x1b") {
				t.Error("escape in output")
			}
		})
	}
}

var ansi = regexp.MustCompile("\x1b\\[[0-9;]*m")

func renderColor(t *testing.T, d output.Document, ascii bool) string {
	t.Helper()
	var b bytes.Buffer
	if err := tree.Render(&b, d, tree.Options{ASCII: ascii, Color: true}); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestColorEscapes(t *testing.T) {
	d := output.Document{Repository: "o/r", Ref: "main", Commit: "1234567890",
		Workflows: []output.Workflow{{Path: "w.yml", Jobs: []output.Job{{ID: "j", Dependencies: []output.Dependency{
			dep("a/b@sha", output.PinSHA), dep("x/y@v1", output.PinTag)}}}}}}
	want := "\x1b[1mo/r @ main (1234567)\x1b[0m\n" +
		"\x1b[2m└── \x1b[0m\x1b[1mw.yml\x1b[0m\n" +
		"\x1b[2m    └── \x1b[0m\x1b[36mjob j\x1b[0m\n" +
		"\x1b[2m        ├── \x1b[0ma/b@sha  \x1b[32m[sha]\x1b[0m\n" +
		"\x1b[2m        └── \x1b[0m\x1b[1;31m!\x1b[0m\x1b[31m x/y@v1  [tag]\x1b[0m\n"
	if got := renderColor(t, d, false); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestColorOffHasNoEscapes(t *testing.T) {
	if strings.Contains(render(t, sample(), false), "\x1b") {
		t.Error("escape in plain output")
	}
}

func TestColorStrippedEqualsPlain(t *testing.T) {
	for _, ascii := range []bool{false, true} {
		got := ansi.ReplaceAllString(renderColor(t, sample(), ascii), "")
		if want := render(t, sample(), ascii); got != want {
			t.Errorf("ascii=%v: stripped color differs from plain\n%s\n%s", ascii, got, want)
		}
	}
}
