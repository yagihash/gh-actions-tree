package pin

import (
	"errors"
	"testing"
	"testing/fstest"

	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/yagihash/gh-actions-tree/internal/fakeapi"
	"github.com/yagihash/gh-actions-tree/internal/lockfile"
	"github.com/yagihash/gh-actions-tree/internal/output"
	"github.com/yagihash/gh-actions-tree/internal/refs"
	"github.com/yagihash/gh-actions-tree/internal/uses"
)

const (
	c1 = "1000000000000000000000000000000000000001"
	c2 = "1000000000000000000000000000000000000002"
	c3 = "1000000000000000000000000000000000000003"
	t1 = "3000000000000000000000000000000000000001"
	cL = "4000000000000000000000000000000000000001"
)

const refsYML = `
tags: {v1: ` + c1 + `, v3.1.0: ` + c1 + `, both: ` + c1 + `, rel/x: ` + c1 + `}
heads: {main: ` + c2 + `, both: ` + c3 + `}
annotated: {v2: {tag_sha: ` + t1 + `, commit: ` + c2 + `}}
`

const lock = `version: 'v0.0.3'
workflows:
  .github/workflows/ci.yml:
    - o/r@v1
    - o/r@both
    - o/r@main
    - o/r@` + c1 + `
    - o/r@gone
    - o/r@v3.1.0
    - o/r/sub@v1
  .github/workflows/other.yml: []
dependencies:
  o/r@v1: {ref: v1, commit: 'sha1-` + cL + `', owner_id: 1, repo_id: 2}
  o/r@both: {ref: both, commit: 'sha1-` + cL + `', owner_id: 1, repo_id: 2}
  o/r@main: {ref: main, commit: 'sha1-` + cL + `', owner_id: 1, repo_id: 2}
  o/r@` + c1 + `: {ref: v1, commit: 'sha1-` + c1 + `', owner_id: 1, repo_id: 2}
  o/r@gone: {ref: gone, commit: 'sha1-` + cL + `', owner_id: 1, repo_id: 2}
  o/r@v3.1.0: {ref: v3.1.0, commit: 'sha1-` + cL + `', owner_id: 1, repo_id: 2}
  o/r/sub@v1: {ref: v1, commit: 'sha1-` + cL + `', owner_id: 1, repo_id: 2, uses: [o/r@main]}
`

func TestDecide(t *testing.T) {
	lf, err := lockfile.Parse([]byte(lock))
	if err != nil {
		t.Fatal(err)
	}
	ci := Lock{File: lf, Workflow: ".github/workflows/ci.yml"}
	other := Lock{File: lf, Workflow: ".github/workflows/other.yml"}
	parent, _ := lf.Lookup(ci.Workflow, mustParse(t, "o/r/sub@v1"))
	child := Lock{File: lf, Workflow: ci.Workflow, Parent: &parent}

	tests := []struct {
		name  string
		lock  Lock
		uses  string
		want  Decision
		calls int
		fail  refs.Reason
	}{
		{"sha, no lockfile", Lock{}, "o/r@" + c3, Decision{output.PinSHA, c3, ""}, 0, ""},
		{"sha with a sha-keyed entry", ci, "o/r@" + c1, Decision{output.PinSHA, c1, "v1"}, 0, ""},
		{"sha without an entry", other, "o/r@" + c3, Decision{output.PinSHA, c3, ""}, 0, ""},
		{"tag, no lockfile", Lock{}, "o/r@v1", Decision{output.PinTag, c1, ""}, 1, ""},
		{"annotated tag", Lock{}, "o/r@v2", Decision{output.PinTag, c2, ""}, 2, ""},
		{"branch, no lockfile", Lock{}, "o/r@main", Decision{output.PinBranch, c2, ""}, 2, ""},
		{"ref with a slash", Lock{}, "o/r@rel/x", Decision{output.PinTag, c1, ""}, 1, ""},
		{"ambiguous without a lockfile is a tag", Lock{}, "o/r@both", Decision{output.PinTag, c1, ""}, 1, ""},
		{"lockfile hit (tag)", ci, "o/r@v1", Decision{output.PinLockfile, cL, "v1"}, 2, ""},
		{"lockfile hit (branch)", ci, "o/r@main", Decision{output.PinLockfile, cL, "main"}, 2, ""},
		{"lockfile hit, ref no longer exists", ci, "o/r@gone", Decision{output.PinLockfile, cL, "gone"}, 2, ""},
		{"lockfile hit, ambiguous name", ci, "o/r@both", Decision{}, 2, refs.ReasonAmbiguous},
		{"lockfile hit, qualified ref of an ambiguous name", ci, "o/r@refs/tags/both", Decision{output.PinTag, c1, ""}, 1, ""},
		{"entry exists but the workflow does not list it", other, "o/r@v1", Decision{output.PinTag, c1, ""}, 2, ""},
		{"stale lockfile (workflow @v3, entry @v3.1.0)", ci, "o/r@v3", Decision{}, 2, refs.ReasonMissing},
		{"ambiguous with a lockfile but no entry", other, "o/r@both", Decision{}, 2, refs.ReasonAmbiguous},
		{"child listed in the parent", child, "o/r@main", Decision{output.PinLockfile, cL, "main"}, 2, ""},
		{"child missing from the parent", child, "o/r@v1", Decision{output.PinTag, c1, ""}, 2, ""},
		{"qualified tag", Lock{}, "o/r@refs/tags/v1", Decision{output.PinTag, c1, ""}, 1, ""},
		{"qualified branch", Lock{}, "o/r@refs/heads/main", Decision{output.PinBranch, c2, ""}, 1, ""},
		{"missing", Lock{}, "o/r@nope", Decision{}, 2, refs.ReasonMissing},
		{"short hex that is no ref", Lock{}, "o/r@abc1234", Decision{}, 2, refs.ReasonMissing},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, tr := resolver(t)
			got, err := Decide(r, tc.lock, mustParse(t, tc.uses))
			if tc.fail != "" {
				var e *refs.Error
				if !errors.As(err, &e) || e.Reason != tc.fail {
					t.Fatalf("err = %v, want reason %q", err, tc.fail)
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

func TestSameRefIsFetchedOnce(t *testing.T) {
	r, tr := resolver(t)
	l := Lock{}
	for _, s := range []string{"o/r@v2", "o/r/a@v2", "O/R/b@v2", "o/r@refs/tags/v2"} {
		if _, err := Decide(r, l, mustParse(t, s)); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(tr.Requests()); n != 2 {
		t.Errorf("%d requests, want 2: %v", n, tr.Requests())
	}
}

func resolver(t *testing.T) (*refs.Resolver, *fakeapi.Transport) {
	t.Helper()
	tr := fakeapi.New(fstest.MapFS{"repos/o/r/refs.yml": {Data: []byte(refsYML)}})
	c, err := api.NewRESTClient(api.ClientOptions{Transport: tr, AuthToken: "x", Host: "github.com"})
	if err != nil {
		t.Fatal(err)
	}
	return refs.New(c), tr
}

func mustParse(t *testing.T, s string) uses.Uses {
	t.Helper()
	u, err := uses.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
