package cli

import (
	"runtime"
	"strings"

	"github.com/cli/go-gh/v2/pkg/term"
)

// Detect reports, for the real standard output, whether to paint the tree with
// colors and whether to draw it with ASCII characters. go-gh's term package
// decides on color as gh does (terminal, NO_COLOR, TERM=dumb, CLICOLOR) and
// turns on virtual terminal processing on Windows. Color therefore reads the real
// environment through term.FromEnv(); getenv is used only for the ASCII choice, so
// that tests can fake the locale.
func Detect(getenv func(string) string) (color, ascii bool) {
	return term.FromEnv().IsColorEnabled(), asciiFor(getenv, runtime.GOOS)
}

// asciiFor reports whether the tree must be drawn with ASCII characters: the
// first non-empty of LC_ALL, LC_CTYPE and LANG is set and is not UTF-8.
// Windows always gets Unicode.
func asciiFor(getenv func(string) string, goos string) bool {
	if goos == "windows" {
		return false
	}
	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := strings.ToLower(getenv(name)); v != "" {
			return !strings.Contains(v, "utf-8") && !strings.Contains(v, "utf8")
		}
	}
	return false
}
