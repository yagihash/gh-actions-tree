package gate

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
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

type limited struct {
	status  int
	headers http.Header
	refuse  int // how many requests are refused before one is answered
	calls   atomic.Int32
}

func (l *limited) Get(string, any) error {
	if int(l.calls.Add(1)) <= l.refuse {
		return &api.HTTPError{StatusCode: l.status, Headers: l.headers, Message: "refused"}
	}
	return nil
}

func TestSecondaryLimitPausesAndRetries(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusForbidden} {
		c := &limited{status: status, headers: http.Header{"Retry-After": {"500"}}, refuse: 2}
		g := New(c)
		var slept []time.Duration
		g.sleep = func(d time.Duration) { slept = append(slept, d) }
		if err := g.Get("x", nil); err != nil || c.calls.Load() != 3 {
			t.Fatalf("%d: err = %v, calls = %d, want success on the 3rd", status, err, c.calls.Load())
		}
		// The wait is cut to MaxWait.
		if len(slept) != 2 || slept[0] > MaxWait || slept[0] < MaxWait-time.Second {
			t.Errorf("%d: pauses = %v", status, slept)
		}
	}
}

func TestSecondaryLimitGivesUpAfterMaxRetries(t *testing.T) {
	c := &limited{status: 429, headers: http.Header{"Retry-After": {"0"}}, refuse: 100}
	if err := New(c).Get("x", nil); err == nil || c.calls.Load() != MaxRetries+1 {
		t.Errorf("err = %v, calls = %d, want %d", err, c.calls.Load(), MaxRetries+1)
	}
}

func TestPrimaryLimitFailsAtOnceWithResetTime(t *testing.T) {
	h := http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {"4102444800"}}
	c := &limited{status: 403, headers: h, refuse: 100}
	err := New(c).Get("x", nil)
	if c.calls.Load() != 1 || err == nil || !strings.Contains(err.Error(), "refused") || !strings.Contains(err.Error(), "rate limit resets at 2100-01-01T00:00:00Z") {
		t.Errorf("err = %v, calls = %d", err, c.calls.Load())
	}
}

func TestOtherFailuresAreNotRetried(t *testing.T) {
	c := &limited{status: 500, headers: http.Header{}, refuse: 100}
	if err := New(c).Get("x", nil); err == nil || c.calls.Load() != 1 {
		t.Errorf("err = %v, calls = %d", err, c.calls.Load())
	}
}
