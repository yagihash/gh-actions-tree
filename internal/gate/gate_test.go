package gate

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type slow struct{ now, max atomic.Int32 }

func (s *slow) Get(string, any) error {
	n := s.now.Add(1)
	for {
		m := s.max.Load()
		if n <= m || s.max.CompareAndSwap(m, n) {
			break
		}
	}
	time.Sleep(5 * time.Millisecond)
	s.now.Add(-1)
	return nil
}

func TestAtMostMaxInFlightRequestsAtOnce(t *testing.T) {
	c := &slow{}
	g := New(c)
	var wg sync.WaitGroup
	for range 4 * MaxInFlight {
		wg.Add(1)
		go func() { defer wg.Done(); _ = g.Get("x", nil) }()
	}
	wg.Wait()
	if got := c.max.Load(); got != MaxInFlight {
		t.Errorf("most requests in flight = %d, want %d", got, MaxInFlight)
	}
}

func TestStopSendsNothingMore(t *testing.T) {
	c := &slow{}
	g := New(c)
	g.Stop()
	if err := g.Get("x", nil); !errors.Is(err, ErrStopped) || c.max.Load() != 0 {
		t.Errorf("err = %v, requests sent = %d", err, c.max.Load())
	}
}
