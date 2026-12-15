package cli

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/yagihash/gh-actions-tree/internal/fakeapi"
)

const testdata = "../../testdata"

var update = flag.Bool("update", false, "rewrite the expected.*.txt tree goldens")

// treeArgs is args without --json, plus extra flags.
func treeArgs(args []string, extra ...string) []string {
	var out []string
	for _, a := range args {
		if a != "--json" {
			out = append(out, a)
		}
	}
	return append(out, extra...)
}

// checkGolden compares got with the golden file, or rewrites it with -update.
func checkGolden(t *testing.T, path, got string) {
	t.Helper()
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update)", err)
	}
	if string(want) != got {
		t.Errorf("%s differs:\n%s", filepath.Base(path), got)
	}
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
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			if c.Repo != "" {
				t.Setenv("GH_REPO", c.Repo)
			}
			dir := t.TempDir()
			if c.Head != nil {
				dir = gitRepo(t, c.Head)
			}
			ft := fakeapi.New(c.Layers(testdata)...)
			var stdout, stderr bytes.Buffer
			code := Run(c.Args, Env{Stdout: &stdout, Stderr: &stderr, Dir: dir, Remote: c.Remote, Version: "test", Transport: ft})

			want := map[string]int{"json": 0, "error": 1, "usage": 2}[c.Expect]
			if code != want {
				t.Fatalf("exit = %d, want %d\nstderr: %s", code, want, &stderr)
			}
			for _, s := range c.StderrContains {
				if !strings.Contains(stderr.String(), s) {
					t.Errorf("stderr %q does not contain %q", &stderr, s)
				}
			}
			if n := len(ft.Requests()); n != *c.Requests {
				t.Errorf("%d requests, want %d: %v", n, *c.Requests, ft.Requests())
			}
			if rep := ft.Repeated(); len(rep) > 0 {
				t.Errorf("repeated requests: %v", rep)
			}
			if c.Expect == "usage" {
				if stdout.Len() != 0 {
					t.Errorf("stdout = %q, want empty", &stdout)
				}
				return
			}
			if c.Expect == "error" {
				if stdout.Len() != 0 {
					t.Errorf("stdout = %q, want empty", &stdout)
				}
				// The tree view fails the same way.
				var o, e bytes.Buffer
				code := Run(treeArgs(c.Args), Env{Stdout: &o, Stderr: &e, Dir: dir, Remote: c.Remote, Version: "test", Transport: fakeapi.New(c.Layers(testdata)...)})
				if code != 1 || o.Len() != 0 {
					t.Errorf("tree view: exit = %d, stdout = %q, want exit 1 and no stdout", code, &o)
				}
				return
			}
			b, err := os.ReadFile(filepath.Join(c.Dir, "expected.json"))
			if err != nil {
				t.Fatal(err)
			}
			var got, exp any
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
				t.Fatalf("stdout is not JSON: %v", err)
			}
			if err := json.Unmarshal(b, &exp); err != nil {
				t.Fatalf("expected.json: %v", err)
			}
			if !reflect.DeepEqual(got, exp) {
				t.Errorf("output differs from expected.json:\n%s", &stdout)
			}
			// Two runs give identical output.
			var again bytes.Buffer
			Run(c.Args, Env{Stdout: &again, Stderr: &bytes.Buffer{}, Dir: dir, Remote: c.Remote, Version: "test", Transport: fakeapi.New(c.Layers(testdata)...)})
			if again.String() != stdout.String() {
				t.Errorf("a second run printed different output:\n%s", &again)
			}

			for _, g := range []struct {
				file  string
				extra []string
			}{{"expected.tree.txt", nil}, {"expected.unpinned.txt", []string{"--unpinned"}}} {
				var o, e bytes.Buffer
				args := treeArgs(c.Args, g.extra...)
				env := Env{Stdout: &o, Stderr: &e, Dir: dir, Remote: c.Remote, Version: "test", Transport: fakeapi.New(c.Layers(testdata)...)}
				if code := Run(args, env); code != 0 {
					t.Fatalf("%v: exit = %d\n%s", args, code, &e)
				}
				checkGolden(t, filepath.Join(c.Dir, g.file), o.String())
				var o2 bytes.Buffer
				env.Stdout, env.Transport = &o2, fakeapi.New(c.Layers(testdata)...)
				Run(args, env)
				if o2.String() != o.String() {
					t.Errorf("%v: a second run printed different output", args)
				}
			}
		})
	}
}

// TestStyledGoldens checks a few cases with colors and with ASCII characters.
func TestStyledGoldens(t *testing.T) {
	for _, g := range []struct {
		name, file string
		env        Env
	}{
		{"pin-mixed-case-owner", "expected.tree.color.txt", Env{Color: true}},
		{"reusable-nested", "expected.tree.color.txt", Env{Color: true}},
		{"lock-branch", "expected.tree.color.txt", Env{Color: true}},
		{"reusable-nested", "expected.tree.ascii.txt", Env{ASCII: true}},
		{"composite-three-deep", "expected.tree.ascii.txt", Env{ASCII: true}},
	} {
		t.Run(g.name+"/"+g.file, func(t *testing.T) {
			cases, err := fakeapi.LoadCases(testdata)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range cases {
				if c.Name != g.name {
					continue
				}
				var o, e bytes.Buffer
				env := g.env
				env.Stdout, env.Stderr, env.Dir, env.Version = &o, &e, t.TempDir(), "test"
				env.Transport = fakeapi.New(c.Layers(testdata)...)
				if code := Run(treeArgs(c.Args), env); code != 0 {
					t.Fatalf("exit = %d\n%s", code, &e)
				}
				checkGolden(t, filepath.Join(c.Dir, g.file), o.String())
				var o2 bytes.Buffer
				env.Stdout, env.Transport = &o2, fakeapi.New(c.Layers(testdata)...)
				Run(treeArgs(c.Args), env)
				if o2.String() != o.String() {
					t.Error("a second run printed different output")
				}
				return
			}
			t.Fatalf("no case %s", g.name)
		})
	}
}

func run(t *testing.T, args ...string) (int, string, string) {
	var o, e bytes.Buffer
	code := Run(args, Env{Stdout: &o, Stderr: &e, Dir: t.TempDir(), Version: "v1.2.3"})
	return code, o.String(), e.String()
}

func TestUnpinnedWithJSONIsAUsageError(t *testing.T) {
	code, out, errOut := run(t, "--json", "--unpinned")
	if code != 2 || out != "" || !strings.Contains(errOut, "--unpinned cannot be used with --json") {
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
