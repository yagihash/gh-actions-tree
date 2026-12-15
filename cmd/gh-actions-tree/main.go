// Command gh-actions-tree is a GitHub CLI extension that shows the GitHub Actions
// dependencies of a repository.
package main

import (
	"fmt"
	"os"
	"os/signal"

	"github.com/cli/go-gh/v2/pkg/term"
	"github.com/yagihash/gh-actions-tree/internal/cli"
	"github.com/yagihash/gh-actions-tree/internal/progress"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot read the current directory:", err)
		os.Exit(1)
	}
	color, ascii := cli.Detect(os.Getenv)
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	os.Exit(cli.Run(os.Args[1:], cli.Env{
		Color: color, ASCII: ascii, Stdout: os.Stdout, Stderr: os.Stderr, Dir: wd, Version: version,
		Getenv: os.Getenv, Interrupt: interrupt,
		Progress: progress.On(term.IsTerminal(os.Stderr), os.Getenv("TERM")),
	}))
}
