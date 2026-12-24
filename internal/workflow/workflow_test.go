package workflow

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"unsafe"

	"github.com/yagihash/gh-actions-tree/internal/uses"
)

const sha = "1000000000000000000000000000000000000001"

func TestParseWorkflow(t *testing.T) {
	src := `name: CI
on: push
jobs:
  build:
    runs-on: ubuntu-latest
    container: node:20
    services:
      redis:
        image: redis@sha256:` + strings.Repeat("ab", 32) + ` # 7.2
      db:
        image: postgres:16
        ports: ["5432"]
      bare:
        options: --x
    steps:
      - run: echo
      - uses: actions/checkout@` + sha + ` # v4.1.0
      - uses: docker://alpine:3
      - uses: ./local
      - uses: '${{ matrix.x }}'
  call:
    uses: o/r/.github/workflows/w.yml@v1
  longc:
    container:
      image: ghcr.io/o/i:1
`
	w, err := ParseWorkflow([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Jobs) != 3 || w.Jobs[0].ID != "build" || w.Jobs[1].ID != "call" || w.Jobs[2].ID != "longc" {
		t.Fatalf("jobs = %+v", w.Jobs)
	}
	b := w.Jobs[0]
	if b.Container == nil || b.Container.Image.Name != "node" || b.Container.Err != nil {
		t.Errorf("container = %+v", b.Container)
	}
	if len(b.Services) != 3 || b.Services[0].ID != "bare" || b.Services[1].ID != "db" || b.Services[2].ID != "redis" {
		t.Fatalf("services = %+v", b.Services)
	}
	if b.Services[0].Image != nil {
		t.Errorf("a service without image should have none")
	}
	if r := b.Services[2].Image; r.VersionComment != "7.2" || !strings.HasSuffix(r.Written, " # 7.2") {
		t.Errorf("redis image = %+v", r)
	}
	// The step that runs a command is not kept; the others keep their place in the list.
	if len(b.Steps) != 4 {
		t.Fatalf("steps = %+v", b.Steps)
	}
	for i, s := range b.Steps {
		if s.Number != i+2 || s.Uses == nil {
			t.Fatalf("step %d = %+v, want number %d and a uses", i, s, i+2)
		}
	}
	co := b.Steps[0].Uses
	if co.Name != "actions/checkout" || co.Written != "actions/checkout@"+sha+" # v4.1.0" || co.VersionComment != "v4.1.0" || co.Uses.RefKind != uses.RefSHA || co.Line != 17 {
		t.Errorf("checkout = %+v", co)
	}
	if d := b.Steps[1].Uses; d.Uses.Kind != uses.Docker || d.Uses.Image.Tag != "3" {
		t.Errorf("docker step = %+v", d)
	}
	if l := b.Steps[2].Uses; l.Uses.Kind != uses.Local {
		t.Errorf("local step = %+v", l)
	}
	var ue *uses.Error
	if x := b.Steps[3].Uses; !errors.As(x.Err, &ue) || ue.Reason != uses.ReasonExpression {
		t.Errorf("expression step error = %v", x.Err)
	}
	if c := w.Jobs[1].Uses; c == nil || c.Uses.Path != ".github/workflows/w.yml" || len(w.Jobs[1].Steps) != 0 {
		t.Errorf("call = %+v", w.Jobs[1])
	}
	if w.Jobs[2].Container.Image.Name != "ghcr.io/o/i" {
		t.Errorf("long container = %+v", w.Jobs[2].Container)
	}
}

func TestParseWorkflowKeepsBadUses(t *testing.T) {
	w, err := ParseWorkflow([]byte("jobs:\n  a:\n    steps:\n      - uses: nope\n      - uses: docker://alpine@sha256:abc\n"))
	if err != nil {
		t.Fatal(err)
	}
	if s := w.Jobs[0].Steps; s[0].Uses.Err == nil || s[1].Uses.Err == nil {
		t.Errorf("bad uses values must carry an error: %+v", s)
	}
}

func TestParseWorkflowAliases(t *testing.T) {
	src := "x: &s\n  - uses: o/r@v1\njobs:\n  a:\n    steps: *s\n"
	w, err := ParseWorkflow([]byte(src))
	if err != nil || len(w.Jobs[0].Steps) != 1 || w.Jobs[0].Steps[0].Uses.Uses.Repo != "r" {
		t.Fatalf("got %+v, %v", w, err)
	}
}

func TestParseWorkflowErrors(t *testing.T) {
	tests := []struct {
		name string
		src  string
		kind ErrorKind
	}{
		{"invalid yaml", "jobs: [", Syntax},
		{"tab indentation", "jobs:\n\ta: 1\n", Syntax},
		{"empty", "", Structure},
		{"scalar", "x", Structure},
		{"no jobs", "name: x\n", Structure},
		{"jobs list", "jobs: [a]\n", Structure},
		{"job scalar", "jobs:\n  a: 1\n", Structure},
		{"steps scalar", "jobs:\n  a:\n    steps: x\n", Structure},
		{"step scalar", "jobs:\n  a:\n    steps: [x]\n", Structure},
		{"uses list", "jobs:\n  a:\n    steps:\n      - uses: [a]\n", Structure},
		{"job uses map", "jobs:\n  a:\n    uses: {a: b}\n", Structure},
		{"services list", "jobs:\n  a:\n    services: [x]\n", Structure},
		{"container list", "jobs:\n  a:\n    container: [x]\n", Structure},
	}
	for _, tt := range tests {
		_, err := ParseWorkflow([]byte(tt.src))
		var e *Error
		if !errors.As(err, &e) || e.Kind != tt.kind {
			t.Errorf("%s: error = %v, want kind %v", tt.name, err, tt.kind)
		}
	}
}

func TestParseWorkflowErrorHasLine(t *testing.T) {
	_, err := ParseWorkflow([]byte("jobs:\n  a:\n    steps: x\n"))
	var e *Error
	if !errors.As(err, &e) || e.Line != 3 {
		t.Fatalf("error = %v", err)
	}
}

func TestParseAction(t *testing.T) {
	comp, err := ParseAction([]byte("name: c\nruns:\n  using: composite\n  steps:\n    - uses: o/r@" + sha + " # v1\n      with: {a: b}\n    - run: x\n      shell: bash\n    - uses: docker://alpine:3\n"))
	if err != nil {
		t.Fatal(err)
	}
	if comp.Using != UsingComposite || len(comp.Steps) != 2 || comp.Steps[0].Uses.VersionComment != "v1" ||
		comp.Steps[1].Number != 3 || comp.Steps[1].Uses.Uses.Kind != uses.Docker {
		t.Errorf("composite = %+v", comp)
	}
	dock, err := ParseAction([]byte("runs:\n  using: docker\n  image: docker://ghcr.io/o/i:1\n"))
	if err != nil || dock.Image == nil || dock.Image.Image.Name != "ghcr.io/o/i" || dock.Image.Image.Tag != "1" {
		t.Errorf("docker = %+v, %v", dock, err)
	}
	df, err := ParseAction([]byte("runs:\n  using: docker\n  image: Dockerfile\n"))
	if err != nil || df.Image != nil {
		t.Errorf("dockerfile = %+v, %v", df, err)
	}
	node, err := ParseAction([]byte("runs:\n  using: node20\n  main: index.js\n"))
	if err != nil || node.Using != "node20" || node.Steps != nil || node.Image != nil {
		t.Errorf("node = %+v, %v", node, err)
	}
	bad, err := ParseAction([]byte("runs:\n  using: docker\n  image: docker://alpine@sha256:abc\n"))
	if err != nil || bad.Image == nil || bad.Image.Err == nil {
		t.Errorf("bad digest should be kept with an error: %+v, %v", bad, err)
	}
}

func TestParseActionErrors(t *testing.T) {
	for name, src := range map[string]string{
		"invalid yaml":    "runs: [",
		"no runs":         "name: x\n",
		"no using":        "runs:\n  main: x\n",
		"using list":      "runs:\n  using: [a]\n",
		"docker no image": "runs:\n  using: docker\n",
		"steps scalar":    "runs:\n  using: composite\n  steps: x\n",
		"image list":      "runs:\n  using: docker\n  image: [a]\n",
		"runs list":       "runs: [using, composite]\n",
	} {
		_, err := ParseAction([]byte(src))
		var e *Error
		if !errors.As(err, &e) {
			t.Errorf("%s: error = %v, want *Error", name, err)
		}
	}
}

func TestControlCharactersInIDsAreRemoved(t *testing.T) {
	_, err := ParseWorkflow([]byte("jobs:\n  a:\n    services: {\"x\\e[2Jy\": [1]}\n"))
	if err == nil || strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("error = %q, want one without control characters", err)
	}
	w, err := ParseWorkflow([]byte("jobs:\n  \"j\\e[2J\":\n    services: {\"s\\e[2J\": x}\n"))
	if err != nil || w.Jobs[0].ID != "j[2J" || w.Jobs[0].Services[0].ID != "s[2J" {
		t.Fatalf("got %+v, %v", w, err)
	}
	a, err := ParseAction([]byte("runs:\n  using: \"no\\e[2Jde\"\n"))
	if err != nil || a.Using != "no[2Jde" {
		t.Fatalf("using = %+v, %v", a, err)
	}
}

// GitHub Actions supports anchors and aliases but not merge keys, so a merge key is an
// error wherever it is, and an alias is still followed as a plain value.
func TestMergeKeysAreRejected(t *testing.T) {
	for name, src := range map[string]string{
		"job":       "x: &b {steps: [{uses: o/r@v1}]}\njobs:\n  a:\n    <<: *b\n",
		"step":      "x: &s {uses: o/r@v1}\njobs:\n  a:\n    steps:\n      - <<: *s\n",
		"list":      "x: &s {uses: o/r@v1}\njobs:\n  a:\n    steps:\n      - <<: [*s]\n",
		"container": "x: &c {image: node:20}\njobs:\n  a:\n    container:\n      <<: *c\n",
	} {
		_, err := ParseWorkflow([]byte(src))
		var e *Error
		if !errors.As(err, &e) || e.Kind != Structure || e.Line == 0 || !strings.Contains(e.Msg, "merge keys (<<)") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	_, err := ParseAction([]byte("runs:\n  using: composite\n  steps:\n    - <<: {uses: o/r@v1}\n"))
	if err == nil || !strings.Contains(err.Error(), "merge keys (<<)") {
		t.Errorf("action: err = %v", err)
	}
	w, err := ParseWorkflow([]byte("x: &s {uses: o/r@v1}\njobs:\n  a:\n    steps:\n      - *s\n"))
	if err != nil || w.Jobs[0].Steps[0].Uses.Uses.Repo != "r" {
		t.Errorf("an alias must still be followed: %+v, %v", w, err)
	}
}

// The runner compares runs.using, and the docker:// prefix of runs.image, without regard
// to case. An action read as another kind would hide what it uses.
func TestParseActionIgnoresCaseWhereTheRunnerDoes(t *testing.T) {
	for _, using := range []string{"Composite", "COMPOSITE", "compo\u017fite"} {
		a, err := ParseAction([]byte("runs:\n  using: \"" + using + "\"\n  steps:\n    - run: x\n    - uses: o/r@v1\n"))
		if err != nil || a.Using != UsingComposite || len(a.Steps) != 1 || a.Steps[0].Number != 2 {
			t.Errorf("using %q: action = %+v, %v", using, a, err)
		}
	}
	for _, src := range []string{
		"runs:\n  using: Docker\n  image: docker://alpine:3\n",
		"runs:\n  using: docker\n  image: Docker://alpine:3\n",
		"runs:\n  using: DOCKER\n  image: DOCKER://alpine:3\n",
	} {
		a, err := ParseAction([]byte(src))
		if err != nil || a.Using != UsingDocker || a.Image == nil || a.Image.Err != nil || a.Image.Image.Name != "alpine" || a.Image.Image.Tag != "3" {
			t.Errorf("%q: action = %+v, %v", src, a, err)
		}
	}
	a, err := ParseAction([]byte("runs:\n  using: docker\n  image: Docker://alpine:3 # 3.20\n"))
	if err != nil || a.Image.Written != "Docker://alpine:3 # 3.20" {
		t.Errorf("the value must stay as written: %+v, %v", a, err)
	}
	if a, err := ParseAction([]byte("runs:\n  using: Node20\n  main: index.js\n")); err != nil || a.Using != "Node20" {
		t.Errorf("another kind keeps its spelling: %+v, %v", a, err)
	}
}

// GitHub takes a docker:// prefix off the image of a container or a service, and reads an
// empty image as no container.
func TestContainerAndServiceImageForms(t *testing.T) {
	src := `jobs:
  short:
    container: docker://node:20 # lts
    services:
      long:
        image: docker://ghcr.io/o/redis:7
      empty:
        image: ''
      scheme-only: docker://
  empty:
    container: ''
  empty-long:
    container: {image: ""}
  other-case:
    container: Docker://node:20
`
	w, err := ParseWorkflow([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	short := w.Jobs[0]
	if c := short.Container; c == nil || c.Err != nil || c.Image.Name != "node" || c.Image.Tag != "20" || c.Written != "docker://node:20 # lts" {
		t.Errorf("container = %+v", c)
	}
	// Sorted by id: empty, long, scheme-only.
	if s := short.Services; len(s) != 3 || s[0].Image != nil || s[2].Image != nil ||
		s[1].Image == nil || s[1].Image.Err != nil || s[1].Image.Image.Name != "ghcr.io/o/redis" {
		t.Errorf("services = %+v", s)
	}
	if w.Jobs[1].Container != nil || w.Jobs[2].Container != nil {
		t.Errorf("an empty image is no container: %+v, %+v", w.Jobs[1].Container, w.Jobs[2].Container)
	}
	// Only this spelling of the prefix is taken off, so the other one is not an image.
	if c := w.Jobs[3].Container; c == nil || c.Err == nil {
		t.Errorf("Docker:// container = %+v, want an error", c)
	}
}

// A node is read once however many aliases point at it, so aliases cannot multiply the
// work of reading a file (here 20000 jobs of 20000 steps each), and what a node gave is shared.
func TestAliasesDoNotMultiplyTheWork(t *testing.T) {
	const n = 20000
	var b strings.Builder
	b.WriteString("x: &s {uses: o/r@v1}\ny: &l\n")
	for range n {
		b.WriteString("  - *s\n")
	}
	b.WriteString("z: &j\n  container: node:20\n  services: {db: postgres:16}\n  steps: *l\njobs:\n")
	for i := range n {
		fmt.Fprintf(&b, "  j%d: *j\n", i)
	}
	w, err := ParseWorkflow([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Jobs) != n {
		t.Fatalf("%d jobs, want %d", len(w.Jobs), n)
	}
	first, last := w.Jobs[0], w.Jobs[n-1]
	if first.ID != "j0" || last.ID != fmt.Sprintf("j%d", n-1) {
		t.Errorf("ids = %q, %q", first.ID, last.ID)
	}
	if len(last.Steps) != n || last.Steps[n-1].Number != n {
		t.Fatalf("%d steps, the last one numbered %d", len(last.Steps), last.Steps[len(last.Steps)-1].Number)
	}
	if &first.Steps[0] != &last.Steps[0] || first.Steps[0].Uses != last.Steps[n-1].Uses ||
		first.Container != last.Container || &first.Services[0] != &last.Services[0] {
		t.Error("what an aliased node gave is not shared")
	}
}

// A value can be most of a file, and any number of steps, containers and services can alias
// it: its text is made once, not once for each.
func TestAliasedValuesShareTheirText(t *testing.T) {
	// The unsafe character and the comment make each text a new string when it is made.
	long := strings.Repeat("c", 100_000)
	src := "x:\n  u: &u o/r@v1 # " + long + "\n  i: &i alpine:3 # " + long + "\n  k: &k \"" + long + "\\u200b\"\n" +
		"jobs:\n"
	const n = 3000
	for i := range n {
		src += fmt.Sprintf("  a%d: {container: {image: *i}, services: {*k : {image: *i}}, steps: [{uses: *u}]}\n  b%d: {uses: *u}\n", i, i)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	w, err := ParseWorkflow([]byte(src))
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Jobs) != 2*n {
		t.Fatalf("%d jobs", len(w.Jobs))
	}
	a, b := w.Jobs[0], w.Jobs[2*n-2]
	if a.Steps[0].Uses != b.Steps[0].Uses || w.Jobs[1].Uses != a.Steps[0].Uses || a.Container != b.Container || a.Services[0].Image != a.Container {
		t.Error("an aliased value is not shared")
	}
	if a.Services[0].ID != long || unsafe.StringData(a.Services[0].ID) != unsafe.StringData(b.Services[0].ID) {
		t.Error("an aliased service id is not shared")
	}
	// A copy of one text for every job would take 300 MB each.
	if mb := (after.TotalAlloc - before.TotalAlloc) >> 20; mb > 100 {
		t.Errorf("reading a file of %d kB allocated %d MB", len(src)>>10, mb)
	}
}

// A key written as an alias is the scalar it points at.
func TestAliasKeyIsReadAsItsScalar(t *testing.T) {
	for _, src := range []string{
		"x: &u uses\njobs:\n  a:\n    steps:\n      - *u : o/r@v1\n",
		"x: &u uses\njobs:\n  a:\n    steps:\n      - {*u : o/r@v1}\n",
		"x: &u uses\njobs:\n  a:\n    *u : o/r/.github/workflows/w.yml@v1\n",
	} {
		w, err := ParseWorkflow([]byte(src))
		if err != nil {
			t.Errorf("%q: %v", src, err)
			continue
		}
		j := w.Jobs[0]
		if len(j.Steps) != 1 && j.Uses == nil {
			t.Errorf("%q: the uses behind the alias key was not read: %+v", src, j)
		}
	}
	w, err := ParseWorkflow([]byte("x: &k build\njobs:\n  *k : {steps: []}\n"))
	if err != nil || len(w.Jobs) != 1 || w.Jobs[0].ID != "build" {
		t.Errorf("job id behind an alias key: %+v, %v", w, err)
	}
}
