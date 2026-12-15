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

// screen plays the bytes written to a terminal that supports "\r" and "\x1b[K"
// and returns what is left visible.
func screen(s string) string {
	var line []rune
	for len(s) > 0 {
		switch {
		case strings.HasPrefix(s, "\x1b[K"):
			line = line[:0]
			s = s[3:]
		case s[0] == '\r':
			line = line[:0]
			s = s[1:]
		default:
			r := []rune(s)[0]
			line = append(line, r)
			s = s[len(string(r)):]
		}
	}
	return string(line)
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

	frames := strings.Split(strings.TrimSuffix(buf.String(), erase), erase)[1:]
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
	if !strings.HasSuffix(buf.String(), erase) {
		t.Errorf("output does not end with the erase sequence: %q", buf.String())
	}
	n := buf.Len()
	s.Stop()
	if buf.Len() != n {
		t.Errorf("a second Stop wrote %q", buf.String()[n:])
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
	if !strings.HasSuffix(buf.String(), erase) {
		t.Errorf("the line was not erased: %q", buf.String())
	}
	if out.String() != "tree\n" {
		t.Errorf("out = %q", &out)
	}
	if _, err := w.Write([]byte("more\n")); err != nil || out.String() != "tree\nmore\n" {
		t.Errorf("out = %q, err = %v", &out, err)
	}
}
