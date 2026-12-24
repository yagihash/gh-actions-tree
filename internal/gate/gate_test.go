package gate

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
)

// slow holds every request until MaxInFlight of them have arrived, so the test
// sees the limit without depending on timing.
type slow struct {
	now, max, total atomic.Int32
	full            chan struct{}
}

func newSlow() *slow { return &slow{full: make(chan struct{})} }

func (s *slow) Get(string, any) error {
	n := s.now.Add(1)
	for {
		m := s.max.Load()
		if n <= m || s.max.CompareAndSwap(m, n) {
			break
		}
	}
	if s.total.Add(1) == MaxInFlight {
		close(s.full)
	}
	<-s.full
	s.now.Add(-1)
	return nil
}

// clock is a fake clock: sleeping moves it forward and takes no time.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) sleep(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func withClock(g *Gate) *clock {
	c := &clock{t: time.Unix(1_000_000, 0)}
	g.now, g.sleep = c.now, c.sleep
	return c
}

func TestAtMostMaxInFlightRequestsAtOnce(t *testing.T) {
	c := newSlow()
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
	if got := c.total.Load(); got != 4*MaxInFlight {
		t.Errorf("requests sent = %d, want %d", got, 4*MaxInFlight)
	}
}

func TestStoppedGateDoesNotWaitOutAPause(t *testing.T) {
	c := &limited{}
	g := New(c)
	withClock(g)
	slept := 0
	g.sleep = func(time.Duration) { slept++ }
	g.pause(30 * time.Second)
	g.Stop()
	if err := g.Get("x", nil); !errors.Is(err, ErrStopped) || slept != 0 || c.calls.Load() != 0 {
		t.Errorf("err = %v, sleeps = %d, requests = %d", err, slept, c.calls.Load())
	}
}

func TestStopDuringAPauseSendsNothing(t *testing.T) {
	c := &limited{}
	g := New(c)
	clk := withClock(g)
	g.pause(30 * time.Second)
	g.sleep = func(d time.Duration) { clk.sleep(d); g.Stop() }
	if err := g.Get("x", nil); !errors.Is(err, ErrStopped) || c.calls.Load() != 0 {
		t.Errorf("err = %v, requests = %d", err, c.calls.Load())
	}
}

func TestPauseMadeLongerDuringASleepIsHonoured(t *testing.T) {
	c := &limited{}
	g := New(c)
	clk := withClock(g)
	g.pause(10 * time.Second)
	var slept []time.Duration
	g.sleep = func(d time.Duration) {
		slept = append(slept, d)
		if len(slept) == 1 {
			g.pause(25 * time.Second) // another goroutine met a limit meanwhile
		}
		clk.sleep(d)
	}
	start := clk.now()
	if err := g.Get("x", nil); err != nil || c.calls.Load() != 1 {
		t.Fatalf("err = %v, requests = %d", err, c.calls.Load())
	}
	if len(slept) != 2 || slept[0] != 10*time.Second || slept[1] != 15*time.Second {
		t.Errorf("sleeps = %v, want 10s then 15s", slept)
	}
	if got := clk.now().Sub(start); got != 25*time.Second {
		t.Errorf("request sent after %v, want 25s", got)
	}
}

func TestStopSendsNothingMore(t *testing.T) {
	c := newSlow()
	g := New(c)
	g.Stop()
	if err := g.Get("x", nil); !errors.Is(err, ErrStopped) || c.total.Load() != 0 {
		t.Errorf("err = %v, requests sent = %d", err, c.total.Load())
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
		clk := withClock(g)
		var slept []time.Duration
		g.sleep = func(d time.Duration) { slept = append(slept, d); clk.sleep(d) }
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

// held is an API whose every request waits for the answer the test gives it.
type held struct {
	started chan string // the path of every request that reached the API
	answers map[string]chan error
}

func newHeld(paths ...string) *held {
	h := &held{started: make(chan string, 64), answers: map[string]chan error{}}
	for _, p := range paths {
		h.answers[p] = make(chan error, 4)
	}
	return h
}

func (h *held) Get(path string, _ any) error {
	h.started <- path
	return <-h.answers[path]
}

func refused(retryAfter string) error {
	return &api.HTTPError{StatusCode: http.StatusTooManyRequests, Headers: http.Header{"Retry-After": {retryAfter}}}
}

// A request that waits for a slot when another request is refused must not be sent in the
// slot that the refused one gives back: the pause holds for it too.
func TestRequestWaitingForASlotHonoursAPauseThatBeganMeanwhile(t *testing.T) {
	var busy, late []string
	for i := range MaxInFlight {
		busy = append(busy, fmt.Sprintf("busy%d", i))
	}
	for i := range 3 {
		late = append(late, fmt.Sprintf("late%d", i))
	}
	h := newHeld(append(busy, late...)...)
	g := New(h)

	var mu sync.Mutex
	now := time.Unix(1_000_000, 0)
	g.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	sleeping, wake := make(chan time.Duration, 64), make(chan struct{})
	g.sleep = func(d time.Duration) { sleeping <- d; <-wake }
	queued := make(chan struct{}, 64)
	g.queued = func() { queued <- struct{}{} }

	errs := make(chan error, len(busy)+len(late))
	for _, p := range busy {
		go func() { errs <- g.Get(p, nil) }()
	}
	for range busy {
		<-h.started // every slot is taken
	}
	for _, p := range late {
		h.answers[p] <- nil
		go func() { errs <- g.Get(p, nil) }()
	}
	for range len(busy) + len(late) {
		<-queued // the late ones have seen no pause and now wait for a slot
	}

	h.answers["busy0"] <- refused("30") // its slot goes to a late request
	h.answers["busy0"] <- nil           // the answer to its second try
	for n := 0; n < 1+len(late); {
		select {
		case d := <-sleeping:
			if d != 30*time.Second {
				t.Errorf("a request waits %v, want 30s", d)
			}
			n++
		case p := <-h.started:
			t.Fatalf("request %s was sent during the pause", p)
		case <-time.After(10 * time.Second):
			t.Fatalf("%d requests wait out the pause, want %d", n, 1+len(late))
		}
	}

	mu.Lock()
	now = now.Add(30 * time.Second)
	mu.Unlock()
	close(wake)
	for _, p := range busy[1:] {
		h.answers[p] <- nil
	}
	for range len(busy) + len(late) {
		if err := <-errs; err != nil {
			t.Errorf("a request failed: %v", err)
		}
	}
	if n := len(h.started); n != 1+len(late) {
		t.Errorf("%d requests were sent after the pause, want %d", n, 1+len(late))
	}
}

func TestStopEndsAPauseAtOnce(t *testing.T) {
	c := &limited{}
	g := New(c)
	asleep, wait := make(chan struct{}), g.sleep
	g.sleep = func(d time.Duration) { close(asleep); wait(d) }
	g.pause(time.Hour)
	errc := make(chan error, 1)
	go func() { errc <- g.Get("x", nil) }()
	<-asleep
	g.Stop()
	select {
	case err := <-errc:
		if !errors.Is(err, ErrStopped) || c.calls.Load() != 0 {
			t.Errorf("err = %v, requests = %d", err, c.calls.Load())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Stop did not end the pause")
	}
}

func TestStopEndsTheWaitForASlot(t *testing.T) {
	var busy []string
	for i := range MaxInFlight {
		busy = append(busy, fmt.Sprintf("busy%d", i))
	}
	h := newHeld(append(busy, "late")...)
	g := New(h)
	queued := make(chan struct{}, 64)
	g.queued = func() { queued <- struct{}{} }
	errs := make(chan error, len(busy))
	for _, p := range busy {
		go func() { errs <- g.Get(p, nil) }()
	}
	for range busy {
		<-h.started
	}
	late := make(chan error, 1)
	go func() { late <- g.Get("late", nil) }()
	for range len(busy) + 1 {
		<-queued
	}
	g.Stop()
	select {
	case err := <-late:
		if !errors.Is(err, ErrStopped) {
			t.Errorf("err = %v, want ErrStopped", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Stop did not end the wait for a slot")
	}
	for _, p := range busy {
		h.answers[p] <- nil
	}
	for range busy {
		if err := <-errs; err != nil {
			t.Errorf("a request already sent failed: %v", err)
		}
	}
	if n := len(h.started); n != 0 {
		t.Errorf("%d requests were sent after Stop", n)
	}
}
