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
	c     Getter
	sem   chan struct{}
	done  chan struct{} // closed by Stop
	stop  sync.Once
	sleep func(time.Duration) // the one New sets returns early when the gate stops
	now   func() time.Time

	mu     sync.Mutex
	resume time.Time // no request is sent before this time

	queued func() // test hook: called by a request about to wait for a slot
}

// New returns a Gate that sends its requests through c.
func New(c Getter) *Gate {
	g := &Gate{c: c, sem: make(chan struct{}, MaxInFlight), done: make(chan struct{}), now: time.Now}
	g.sleep = g.wait
	return g
}

// Get sends the request when there is room for it. A secondary rate limit (429, or 403
// with Retry-After) pauses every request for Retry-After (at most MaxWait) and the
// request is sent again, up to MaxRetries times. An exhausted primary limit fails at
// once, with the time it resets added to the error. Other failures are returned as they are.
func (g *Gate) Get(path string, out any) error {
	for attempt := 0; ; attempt++ {
		again, err := g.send(path, out, attempt < MaxRetries)
		if !again {
			return withReset(err)
		}
	}
}

// send sends the request once, in a slot taken while no pause is in effect. again says
// that a secondary rate limit refused it and that it is to be sent again. The refusal
// starts the pause before the slot is given back, so the request that takes the slot
// next finds the pause.
func (g *Gate) send(path string, out any, retry bool) (again bool, err error) {
	if err := g.acquire(); err != nil {
		return false, err
	}
	defer func() { <-g.sem }()
	err = g.c.Get(path, out)
	wait, secondary := secondaryLimit(err)
	if !secondary || !retry {
		return false, err
	}
	g.pause(wait)
	return true, err
}

// acquire takes a slot. It looks at the pause before it waits for the slot and again when
// it has it: a pause may begin while the request waits, and a request that waited must not
// go out in the middle of it. Then the slot is given back and the pause waited out.
func (g *Gate) acquire() error {
	for {
		if err := g.waitOut(); err != nil {
			return err
		}
		if g.queued != nil {
			g.queued()
		}
		select {
		case g.sem <- struct{}{}:
		case <-g.done:
			return ErrStopped
		}
		if g.stopped() {
			<-g.sem
			return ErrStopped
		}
		if g.pending() <= 0 {
			return nil
		}
		<-g.sem
	}
}

// waitOut waits until the pause is over. It looks at the stop before every sleep, and at
// resume again after it, because another goroutine may have made the pause longer.
func (g *Gate) waitOut() error {
	for {
		if g.stopped() {
			return ErrStopped
		}
		d := g.pending()
		if d <= 0 {
			return nil
		}
		g.sleep(d)
	}
}

// wait sleeps for d, or until the gate stops.
func (g *Gate) wait(d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-g.done:
	}
}

func (g *Gate) stopped() bool {
	select {
	case <-g.done:
		return true
	default:
		return false
	}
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

// Stop makes every later Get fail with ErrStopped, and ends the waiting of the requests
// that are paused or wait for a slot: they fail with ErrStopped at once. Requests already
// sent are not cancelled.
func (g *Gate) Stop() { g.stop.Do(func() { close(g.done) }) }
