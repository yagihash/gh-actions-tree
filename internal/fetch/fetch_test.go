package fetch

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestConcurrentCallersOfOneKeyRunOnce(t *testing.T) {
	const callers = 20
	var m Memo[string, int]
	var calls atomic.Int32
	release := make(chan struct{})
	started := make(chan struct{})
	var waiting sync.WaitGroup
	waiting.Add(callers - 1)
	m.waiting = waiting.Done
	var wg sync.WaitGroup
	got := make([]int, callers)
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i] = m.Do("k", func() int {
				calls.Add(1)
				close(started)
				<-release
				return 42
			})
		}()
	}
	// fn blocks on release, so the key stays in flight until every other caller
	// has reached the wait on it.
	<-started
	waiting.Wait()
	close(release)
	wg.Wait()
	if n := calls.Load(); n != 1 {
		t.Errorf("fn ran %d times, want 1", n)
	}
	for i, v := range got {
		if v != 42 {
			t.Errorf("caller %d got %d, want 42", i, v)
		}
	}
}

func TestKeysAreIndependentAndRemembered(t *testing.T) {
	var m Memo[string, string]
	n := 0
	for range 2 {
		m.Do("a", func() string { n++; return "A" })
		m.Do("b", func() string { n++; return "B" })
	}
	if n != 2 {
		t.Errorf("fn ran %d times, want 2", n)
	}
}
