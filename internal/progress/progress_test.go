package progress

import (
	"bytes"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOn(t *testing.T) {
	tests := []struct {
		name string
		tty  bool
		term string
		want bool
	}{
		{"terminal", true, "xterm-256color", true},
		{"terminal without TERM", true, "", true},
		{"redirected", false, "xterm", false},
		{"dumb terminal", true, "dumb", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := On(tt.tty, tt.term); got != tt.want {
				t.Errorf("On = %v, want %v", got, tt.want)
			}
		})
	}
}

// screen plays the bytes written to a terminal that knows nothing but the carriage
// return, and returns what the line shows: a character stays until another is written
// over it. Spaces at the end of the line cannot be seen and are left out.
func screen(s string) string {
	var line []rune
	col := 0
	for _, r := range s {
		if r == '\r' {
			col = 0
			continue
		}
		if col == len(line) {
			line = append(line, r)
		} else {
			line[col] = r
		}
		col++
	}
	return strings.TrimRight(string(line), " ")
}

// drawnFrames cuts what a spinner wrote into the frames it drew, without the spaces that
// cover the frame before.
func drawnFrames(s string) []string {
	var out []string
	for _, f := range strings.Split(s, "\r") {
		if f = strings.TrimRight(f, " "); f != "" {
			out = append(out, f)
		}
	}
	return out
}

func TestSpinnerFramesAndErase(t *testing.T) {
	var buf bytes.Buffer
	var c Counter
	var secs atomic.Int64
	tick := make(chan time.Time)
	s := Start(&buf, &c, tick, func() time.Time { return time.Unix(secs.Load(), 0) }, false)

	// A send returns when the previous draw has finished, so the third send makes
	// sure that the second frame is drawn; the third frame may or may not be.
	c.Add()
	tick <- time.Time{}
	secs.Store(3)
	c.Add()
	tick <- time.Time{}
	tick <- time.Time{}
	s.Stop() // waits for the drawing to end, so buf can be read

	frames := drawnFrames(buf.String())
	want := []string{
		"⠋ Reading dependencies… 0 requests, 0s",
		"⠙ Reading dependencies… 1 request, 0s",
		"⠹ Reading dependencies… 2 requests, 3s",
	}
	if len(frames) < len(want) {
		t.Fatalf("frames = %q, want %q first", frames, want)
	}
	for i := range want {
		if frames[i] != want[i] {
			t.Errorf("frame %d = %q, want %q", i, frames[i], want[i])
		}
	}
	if got := screen(buf.String()); got != "" {
		t.Errorf("after Stop the screen holds %q", got)
	}
	if !strings.HasSuffix(buf.String(), "\r") {
		t.Errorf("the cursor is not back at the start of the line: %q", buf.String())
	}
	n := buf.Len()
	s.Stop()
	if buf.Len() != n {
		t.Errorf("a second Stop wrote %q", buf.String()[n:])
	}
}

// A frame that is shorter than the one before leaves nothing of it on the screen.
func TestShorterFrameCoversTheLongerOne(t *testing.T) {
	var buf bytes.Buffer
	var c Counter
	for range 1000 {
		c.Add()
	}
	var secs atomic.Int64
	secs.Store(100)
	start := time.Unix(0, 0)
	now := func() time.Time { return start.Add(time.Duration(secs.Load()) * time.Second) }
	s := &Spinner{w: &buf, count: &c, now: now, ascii: true, start: start, quit: make(chan struct{}), done: make(chan struct{})}
	close(s.done)
	s.draw()
	if got := screen(buf.String()); got != "| Reading dependencies... 1000 requests, 100s" {
		t.Fatalf("screen = %q", got)
	}
	// The counts never go down in a run; a test can make them, to get a shorter line.
	c.n.Store(1)
	secs.Store(2)
	s.draw()
	if got := screen(buf.String()); got != "/ Reading dependencies... 1 request, 2s" {
		t.Errorf("screen = %q", got)
	}
	s.Stop()
	if got := screen(buf.String()); got != "" {
		t.Errorf("after Stop the screen holds %q", got)
	}
}

// Nothing the spinner writes is an escape sequence, and the spaces that erase the line
// reach as far as the line does on a terminal that draws its symbols two columns wide.
func TestLineUsesNoEscapeSequenceAndIsErasedInFull(t *testing.T) {
	for _, ascii := range []bool{false, true} {
		var buf bytes.Buffer
		var c Counter
		s := Start(&buf, &c, make(chan time.Time), time.Now, ascii)
		s.Stop()
		out := buf.String()
		if strings.ContainsRune(out, '\x1b') {
			t.Errorf("ascii=%v: an escape sequence in %q", ascii, out)
		}
		frame := drawnFrames(out)[0]
		wide := 0
		for _, r := range frame {
			wide++
			if r > 0x7e {
				wide++
			}
		}
		if !strings.HasSuffix(out, "\r"+strings.Repeat(" ", wide)+"\r") {
			t.Errorf("ascii=%v: the line %q (up to %d columns) is not erased in full: %q", ascii, frame, wide, out)
		}
	}
}

func TestBeforeErasesOnFirstWrite(t *testing.T) {
	var buf bytes.Buffer
	var c Counter
	s := Start(&buf, &c, make(chan time.Time), time.Now, false)
	var out bytes.Buffer
	w := s.Before(&out)
	if _, err := w.Write([]byte("tree\n")); err != nil {
		t.Fatal(err)
	}
	if got := screen(buf.String()); got != "" {
		t.Errorf("screen = %q", got)
	}
	if out.String() != "tree\n" {
		t.Errorf("out = %q", &out)
	}
	if _, err := w.Write([]byte("more\n")); err != nil || out.String() != "tree\nmore\n" {
		t.Errorf("out = %q, err = %v", &out, err)
	}
}
