package fakeapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testdata = "../../testdata"

func TestEveryCaseParses(t *testing.T) {
	cases, err := LoadCases(testdata)
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no cases found")
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			switch c.Expect {
			case "json":
				b, err := os.ReadFile(filepath.Join(c.Dir, "expected.json"))
				if err != nil {
					t.Fatal(err)
				}
				var m map[string]any
				if err := json.Unmarshal(b, &m); err != nil {
					t.Fatalf("expected.json: %v", err)
				}
				if m["schema_version"] != float64(1) {
					t.Errorf("schema_version = %v, want 1", m["schema_version"])
				}
			case "error", "usage":
				if len(c.StderrContains) == 0 {
					t.Error("an error case needs stderr_contains")
				}
				if _, err := os.Stat(filepath.Join(c.Dir, "expected.json")); err == nil {
					t.Error("an error case must not have expected.json")
				}
			}
			// Every commit named in a case must be a full SHA, or its files are never served.
			for _, e := range checkRepos(filepath.Join(c.Dir, "repos")) {
				t.Error(e)
			}
			// The repository a case reads must be served.
			for i, a := range c.Args {
				if a == "--repo" && i+1 < len(c.Args) {
					resp, err := (&http.Client{Transport: New(c.Layers(testdata)...)}).Get("https://api.github.com/repos/" + c.Args[i+1])
					if err != nil {
						t.Fatal(err)
					}
					resp.Body.Close()
					if resp.StatusCode != 200 {
						t.Errorf("GET /repos/%s = %d, want 200", c.Args[i+1], resp.StatusCode)
					}
				}
			}
		})
	}
}

func TestSharedReposAreValid(t *testing.T) {
	for _, e := range checkRepos(filepath.Join(testdata, "shared", "repos")) {
		t.Error(e)
	}
}

// checkRepos checks a repos/ tree: every files/<commit> directory and every
// commit in refs.yml is 40 lowercase hex, and refs.yml and repo.json parse
// strictly. A missing tree is fine; any other error is reported.
func checkRepos(root string) []error {
	var errs []error
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && p == root {
				return nil
			}
			errs = append(errs, err)
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) == 4 && parts[2] == "files" && !sha40.MatchString(parts[3]) {
			errs = append(errs, fmt.Errorf("%s: %q is not a 40-hex commit", rel, parts[3]))
		}
		if d.IsDir() || len(parts) != 3 {
			return nil
		}
		switch d.Name() {
		case "refs.yml":
			b, err := os.ReadFile(p)
			if err != nil {
				errs = append(errs, err)
				return nil
			}
			r, err := parseRefs(b)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", rel, err))
				return nil
			}
			all := []string{}
			for _, m := range []map[string]string{r.Tags, r.Heads} {
				for _, v := range m {
					all = append(all, v)
				}
			}
			for _, a := range r.Annotated {
				all = append(all, a.TagSHA, a.Commit)
			}
			for _, v := range all {
				if !sha40.MatchString(v) {
					errs = append(errs, fmt.Errorf("%s: %q is not 40-hex", rel, v))
				}
			}
		case "repo.json":
			b, err := os.ReadFile(p)
			if err != nil {
				errs = append(errs, err)
				return nil
			}
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", rel, err))
			}
		}
		return nil
	})
	if err != nil {
		errs = append(errs, err)
	}
	return errs
}

func TestCheckReposReportsBadData(t *testing.T) {
	root := t.TempDir()
	write := func(name, content string) {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("o/r/files/abc123/action.yml", "x")
	write("o/r/refs.yml", "tags:\n  v1: abc\n")
	write("o/s/refs.yml", "tagz: {}\n")
	write("o/s/repo.json", "{")
	got := checkRepos(root)
	for _, want := range []string{`"abc123" is not a 40-hex commit`, `"abc" is not 40-hex`, "tagz", "o/s/repo.json"} {
		found := false
		for _, e := range got {
			found = found || strings.Contains(e.Error(), want)
		}
		if !found {
			t.Errorf("no error mentions %q; got %v", want, got)
		}
	}
	if errs := checkRepos(filepath.Join(root, "missing")); len(errs) != 0 {
		t.Errorf("a missing tree should be fine, got %v", errs)
	}
}

// pending.txt lists the cases that are still expected to fail (one name per line).
func TestPendingListsOnlyRealCases(t *testing.T) {
	cases, err := LoadCases(testdata)
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]bool{}
	for _, c := range cases {
		known[c.Name] = true
	}
	b, err := os.ReadFile(filepath.Join(testdata, "pending.txt"))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !known[line] {
			t.Errorf("pending.txt names %q, which is not a case", line)
		}
		if seen[line] {
			t.Errorf("pending.txt names %q twice", line)
		}
		seen[line] = true
	}
}
