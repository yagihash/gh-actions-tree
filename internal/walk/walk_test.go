package walk

import (
	"encoding/json"
	"strings"
	"testing"
)

// listing answers the workflows directory with the given entries and nothing else.
type listing []map[string]string

func (l listing) Get(path string, out any) error {
	if strings.Contains(path, "contents/.github/workflows?") {
		b, _ := json.Marshal(l)
		return json.Unmarshal(b, out)
	}
	return nil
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
