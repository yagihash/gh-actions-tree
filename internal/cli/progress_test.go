package cli

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/yagihash/gh-actions-tree/internal/fakeapi"
)

// visible plays what was written to a terminal that knows nothing but "\r" and "\n",
// and returns the text that stays on it: a character stays until another is written over
// it. Spaces at the end of a line cannot be seen and are left out.
func visible(s string) string {
	var out strings.Builder
	var line []rune
	col := 0
	flush := func() string { return strings.TrimRight(string(line), " ") }
	for _, r := range s {
		switch r {
		case '\r':
			col = 0
		case '\n':
			out.WriteString(flush() + "\n")
			line, col = line[:0], 0
		default:
			if col == len(line) {
				line = append(line, r)
			} else {
				line[col] = r
			}
			col++
		}
	}
	return out.String() + flush()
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
			if got := visible(errOut2); got != visible(errOut) {
				t.Errorf("stderr with progress shows %q, want %q", got, errOut)
			}
			if !strings.Contains(errOut2, "Reading dependencies") && c.Expect != "usage" {
				t.Errorf("no progress line drawn: %q", errOut2)
			}
			if c.Expect == "usage" && errOut2 != errOut {
				t.Errorf("a usage error drew on the progress line: %q", errOut2)
			}
			if strings.Contains(errOut, "\x1b") || strings.Contains(errOut, "\r") {
				t.Errorf("stderr without progress has control characters: %q", errOut)
			}
		})
	}
}

func progressRun(t *testing.T, env Env) (int, string, string) {
	t.Helper()
	var o, e bytes.Buffer
	env.Stdout, env.Stderr, env.Version, env.Remote = &o, &e, "test", "example/app"
	env.Dir = gitRepo(t, &fakeapi.Head{Commit: "2000000000000000000000000000000000000001", Branch: "main"})
	env.Progress = true
	env.Tick = make(chan time.Time)
	env.Transport = fakeapi.New(cliCase(t, "cli-head-branch").Layers(testdata)...)
	return Run([]string{"--json"}, env), o.String(), e.String()
}

func cliCase(t *testing.T, name string) fakeapi.Case {
	t.Helper()
	cases, err := fakeapi.LoadCases(testdata)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no case %s", name)
	return fakeapi.Case{}
}

func TestProgressLineIsASCIIWhenTheOutputIs(t *testing.T) {
	for _, ascii := range []bool{false, true} {
		_, _, errOut := progressRun(t, Env{ASCII: ascii})
		first, _, _ := strings.Cut(strings.TrimPrefix(errOut, "\r"), "\r")
		want := "⠋ Reading dependencies… 0 requests, 0s"
		if ascii {
			want = "| Reading dependencies... 0 requests, 0s"
		}
		if first != want {
			t.Errorf("ascii=%v: first frame = %q, want %q", ascii, first, want)
		}
		if ascii && strings.ContainsFunc(errOut, func(r rune) bool { return r > 0x7e }) {
			t.Errorf("non-ASCII character in %q", errOut)
		}
	}
}

func TestInterruptErasesTheLineAndExits130(t *testing.T) {
	interrupt := make(chan os.Signal, 1)
	exited := make(chan int, 1)
	var o bytes.Buffer
	var e lockedBuf
	block := make(chan struct{})
	done := make(chan int)
	go func() {
		done <- Run([]string{"--json", "--repo", "example/app"}, Env{
			Stdout: &o, Stderr: &e, Version: "test", Progress: true, Tick: make(chan time.Time),
			Transport: blockingTransport{block}, Interrupt: interrupt, Exit: func(c int) { exited <- c },
		})
	}()
	for !strings.Contains(e.String(), "Reading dependencies") {
		time.Sleep(time.Millisecond)
	}
	interrupt <- syscall.SIGINT
	if code := <-exited; code != 130 {
		t.Errorf("exit = %d, want 130", code)
	}
	if got := visible(e.String()); got != "" {
		t.Errorf("the screen holds %q after the interrupt", got)
	}
	close(block)
	<-done
}

// lockedBuf is a buffer that the progress goroutine and the test can use together.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// blockingTransport holds every request until block is closed.
type blockingTransport struct{ block chan struct{} }

func (b blockingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	<-b.block
	return nil, errors.New("closed")
}

// The interrupt ends the process whether or not a progress line is drawn: main
// subscribes to the signal for the whole run.
func TestInterruptExits130WithoutProgress(t *testing.T) {
	interrupt := make(chan os.Signal, 1)
	exited := make(chan int, 1)
	block := make(chan struct{})
	done := make(chan int)
	var o, e lockedBuf
	go func() {
		done <- Run([]string{"--json", "--repo", "example/app"}, Env{
			Stdout: &o, Stderr: &e, Version: "test", Transport: blockingTransport{block},
			Interrupt: interrupt, Exit: func(c int) { exited <- c },
		})
	}()
	interrupt <- syscall.SIGINT
	if code := <-exited; code != 130 {
		t.Errorf("exit = %d, want 130", code)
	}
	if e.String() != "" {
		t.Errorf("stderr = %q, want nothing", e.String())
	}
	close(block)
	<-done
}
