package walk

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/yagihash/gh-actions-tree/internal/apierr"
	"github.com/yagihash/gh-actions-tree/internal/gate"
	"github.com/yagihash/gh-actions-tree/internal/output"
)

// place is where in the files something is: a chain from a workflow file down to a step.
// Its text is put together only when it is printed. A part holds what a file says, which
// can be long, and there can be very many places inside one part; a text for each of them
// would multiply the two.
type place struct {
	up   *place // nil for the first part
	text string
}

// in returns the place that is further inside p: the text of p and then parts.
func (p *place) in(parts ...string) *place {
	for _, s := range parts {
		p = &place{up: p, text: s}
	}
	return p
}

// at returns the place that parts name by themselves.
func at(parts ...string) *place { return (*place)(nil).in(parts...) }

func (p *place) String() string {
	var parts []string
	for ; p != nil; p = p.up {
		parts = append(parts, p.text)
	}
	slices.Reverse(parts)
	return strings.Join(parts, "")
}

// problem is a dependency that cannot be followed. A problem with a once key is
// reported by every branch that meets it, and only the first one in traversal order is kept.
type problem struct {
	where  *place
	format string // with args, what is wrong; put together when it is printed, like where
	args   []any
	once   string
}

// String is the text of the problem. It holds what files say (a job id, a uses value, a
// comment), so it is made one safe line: it cannot begin a line of its own in the output.
func (p problem) String() string {
	return output.Line(p.where.String() + ": " + fmt.Sprintf(p.format, p.args...))
}

// report is what one branch of the walk found: its problems, in the order the
// sequential walk would give them, and the first failure of the GitHub API in that order.
type report struct {
	probs []problem
	notes []problem // what could not be checked, and does not fail the run
	err   error
}

func (r *report) problem(where *place, format string, args ...any) {
	if false {
		_ = fmt.Sprintf(format, args...) // tells go vet that this is a printf-like function
	}
	r.probs = append(r.probs, problem{where: where, format: format, args: args})
}

// note reports a dependency that is kept, though what it uses is not known.
func (r *report) note(where *place, format string, args ...any) {
	if false {
		_ = fmt.Sprintf(format, args...) // tells go vet that this is a printf-like function
	}
	r.notes = append(r.notes, problem{where: where, format: format, args: args})
}

func (r *report) onceProblem(once string, where *place, format string, args ...any) {
	r.problem(where, format, args...)
	r.probs[len(r.probs)-1].once = once
}

func (r *report) fail(err error) {
	if r.err == nil || errors.Is(r.err, gate.ErrStopped) {
		r.err = apierr.Wrap(err)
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
	r.notes = append(r.notes, c.notes...)
	if c.err != nil {
		r.err = c.err
	}
}

// texts returns the texts of ps, keeping the first of each once key. It is false when they
// are more than limit bytes together.
func texts(ps []problem, limit int64) ([]string, bool) {
	seen := map[string]bool{}
	var out []string
	for _, p := range ps {
		if p.once != "" {
			if seen[p.once] {
				continue
			}
			seen[p.once] = true
		}
		text := p.String()
		if limit -= int64(len(text)); limit < 0 {
			return nil, false
		}
		out = append(out, text)
	}
	return out, true
}

// maxGoroutines is how many goroutines a walk starts at most. They wait for answers of
// the API, and gate.MaxInFlight requests go out at a time, so more would only wait longer.
const maxGoroutines = 256

// pool holds a place for every goroutine a walk may start. A tree can have as many nodes
// as MaxNodes; a goroutine for each would cost far more memory than the tree.
type pool chan struct{}

// fanOut runs fn for 0..n-1 and returns the results in order. The calls run at the same
// time as long as the pool has places; when it has none, and for the last call, the caller
// does the work itself. What each call reports is merged into r in order, so the outcome
// does not depend on timing.
func fanOut[T any](p pool, r *report, n int, fn func(i int, r *report) T) []T {
	out := make([]T, n)
	reps := make([]report, n)
	var wg sync.WaitGroup
	for i := range n {
		if i < n-1 {
			select {
			case p <- struct{}{}:
				wg.Add(1)
				go func() {
					defer func() { <-p; wg.Done() }()
					out[i] = fn(i, &reps[i])
				}()
				continue
			default:
			}
		}
		out[i] = fn(i, &reps[i])
	}
	wg.Wait()
	for i := range reps {
		r.merge(&reps[i])
	}
	return out
}
