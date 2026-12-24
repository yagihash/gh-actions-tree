package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

// What is wrong with the local HEAD is said as it is: no commit yet, or a commit id that
// GitHub cannot have.
func TestLocalHeadThatCannotBeUsed(t *testing.T) {
	client, err := newClient(Env{Transport: fakeapi.New()}, "github.com")
	if err != nil {
		t.Fatal(err)
	}
	repo := repository.Repository{Host: "github.com", Owner: "example", Name: "app"}

	unborn := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "-b", "main", unborn).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	_, err = resolveTarget(client, unborn, repo, false, "")
	if err == nil || !strings.Contains(err.Error(), "cannot read the local HEAD") || !strings.Contains(err.Error(), "with a commit?") {
		t.Errorf("a repository without a commit: %v", err)
	}

	long := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "-b", "main", "--object-format=sha256", long).CombinedOutput(); err != nil {
		t.Skipf("this git cannot make a SHA-256 repository: %v\n%s", err, out)
	}
	id := strings.Repeat("ab", 32)
	if err := os.WriteFile(filepath.Join(long, ".git", "HEAD"), []byte(id+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = resolveTarget(client, long, repo, false, "")
	if err == nil || !strings.Contains(err.Error(), `cannot use the local HEAD "`+id+`": it is not a 40-character commit SHA`) {
		t.Errorf("a SHA-256 repository: %v", err)
	}
}
