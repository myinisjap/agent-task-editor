package runtimeci

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// RunStep is one `run:` step of a workflow job.
type RunStep struct {
	Workflow string `json:"workflow"`
	Job      string `json:"job"`
	Name     string `json:"name,omitempty"`
	Run      string `json:"run"`
}

// ParseRunSteps extracts the shell `run:` steps of one workflow file, jobs in
// document order.
func ParseRunSteps(name string, data []byte) ([]RunStep, error) {
	var doc workflowDoc
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	var out []RunStep
	if doc.Jobs.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(doc.Jobs.Content); i += 2 {
		id := doc.Jobs.Content[i].Value
		var j job
		if err := doc.Jobs.Content[i+1].Decode(&j); err != nil {
			continue
		}
		label := id
		if j.Name != "" {
			label = j.Name
		}
		for _, s := range j.Steps {
			if strings.TrimSpace(s.Run) == "" {
				continue
			}
			out = append(out, RunStep{Workflow: name, Job: label, Name: s.Name, Run: s.Run})
		}
	}
	return out, nil
}

// ReadRunStepsFromDir reads .github/workflows/*.yml|yaml from the working
// tree of dir (sorted by file name) and returns their run steps. Unreadable,
// oversized or malformed files are skipped. Read-only.
func ReadRunStepsFromDir(dir string) []RunStep {
	wf := filepath.Join(dir, ".github", "workflows")
	entries, err := os.ReadDir(wf)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || (!strings.HasSuffix(n, ".yml") && !strings.HasSuffix(n, ".yaml")) {
			continue
		}
		names = append(names, n)
	}
	sort.Strings(names)
	if len(names) > maxWorkflowFiles {
		names = names[:maxWorkflowFiles]
	}
	var out []RunStep
	for _, n := range names {
		p := filepath.Join(wf, n)
		st, err := os.Stat(p)
		if err != nil || !st.Mode().IsRegular() || st.Size() > maxFileBytes {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		steps, err := ParseRunSteps(n, data)
		if err != nil {
			continue
		}
		out = append(out, steps...)
	}
	return out
}
