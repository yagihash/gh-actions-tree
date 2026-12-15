package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/yagihash/gh-actions-tree/internal/fakeapi"
)

// visible plays what was written to a terminal that handles "\r" and "\x1b[K" and
// returns the text that stays on it.
func visible(s string) string {
	s = strings.ReplaceAll(s, "\x1b[K", "\r")
	var out strings.Builder
	var line strings.Builder
	for _, r := range s {
		switch r {
		case '\r':
			line.Reset()
		case '\n':
			out.WriteString(line.String() + "\n")
			line.Reset()
		default:
			line.WriteRune(r)
		}
	}
	return out.String() + line.String()
}

// With the progress line on, stdout, the exit code and what stays on stderr are the
// same as with it off: the line leaves nothing behind, on success or failure.
func TestProgressLeavesNothing(t *testing.T) {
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
			run := func(progress bool) (int, string, string) {
				var o, e bytes.Buffer
				tick := make(chan time.Time) // never fires: only the first frame is drawn
				code := Run(c.Args, Env{Stdout: &o, Stderr: &e, Dir: dir, Remote: c.Remote, Version: "test",
					Transport: fakeapi.New(c.Layers(testdata)...), Progress: progress, Tick: tick})
				return code, o.String(), e.String()
			}
			code, out, errOut := run(false)
			code2, out2, errOut2 := run(true)
			if code != code2 || out != out2 {
				t.Errorf("exit/stdout differ: %d %q vs %d %q", code, out, code2, out2)
			}
			if got := visible(errOut2); got != errOut {
				t.Errorf("stderr with progress shows %q, want %q", got, errOut)
			}
			if !strings.Contains(errOut2, "Reading dependencies") && c.Expect != "usage" {
				t.Errorf("no progress line drawn: %q", errOut2)
			}
			if strings.Contains(errOut, "\x1b") || strings.Contains(errOut, "\r") {
				t.Errorf("stderr without progress has control characters: %q", errOut)
			}
		})
	}
}
