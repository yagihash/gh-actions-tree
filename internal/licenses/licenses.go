// Package licenses holds the license texts of this program and of the code linked into it.
//
// The texts are embedded from data/. A development build has only a placeholder there; the release build
// (scripts/build-release-archives.sh) puts the LICENSE and THIRD_PARTY_LICENSES of each target into data/ before it builds, so the
// embedded texts are the ones in that target's archive.
package licenses

import (
	"embed"
	"errors"
	"io/fs"
	"path"
	"strings"
)

//go:embed all:data
var embedded embed.FS

// ErrNotAvailable means this build has no license texts embedded.
var ErrNotAvailable = errors.New("licenses: not available in this build")

// Text returns the licenses embedded in this build.
func Text() (string, error) {
	data, err := fs.Sub(embedded, "data")
	if err != nil {
		return "", err
	}
	return render(data)
}

// render prints the project's LICENSE, then one "==== <name> ====" section for each directory of THIRD_PARTY_LICENSES that holds files
// (the directory name is the module path and version, or "go" for the standard library), in path order.
func render(fsys fs.FS) (string, error) {
	own, err := fs.ReadFile(fsys, "LICENSE")
	if errors.Is(err, fs.ErrNotExist) {
		return "", ErrNotAvailable
	}
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(strings.TrimRight(string(own), "\n") + "\n")

	const root = "THIRD_PARTY_LICENSES"
	err = fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		entries, err := fs.ReadDir(fsys, p)
		if err != nil {
			return err
		}
		first := true
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			text, err := fs.ReadFile(fsys, path.Join(p, e.Name()))
			if err != nil {
				return err
			}
			if first {
				b.WriteString("\n==== " + strings.TrimPrefix(p, root+"/") + " ====\n")
				first = false
			}
			b.WriteString("\n" + strings.TrimRight(string(text), "\n") + "\n")
		}
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return b.String(), nil
}
