package walk

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/yagihash/gh-actions-tree/internal/gate"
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
		}, "workflow file too large to read (over 1 MB)"},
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
