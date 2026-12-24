package workflow

import (
	"strings"

	"github.com/yagihash/gh-actions-tree/internal/dockerref"
	"github.com/yagihash/gh-actions-tree/internal/output"
)

// The values of runs.using that have dependencies to follow.
const (
	UsingComposite = "composite"
	UsingDocker    = "docker"
)

// Action is a parsed action.yml.
type Action struct {
	// Using is runs.using, for example composite, docker, node20. The runner reads it
	// without regard to case, so composite and docker are always spelled as UsingComposite
	// and UsingDocker here.
	Using string
	Steps []Step // the steps of a composite action that have a uses
	Image *Image // runs.image of a docker action; nil when it is not a docker:// reference (a Dockerfile)
}

// ParseAction parses an action.yml (or action.yaml).
func ParseAction(data []byte) (*Action, error) {
	r, err := root(data)
	if err != nil {
		return nil, err
	}
	runs := get(r, "runs")
	if runs == nil {
		return nil, structure(r, "an action needs a runs mapping")
	}
	using := get(runs, "using")
	if using == nil {
		return nil, structure(runs, "runs.using is missing")
	}
	sc, err := scalar(using, "runs.using")
	if err != nil {
		return nil, err
	}
	a := &Action{Using: foldUsing(output.Line(sc.Value))}
	switch a.Using {
	case UsingComposite:
		a.Steps, err = newParser().stepList(get(runs, "steps"))
		if err != nil {
			return nil, err
		}
	case UsingDocker:
		v := get(runs, "image")
		if v == nil {
			return nil, structure(runs, "runs.image is missing")
		}
		sc, err := scalar(v, "runs.image")
		if err != nil {
			return nil, err
		}
		if ref, ok := cutSchemeFold(sc.Value); ok {
			a.Image = newImage(sc, ref)
		}
	}
	return a, nil
}

// foldUsing spells composite and docker the one way the rest of the program compares
// with, whatever their case. The runner compares runs.using without regard to case, so
// "Composite" is a composite action; reading it as any other kind would hide what its
// steps use.
func foldUsing(s string) string {
	for _, known := range []string{UsingComposite, UsingDocker} {
		if strings.EqualFold(s, known) {
			return known
		}
	}
	return s
}

// cutSchemeFold cuts the docker:// prefix off s, in any case: unlike in a step's uses,
// the runner takes Docker:// as well in runs.image.
func cutSchemeFold(s string) (string, bool) {
	n := len(dockerref.Scheme)
	if len(s) < n || !strings.EqualFold(s[:n], dockerref.Scheme) {
		return "", false
	}
	return s[n:], true
}
