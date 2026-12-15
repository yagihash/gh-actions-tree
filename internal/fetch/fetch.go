// Package fetch is the per-run fetch layer: it computes the value of each key once,
// however many callers ask for it and however they are interleaved. Files, lockfiles
// and ref lookups all go through it, so no request is repeated within a run.
package fetch

import "sync"

// Memo remembers the value of every key. It is safe for concurrent use: callers that
// ask for a key while it is being computed wait for that one computation instead of
// starting another.
type Memo[K comparable, V any] struct {
	mu sync.Mutex
	m  map[K]*entry[V]

	waiting func() // test hook: called by a caller about to wait for a computation in flight
}

type entry[V any] struct {
	done chan struct{}
	val  V
}

// Do returns the value of k. The first caller runs fn; every other caller of k gets
// its result. A failure is a value like any other and is remembered too.
func (m *Memo[K, V]) Do(k K, fn func() V) V {
	m.mu.Lock()
	if m.m == nil {
		m.m = map[K]*entry[V]{}
	}
	if e, ok := m.m[k]; ok {
		m.mu.Unlock()
		if m.waiting != nil {
			m.waiting()
		}
		<-e.done
		return e.val
	}
	e := &entry[V]{done: make(chan struct{})}
	m.m[k] = e
	m.mu.Unlock()
	// If fn panics, the panic goes to this caller; waiters get the zero value.
	defer close(e.done)
	e.val = fn()
	return e.val
}
