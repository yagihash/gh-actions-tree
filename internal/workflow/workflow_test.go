package workflow

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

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
	if len(b.Steps) != 5 || b.Steps[0].Uses != nil {
		t.Fatalf("steps = %+v", b.Steps)
	}
	co := b.Steps[1].Uses
	if co.Written != "actions/checkout@"+sha+" # v4.1.0" || co.VersionComment != "v4.1.0" || co.Uses.RefKind != uses.RefSHA || co.Line != 17 {
		t.Errorf("checkout = %+v", co)
	}
	if d := b.Steps[2].Uses; d.Uses.Kind != uses.Docker || d.Uses.Image.Tag != "3" {
		t.Errorf("docker step = %+v", d)
	}
	if l := b.Steps[3].Uses; l.Uses.Kind != uses.Local {
		t.Errorf("local step = %+v", l)
	}
	var ue *uses.Error
	if x := b.Steps[4].Uses; !errors.As(x.Err, &ue) || ue.Reason != uses.ReasonExpression {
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
	if comp.Using != "composite" || len(comp.Steps) != 3 || comp.Steps[0].Uses.VersionComment != "v1" || comp.Steps[2].Uses.Uses.Kind != uses.Docker {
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

func TestParseWorkflowFollowsMergeKeys(t *testing.T) {
	src := `defs:
  base: &base
    container: node:20
    steps:
      - uses: o/base@v1
  step: &step
    uses: o/merged@v2
jobs:
  a:
    <<: *base
  b:
    <<: *base
    steps:
      - <<: *step
      - uses: o/own@v3
  c:
    <<: [*base]
    runs-on: x
  d:
    steps:
      - <<: *step
        uses: o/override@v4
`
	w, err := ParseWorkflow([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, j := range w.Jobs {
		c := "-"
		if j.Container != nil {
			c = j.Container.Image.Name
		}
		got = append(got, j.ID+":"+c)
		for _, s := range j.Steps {
			got = append(got, s.Uses.Uses.Owner+"/"+s.Uses.Uses.Repo+"@"+s.Uses.Uses.Ref)
		}
	}
	want := "a:node o/base@v1 b:node o/merged@v2 o/own@v3 c:node o/base@v1 d:- o/override@v4"
	if g := strings.Join(got, " "); g != want {
		t.Errorf("got  %s\nwant %s", g, want)
	}
}

// A wide fan-out of merges must not make the parser slow: each mapping is visited once.
func TestParseWorkflowMergeFanOutIsFast(t *testing.T) {
	var b strings.Builder
	b.WriteString("l0: &l0 {uses: o/r@v1}\n")
	for i := 1; i <= 12; i++ {
		b.WriteString("l" + strconv.Itoa(i) + ": &l" + strconv.Itoa(i) + " {<<: [" + strings.Repeat("*l"+strconv.Itoa(i-1)+", ", 10) + "]}\n")
	}
	b.WriteString("jobs:\n  a:\n    <<: *l12\n")
	done := make(chan error, 1)
	go func() { _, err := ParseWorkflow([]byte(b.String())); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("merge keys with a wide fan-out take too long")
	}
}
