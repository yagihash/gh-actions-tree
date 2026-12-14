package fakeapi

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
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
			filepath.WalkDir(filepath.Join(c.Dir, "repos"), func(p string, d fs.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				rel, _ := filepath.Rel(c.Dir, p)
				if parts := strings.Split(filepath.ToSlash(rel), "/"); len(parts) == 5 && parts[3] == "files" && !sha40.MatchString(parts[4]) {
					t.Errorf("%s: %q is not a 40-hex commit", rel, parts[4])
				}
				if d.Name() == "refs.yml" {
					b, _ := os.ReadFile(p)
					var r refs
					if err := yaml.Unmarshal(b, &r); err != nil {
						t.Errorf("%s: %v", rel, err)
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
							t.Errorf("%s: %q is not 40-hex", rel, v)
						}
					}
				}
				return nil
			})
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
