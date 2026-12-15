// Package gate limits how many requests are in flight at once. Every request of a
// run goes through one Gate, so the walk can be as wide as the dependencies are and
// the API still sees at most MaxInFlight requests at a time.
package gate

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
)

// MaxInFlight is how many requests may be in flight at once.
const MaxInFlight = 8

const (
	// MaxRetries is how many times a request refused by a secondary rate limit is sent again.
	MaxRetries = 3
	// MaxWait is the longest pause for one refusal, whatever Retry-After says.
	MaxWait = 60 * time.Second
)

// ErrStopped is returned by Get after Stop: the run has already failed, so the request is not sent.
var ErrStopped = errors.New("request not sent: the run has already failed")

// Getter is the part of go-gh's REST client that the walker uses.
type Getter interface {
	Get(path string, out any) error
}

// Gate is a Getter that sends at most MaxInFlight requests at a time. It is safe for concurrent use.
type Gate struct {
	c       Getter
	sem     chan struct{}
	stopped atomic.Bool
	sleep   func(time.Duration)
	now     func() time.Time

	mu     sync.Mutex
	resume time.Time // no request is sent before this time
}

// New returns a Gate that sends its requests through c.
func New(c Getter) *Gate {
	return &Gate{c: c, sem: make(chan struct{}, MaxInFlight), sleep: time.Sleep, now: time.Now}
}

// Get sends the request when there is room for it. A secondary rate limit (429, or 403
// with Retry-After) pauses every request for Retry-After (at most MaxWait) and the
// request is sent again, up to MaxRetries times. An exhausted primary limit fails at
// once, with the time it resets added to the error. Other failures are returned as they are.
func (g *Gate) Get(path string, out any) error {
	for attempt := 0; ; attempt++ {
		if err := g.waitOut(); err != nil {
			return err
		}
		err := g.send(path, out)
		wait, secondary := secondaryLimit(err)
		if !secondary || attempt == MaxRetries {
			return withReset(err)
		}
		g.pause(wait)
	}
}

// waitOut waits until the pause is over. It looks at stopped before every sleep, and at
// resume again after it, because another goroutine may have made the pause longer.
func (g *Gate) waitOut() error {
	for {
		if g.stopped.Load() {
			return ErrStopped
		}
		d := g.pending()
		if d <= 0 {
			return nil
		}
		g.sleep(d)
	}
}

func (g *Gate) send(path string, out any) error {
	if g.stopped.Load() {
		return ErrStopped
	}
	g.sem <- struct{}{}
	defer func() { <-g.sem }()
	if g.stopped.Load() {
		return ErrStopped
	}
	return g.c.Get(path, out)
}

func (g *Gate) pending() time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.resume.Sub(g.now())
}

func (g *Gate) pause(d time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if t := g.now().Add(d); t.After(g.resume) {
		g.resume = t
	}
}

// secondaryLimit says whether err is a refusal that a pause cures, and for how long.
func secondaryLimit(err error) (time.Duration, bool) {
	var he *api.HTTPError
	if !errors.As(err, &he) || (he.StatusCode != http.StatusTooManyRequests && he.StatusCode != http.StatusForbidden) {
		return 0, false
	}
	after := he.Headers.Get("Retry-After")
	if after == "" {
		if he.StatusCode == http.StatusTooManyRequests && he.Headers.Get("X-RateLimit-Remaining") != "0" {
			return MaxWait, true
		}
		return 0, false
	}
	secs, err := strconv.Atoi(after)
	if err != nil || secs < 0 {
		return MaxWait, true
	}
	return min(time.Duration(secs)*time.Second, MaxWait), true
}

// withReset adds the time an exhausted primary limit resets to its error.
func withReset(err error) error {
	var he *api.HTTPError
	if !errors.As(err, &he) || he.Headers.Get("X-RateLimit-Remaining") != "0" || he.Headers.Get("Retry-After") != "" {
		return err
	}
	reset, perr := strconv.ParseInt(he.Headers.Get("X-RateLimit-Reset"), 10, 64)
	if perr != nil {
		return err
	}
	return fmt.Errorf("%w (rate limit resets at %s)", err, time.Unix(reset, 0).UTC().Format(time.RFC3339))
}

// Stop makes every later Get fail with ErrStopped. Requests already sent are not cancelled.
func (g *Gate) Stop() { g.stopped.Store(true) }
