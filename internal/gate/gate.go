// Package gate limits how many requests are in flight at once. Every request of a
// run goes through one Gate, so the walk can be as wide as the dependencies are and
// the API still sees at most MaxInFlight requests at a time.
package gate

import (
	"errors"
	"sync/atomic"
)

// MaxInFlight is how many requests may be in flight at once.
const MaxInFlight = 8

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
}

// New returns a Gate that sends its requests through c.
func New(c Getter) *Gate { return &Gate{c: c, sem: make(chan struct{}, MaxInFlight)} }

// Get sends the request when there is room for it.
func (g *Gate) Get(path string, out any) error {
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

// Stop makes every later Get fail with ErrStopped. Requests already sent are not cancelled.
func (g *Gate) Stop() { g.stopped.Store(true) }
