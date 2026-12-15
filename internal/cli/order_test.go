package cli

import (
	"bytes"
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/yagihash/gh-actions-tree/internal/fakeapi"
)

type outcome struct {
	code           int
	stdout, stderr string
	requests       []string
}

func runCase(t *testing.T, c fakeapi.Case, args []string, ft *fakeapi.Transport) outcome {
	t.Helper()
	dir := t.TempDir()
	if c.Head != nil {
		dir = gitRepo(t, c.Head)
	}
	var o, e bytes.Buffer
	code := Run(args, Env{Stdout: &o, Stderr: &e, Dir: dir, Remote: c.Remote, Version: "test", Transport: ft})
	var reqs []string
	for _, r := range ft.Requests() {
		reqs = append(reqs, r.Method+" "+r.Path)
	}
	sort.Strings(reqs)
	return outcome{code, o.String(), e.String(), reqs}
}

// TestAnyResponseOrderGivesTheSameOutput runs every case with responses that come back late
// and in an order drawn from a seed. The output, the problems with their order and the exit
// code must not change, and (when the run does not fail on the API) neither must the requests.
func TestAnyResponseOrderGivesTheSameOutput(t *testing.T) {
	cases, err := fakeapi.LoadCases(testdata)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if c.Expect == "usage" {
			continue
		}
		t.Run(c.Name, func(t *testing.T) {
			if c.Repo != "" {
				t.Setenv("GH_REPO", c.Repo)
			}
			for _, args := range [][]string{c.Args, treeArgs(c.Args)} {
				want := runCase(t, c, args, fakeapi.New(c.Layers(testdata)...))
				for seed := int64(1); seed <= 10; seed++ {
					ft := fakeapi.New(c.Layers(testdata)...).Delays(seed, time.Millisecond)
					got := runCase(t, c, args, ft)
					if got.code != want.code || got.stdout != want.stdout || got.stderr != want.stderr {
						t.Fatalf("seed %d, %v: output differs\nwant %+v\ngot  %+v", seed, args, want, got)
					}
					if c.Expect != "error" && fmt.Sprint(got.requests) != fmt.Sprint(want.requests) {
						t.Fatalf("seed %d, %v: requests differ\nwant %v\ngot  %v", seed, args, want.requests, got.requests)
					}
					if rep := ft.Repeated(); len(rep) > 0 {
						t.Fatalf("seed %d: repeated requests %v", seed, rep)
					}
				}
			}
		})
	}
}
