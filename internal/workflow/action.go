package workflow

import (
	"strings"

	"github.com/yagihash/gh-actions-tree/internal/output"
)

// Action is a parsed action.yml.
type Action struct {
	Using string // runs.using, for example composite, docker, node20
	Steps []Step // composite steps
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
	a := &Action{Using: output.Clean(sc.Value)}
	switch {
	case a.Using == "composite":
		a.Steps, err = steps(get(runs, "steps"))
		if err != nil {
			return nil, err
		}
	case a.Using == "docker":
		v := get(runs, "image")
		if v == nil {
			return nil, structure(runs, "runs.image is missing")
		}
		sc, err := scalar(v, "runs.image")
		if err != nil {
			return nil, err
		}
		if strings.HasPrefix(sc.Value, "docker://") {
			a.Image = newImage(sc, true)
		}
	}
	return a, nil
}
