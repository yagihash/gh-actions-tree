package fetch

import (
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
)

func TestConcurrentCallersOfOneKeyRunOnce(t *testing.T) {
	var m Memo[string, int]
	var calls atomic.Int32
	release := make(chan struct{})
	var wg sync.WaitGroup
	got := make([]int, 20)
	var entered sync.WaitGroup
	entered.Add(len(got) - 1)
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i > 0 {
				entered.Done()
			}
			got[i] = m.Do("k", func() int {
				calls.Add(1)
				<-release
				return 42
			})
		}()
	}
	// Every caller but the one running fn has been started and is waiting for it, or
	// about to. fn blocks on release, so the key is in flight the whole time.
	entered.Wait()
	runtime.Gosched()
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
