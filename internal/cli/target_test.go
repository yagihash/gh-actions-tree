package cli

import (
	"testing"

	"github.com/cli/go-gh/v2/pkg/repository"
	"github.com/yagihash/gh-actions-tree/internal/fakeapi"
)

func TestResolveTarget(t *testing.T) {
	const c1 = "2000000000000000000000000000000000000001"
	cases, err := fakeapi.LoadCases(testdata)
	if err != nil {
		t.Fatal(err)
	}
	var base fakeapi.Case
	for _, c := range cases {
		if c.Name == "cli-head-branch" {
			base = c
		}
	}
	client, err := newClient(Env{Transport: fakeapi.New(base.Layers(testdata)...)}, "github.com")
	if err != nil {
		t.Fatal(err)
	}
	repo := repository.Repository{Host: "github.com", Owner: "example", Name: "app"}
	tests := []struct {
		name     string
		head     *fakeapi.Head
		explicit bool
		ref      string
		want     Target
	}{
		{"local branch", &fakeapi.Head{Commit: c1, Branch: "main"}, false, "", Target{"example/app", "main", c1}},
		{"local detached", &fakeapi.Head{Commit: c1}, false, "", Target{"example/app", c1, c1}},
		{"default branch", nil, true, "", Target{"example/app", "main", c1}},
		{"explicit ref", nil, true, "main", Target{"example/app", "main", c1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.head != nil {
				dir = gitRepo(t, tt.head)
			}
			got, err := resolveTarget(client, dir, repo, tt.explicit, tt.ref)
			if err != nil || got != tt.want {
				t.Errorf("got %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
	if _, err := resolveTarget(client, t.TempDir(), repo, true, "nope"); err == nil {
		t.Error("a missing ref must be an error")
	}
}
