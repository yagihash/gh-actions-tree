package walk

import (
	"errors"
	"fmt"
	"sync"

	"github.com/yagihash/gh-actions-tree/internal/gate"
	"github.com/yagihash/gh-actions-tree/internal/output"
)

// problem is a dependency that cannot be followed. A problem with a once key is
// reported by every branch that meets it, and only the first one in traversal order is kept.
type problem struct{ text, once string }

// report is what one branch of the walk found: its problems, in the order the
// sequential walk would give them, and the first failure of the GitHub API in that order.
type report struct {
	probs []problem
	err   error
}

func (r *report) problem(where, format string, args ...any) {
	r.probs = append(r.probs, problem{text: output.Clean(where + ": " + fmt.Sprintf(format, args...))})
}

func (r *report) onceProblem(once, where, format string, args ...any) {
	r.problem(where, format, args...)
	r.probs[len(r.probs)-1].once = once
}

func (r *report) fail(err error) {
	if r.err == nil || errors.Is(r.err, gate.ErrStopped) {
		r.err = output.CleanError(fmt.Errorf("GitHub API error (not a problem of the dependencies): %w", err))
	}
}

// merge adds what the next branch in source order found. After a failure the
// sequential walk would have stopped, so later branches are dropped. A request that was
// not sent because the run had failed elsewhere does not count as the failure.
func (r *report) merge(c *report) {
	if r.err != nil && !errors.Is(r.err, gate.ErrStopped) {
		return
	}
	r.probs = append(r.probs, c.probs...)
	if c.err != nil {
		r.err = c.err
	}
}

// problems returns the problem texts, keeping the first of each once key.
func (r *report) problems() []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range r.probs {
		if p.once != "" {
			if seen[p.once] {
				continue
			}
			seen[p.once] = true
		}
		out = append(out, p.text)
	}
	return out
}

// fanOut runs fn for 0..n-1 at the same time and returns the results in order. What each
// call reports is merged into r in order, so the outcome does not depend on timing.
func fanOut[T any](r *report, n int, fn func(i int, r *report) T) []T {
	out := make([]T, n)
	reps := make([]*report, n)
	var wg sync.WaitGroup
	for i := range n {
		reps[i] = &report{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = fn(i, reps[i])
		}()
	}
	wg.Wait()
	for _, c := range reps {
		r.merge(c)
	}
	return out
}
