package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yagihash/gh-actions-tree/internal/fakeapi"
)

const testdata = "../../testdata"

func pending(t *testing.T) map[string]bool {
	b, err := os.ReadFile(filepath.Join(testdata, "pending.txt"))
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]bool{}
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			m[l] = true
		}
	}
	return m
}

// gitRepo makes a real git repository whose HEAD is the given commit (the ref
// files are written directly, so the commit object need not exist).
func gitRepo(t *testing.T, h *fakeapi.Head) string {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "-b", "main", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	head := h.Commit
	if h.Branch != "" {
		if err := os.WriteFile(filepath.Join(dir, ".git", "refs", "heads", h.Branch), []byte(h.Commit+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		head = "ref: refs/heads/" + h.Branch
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte(head+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCases(t *testing.T) {
	cases, err := fakeapi.LoadCases(testdata)
	if err != nil {
		t.Fatal(err)
	}
	skip := pending(t)
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			if skip[c.Name] {
				t.Skip("pending")
			}
			if c.Repo != "" {
				t.Setenv("GH_REPO", c.Repo)
			}
			dir := t.TempDir()
			if c.Head != nil {
				dir = gitRepo(t, c.Head)
			}
			ft := fakeapi.New(c.Layers(testdata)...)
			var stdout, stderr bytes.Buffer
			code := Run(c.Args, Env{Stdout: &stdout, Stderr: &stderr, Dir: dir, Version: "test", Transport: ft})

			want := map[string]int{"json": 0, "error": 1, "usage": 2}[c.Expect]
			if code != want {
				t.Fatalf("exit = %d, want %d\nstderr: %s", code, want, &stderr)
			}
			for _, s := range c.StderrContains {
				if !strings.Contains(stderr.String(), s) {
					t.Errorf("stderr %q does not contain %q", &stderr, s)
				}
			}
			if c.MaxRequests > 0 && len(ft.Requests()) > c.MaxRequests {
				t.Errorf("%d requests, want at most %d", len(ft.Requests()), c.MaxRequests)
			}
			if c.Expect != "json" {
				if stdout.Len() != 0 {
					t.Errorf("stdout = %q, want empty", &stdout)
				}
				return
			}
			b, _ := os.ReadFile(filepath.Join(c.Dir, "expected.json"))
			var got, exp any
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
				t.Fatalf("stdout is not JSON: %v", err)
			}
			json.Unmarshal(b, &exp)
			if !reflect.DeepEqual(got, exp) {
				t.Errorf("output differs from expected.json:\n%s", &stdout)
			}
			// Two runs give identical output.
			var again bytes.Buffer
			Run(c.Args, Env{Stdout: &again, Stderr: &bytes.Buffer{}, Dir: dir, Version: "test", Transport: fakeapi.New(c.Layers(testdata)...)})
			if again.String() != stdout.String() {
				t.Errorf("a second run printed different output:\n%s", &again)
			}
		})
	}
}

func run(t *testing.T, args ...string) (int, string, string) {
	var o, e bytes.Buffer
	code := Run(args, Env{Stdout: &o, Stderr: &e, Dir: t.TempDir(), Version: "v1.2.3"})
	return code, o.String(), e.String()
}

func TestWithoutJSONIsAUsageError(t *testing.T) {
	code, out, errOut := run(t)
	if code != 2 || out != "" || !strings.Contains(errOut, "--json is required (a tree view comes later)") {
		t.Errorf("code=%d stdout=%q stderr=%q", code, out, errOut)
	}
}

func TestVersionAndLicenses(t *testing.T) {
	if code, out, _ := run(t, "--version"); code != 0 || out != "v1.2.3\n" {
		t.Errorf("--version: code=%d out=%q", code, out)
	}
	if code, _, errOut := run(t, "--licenses"); code != 1 || !strings.Contains(errOut, "not available in this build") {
		t.Errorf("--licenses: code=%d err=%q", code, errOut)
	}
	if code, _, _ := run(t, "--bogus"); code != 2 {
		t.Errorf("unknown flag: code=%d, want 2", code)
	}
}
