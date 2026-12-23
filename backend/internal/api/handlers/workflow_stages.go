package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// Stage (workflow label) renames and removals. Stages are linked to tasks,
// agents, ask rules and settings by name only, and a workflow save deletes
// and recreates its labels, so the save has to carry those references itself.
// planStageChanges validates the request; applyStageChanges runs inside the
// save transaction, before the labels are deleted. See ADR 0042.

// Conflict codes returned in the 409 body.
const (
	stageHasTasks       = "stage_has_tasks"
	stageHasReferences  = "stage_has_references"
	stageHasLiveRun     = "stage_has_live_run"
	agentLabelConflictC = "agent_label_conflict"
)

type stageInput struct{ Name, RenamedFrom string }

type stagePlan struct {
	Renames map[string]string // old -> new
	Removed []string          // stored stages that are neither kept nor renamed
}

// stageRefs lists what still points at one stage.
type stageRefs struct {
	Stage         string   `json:"stage"`
	Tasks         int64    `json:"tasks"`
	ArchivedTasks int64    `json:"archived_tasks"`
	SampleTitles  []string `json:"sample_titles"`
	Agents        []string `json:"agents"`
	AskRules      int64    `json:"ask_rules"`
	RuleProposals int64    `json:"rule_proposals"`
	Settings      []string `json:"settings"`
}

func (s stageRefs) hasTasks() bool { return s.Tasks+s.ArchivedTasks > 0 }
func (s stageRefs) hasRefs() bool {
	return len(s.Agents) > 0 || s.AskRules > 0 || s.RuleProposals > 0 || len(s.Settings) > 0
}

// stageConflictError is rendered as a 409 with the structured body.
type stageConflictError struct {
	Code   string
	Msg    string
	Stages []stageRefs
}

func (e *stageConflictError) Error() string { return e.Msg }

type stageReport struct {
	Renames  map[string]string
	Warnings []string
}

// writeStageErr writes a *stageConflictError as a 409 and reports whether it did.
func writeStageErr(w http.ResponseWriter, err error) bool {
	var ce *stageConflictError
	if !errors.As(err, &ce) {
		return false
	}
	stages := ce.Stages
	if stages == nil {
		stages = []stageRefs{}
	}
	JSON(w, http.StatusConflict, map[string]any{"error": ce.Msg, "code": ce.Code, "stages": stages})
	return true
}

// planStageChanges validates renamed_from against the stored labels.
func planStageChanges(stored []gen.WorkflowLabel, in []stageInput) (stagePlan, error) {
	p := stagePlan{Renames: map[string]string{}}
	storedSet := map[string]bool{}
	for _, l := range stored {
		storedSet[l.Name] = true
	}
	payload := map[string]bool{}
	for _, l := range in {
		payload[l.Name] = true
	}
	used := map[string]string{}
	for _, l := range in {
		from := strings.TrimSpace(l.RenamedFrom)
		if from == "" || from == l.Name {
			continue
		}
		if !storedSet[from] {
			return p, fmt.Errorf("label %q: renamed_from %q is not a current stage of this workflow", l.Name, from)
		}
		if payload[from] {
			return p, fmt.Errorf("label %q: renamed_from %q is still a label in this request; swapping or chaining names in one save is not supported, rename in two saves", l.Name, from)
		}
		if other, dup := used[from]; dup {
			return p, fmt.Errorf("renamed_from %q is used by both %q and %q", from, other, l.Name)
		}
		used[from] = l.Name
		p.Renames[from] = l.Name
	}
	for _, l := range stored {
		if payload[l.Name] {
			continue
		}
		if _, renamed := p.Renames[l.Name]; renamed {
			continue
		}
		p.Removed = append(p.Removed, l.Name)
	}
	return p, nil
}

// stageSetting is one repo/schedule/intake setting naming a stage.
type stageSetting struct {
	desc      string
	ambiguous bool // effective workflow could not be determined
	set       func(newName string) error
}

// firstNonEmpty returns the first non-empty value, or "".
func firstNonEmpty(vals ...*string) string {
	for _, v := range vals {
		if v != nil && *v != "" {
			return *v
		}
	}
	return ""
}

// stageSettings finds the settings that name `old` and resolve to wfID.
// Ambiguous ones (no way to tell the workflow) are returned with ambiguous
// set only when no other workflow has the name; otherwise they are skipped.
func stageSettings(ctx context.Context, tq *gen.Queries, wfID, old string) ([]stageSetting, []string, error) {
	var out []stageSetting
	var warnings []string
	defaultID, _ := storage.DefaultWorkflowID(ctx, tq)
	prReviewID := ""
	if wf, err := tq.GetWorkflowByName(ctx, "PR review"); err == nil {
		prReviewID = wf.ID
	}
	otherUses, err := tq.LabelNameUsedByOtherWorkflow(ctx, gen.LabelNameUsedByOtherWorkflowParams{WorkflowID: wfID, Name: old})
	if err != nil {
		return nil, nil, err
	}

	repos, err := tq.ListReposWithStageSetting(ctx, old)
	if err != nil {
		return nil, nil, err
	}
	for _, r := range repos {
		r := r
		if r.IssueSyncGoneLabel == old && firstNonEmpty(r.WorkflowID, &defaultID) == wfID {
			out = append(out, stageSetting{desc: fmt.Sprintf("repo %s: issue_sync_gone_label", r.Name), set: func(n string) error {
				return tq.SetRepoGoneLabel(ctx, gen.SetRepoGoneLabelParams{IssueSyncGoneLabel: n, ID: r.ID})
			}})
		}
		if r.PrReviewTargetLabel == old && firstNonEmpty(r.PrReviewWorkflowID, &prReviewID) == wfID {
			out = append(out, stageSetting{desc: fmt.Sprintf("repo %s: pr_review_target_label", r.Name), set: func(n string) error {
				return tq.SetRepoPRReviewTargetLabel(ctx, gen.SetRepoPRReviewTargetLabelParams{PrReviewTargetLabel: n, ID: r.ID})
			}})
		}
	}

	scheds, err := tq.ListSchedulesWithTargetLabel(ctx, old)
	if err != nil {
		return nil, nil, err
	}
	for _, s := range scheds {
		s := s
		if firstNonEmpty(s.TemplateWorkflowID, s.RepoWorkflowID, &defaultID) == wfID {
			out = append(out, stageSetting{desc: fmt.Sprintf("schedule %s on %s: target_label", s.TemplateName, s.RepoName), set: func(n string) error {
				return tq.SetScheduleTargetLabel(ctx, gen.SetScheduleTargetLabelParams{TargetLabel: n, ID: s.ID})
			}})
		}
	}

	rules, err := tq.ListIntakeRulesWithTargetLabel(ctx, old)
	if err != nil {
		return nil, nil, err
	}
	for _, ir := range rules {
		ir := ir
		eff := firstNonEmpty(ir.ApplyWorkflowID, ir.TemplateWorkflowID, ir.RepoWorkflowID)
		desc := fmt.Sprintf("intake rule %s: apply_target_label", ir.Name)
		set := func(n string) error {
			return tq.SetIntakeRuleTargetLabel(ctx, gen.SetIntakeRuleTargetLabelParams{ApplyTargetLabel: n, ID: ir.ID})
		}
		switch {
		case eff == wfID:
			out = append(out, stageSetting{desc: desc, set: set})
		case eff == "" && otherUses == 0:
			out = append(out, stageSetting{desc: desc, set: set, ambiguous: true})
		case eff == "":
			warnings = append(warnings, desc+" may name the renamed stage but its workflow is ambiguous; left unchanged")
		}
	}

	eps, err := tq.ListIntakeEndpointsWithTargetLabel(ctx, old)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range eps {
		e := e
		if firstNonEmpty(e.WorkflowID, e.RepoWorkflowID, &defaultID) == wfID {
			out = append(out, stageSetting{desc: fmt.Sprintf("intake endpoint %s: target_label", e.Name), set: func(n string) error {
				return tq.SetIntakeEndpointTargetLabel(ctx, gen.SetIntakeEndpointTargetLabelParams{TargetLabel: n, ID: e.ID})
			}})
		}
	}

	targeting, err := tq.ListWorkflowsTargetingLabel(ctx, gen.ListWorkflowsTargetingLabelParams{DesignTargetWorkflowID: &wfID, DesignTargetLabel: &old})
	if err != nil {
		return nil, nil, err
	}
	for _, t := range targeting {
		out = append(out, stageSetting{desc: fmt.Sprintf("design workflow %s: design_target_label", t.Name), set: func(n string) error {
			return tq.RenameDesignTargetLabel(ctx, gen.RenameDesignTargetLabelParams{
				DesignTargetLabel: &n, DesignTargetWorkflowID: &wfID, DesignTargetLabel_2: &old,
			})
		}})
	}
	return out, warnings, nil
}

func splitLabelList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func containsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// swapLabel returns list with old replaced by new (or new added after old
// when keepOld). Returns false when old is not in the list.
func swapLabel(list []string, old, nw string, keepOld bool) ([]string, bool) {
	if !containsStr(list, old) {
		return list, false
	}
	out := make([]string, 0, len(list)+1)
	for _, x := range list {
		if x == old {
			if keepOld {
				out = append(out, x)
			}
			if !containsStr(list, nw) && !containsStr(out, nw) {
				out = append(out, nw)
			}
			continue
		}
		out = append(out, x)
	}
	return out, true
}

// agentsOnStage lists agents whose labels include name.
func agentsOnStage(all []gen.AgentConfig, name string) []gen.AgentConfig {
	var out []gen.AgentConfig
	for _, a := range all {
		var ls []string
		if json.Unmarshal([]byte(a.Labels), &ls) == nil && containsStr(ls, name) {
			out = append(out, a)
		}
	}
	return out
}

// agentLabelConflictQ returns the name of any enabled agent (excluding
// excludeID) that shares a label with labelsJSON. Shared by the agents
// handler and the stage rename.
func agentLabelConflictQ(ctx context.Context, q *gen.Queries, labelsJSON, excludeID string) (string, error) {
	var newLabels []string
	if err := json.Unmarshal([]byte(labelsJSON), &newLabels); err != nil || len(newLabels) == 0 {
		return "", nil
	}
	active, err := q.ListAgentConfigs(ctx)
	if err != nil {
		return "", err
	}
	for _, cfg := range active {
		if cfg.ID == excludeID {
			continue
		}
		var existing []string
		if err := json.Unmarshal([]byte(cfg.Labels), &existing); err != nil {
			continue
		}
		for _, el := range existing {
			if containsStr(newLabels, el) {
				return cfg.Name, nil
			}
		}
	}
	return "", nil
}

// stageReferences gathers what points at one stage of wfID.
func stageReferences(ctx context.Context, tq *gen.Queries, wfID, name string, agents []gen.AgentConfig) (stageRefs, error) {
	ref := stageRefs{Stage: name, SampleTitles: []string{}, Agents: []string{}, Settings: []string{}}
	var err error
	if ref.Tasks, err = tq.CountLiveTasksOnLabel(ctx, gen.CountLiveTasksOnLabelParams{WorkflowID: wfID, Label: name}); err != nil {
		return ref, err
	}
	if ref.ArchivedTasks, err = tq.CountArchivedTasksOnLabel(ctx, gen.CountArchivedTasksOnLabelParams{WorkflowID: wfID, Label: name}); err != nil {
		return ref, err
	}
	if ref.hasTasks() {
		if ref.SampleTitles, err = tq.SampleTaskTitlesOnLabel(ctx, gen.SampleTaskTitlesOnLabelParams{WorkflowID: wfID, Label: name}); err != nil {
			return ref, err
		}
	}
	if ref.AskRules, err = tq.CountAskRulesOnLabel(ctx, gen.CountAskRulesOnLabelParams{WorkflowID: wfID, Label: &name}); err != nil {
		return ref, err
	}
	if ref.RuleProposals, err = tq.CountRuleProposalsOnLabel(ctx, gen.CountRuleProposalsOnLabelParams{WorkflowID: wfID, Label: name}); err != nil {
		return ref, err
	}
	// Agent labels are shared names: only a reference when no other workflow
	// still has this stage name.
	other, err := tq.LabelNameUsedByOtherWorkflow(ctx, gen.LabelNameUsedByOtherWorkflowParams{WorkflowID: wfID, Name: name})
	if err != nil {
		return ref, err
	}
	if other == 0 {
		for _, a := range agentsOnStage(agents, name) {
			ref.Agents = append(ref.Agents, a.Name)
		}
	}
	settings, _, err := stageSettings(ctx, tq, wfID, name)
	if err != nil {
		return ref, err
	}
	for _, s := range settings {
		ref.Settings = append(ref.Settings, s.desc)
	}
	return ref, nil
}

func plural(n int64, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// applyStageChanges checks and applies a stage plan inside the save
// transaction. It must run before the workflow's labels are deleted.
// Refusals return a *stageConflictError and change nothing (the caller's
// transaction is rolled back).
func applyStageChanges(ctx context.Context, tq *gen.Queries, wfID string, p stagePlan, confirmRemove bool) (*stageReport, error) {
	rep := &stageReport{Renames: p.Renames}
	if len(p.Renames) == 0 && len(p.Removed) == 0 {
		return rep, nil
	}
	renamedOld := make([]string, 0, len(p.Renames))
	for old := range p.Renames {
		renamedOld = append(renamedOld, old)
	}
	sort.Strings(renamedOld)

	// (a) a live run blocks both renames and removals.
	for _, st := range append(append([]string{}, renamedOld...), p.Removed...) {
		title, err := tq.GetLiveRunTaskTitleOnLabel(ctx, gen.GetLiveRunTaskTitleOnLabelParams{WorkflowID: wfID, Label: st})
		if err == nil {
			return nil, &stageConflictError{Code: stageHasLiveRun, Msg: fmt.Sprintf("stage %q has a running agent on task %q; wait for it to finish or cancel it", st, title)}
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}

	agents, err := tq.ListAllAgentConfigs(ctx)
	if err != nil {
		return nil, err
	}

	// (b)/(c) removed stages.
	var withTasks, withRefs []stageRefs
	for _, st := range p.Removed {
		ref, err := stageReferences(ctx, tq, wfID, st, agents)
		if err != nil {
			return nil, err
		}
		if ref.hasTasks() {
			withTasks = append(withTasks, ref)
		} else if ref.hasRefs() {
			withRefs = append(withRefs, ref)
		}
	}
	if len(withTasks) > 0 {
		var parts []string
		for _, r := range withTasks {
			n := r.Tasks + r.ArchivedTasks
			titles := make([]string, len(r.SampleTitles))
			for i, t := range r.SampleTitles {
				titles[i] = fmt.Sprintf("%q", t)
			}
			s := fmt.Sprintf("stage %q still holds %s", r.Stage, plural(n, "task", "tasks"))
			if r.ArchivedTasks > 0 {
				s += fmt.Sprintf(" (%d archived)", r.ArchivedTasks)
			}
			s += fmt.Sprintf(" (e.g. %s)", strings.Join(titles, ", "))
			parts = append(parts, s)
		}
		return nil, &stageConflictError{
			Code:   stageHasTasks,
			Msg:    strings.Join(parts, "; ") + "; move them first or set renamed_from on the label that replaces it",
			Stages: append(withTasks, withRefs...),
		}
	}
	if len(withRefs) > 0 && !confirmRemove {
		var parts []string
		for _, r := range withRefs {
			var what []string
			if len(r.Agents) > 0 {
				what = append(what, "agents "+strings.Join(r.Agents, ", "))
			}
			if r.AskRules > 0 {
				what = append(what, plural(r.AskRules, "ask rule", "ask rules"))
			}
			if r.RuleProposals > 0 {
				what = append(what, plural(r.RuleProposals, "rule proposal", "rule proposals"))
			}
			what = append(what, r.Settings...)
			parts = append(parts, fmt.Sprintf("stage %q is still used by %s", r.Stage, strings.Join(what, "; ")))
		}
		return nil, &stageConflictError{
			Code:   stageHasReferences,
			Msg:    strings.Join(parts, "; ") + "; confirm the removal to leave them inert, or set renamed_from to carry them to a new stage",
			Stages: withRefs,
		}
	}
	// Confirmed removals leave references untouched (inert; they work again
	// if a stage with that name comes back). See ADR 0042.

	// (d) renames.
	for _, old := range renamedOld {
		nw := p.Renames[old]
		if err := renameStage(ctx, tq, wfID, old, nw, rep); err != nil {
			return nil, err
		}
	}
	return rep, nil
}

func renameStage(ctx context.Context, tq *gen.Queries, wfID, old, nw string, rep *stageReport) error {
	// Agents and inject_labels first: these can refuse.
	otherUses, err := tq.LabelNameUsedByOtherWorkflow(ctx, gen.LabelNameUsedByOtherWorkflowParams{WorkflowID: wfID, Name: old})
	if err != nil {
		return err
	}
	keepOld := otherUses > 0
	agents, err := tq.ListAllAgentConfigs(ctx)
	if err != nil {
		return err
	}
	holders := agentsOnStage(agents, nw)
	for _, a := range agentsOnStage(agents, old) {
		var ls []string
		_ = json.Unmarshal([]byte(a.Labels), &ls)
		upd, _ := swapLabel(ls, old, nw, keepOld)
		if a.Enabled != 0 {
			for _, h := range holders {
				if h.ID != a.ID && h.Enabled != 0 {
					return &stageConflictError{Code: agentLabelConflictC, Msg: fmt.Sprintf(
						"cannot rename stage %q to %q: agent %q is enabled and would share the label with enabled agent %q (only one enabled agent may own a label)", old, nw, a.Name, h.Name)}
				}
			}
		}
		b, _ := json.Marshal(upd)
		if err := tq.SetAgentConfigLabels(ctx, gen.SetAgentConfigLabelsParams{Labels: string(b), ID: a.ID}); err != nil {
			return err
		}
	}
	if g, err := tq.GetRepoMapGlobal(ctx); err == nil {
		if upd, ok := swapLabel(splitLabelList(g.InjectLabels), old, nw, keepOld); ok {
			if _, err := tq.UpdateRepoMapGlobal(ctx, gen.UpdateRepoMapGlobalParams{InjectLabels: strings.Join(upd, ","), ExcludedAgentIds: g.ExcludedAgentIds}); err != nil {
				return err
			}
		}
	}

	if err := tq.RenameTaskLabelInWorkflow(ctx, gen.RenameTaskLabelInWorkflowParams{Label: nw, WorkflowID: wfID, Label_2: old}); err != nil {
		return err
	}
	if err := tq.RenameAskRuleLabel(ctx, gen.RenameAskRuleLabelParams{Label: &nw, WorkflowID: wfID, Label_2: &old}); err != nil {
		return err
	}
	// The new name is fresh (it is not a stored stage), so the proposals
	// UNIQUE(workflow_id, label, rule_key) index cannot collide; guard anyway.
	if n, err := tq.CountRuleProposalsOnLabel(ctx, gen.CountRuleProposalsOnLabelParams{WorkflowID: wfID, Label: nw}); err != nil {
		return err
	} else if n == 0 {
		if err := tq.RenameRuleProposalLabel(ctx, gen.RenameRuleProposalLabelParams{Label: nw, WorkflowID: wfID, Label_2: old}); err != nil {
			return err
		}
	}

	settings, warns, err := stageSettings(ctx, tq, wfID, old)
	if err != nil {
		return err
	}
	rep.Warnings = append(rep.Warnings, warns...)
	for _, s := range settings {
		if err := s.set(nw); err != nil {
			return err
		}
	}
	for _, w := range warns {
		slog.Warn("stage rename", "workflow_id", wfID, "stage", old, "warning", w)
	}
	return nil
}

// renameStoredLabels returns old with renamed stages carrying their new name,
// so recordAutonomyChanges does not log a rename as a policy change.
func renameStoredLabels(old []gen.WorkflowLabel, renames map[string]string) []gen.WorkflowLabel {
	if len(renames) == 0 {
		return old
	}
	out := make([]gen.WorkflowLabel, len(old))
	copy(out, old)
	for i := range out {
		if nw, ok := renames[out[i].Name]; ok {
			out[i].Name = nw
		}
	}
	return out
}
