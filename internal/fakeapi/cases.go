package fakeapi

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Case is one test case: a directory under testdata/cases with a case.yml.
type Case struct {
	Name string `yaml:"-"`
	Dir  string `yaml:"-"`

	// Args are the command line arguments, without the program name.
	Args []string `yaml:"args"`
	// Repo is the value of GH_REPO for the run.
	Repo string `yaml:"repo"`
	// Remote is OWNER/NAME of the local repository's GitHub remote (cases that read the local HEAD).
	Remote string `yaml:"remote"`
	// Head makes the test put this commit into a temporary git repository.
	Head *Head `yaml:"head"`
	// Expect is "json" (output equals expected.json, exit 0), "error" (exit 1,
	// nothing on stdout) or "usage" (a usage error: exit 2). Error and usage cases
	// check stderr with StderrContains; there is no expected_stderr file.
	Expect string `yaml:"expect"`
	// StderrContains lists strings stderr must contain (error cases).
	StderrContains []string `yaml:"stderr_contains"`
	// Requests is the exact number of requests the run makes (required; 0 is valid).
	Requests *int `yaml:"requests"`
}

// Head describes the local git HEAD of a case. An empty Branch means detached.
type Head struct {
	Commit string `yaml:"commit"`
	Branch string `yaml:"branch"`
}

// Layers returns the data layers of the case: its own repos, then the shared ones.
func (c Case) Layers(testdata string) []fs.FS {
	return []fs.FS{os.DirFS(c.Dir), os.DirFS(filepath.Join(testdata, "shared"))}
}

// LoadCases reads every case under <testdata>/cases, sorted by name. It checks
// each case.yml strictly (unknown keys are errors).
func LoadCases(testdata string) ([]Case, error) {
	root := filepath.Join(testdata, "cases")
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var cases []Case
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		c, err := loadCase(filepath.Join(root, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("case %s: %w", e.Name(), err)
		}
		cases = append(cases, c)
	}
	sort.Slice(cases, func(i, j int) bool { return cases[i].Name < cases[j].Name })
	return cases, nil
}

func loadCase(dir string) (Case, error) {
	b, err := os.ReadFile(filepath.Join(dir, "case.yml"))
	if err != nil {
		return Case{}, err
	}
	var c Case
	dec := yaml.NewDecoder(strings.NewReader(string(b)))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return Case{}, err
	}
	c.Name, c.Dir = filepath.Base(dir), dir
	if c.Expect != "json" && c.Expect != "error" && c.Expect != "usage" {
		return Case{}, fmt.Errorf("expect must be json, error or usage, got %q", c.Expect)
	}
	if c.Requests == nil || *c.Requests < 0 {
		return Case{}, fmt.Errorf("requests is required and must not be negative")
	}
	if len(c.Args) == 0 {
		return Case{}, fmt.Errorf("args is empty")
	}
	return c, nil
}
