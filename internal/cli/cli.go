// Package cli is the command line of gh-actions-tree: flags, which repository and
// commit to read, and the GitHub client.
package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/cli/go-gh/v2/pkg/repository"
	"github.com/yagihash/gh-actions-tree/internal/licenses"
	"github.com/yagihash/gh-actions-tree/internal/output"
	"github.com/yagihash/gh-actions-tree/internal/progress"
	"github.com/yagihash/gh-actions-tree/internal/tree"
	"github.com/yagihash/gh-actions-tree/internal/walk"
)

// Env is what Run talks to. Tests replace Transport with a fake API.
type Env struct {
	Stdout, Stderr io.Writer
	Color, ASCII   bool              // paint the tree; draw it with ASCII characters
	Dir            string            // directory whose git repository is "local"
	Remote         string            // OWNER/NAME of that repository on GitHub; empty means ask git (tests set it)
	Version        string            // printed by --version
	Transport      http.RoundTripper // nil means the real network
	Progress       bool              // draw a progress line on Stderr while reading
	Tick           <-chan time.Time  // when to redraw it; nil means every progress.Interval
}

// Exit codes.
const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

// Run runs the command and returns the exit code.
func Run(args []string, env Env) int {
	fs := flag.NewFlagSet("gh actions-tree", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	var (
		asJSON       = fs.Bool("json", false, "print the dependencies as JSON instead of a tree")
		unpinned     = fs.Bool("unpinned", false, "show only the unpinned dependencies and the paths to them")
		repoFlag     = fs.String("repo", "", "read `OWNER/NAME` instead of the current repository")
		refFlag      = fs.String("ref", "", "read this branch, tag or commit instead of the default")
		version      = fs.Bool("version", false, "print the version")
		showLicenses = fs.Bool("licenses", false, "print the licenses of the code in this build")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	switch {
	case *version:
		fmt.Fprintln(env.Stdout, env.Version)
		return exitOK
	case *showLicenses:
		text, err := licenses.Text()
		if err != nil {
			fmt.Fprintln(env.Stderr, err)
			return exitFailure
		}
		fmt.Fprint(env.Stdout, text)
		return exitOK
	case *asJSON && *unpinned:
		fmt.Fprintln(env.Stderr, "--unpinned cannot be used with --json")
		return exitUsage
	case fs.NArg() > 0:
		fmt.Fprintf(env.Stderr, "unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}

	// From here on, whatever is written first erases the progress line.
	var count progress.Counter
	if env.Progress {
		tick := env.Tick
		if tick == nil {
			t := time.NewTicker(progress.Interval)
			defer t.Stop()
			tick = t.C
		}
		sp := progress.Start(env.Stderr, &count, tick, time.Now)
		defer sp.Stop()
		env.Stdout, env.Stderr = sp.Before(env.Stdout), sp.Before(env.Stderr)
	}

	repo, explicitRepo, err := resolveRepo(env, *repoFlag)
	if err != nil {
		fmt.Fprintln(env.Stderr, "cannot tell which repository to read:", output.Clean(err.Error()))
		return exitUsage
	}
	api, err := newClient(env, repo.Host)
	if err != nil {
		fmt.Fprintln(env.Stderr, err)
		return exitFailure
	}
	target, err := resolveTarget(api, env.Dir, repo, explicitRepo, *refFlag)
	if err != nil {
		fmt.Fprintln(env.Stderr, err)
		return exitFailure
	}
	res := walk.New(counted{api, &count}).Walk(target.Repo, target.Ref, target.Commit)
	if res.Err != nil {
		fmt.Fprintln(env.Stderr, res.Err)
		return exitFailure
	}
	if len(res.Problems) > 0 {
		fmt.Fprintf(env.Stderr, "cannot follow %d dependencies:\n", len(res.Problems))
		for _, p := range res.Problems {
			fmt.Fprintln(env.Stderr, "  "+p)
		}
		return exitFailure
	}
	doc := output.Sanitize(res.Document)
	if !*asJSON {
		opts := tree.Options{ASCII: env.ASCII, Color: env.Color}
		if *unpinned {
			doc = tree.Prune(doc)
			opts.Empty = "no unpinned dependencies"
		}
		if err := tree.Render(env.Stdout, doc, opts); err != nil {
			fmt.Fprintln(env.Stderr, err)
			return exitFailure
		}
		return exitOK
	}
	if err := output.Encode(env.Stdout, doc); err != nil {
		fmt.Fprintln(env.Stderr, err)
		return exitFailure
	}
	return exitOK
}

// resolveRepo tells which repository to read. explicit is true when the user named it
// (--repo, or GH_REPO as gh does): then the local HEAD says nothing about it.
func resolveRepo(env Env, flagValue string) (r repository.Repository, explicit bool, err error) {
	switch {
	case flagValue != "":
		r, err = repository.Parse(flagValue)
		return r, true, err
	case os.Getenv("GH_REPO") != "":
		r, err = repository.Parse(os.Getenv("GH_REPO"))
		return r, true, err
	case env.Remote != "":
		r, err = repository.Parse(env.Remote)
		return r, false, err
	}
	r, err = repository.Current()
	return r, false, err
}

// counted counts the requests of the walk.
type counted struct {
	g walk.Getter
	c *progress.Counter
}

func (c counted) Get(path string, out any) error {
	c.c.Add()
	return c.g.Get(path, out)
}
