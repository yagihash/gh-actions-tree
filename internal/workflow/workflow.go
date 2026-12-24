package workflow

import (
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
	Steps     []Step    // the steps that have a uses, in file order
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
	p := newParser()
	w := &Workflow{}
	for _, e := range entries(jobs) {
		j, err := p.job(output.Line(e.key.Value), e.value)
		if err != nil {
			return nil, err
		}
		w.Jobs = append(w.Jobs, j)
	}
	return w, nil
}
