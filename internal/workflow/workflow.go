package workflow

import (
	"fmt"
	"sort"

	"github.com/yagihash/gh-actions-tree/internal/output"
	"gopkg.in/yaml.v3"
)

// Workflow is a parsed workflow file.
type Workflow struct {
	Jobs []Job // in file order
}

// Job is a job. A job with Uses calls a reusable workflow and has no steps.
type Job struct {
	ID        string
	Uses      *Use
	Container *Image
	Services  []Service // sorted by id
	Steps     []Step
}

// Service is a services.<id> entry.
type Service struct {
	ID    string
	Image *Image
}

// ParseWorkflow parses a workflow file (or a reusable workflow, which has the same shape).
func ParseWorkflow(data []byte) (*Workflow, error) {
	r, err := root(data)
	if err != nil {
		return nil, err
	}
	jobs := get(r, "jobs")
	if jobs == nil || jobs.Kind != yaml.MappingNode {
		return nil, structure(r, "a workflow needs a jobs mapping")
	}
	w := &Workflow{}
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		j, err := parseJob(output.Clean(jobs.Content[i].Value), deref(jobs.Content[i+1]))
		if err != nil {
			return nil, err
		}
		w.Jobs = append(w.Jobs, *j)
	}
	return w, nil
}

func parseJob(id string, n *yaml.Node) (*Job, error) {
	if n.Kind != yaml.MappingNode {
		return nil, structure(n, "job %q must be a mapping", id)
	}
	j := &Job{ID: id}
	if v := get(n, "uses"); v != nil {
		sc, err := scalar(v, "uses")
		if err != nil {
			return nil, err
		}
		j.Uses = newUse(sc)
	}
	if v := get(n, "container"); v != nil {
		img, err := imageOf(v, "container")
		if err != nil {
			return nil, err
		}
		j.Container = img
	}
	if v := get(n, "services"); v != nil {
		if v.Kind != yaml.MappingNode {
			return nil, structure(v, "services must be a mapping")
		}
		for i := 0; i+1 < len(v.Content); i += 2 {
			id := output.Clean(v.Content[i].Value)
			img, err := imageOf(deref(v.Content[i+1]), fmt.Sprintf("service %q", id))
			if err != nil {
				return nil, err
			}
			j.Services = append(j.Services, Service{ID: id, Image: img})
		}
		sort.SliceStable(j.Services, func(a, b int) bool { return j.Services[a].ID < j.Services[b].ID })
	}
	s, err := steps(get(n, "steps"))
	if err != nil {
		return nil, err
	}
	j.Steps = s
	return j, nil
}

// imageOf reads the short form (a string) or the long form (a mapping with image).
// A long form without image gives nil.
func imageOf(n *yaml.Node, what string) (*Image, error) {
	if n.Kind == yaml.MappingNode {
		v := get(n, "image")
		if v == nil {
			return nil, nil
		}
		n = v
	}
	sc, err := scalar(n, what+" image")
	if err != nil {
		return nil, err
	}
	return newImage(sc, false), nil
}
