package walk

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/yagihash/gh-actions-tree/internal/fetch"
	"github.com/yagihash/gh-actions-tree/internal/gate"
	"github.com/yagihash/gh-actions-tree/internal/output"
)

// listing answers the workflows directory with the given entries and nothing else.
type listing []map[string]string

func (l listing) Get(path string, out any) error {
	if strings.Contains(path, "contents/.github/workflows?") {
		b, _ := json.Marshal(l)
		return json.Unmarshal(b, out)
	}
	return &api.HTTPError{StatusCode: http.StatusNotFound}
}

func TestControlCharactersInWorkflowNamesNeverReachProblems(t *testing.T) {
	g := listing{{"type": "file", "path": ".github/workflows/\x1b]0;x\x07.yml"}}
	res := New(g).Walk("o/r", "main", strings.Repeat("a", 40))
	if len(res.Problems) != 1 || len(res.Document.Workflows) != 0 {
		t.Fatalf("result = %+v", res)
	}
	if strings.ContainsAny(res.Problems[0], "\x1b\x07") || !strings.Contains(res.Problems[0], "control character") {
		t.Errorf("problem = %q", res.Problems[0])
	}
}

// files answers contents requests: a path maps to a JSON body, or to an error.
type files map[string]any

func (f files) Get(path string, out any) error {
	p := strings.TrimPrefix(path, "repos/o/r/contents/")
	p, _, _ = strings.Cut(p, "?")
	v, ok := f[p]
	if !ok {
		return &api.HTTPError{StatusCode: http.StatusNotFound}
	}
	if err, isErr := v.(error); isErr {
		return err
	}
	b, _ := json.Marshal(v)
	return json.Unmarshal(b, out)
}

func walkOf(f files) Result {
	return New(f).Walk("o/r", "main", strings.Repeat("a", 40))
}

func TestUnreadablePathsAreProblemsNotFatal(t *testing.T) {
	dir := []map[string]string{{"type": "dir", "path": "x"}}
	tests := []struct {
		name string
		f    files
		want string
	}{
		{"workflows is a file", files{".github/workflows": map[string]string{"type": "file"}}, ".github/workflows: not a directory"},
		{"lockfile is a directory", files{".github/workflows/actions.lock": dir}, "the lockfile is not a regular file"},
		{"workflow over 1 MB", files{
			".github/workflows":       []map[string]string{{"type": "file", "path": ".github/workflows/a.yml"}},
			".github/workflows/a.yml": map[string]string{"type": "file", "encoding": "none"},
		}, ".github/workflows/a.yml: the workflow file is too large to read (over 1 MB)"},
		{"called workflow is a directory", files{
			".github/workflows":       []map[string]string{{"type": "file", "path": ".github/workflows/a.yml"}},
			".github/workflows/a.yml": map[string]string{"type": "file", "encoding": "base64", "content": "am9iczoKICBjOgogICAgdXNlczogLi8uZ2l0aHViL3dvcmtmbG93cy9iLnltbA=="},
			".github/workflows/b.yml": dir,
		}, "not a regular file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := walkOf(tt.f)
			if res.Err != nil || len(res.Problems) == 0 || !strings.Contains(strings.Join(res.Problems, "\n"), tt.want) {
				t.Errorf("err = %v, problems = %q; want a problem with %q", res.Err, res.Problems, tt.want)
			}
		})
	}
}

func TestActionFetchFailureIsNotAlsoAMissingAction(t *testing.T) {
	wf := "am9iczoKICBjOgogICAgc3RlcHM6CiAgICAgIC0gdXNlczogLi9hY3Q=" // jobs: c: steps: - uses: ./act
	res := walkOf(files{
		".github/workflows":       []map[string]string{{"type": "file", "path": ".github/workflows/a.yml"}},
		".github/workflows/a.yml": map[string]string{"type": "file", "encoding": "base64", "content": wf},
		"act/action.yml":          &api.HTTPError{StatusCode: http.StatusInternalServerError},
	})
	if res.Err == nil || len(res.Problems) != 0 {
		t.Errorf("err = %v, problems = %q; want only the API error", res.Err, res.Problems)
	}
}

// A file that cannot be read fails the run like an API failure does: no more requests are sent.
func TestUnreadableFileContentsStopTheRun(t *testing.T) {
	for name, file := range map[string]map[string]string{
		"bad base64":       {"type": "file", "encoding": "base64", "content": "!!not base64!!"},
		"unknown encoding": {"type": "file", "encoding": "rot13", "content": "x"},
	} {
		t.Run(name, func(t *testing.T) {
			w := New(files{
				".github/workflows":       []map[string]string{{"type": "file", "path": ".github/workflows/a.yml"}},
				".github/workflows/a.yml": file,
			})
			res := w.Walk("o/r", "main", strings.Repeat("a", 40))
			if res.Err == nil {
				t.Fatalf("err = nil, problems = %q", res.Problems)
			}
			if err := w.c.Get("repos/o/r/contents/x", nil); !errors.Is(err, gate.ErrStopped) {
				t.Errorf("a request after the failure got %v, want ErrStopped", err)
			}
		})
	}
}

const sha = "1000000000000000000000000000000000000001"

type fetchMemo = fetch.Memo[fileKey, parsed[int]]

// text is the answer of the contents API for a file with this text.
func text(s string) map[string]string {
	return map[string]string{"type": "file", "encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(s))}
}

// oneWorkflow is a repository whose only workflow is a.yml with this text.
func oneWorkflow(yml string) files {
	return files{
		".github/workflows":       []map[string]string{{"type": "file", "path": ".github/workflows/a.yml"}},
		".github/workflows/a.yml": text(yml),
	}
}

func deps(t *testing.T, res Result) []output.Dependency {
	t.Helper()
	if res.Err != nil || len(res.Document.Workflows) != 1 || len(res.Document.Workflows[0].Jobs) == 0 {
		t.Fatalf("result = %+v", res)
	}
	return res.Document.Workflows[0].Jobs[0].Dependencies
}

// The contents API lists 1000 entries of a directory at most. A full list may be cut, so
// it is reported instead of being read as all the workflows.
func TestFullListingOfWorkflowsIsAProblem(t *testing.T) {
	entries := func(n int) listing {
		var l listing
		for i := range n {
			l = append(l, map[string]string{"type": "dir", "path": fmt.Sprintf(".github/workflows/d%04d", i)})
		}
		return l
	}
	res := New(entries(1000)).Walk("o/r", "main", strings.Repeat("a", 40))
	if res.Err != nil || len(res.Problems) != 1 || !strings.Contains(res.Problems[0], "lists only the first 1000") ||
		!strings.HasPrefix(res.Problems[0], ".github/workflows: ") {
		t.Errorf("1000 entries: err = %v, problems = %q", res.Err, res.Problems)
	}
	if res := New(entries(999)).Walk("o/r", "main", strings.Repeat("a", 40)); res.Err != nil || len(res.Problems) != 0 {
		t.Errorf("999 entries: err = %v, problems = %q", res.Err, res.Problems)
	}
}

// A repository that GitHub does not serve (blocked, or empty) makes the dependencies on
// it problems, listed with the others; the walk goes on, as it does not for an API failure.
func TestRepositoryGitHubDoesNotServeIsAProblemNotAFailure(t *testing.T) {
	dmca := &api.HTTPError{StatusCode: 451, Message: "Repository unavailable due to DMCA takedown."}
	tos := &api.HTTPError{StatusCode: 403, Message: "Repository access blocked"}
	empty := &api.HTTPError{StatusCode: 409, Message: "Git Repository is empty."}
	f := oneWorkflow("jobs:\n  j:\n    steps:\n" +
		"      - uses: x/dmca@v1\n" +
		"      - uses: x/dmca@" + sha + "\n" +
		"      - uses: x/tos@v1\n" +
		"      - uses: x/empty@main\n" +
		"      - uses: x/dmca/.github/workflows/w.yml@" + sha + "\n" +
		"      - uses: docker://alpine:3\n" +
		"  call:\n    uses: x/dmca/.github/workflows/w.yml@" + sha + "\n")
	f["repos/x/dmca/git/ref/tags/v1"] = dmca
	f["repos/x/dmca/contents/action.yml"] = dmca
	f["repos/x/dmca/contents/.github/workflows/w.yml/action.yml"] = dmca
	f["repos/x/dmca/contents/.github/workflows/w.yml"] = dmca
	f["repos/x/tos/git/ref/tags/v1"] = tos
	f["repos/x/empty/git/ref/tags/main"] = empty
	w := New(f)
	res := w.Walk("o/r", "main", strings.Repeat("a", 40))
	if res.Err != nil {
		t.Fatalf("err = %v, want problems only", res.Err)
	}
	want := []string{
		`.github/workflows/a.yml, job j, step 1: x/dmca@v1: x/dmca: ref "v1" cannot be looked up: GitHub does not serve the repository (HTTP 451: Repository unavailable due to DMCA takedown.)`,
		`.github/workflows/a.yml, job j, step 2: x/dmca@` + sha + `: action.yml is not readable: GitHub does not serve the repository (HTTP 451: Repository unavailable due to DMCA takedown.)`,
		`.github/workflows/a.yml, job j, step 3: x/tos@v1: x/tos: ref "v1" cannot be looked up: GitHub does not serve the repository (HTTP 403: Repository access blocked)`,
		`.github/workflows/a.yml, job j, step 4: x/empty@main: x/empty: ref "main" cannot be looked up: GitHub does not serve the repository (HTTP 409: Git Repository is empty.)`,
		`.github/workflows/a.yml, job j, step 5: x/dmca/.github/workflows/w.yml@` + sha + `: .github/workflows/w.yml/action.yml is not readable: GitHub does not serve the repository (HTTP 451: Repository unavailable due to DMCA takedown.)`,
		`.github/workflows/a.yml, job call: x/dmca/.github/workflows/w.yml@` + sha + `: workflow file .github/workflows/w.yml of x/dmca@` + sha + ` is not readable: GitHub does not serve the repository (HTTP 451: Repository unavailable due to DMCA takedown.)`,
	}
	if fmt.Sprintf("%q", res.Problems) != fmt.Sprintf("%q", want) {
		t.Errorf("problems:\n%s\nwant:\n%s", strings.Join(res.Problems, "\n"), strings.Join(want, "\n"))
	}
	if err := w.c.Get("repos/o/r/contents/x", nil); errors.Is(err, gate.ErrStopped) {
		t.Error("the walk was stopped as for a failure of the API")
	}
}

// Any other 403 is about the token, not the repository: it fails the run.
func TestOtherForbiddenAnswersStillFailTheRun(t *testing.T) {
	f := oneWorkflow("jobs:\n  j:\n    steps:\n      - uses: x/sso@" + sha + "\n")
	f["repos/x/sso/contents/action.yml"] = &api.HTTPError{StatusCode: 403, Message: "Resource protected by organization SAML enforcement."}
	res := walkOf(f)
	if res.Err == nil || len(res.Problems) != 0 || !strings.Contains(res.Err.Error(), "not a problem of the dependencies") {
		t.Errorf("err = %v, problems = %q; want only the API error", res.Err, res.Problems)
	}
	if n := strings.Count(res.Err.Error(), "GitHub API error"); n != 1 {
		t.Errorf("the error says what it is %d times: %v", n, res.Err)
	}
}

// A failure of the API while a ref is looked up says once that it is one.
func TestRefLookupFailureIsMarkedOnce(t *testing.T) {
	f := oneWorkflow("jobs:\n  j:\n    steps:\n      - uses: x/y@v1\n")
	f["repos/x/y/git/ref/tags/v1"] = &api.HTTPError{StatusCode: 502, Message: "Bad Gateway"}
	res := walkOf(f)
	if res.Err == nil || strings.Count(res.Err.Error(), "GitHub API error (not a problem of the dependencies)") != 1 {
		t.Errorf("err = %v", res.Err)
	}
}

// A directory with a Dockerfile and no action.yml is a docker action, as GitHub reads it.
func TestDirectoryWithOnlyADockerfileIsAnAction(t *testing.T) {
	steps := "jobs:\n  j:\n    steps:\n"
	for _, dir := range []string{"upper", "lower", "big"} {
		steps += "      - uses: ./" + dir + "\n"
	}
	f := oneWorkflow(steps)
	f["upper/Dockerfile"] = text("FROM alpine:3\n")
	f["lower/dockerfile"] = text("FROM alpine:3\n")
	f["big/Dockerfile"] = map[string]string{"type": "file", "encoding": "none"}
	res := walkOf(f)
	if len(res.Problems) != 0 {
		t.Fatalf("problems = %q", res.Problems)
	}
	ds := deps(t, res)
	if len(ds) != 3 {
		t.Fatalf("dependencies = %+v", ds)
	}
	for _, d := range ds {
		if d.Kind != output.KindLocalAction || d.Pin != output.PinLocal || len(d.Children) != 0 {
			t.Errorf("dependency = %+v", d)
		}
	}
}

func TestDirectoryWithoutAnActionFileIsAProblem(t *testing.T) {
	for name, extra := range map[string]files{
		"nothing":                   {},
		"Dockerfile is a directory": {"act/Dockerfile": []map[string]string{{"type": "file", "path": "act/Dockerfile/x"}}},
	} {
		// $/ is the repository at the commit, which no step can change.
		f := oneWorkflow("jobs:\n  j:\n    steps:\n      - uses: $/act\n")
		for k, v := range extra {
			f[k] = v
		}
		res := walkOf(f)
		want := ".github/workflows/a.yml, job j, step 1: $/act: no action.yml, action.yaml or Dockerfile in o/r@" + strings.Repeat("a", 40) + "/act"
		if res.Err != nil || len(res.Problems) != 1 || res.Problems[0] != want || len(res.Notes) != 0 {
			t.Errorf("%s: err = %v, problems = %q, notes = %q\nwant %q", name, res.Err, res.Problems, res.Notes, want)
		}
	}
	// A failure of the API while the Dockerfile is looked for is not "no action file".
	f := oneWorkflow("jobs:\n  j:\n    steps:\n      - uses: ./act\n")
	f["act/Dockerfile"] = &api.HTTPError{StatusCode: http.StatusBadGateway}
	if res := walkOf(f); res.Err == nil || len(res.Problems) != 0 || len(res.Notes) != 0 {
		t.Errorf("err = %v, problems = %q, notes = %q; want only the API error", res.Err, res.Problems, res.Notes)
	}
}

// ./ is the workspace, where a step can put an action that the commit does not have. Such
// an action is kept as not pinned, and noted. One that is there and broken is a problem.
func TestWorkspaceActionThatIsNotInTheCommitIsNoted(t *testing.T) {
	f := oneWorkflow("jobs:\n  j:\n    steps:\n      - uses: ./here\n      - uses: ./made\n")
	f["here/action.yml"] = text("runs:\n  using: composite\n  steps:\n    - uses: ./made/too\n")
	res := walkOf(f)
	ds := deps(t, res)
	if len(res.Problems) != 0 || len(ds) != 2 || len(ds[0].Children) != 1 {
		t.Fatalf("problems = %q, dependencies = %+v", res.Problems, ds)
	}
	if ds[0].Pin != output.PinLocal || ds[0].Children[0].Pin != output.PinNone || ds[1].Pin != output.PinNone {
		t.Errorf("dependencies = %+v", ds)
	}
	in := " no action.yml, action.yaml or Dockerfile in o/r@" + strings.Repeat("a", 40)
	want := []string{
		".github/workflows/a.yml, job j, step 1 -> ./here step 1: ./made/too:" + in + "/made/too",
		".github/workflows/a.yml, job j, step 2: ./made:" + in + "/made",
	}
	if !slices.Equal(res.Notes, want) {
		t.Errorf("notes = %q\nwant %q", res.Notes, want)
	}

	f["made/action.yml"] = text("name: x\n")
	if res := walkOf(f); len(res.Problems) != 1 || len(res.Notes) != 1 {
		t.Errorf("a broken action: problems = %q, notes = %q", res.Problems, res.Notes)
	}
}

// The name of a local action is its path as written, also when the path has a space that
// is not an ASCII one.
func TestLocalNameIsTheWholePath(t *testing.T) {
	f := oneWorkflow("jobs:\n  j:\n    steps:\n      - uses: \"./a\\u00a0b\" # note\n  call:\n    uses: \"./.github/workflows/c\\u00a0d.yml\"\n")
	// The fake sees the path as it is in the URL.
	f["a%C2%A0b/action.yml"] = text("runs:\n  using: node20\n  main: i.js\n")
	f[".github/workflows/c%C2%A0d.yml"] = text("jobs: {}\n")
	res := walkOf(f)
	if res.Err != nil || len(res.Problems) != 0 {
		t.Fatalf("err = %v, problems = %q", res.Err, res.Problems)
	}
	d := deps(t, res)[0]
	if d.Name != "./a\u00a0b" || d.Uses != "./a\u00a0b # note" {
		t.Errorf("name = %q, uses = %q", d.Name, d.Uses)
	}
	if c := res.Document.Workflows[0].Jobs[1].Dependencies[0]; c.Name != "./.github/workflows/c\u00a0d.yml" {
		t.Errorf("name of the called workflow = %q", c.Name)
	}
}

// tenByTen is a workflow of 10 jobs with 10 steps each: 110 jobs and dependencies.
func tenByTen() files {
	var b strings.Builder
	b.WriteString("jobs:\n")
	for j := range 10 {
		fmt.Fprintf(&b, "  j%d:\n    steps:\n", j)
		for range 10 {
			b.WriteString("      - uses: docker://alpine:3\n")
		}
	}
	return oneWorkflow(b.String())
}

func TestTreeOverTheLimitFailsTheWalk(t *testing.T) {
	w := New(tenByTen())
	w.maxNodes = 110
	res := w.Walk("o/r", "main", strings.Repeat("a", 40))
	if res.Err != nil || len(res.Problems) != 0 || len(res.Document.Workflows[0].Jobs) != 10 {
		t.Fatalf("a tree of exactly the limit: err = %v, problems = %q", res.Err, res.Problems)
	}

	w = New(tenByTen())
	w.maxNodes = 109
	res = w.Walk("o/r", "main", strings.Repeat("a", 40))
	if !errors.Is(res.Err, ErrTooLarge) || len(res.Problems) != 0 || len(res.Document.Workflows) != 0 {
		t.Fatalf("a tree over the limit: err = %v, problems = %q, workflows = %d", res.Err, res.Problems, len(res.Document.Workflows))
	}
	if got, want := res.Err.Error(), "the dependency tree is too large: more than 109 jobs and dependencies, or more than 256 MB of text in them"; got != want {
		t.Errorf("err = %q, want %q", got, want)
	}
	if err := w.c.Get("repos/o/r/contents/x", nil); !errors.Is(err, gate.ErrStopped) {
		t.Errorf("a request after the limit got %v, want ErrStopped", err)
	}
}

// One long text can be used by every node of a tree, and is printed for each. The walk of
// such a tree is quick; what it would print has a limit.
func TestTextOverTheLimitFailsTheWalk(t *testing.T) {
	comment := strings.Repeat("c", 1000)
	written := "docker://alpine:3 # " + comment
	f := oneWorkflow("jobs:\n  j:\n    steps:\n      - &s\n        uses: " + written + "\n" + strings.Repeat("      - *s\n", 99))
	commit := strings.Repeat("a", 40)
	// The repository, the ref, the commit, the path and the job id; then 100 times the text,
	// the name and the tag.
	size := int64(len("o/r"+"main"+commit+".github/workflows/a.yml"+"j") + 100*len(written+"alpine"+"3"))

	w := New(f)
	w.maxText = size
	if res := w.Walk("o/r", "main", commit); res.Err != nil || res.Document.TextSize() != size {
		t.Fatalf("a text of exactly the limit: err = %v, size %d, want %d", res.Err, res.Document.TextSize(), size)
	}
	w = New(f)
	w.maxText = size - 1
	if res := w.Walk("o/r", "main", commit); !errors.Is(res.Err, ErrTooLarge) || len(res.Document.Workflows) != 0 {
		t.Errorf("a text over the limit: err = %v, %d workflows", res.Err, len(res.Document.Workflows))
	}
}

// A problem names every file on the way to it, so the text of the problems has the limit too.
func TestProblemTextOverTheLimitFailsTheWalk(t *testing.T) {
	f := oneWorkflow("jobs:\n  j:\n    steps:\n      - uses: ./act # " + strings.Repeat("c", 1000) + "\n")
	f["act/action.yml"] = text("runs:\n  using: composite\n  steps: [&s {uses: bad}" + strings.Repeat(", *s", 99) + "]\n")
	res := walkOf(f)
	if res.Err != nil || len(res.Problems) != 100 {
		t.Fatalf("err = %v, %d problems", res.Err, len(res.Problems))
	}
	if last := res.Problems[99]; !strings.HasPrefix(last, ".github/workflows/a.yml, job j, step 1 -> ./act # ccc") || !strings.Contains(last, `ccc step 100: bad: invalid uses "bad"`) {
		t.Errorf("the last problem is %q", last)
	}
	size := int64(len(strings.Join(res.Problems, "")))

	w := New(f)
	w.maxText = size
	if res := w.Walk("o/r", "main", strings.Repeat("a", 40)); res.Err != nil || len(res.Problems) != 100 {
		t.Errorf("problems of exactly the limit: err = %v, %d problems", res.Err, len(res.Problems))
	}
	w = New(f)
	w.maxText = size - 1
	if res := w.Walk("o/r", "main", strings.Repeat("a", 40)); !errors.Is(res.Err, ErrTooLarge) || len(res.Problems) != 0 {
		t.Errorf("problems over the limit: err = %v, %d problems", res.Err, len(res.Problems))
	}
}

// Problems met before the limit do not hide that the tree is too large: the list of
// problems of a walk that was cut short would be a part of the truth.
func TestTooLargeWinsOverProblems(t *testing.T) {
	f := tenByTen()
	f[".github/workflows"] = []map[string]string{{"type": "file", "path": ".github/workflows/a.yml"}, {"type": "file", "path": ".github/workflows/broken.yml"}}
	f[".github/workflows/broken.yml"] = text("jobs: [")
	w := New(f)
	w.maxNodes = 50
	res := w.Walk("o/r", "main", strings.Repeat("a", 40))
	if !errors.Is(res.Err, ErrTooLarge) || len(res.Problems) != 0 {
		t.Errorf("err = %v, problems = %q", res.Err, res.Problems)
	}
}

// What is used a thousand times is one file: it is fetched once and parsed once, and the
// tree still shows it a thousand times.
func TestAFileUsedManyTimesIsReadAndParsedOnce(t *testing.T) {
	var b strings.Builder
	b.WriteString("jobs:\n  j:\n    steps:\n")
	for range 1000 {
		b.WriteString("      - uses: ./act\n")
	}
	f := oneWorkflow(b.String())
	f["act/action.yml"] = text("runs:\n  using: composite\n  steps:\n    - uses: docker://alpine:3\n")
	c := &counting{Getter: f}
	res := New(c).Walk("o/r", "main", strings.Repeat("a", 40))
	ds := deps(t, res)
	if len(ds) != 1000 || len(ds[999].Children) != 1 {
		t.Fatalf("%d dependencies", len(ds))
	}
	// The lockfile, the listing, the workflow and the action.
	if n := c.n.Load(); n != 4 {
		t.Errorf("%d requests, want 4", n)
	}

	w := New(f)
	var parses atomic.Int64
	parse := func(data []byte) (int, error) { parses.Add(1); return len(data), nil }
	var m fetchMemo
	for range 50 {
		if got := load(w, &m, &report{}, "o/r", strings.Repeat("a", 40), "act/action.yml", parse); got.state != fileFound || got.val == 0 {
			t.Fatalf("load = %+v", got)
		}
	}
	if parses.Load() != 1 {
		t.Errorf("the file was parsed %d times, want 1", parses.Load())
	}
}

type counting struct {
	Getter
	n atomic.Int64
}

func (c *counting) Get(path string, out any) error {
	c.n.Add(1)
	return c.Getter.Get(path, out)
}

// Reusable workflows and actions are counted apart, as GitHub does: ten of one kind are
// not too deep because some of the other kind are around them.
func TestDepthIsCountedByKind(t *testing.T) {
	w := New(files{})
	key := func(i int) fileKey { return fileKey{"o/r", sha, fmt.Sprintf("f%d", i)} }
	sc := scope{}
	for i := range maxWorkflowDepth {
		var ok bool
		if sc, ok = w.enter(&report{}, at("here"), sc, key(i), "w", true); !ok {
			t.Fatalf("reusable workflow %d was refused", i+1)
		}
	}
	rep := &report{}
	if _, ok := w.enter(rep, at("here"), sc, key(100), "w", true); ok || len(rep.probs) != 1 ||
		!strings.Contains(rep.probs[0].String(), "depth limit exceeded: more than 10 reusable workflows are nested") {
		t.Errorf("the reusable workflow over the limit: ok = %v, problems = %+v", ok, rep.probs)
	}
	for i := range maxActionDepth {
		var ok bool
		if sc, ok = w.enter(&report{}, at("here"), sc, key(200+i), "a", false); !ok {
			t.Fatalf("action %d inside %d reusable workflows was refused", i+1, maxWorkflowDepth)
		}
	}
	rep = &report{}
	if _, ok := w.enter(rep, at("here"), sc, key(300), "a", false); ok || len(rep.probs) != 1 ||
		!strings.Contains(rep.probs[0].String(), "depth limit exceeded: more than 10 actions are nested") {
		t.Errorf("the action over the limit: ok = %v, problems = %+v", ok, rep.probs)
	}
	rep = &report{}
	if _, ok := w.enter(rep, at("here"), sc, key(3), "again", false); ok || !strings.Contains(rep.probs[0].String(), "cycle") {
		t.Errorf("a file followed again: ok = %v, problems = %+v", ok, rep.probs)
	}
}

// A problem is one line whatever the files say: a line break in a job id cannot start a
// line of its own among the problems.
func TestProblemIsOneLine(t *testing.T) {
	f := oneWorkflow("jobs:\n  \"a\\n::error::forged\\r\\n  .github/workflows/x.yml, job y\":\n    steps:\n      - uses: o/r@${{ x }}\n")
	res := walkOf(f)
	if res.Err != nil || len(res.Problems) != 1 {
		t.Fatalf("err = %v, problems = %q", res.Err, res.Problems)
	}
	if strings.ContainsAny(res.Problems[0], "\r\n") {
		t.Errorf("the problem has a line break: %q", res.Problems[0])
	}
	if !strings.HasPrefix(res.Problems[0], ".github/workflows/a.yml, job a ::error::forged") {
		t.Errorf("problem = %q", res.Problems[0])
	}
}

// With more calls than the pool has places the caller does the rest itself: every result
// is there, in order, and what the calls report is merged in order too.
func TestFanOutBeyondThePool(t *testing.T) {
	for _, places := range []int{0, 1, 3, 1000} {
		p := make(pool, places)
		rep := &report{}
		var running, most atomic.Int64
		out := fanOut(p, rep, 200, func(i int, r *report) int {
			n := running.Add(1)
			for {
				m := most.Load()
				if n <= m || most.CompareAndSwap(m, n) {
					break
				}
			}
			defer running.Add(-1)
			r.problem(at("p"), "%d", i)
			// One level down, as a job does for its steps.
			inner := fanOut(p, r, 3, func(j int, r *report) int { return j })
			return i*10 + len(inner)
		})
		for i, v := range out {
			if v != i*10+3 {
				t.Fatalf("pool of %d: out[%d] = %d", places, i, v)
			}
		}
		for i, pr := range rep.probs {
			if pr.String() != fmt.Sprintf("p: %d", i) {
				t.Fatalf("pool of %d: problem %d = %q", places, i, pr.String())
			}
		}
		if len(rep.probs) != 200 {
			t.Errorf("pool of %d: %d problems", places, len(rep.probs))
		}
		if m := most.Load(); m > int64(places)+1 {
			t.Errorf("pool of %d: %d calls ran at the same time", places, m)
		}
		if len(p) != 0 {
			t.Errorf("pool of %d: %d places were not given back", places, len(p))
		}
	}
}

// Parsing takes many times the size of a file in memory, so files must not be parsed at
// the same time, however many are read at once.
func TestOneFileIsParsedAtATime(t *testing.T) {
	const n = 20
	f := files{}
	for i := range n {
		f[fmt.Sprintf("f%d", i)] = text("x")
	}
	w := New(f)
	var parsing, most, calls atomic.Int32
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got := w.parseFile("o/r", strings.Repeat("a", 40), fmt.Sprintf("f%d", i), func([]byte) {
				if now := parsing.Add(1); now > most.Load() {
					most.Store(now)
				}
				calls.Add(1)
				time.Sleep(time.Millisecond)
				parsing.Add(-1)
			})
			if got.state != fileFound {
				t.Errorf("f%d: state = %v", i, got.state)
			}
		}()
	}
	wg.Wait()
	if most.Load() != 1 || calls.Load() != n {
		t.Errorf("%d files parsed at once in %d calls, want 1 in %d", most.Load(), calls.Load(), n)
	}
}
