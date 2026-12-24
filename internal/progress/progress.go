// Package progress shows a spinner and counts on stderr while the tool waits for
// GitHub. The line is redrawn in place and erased completely before anything else
// is written.
//
// The line is drawn with a carriage return and spaces alone, without an escape sequence:
// a frame starts at the first column and is followed by the spaces that cover what is
// left of the frame before it. So a terminal that does not read escape sequences (an
// older Windows console, when only the standard output is redirected) shows no stray
// characters.
package progress

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Interval is how often the line is redrawn.
const Interval = 100 * time.Millisecond

// cells is how many columns s takes on a terminal at most. A character outside ASCII
// counts for two: some terminals draw the ones of the line (the spinner, the ellipsis)
// that wide, and a space too many is not seen where a character left behind would be.
func cells(s string) int {
	n := 0
	for _, r := range s {
		n++
		if r >= utf8.RuneSelf {
			n++
		}
	}
	return n
}

var (
	frames      = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	asciiFrames = []string{"|", "/", "-", `\`}
)

// On reports whether to show the line: only when stderr is a terminal that can
// redraw a line (TERM=dumb cannot).
func On(stderrIsTerminal bool, termEnv string) bool {
	return stderrIsTerminal && termEnv != "dumb"
}

// Counter counts the requests sent. It is safe for concurrent use.
type Counter struct{ n atomic.Int64 }

// Add counts one request.
func (c *Counter) Add() { c.n.Add(1) }

// Count is the number of requests so far.
func (c *Counter) Count() int64 { return c.n.Load() }

// Spinner draws the line on every tick until Stop.
type Spinner struct {
	mu      sync.Mutex
	w       io.Writer
	count   *Counter
	now     func() time.Time
	ascii   bool
	start   time.Time
	frame   int
	width   int // the columns the line on the screen takes at most; 0 when there is none
	stopped bool
	quit    chan struct{}
	done    chan struct{}
}

// Start draws the first frame and then one on every value of tick. now gives the
// time used for the elapsed seconds. With ascii, the line has only ASCII characters.
func Start(w io.Writer, count *Counter, tick <-chan time.Time, now func() time.Time, ascii bool) *Spinner {
	s := &Spinner{w: w, count: count, now: now, ascii: ascii, start: now(), quit: make(chan struct{}), done: make(chan struct{})}
	s.draw()
	go func() {
		defer close(s.done)
		for {
			select {
			case <-tick:
				s.draw()
			case <-s.quit:
				return
			}
		}
	}()
	return s
}

func (s *Spinner) draw() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return
	}
	n := s.count.Count()
	unit := "requests"
	if n == 1 {
		unit = "request"
	}
	secs := int(s.now().Sub(s.start) / time.Second)
	fs, dots := frames, "…"
	if s.ascii {
		fs, dots = asciiFrames, "..."
	}
	line := fmt.Sprintf("%s Reading dependencies%s %d %s, %ds", fs[s.frame%len(fs)], dots, n, unit, secs)
	width := cells(line)
	fmt.Fprintf(s.w, "\r%s%s", line, strings.Repeat(" ", max(s.width-width, 0)))
	s.frame++
	s.width = width
}

// Stop erases the line and ends the redrawing. When it returns, the spinner writes
// nothing more. It is safe to call more than once.
func (s *Spinner) Stop() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	if s.width > 0 {
		// Spaces over the whole line, and back to its start for what is written next.
		io.WriteString(s.w, "\r"+strings.Repeat(" ", s.width)+"\r")
	}
	s.mu.Unlock()
	close(s.quit)
	<-s.done
}

// Before returns a writer that stops the spinner before the first write to w, so
// that nothing of the line is left when the output starts.
func (s *Spinner) Before(w io.Writer) io.Writer { return &stopper{s: s, w: w} }

type stopper struct {
	s *Spinner
	w io.Writer
}

func (p *stopper) Write(b []byte) (int, error) {
	p.s.Stop()
	return p.w.Write(b)
}
