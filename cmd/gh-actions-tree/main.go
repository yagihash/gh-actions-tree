// Command gh-actions-tree is a GitHub CLI extension that shows the GitHub Actions
// dependencies of a repository.
package main

import (
	"os"

	"github.com/yagihash/gh-actions-tree/internal/cli"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	wd, _ := os.Getwd()
	color, ascii := cli.Detect(os.Getenv)
	os.Exit(cli.Run(os.Args[1:], cli.Env{
		Color: color, ASCII: ascii, Stdout: os.Stdout, Stderr: os.Stderr, Dir: wd, Version: version,
	}))
}
