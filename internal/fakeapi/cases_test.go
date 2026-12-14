package fakeapi

import (
	"encoding/json"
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
