package design

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ErrInvalidApproval wraps every PlanApproval validation failure so callers
// can map it to a 400.
var ErrInvalidApproval = errors.New("invalid design approval")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidApproval, fmt.Sprintf(format, a...))
}

// ApproveTaskInput is one entry of the approve request's tasks array.
// Hand-added tasks (spec 5.4) are not supported: every ordinal must exist in
// the revision. The review panel task can extend this later.
type ApproveTaskInput struct {
	Ordinal        int64
	Include        *bool // nil = true
	Title          *string
	Description    *string
	RepoID         *string
	RelatedRepoIDs *[]string
	DependsOn      *[]int64 // nil = keep proposed edges; non-nil replaces them
}

// Proposed is a stored proposed task of the revision being approved.
type Proposed struct {
	Ordinal        int64
	Title          string
	Description    string
	Type           string
	RepoID         *string
	RelatedRepoIDs []string
	DependsOn      []int64
	FileScope      []string
}

// PlannedTask is a task to create on approval.
type PlannedTask struct {
	Ordinal        int64
	Title          string
	Description    string
	Type           string
	RepoID         string
	RelatedRepoIDs []string
	FileScope      []string
	DependsOn      []int64
}

// PlanApproval applies the request overrides to the proposed tasks and
// validates the result. The output is in ordinal order.
func PlanApproval(proposed []Proposed, in []ApproveTaskInput, designRepoID string) ([]PlannedTask, error) {
	byOrd := map[int64]Proposed{}
	for _, p := range proposed {
		byOrd[p.Ordinal] = p
	}
	over := map[int64]ApproveTaskInput{}
	for _, o := range in {
		if _, ok := byOrd[o.Ordinal]; !ok {
			return nil, invalid("task T%d is not in this revision", o.Ordinal)
		}
		if _, dup := over[o.Ordinal]; dup {
			return nil, invalid("duplicate entry for task T%d", o.Ordinal)
		}
		over[o.Ordinal] = o
	}
	ords := make([]int64, 0, len(proposed))
	for _, p := range proposed {
		ords = append(ords, p.Ordinal)
	}
	sort.Slice(ords, func(i, j int) bool { return ords[i] < ords[j] })

	kept := map[int64]bool{}
	for _, ord := range ords {
		o := over[ord]
		kept[ord] = o.Include == nil || *o.Include
	}
	var out []PlannedTask
	for _, ord := range ords {
		if !kept[ord] {
			continue
		}
		t, err := planOne(byOrd[ord], over[ord], designRepoID, byOrd, kept)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	if err := checkCycles(out); err != nil {
		return nil, err
	}
	return out, nil
}

func planOne(p Proposed, o ApproveTaskInput, designRepoID string, byOrd map[int64]Proposed, kept map[int64]bool) (PlannedTask, error) {
	t := PlannedTask{Ordinal: p.Ordinal, Title: p.Title, Description: p.Description, Type: p.Type,
		FileScope: p.FileScope}
	if o.Title != nil {
		t.Title = *o.Title
	}
	if o.Description != nil {
		t.Description = *o.Description
	}
	t.Title = strings.TrimSpace(t.Title)
	if t.Title == "" {
		return t, invalid("T%d: title must not be empty", p.Ordinal)
	}
	if len(t.Description) > MaxTaskDescBytes {
		return t, invalid("T%d: description exceeds %d bytes", p.Ordinal, MaxTaskDescBytes)
	}
	switch {
	case o.RepoID != nil && *o.RepoID != "":
		t.RepoID = *o.RepoID
	case p.RepoID != nil && *p.RepoID != "":
		t.RepoID = *p.RepoID
	default:
		t.RepoID = designRepoID
	}
	related := p.RelatedRepoIDs
	if o.RelatedRepoIDs != nil {
		related = *o.RelatedRepoIDs
	} else if o.RepoID != nil && *o.RepoID != "" {
		// Moving the task to one of its also-touches repos swaps the two:
		// the old primary becomes an also-touches repo.
		old := designRepoID
		if p.RepoID != nil && *p.RepoID != "" {
			old = *p.RepoID
		}
		for _, r := range p.RelatedRepoIDs {
			if r == t.RepoID {
				swapped := make([]string, 0, len(p.RelatedRepoIDs))
				for _, x := range p.RelatedRepoIDs {
					if x == t.RepoID {
						x = old
					}
					swapped = append(swapped, x)
				}
				related = swapped
				break
			}
		}
	}
	seen := map[string]bool{}
	t.RelatedRepoIDs = []string{}
	for _, r := range related {
		if r == "" {
			return t, invalid("T%d: related_repo_ids contains an empty entry", p.Ordinal)
		}
		if r == t.RepoID {
			return t, invalid("T%d: related_repo_ids must not contain the primary repo", p.Ordinal)
		}
		if !seen[r] {
			seen[r] = true
			t.RelatedRepoIDs = append(t.RelatedRepoIDs, r)
		}
	}
	deps := p.DependsOn
	if o.DependsOn != nil {
		deps = *o.DependsOn
	}
	dseen := map[int64]bool{}
	t.DependsOn = []int64{}
	for _, d := range deps {
		if d == p.Ordinal {
			return t, invalid("T%d cannot depend on itself", p.Ordinal)
		}
		if _, ok := byOrd[d]; !ok {
			return t, invalid("T%d depends on T%d, which is not in this revision", p.Ordinal, d)
		}
		if !kept[d] {
			return t, invalid("T%d depends on T%d, which is excluded; drop the edge or include T%d", p.Ordinal, d, d)
		}
		if !dseen[d] {
			dseen[d] = true
			t.DependsOn = append(t.DependsOn, d)
		}
	}
	sort.Slice(t.DependsOn, func(i, j int) bool { return t.DependsOn[i] < t.DependsOn[j] })
	return t, nil
}

func checkCycles(tasks []PlannedTask) error {
	deps := map[int64][]int64{}
	for _, t := range tasks {
		deps[t.Ordinal] = t.DependsOn
	}
	state := map[int64]int{} // 1 visiting, 2 done
	var stack []int64
	var visit func(n int64) []int64
	visit = func(n int64) []int64 {
		state[n] = 1
		stack = append(stack, n)
		for _, d := range deps[n] {
			if state[d] == 1 {
				for i, s := range stack {
					if s == d {
						return append(append([]int64{}, stack[i:]...), d)
					}
				}
			}
			if state[d] == 0 {
				if c := visit(d); c != nil {
					return c
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[n] = 2
		return nil
	}
	for _, t := range tasks {
		if state[t.Ordinal] == 0 {
			if c := visit(t.Ordinal); c != nil {
				parts := make([]string, len(c))
				for i, n := range c {
					parts[i] = fmt.Sprintf("T%d", n)
				}
				return invalid("dependency cycle: %s", strings.Join(parts, " -> "))
			}
		}
	}
	return nil
}
