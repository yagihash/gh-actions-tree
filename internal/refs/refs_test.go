package refs

import (
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/yagihash/gh-actions-tree/internal/fakeapi"
	"github.com/yagihash/gh-actions-tree/internal/uses"
)

const (
	c1 = "1000000000000000000000000000000000000001"
	c2 = "1000000000000000000000000000000000000002"
	c3 = "1000000000000000000000000000000000000003"
	t1 = "3000000000000000000000000000000000000001"
)

func setup(t *testing.T, refsYML string) (*Resolver, *fakeapi.Transport) {
	t.Helper()
	fsys := fstest.MapFS{"repos/o/r/refs.yml": {Data: []byte(refsYML)}}
	tr := fakeapi.New(fsys)
	c, err := api.NewRESTClient(api.ClientOptions{Transport: tr, AuthToken: "x", Host: "github.com"})
	if err != nil {
		t.Fatal(err)
	}
	return New(c), tr
}

const data = `
tags: {v1: ` + c1 + `, both: ` + c1 + `, rel/x: ` + c1 + `}
heads: {main: ` + c2 + `, both: ` + c3 + `, brk: ` + c3 + `}
annotated: {v2: {tag_sha: ` + t1 + `, commit: ` + c2 + `}}
`

func TestResolve(t *testing.T) {
	tests := []struct {
		name   string
		ref    string
		qual   uses.RefKind
		strict bool
		want   Resolved
		reason Reason
		calls  int
	}{
		{"tag", "v1", uses.RefName, false, Resolved{Tag, c1}, "", 1},
		{"tag strict", "v1", uses.RefName, true, Resolved{Tag, c1}, "", 2},
		{"branch", "main", uses.RefName, false, Resolved{Branch, c2}, "", 2},
		{"annotated tag", "v2", uses.RefName, false, Resolved{Tag, c2}, "", 2},
		{"slash in name", "rel/x", uses.RefName, false, Resolved{Tag, c1}, "", 1},
		{"both, tag wins", "both", uses.RefName, false, Resolved{Tag, c1}, "", 1},
		{"both, strict", "both", uses.RefName, true, Resolved{}, ReasonAmbiguous, 2},
		{"qualified tag of an ambiguous name", "both", uses.RefTag, true, Resolved{Tag, c1}, "", 1},
		{"qualified branch of an ambiguous name", "both", uses.RefBranch, true, Resolved{Branch, c3}, "", 1},
		{"qualified tag missing", "main", uses.RefTag, false, Resolved{}, ReasonMissing, 1},
		{"qualified branch missing", "v1", uses.RefBranch, false, Resolved{}, ReasonMissing, 1},
		{"missing", "nope", uses.RefName, false, Resolved{}, ReasonMissing, 2},
		{"bad name", "a/../b", uses.RefName, false, Resolved{}, ReasonBadName, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, tr := setup(t, data)
			got, err := r.Resolve("O/R", tc.ref, tc.qual, tc.strict)
			if tc.reason != "" {
				var e *Error
				if !errors.As(err, &e) || e.Reason != tc.reason {
					t.Fatalf("err = %v, want reason %q", err, tc.reason)
				}
			} else if err != nil || got != tc.want {
				t.Fatalf("got %+v, %v; want %+v", got, err, tc.want)
			}
			if n := len(tr.Requests()); n != tc.calls {
				t.Errorf("%d requests, want %d: %v", n, tc.calls, tr.Requests())
			}
		})
	}
}

func TestResolveFetchesOnce(t *testing.T) {
	r, tr := setup(t, data)
	for i := 0; i < 3; i++ {
		if _, err := r.Resolve("o/r", "v2", uses.RefName, false); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Resolve("o/r", "main", uses.RefName, false); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Resolve("o/r", "nope", uses.RefName, false); err == nil {
			t.Fatal("want an error")
		}
	}
	// v2: ref + tag object; main: tag miss + head; nope: tag miss + head miss.
	if n := len(tr.Requests()); n != 6 {
		t.Errorf("%d requests, want 6: %v", n, tr.Requests())
	}
	// A strict lookup reuses the tag answer and adds only the branch.
	if _, err := r.Resolve("o/r", "v1", uses.RefName, false); err != nil {
		t.Fatal(err)
	}
	before := len(tr.Requests())
	if _, err := r.Resolve("o/r", "v1", uses.RefName, true); err != nil {
		t.Fatal(err)
	}
	if n := len(tr.Requests()) - before; n != 1 {
		t.Errorf("strict after plain made %d requests, want 1", n)
	}
}

// A failure of the API is returned as it is: who reports it says what kind of failure it is.
func TestAPIFailureIsNotAReasonError(t *testing.T) {
	fsys := fstest.MapFS{"repos/o/r/rate_limited": {Data: []byte("x")}}
	c, _ := api.NewRESTClient(api.ClientOptions{Transport: fakeapi.New(fsys), AuthToken: "x", Host: "github.com"})
	_, err := New(c).Resolve("o/r", "v1", uses.RefName, false)
	var e *Error
	var he *api.HTTPError
	if err == nil || errors.As(err, &e) || !errors.As(err, &he) || he.StatusCode != 403 {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "not a problem of the dependencies") {
		t.Errorf("the resolver must not mark the error itself: %v", err)
	}
}

// getter answers every request with err.
type getter struct {
	err   error
	calls int
}

func (g *getter) Get(string, any) error { g.calls++; return g.err }

// A repository that GitHub does not serve is a problem of the dependency on it, with
// GitHub's words; the run does not stop as it does for a failure of the API.
func TestRepositoryThatGitHubDoesNotServeIsAReasonError(t *testing.T) {
	for _, tc := range []struct {
		status int
		msg    string
		want   string
	}{
		{451, "Repository unavailable due to DMCA takedown.",
			`o/r: ref "v1" cannot be looked up: GitHub does not serve the repository (HTTP 451: Repository unavailable due to DMCA takedown.)`},
		{403, "Repository access blocked",
			`o/r: ref "v1" cannot be looked up: GitHub does not serve the repository (HTTP 403: Repository access blocked)`},
		{409, "Git Repository is empty.",
			`o/r: ref "v1" cannot be looked up: GitHub does not serve the repository (HTTP 409: Git Repository is empty.)`},
	} {
		g := &getter{err: &api.HTTPError{StatusCode: tc.status, Message: tc.msg}}
		r := New(g)
		_, err := r.Resolve("o/r", "v1", uses.RefName, false)
		var e *Error
		if !errors.As(err, &e) || e.Reason != ReasonUnavailable || err.Error() != tc.want {
			t.Errorf("%d: err = %v\nwant  %s", tc.status, err, tc.want)
		}
		// The answer is remembered like any other.
		if _, err := r.Resolve("o/r", "v1", uses.RefName, false); err == nil || g.calls != 1 {
			t.Errorf("%d: second lookup: err = %v, %d requests", tc.status, err, g.calls)
		}
	}
	// Any other 403 is a failure of the API.
	g := &getter{err: &api.HTTPError{StatusCode: 403, Message: "Resource protected by organization SAML enforcement."}}
	_, err := New(g).Resolve("o/r", "v1", uses.RefName, false)
	var e *Error
	if err == nil || errors.As(err, &e) {
		t.Errorf("err = %v, want an error that is not about the ref", err)
	}
}

func TestValidName(t *testing.T) {
	for _, n := range []string{"v1", "release/1.x", "a.b", "feat/@x", "v1 beta"} {
		if !ValidName(n) {
			t.Errorf("%q is refused", n)
		}
	}
	for _, n := range []string{"", "a//b", "/a", "a/", "a/../b", ".", "v1\n", "v1\tx", "v\x1b[1m", "v\u202e1", "v\u00851"} {
		if ValidName(n) {
			t.Errorf("%q is accepted", n)
		}
	}
}

func TestResolveRejectsASHARefKind(t *testing.T) {
	r, tr := setup(t, data)
	if _, err := r.Resolve("o/r", c1, uses.RefSHA, false); err == nil {
		t.Error("a SHA ref kind must be rejected")
	}
	if n := len(tr.Requests()); n != 0 {
		t.Errorf("%d requests, want 0", n)
	}
}
