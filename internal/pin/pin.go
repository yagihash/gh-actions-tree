// Package pin decides how a remote action or reusable workflow reference is pinned
// and which commit it is. It is the one function that applies the order: a full SHA,
// then the lockfile, then a tag or branch, and the ambiguity rule.
package pin

import (
	"errors"
	"fmt"

	"github.com/yagihash/gh-actions-tree/internal/lockfile"
	"github.com/yagihash/gh-actions-tree/internal/output"
	"github.com/yagihash/gh-actions-tree/internal/refs"
	"github.com/yagihash/gh-actions-tree/internal/uses"
)

// Lock is the lockfile in effect for a dependency: the lockfile of the repository
// being read, and where the dependency is written. A nil File means no lockfile.
type Lock struct {
	File     *lockfile.Lockfile
	Workflow string          // path of the workflow that writes the dependency
	Parent   *lockfile.Entry // set when written inside the action that Parent locks
}

func (l Lock) find(u uses.Uses) (lockfile.Entry, bool) {
	switch {
	case l.File == nil:
		return lockfile.Entry{}, false
	case l.Parent != nil:
		return l.File.LookupChild(*l.Parent, u)
	}
	return l.File.Lookup(l.Workflow, u)
}

// Entry is the lockfile entry that locks u in this place, if any.
func (l Lock) Entry(u uses.Uses) (lockfile.Entry, bool) { return l.find(u) }

// Decision is the pin of one dependency.
type Decision struct {
	Pin       output.Pin
	Commit    string // the commit to read the dependency at
	LockedRef string // the lockfile entry's ref, when an entry matched
}

// Decide decides the pin of the remote reference u. Only a missing ref, an
// ambiguous name or an API failure is an error.
//
// A full SHA is "sha" (LockedRef is filled from a matching entry). Otherwise a
// lockfile entry makes it "lockfile". Otherwise it is a "tag" or a "branch". When
// the repository has a lockfile, a bare name that is both a tag and a branch is an
// error even if an entry matches, so a hit still looks the name up.
func Decide(r *refs.Resolver, l Lock, u uses.Uses) (Decision, error) {
	if u.Kind != uses.Remote {
		return Decision{}, fmt.Errorf("pin: %q is not a remote reference", u.Ref)
	}
	repo := u.Owner + "/" + u.Repo
	entry, hit := l.find(u)
	if u.RefKind == uses.RefSHA {
		return Decision{Pin: output.PinSHA, Commit: u.Ref, LockedRef: entry.Ref}, nil
	}
	strict := l.File != nil
	res, err := r.Resolve(repo, u.RefName(), u.RefKind, strict)
	if hit {
		var e *refs.Error
		if err == nil || errors.As(err, &e) && e.Reason != refs.ReasonAmbiguous {
			return Decision{Pin: output.PinLockfile, Commit: entry.Commit, LockedRef: entry.Ref}, nil
		}
	}
	if err != nil {
		return Decision{}, err
	}
	p := output.PinTag
	if res.Kind == refs.Branch {
		p = output.PinBranch
	}
	return Decision{Pin: p, Commit: res.Commit}, nil
}
