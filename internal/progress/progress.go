// Package progress shows a spinner and counts on stderr while the tool waits for
// GitHub. The line is redrawn in place and erased completely before anything else
// is written.
package progress

import (
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// Interval is how often the line is redrawn.
const Interval = 100 * time.Millisecond

// erase moves to the start of the line and clears it.
const erase = "\r\x1b[K"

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
	drawn   bool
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
	fmt.Fprintf(s.w, "%s%s Reading dependencies%s %d %s, %ds", erase, fs[s.frame%len(fs)], dots, n, unit, secs)
	s.frame++
	s.drawn = true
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
	if s.drawn {
		io.WriteString(s.w, erase)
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
