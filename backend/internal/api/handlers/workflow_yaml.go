package handlers

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/middleware"
	"github.com/myinisjap/agent-task-editor/backend/internal/autonomy"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
	"gopkg.in/yaml.v3"
)

// yamlWorkflow is the portable YAML representation of a workflow.
type yamlWorkflow struct {
	Name        string           `yaml:"name"`
	Description string           `yaml:"description,omitempty"`
	Labels      []yamlLabel      `yaml:"labels"`
	Transitions []yamlTransition `yaml:"transitions"`

	// Design workflow settings (kind: design). DesignTargetWorkflow is the
	// target workflow's name (an id is accepted on import as a fallback).
	Kind                 string  `yaml:"kind,omitempty"`
	DesignTargetWorkflow *string `yaml:"design_target_workflow,omitempty"`
	DesignTargetLabel    *string `yaml:"design_target_label,omitempty"`
	DesignSavePath       string  `yaml:"design_save_path,omitempty"`
}

type yamlLabel struct {
	Name         string `yaml:"name"`
	DisplayName  string `yaml:"display_name,omitempty"`
	Color        string `yaml:"color"`
	SortOrder    int    `yaml:"sort_order"`
	AgentIgnore  bool   `yaml:"agent_ignore,omitempty"`
	IsTerminal   bool   `yaml:"is_terminal,omitempty"`
	CreatePR     bool   `yaml:"create_pr,omitempty"`
	WipLimit     *int   `yaml:"wip_limit,omitempty"`
	WipLimitHard bool   `yaml:"wip_limit_hard,omitempty"`
	// VerifyMode is inherit (omitted) | custom | disabled; see resolveLabelVerify.
	VerifyMode    string `yaml:"verify_mode,omitempty"`
	VerifyCommand string `yaml:"verify_command,omitempty"`
	// PRFeedbackLabel is where ghsync sends a task on PR feedback (empty = failure path).
	PRFeedbackLabel string `yaml:"pr_feedback_label,omitempty"`
	// Autonomy is the optional per-gate autonomy policy (absent = ask).
	Autonomy *yamlAutonomy `yaml:"autonomy,omitempty"`
	// DesignGate marks the design workflow's approval gate (kind: design only).
	DesignGate *bool `yaml:"design_gate,omitempty"`
	// RenamedFrom marks this label as the renamed successor of the stored stage
	// of that name, so tasks, agents, rules and settings move with it. Input
	// only: export never writes it. See ADR 0042.
	RenamedFrom string `yaml:"renamed_from,omitempty"`
}

type yamlTransition struct {
	From        string  `yaml:"from"`
	To          string  `yaml:"to"`
	TriggerType string  `yaml:"trigger"`
	AgentConfig *string `yaml:"agent_config,omitempty"`
	Path        *string `yaml:"path,omitempty"`
}

// validate checks workflow-level invariants beyond per-field parsing.
func (wf yamlWorkflow) validate() error {
	// At most one label may auto-open a PR — otherwise a task moving through
	// several such labels would try to open a PR more than once.
	createPR := 0
	for _, l := range wf.Labels {
		if l.CreatePR {
			createPR++
		}
	}
	if createPR > 1 {
		return fmt.Errorf("at most one label may set create_pr; found %d", createPR)
	}
	for _, l := range wf.Labels {
		if l.WipLimit != nil && *l.WipLimit <= 0 {
			return fmt.Errorf("label %q: wip_limit must be a positive integer if set", l.Name)
		}
	}
	var pl []prFeedbackLabel
	for _, l := range wf.Labels {
		pl = append(pl, prFeedbackLabel{l.Name, l.PRFeedbackLabel, l.AgentIgnore, l.IsTerminal})
	}
	var pt []prFeedbackTransition
	for _, t := range wf.Transitions {
		pt = append(pt, prFeedbackTransition{t.From, t.To, t.TriggerType})
	}
	if _, err := validateLabelPRFeedback(pl, pt); err != nil {
		return err
	}
	gates := wf.gateSet()
	for _, l := range wf.Labels {
		if _, err := validateLabelDisplayName(l.Name, l.DisplayName); err != nil {
			return err
		}
		if err := validateLabelColor(l.Name, l.Color); err != nil {
			return err
		}
		if _, _, err := resolveLabelVerify(l.Name, l.VerifyMode, l.VerifyCommand); err != nil {
			return err
		}
		if _, err := resolveYAMLAutonomy(l, gates[l.Name]); err != nil {
			return err
		}
	}
	return nil
}

// ExportWorkflowYAML exports a workflow as YAML.
func (h *WorkflowsHandler) ExportWorkflowYAML(w http.ResponseWriter, r *http.Request) {
	wf, err := h.q.GetWorkflow(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		Err(w, http.StatusNotFound, "workflow not found")
		return
	}
	labels, err := h.q.ListWorkflowLabels(r.Context(), wf.ID)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	transitions, err := h.q.ListWorkflowTransitions(r.Context(), wf.ID)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}

	out := yamlWorkflow{Name: wf.Name, Description: wf.Description}
	if wf.Kind == workflow.KindDesign {
		out.Kind = wf.Kind
		if wf.DesignTargetWorkflowID != nil {
			if tw, err := h.q.GetWorkflow(r.Context(), *wf.DesignTargetWorkflowID); err == nil {
				name := tw.Name
				out.DesignTargetWorkflow = &name
				out.DesignTargetLabel = wf.DesignTargetLabel
			}
		}
		if wf.DesignSavePath != workflow.DefaultDesignSavePath {
			out.DesignSavePath = wf.DesignSavePath
		}
	}
	for _, l := range labels {
		var wipLimit *int
		if l.WipLimit != nil {
			v := int(*l.WipLimit)
			wipLimit = &v
		}
		yl := yamlLabel{
			Name:            l.Name,
			DisplayName:     l.DisplayName,
			Color:           l.Color,
			SortOrder:       int(l.SortOrder),
			AgentIgnore:     l.AgentIgnore != 0,
			IsTerminal:      l.IsTerminal != 0,
			CreatePR:        l.CreatePr != 0,
			WipLimit:        wipLimit,
			WipLimitHard:    l.WipLimitHard != 0,
			PRFeedbackLabel: l.PrFeedbackLabel,
		}
		if l.DesignGate != 0 {
			t := true
			yl.DesignGate = &t
		}
		if l.VerifyMode != "" && l.VerifyMode != verifyModeInherit {
			yl.VerifyMode, yl.VerifyCommand = l.VerifyMode, l.VerifyCommand
		}
		if a := autonomyJSON(l); a != nil {
			yl.Autonomy = &yamlAutonomy{Mode: a.Mode, AskOn: a.AskOn, Hold: autonomy.FormatHold(int(a.HoldSeconds)), MaxCostUSD: a.MaxCostUSD}
		}
		out.Labels = append(out.Labels, yl)
	}
	for _, t := range transitions {
		out.Transitions = append(out.Transitions, yamlTransition{
			From:        t.FromLabel,
			To:          t.ToLabel,
			TriggerType: t.TriggerType,
			AgentConfig: t.AgentConfigID,
			Path:        t.Path,
		})
	}

	data, err := yaml.Marshal(out)
	if err != nil {
		Err(w, http.StatusInternalServerError, "yaml marshal error")
		return
	}
	setETag(w, wf.Revision)
	w.Header().Set("Content-Type", "application/yaml")
	w.Header().Set("Content-Disposition", `attachment; filename="workflow.yaml"`)
	_, _ = w.Write(data)
}

// noLabelsMsg is the refusal for a document or body without labels. An update
// replaces the whole workflow, so a missing or empty labels list would delete
// every stage; the caller has to send the full document.
const noLabelsMsg = "workflow must have at least one label; send the whole document (start from GET /workflows/{id}/export.yaml or get_workflow)"

// UpdateWorkflowYAML replaces a workflow's labels and transitions from a YAML body.
func (h *WorkflowsHandler) UpdateWorkflowYAML(w http.ResponseWriter, r *http.Request) {
	var node yaml.Node
	if err := yaml.NewDecoder(r.Body).Decode(&node); err != nil {
		Err(w, http.StatusBadRequest, "invalid yaml: "+err.Error())
		return
	}
	var in yamlWorkflow
	if err := node.Decode(&in); err != nil {
		Err(w, http.StatusBadRequest, "invalid yaml: "+err.Error())
		return
	}
	if in.Name == "" {
		Err(w, http.StatusBadRequest, "name is required")
		return
	}
	if len(in.Labels) == 0 {
		Err(w, http.StatusBadRequest, noLabelsMsg)
		return
	}

	ctx := r.Context()
	wfID := chi.URLParam(r, "id")
	ifRev, hasIfRev, ok := parseIfMatchRevision(w, r)
	if !ok {
		return
	}

	current, err := h.q.GetWorkflow(ctx, wfID)
	if err != nil {
		Err(w, http.StatusNotFound, "workflow not found")
		return
	}
	storedLabels, err := h.q.ListWorkflowLabels(ctx, wfID)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	in, err = mergeStoredDesign(in, presentKeys(&node), current, storedLabels)
	if err != nil {
		Err(w, http.StatusBadRequest, err.Error())
		return
	}
	stageIn := make([]stageInput, len(in.Labels))
	for i, l := range in.Labels {
		stageIn[i] = stageInput{l.Name, l.RenamedFrom}
	}
	plan, err := planStageChanges(storedLabels, stageIn)
	if err != nil {
		Err(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := in.validate(); err != nil {
		Err(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.checkAgentConfigs(ctx, in.Transitions); err != nil {
		Err(w, http.StatusBadRequest, err.Error())
		return
	}

	// Enforce name uniqueness — allow keeping the same name for the same workflow
	if existing, err := h.q.GetWorkflowByName(ctx, in.Name); err == nil && existing.ID != wfID {
		Err(w, http.StatusBadRequest, "a workflow with that name already exists")
		return
	}

	kind := in.Kind
	if kind == "" {
		kind = workflow.KindBuild
	}
	savePath := in.DesignSavePath
	if savePath == "" {
		savePath = workflow.DefaultDesignSavePath
	}
	dLabels, dTrans, err := in.designRows()
	if err != nil {
		Err(w, http.StatusBadRequest, err.Error())
		return
	}
	targetID, err := validateDesignSettings(ctx, h.q, wfID, kind, dLabels, dTrans, in.DesignTargetWorkflow, in.DesignTargetLabel)
	if err == nil {
		err = checkNotTargeted(ctx, h.q, wfID, kind)
	}
	if err != nil {
		Err(w, http.StatusBadRequest, err.Error())
		return
	}

	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = tx.Rollback() }()
	tq := gen.New(tx)
	if !lockCheckWorkflow(ctx, tq, w, wfID, ifRev, hasIfRev) {
		return
	}

	// Inside the tx so a refused or failed save leaves name and description alone.
	if _, err := tq.UpdateWorkflow(ctx, gen.UpdateWorkflowParams{ID: wfID, Name: in.Name, Description: in.Description}); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}

	oldLabels, err := tq.ListWorkflowLabels(ctx, wfID)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}

	if _, err := applyStageChanges(ctx, tq, wfID, plan, r.URL.Query().Get("confirm_remove") == "true"); err != nil {
		if !writeStageErr(w, err) {
			Err(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	if err := tq.DeleteWorkflowLabels(ctx, wfID); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	gates := in.gateSet()
	for _, l := range in.Labels {
		agentIgnore := int64(0)
		if l.AgentIgnore {
			agentIgnore = 1
		}
		isTerminal := int64(0)
		if l.IsTerminal {
			isTerminal = 1
		}
		createPR := int64(0)
		if l.CreatePR {
			createPR = 1
		}
		wipLimitHard := int64(0)
		if l.WipLimitHard {
			wipLimitHard = 1
		}
		var wipLimit *int64
		if l.WipLimit != nil {
			v := int64(*l.WipLimit)
			wipLimit = &v
		}
		verifyMode, verifyCmd, err := resolveLabelVerify(l.Name, l.VerifyMode, l.VerifyCommand)
		if err != nil {
			Err(w, http.StatusBadRequest, err.Error())
			return
		}
		created, err := tq.CreateWorkflowLabel(ctx, gen.CreateWorkflowLabelParams{
			ID:              uuid.NewString(),
			WorkflowID:      wfID,
			Name:            l.Name,
			DisplayName:     strings.TrimSpace(l.DisplayName),
			Color:           l.Color,
			SortOrder:       int64(l.SortOrder),
			AgentIgnore:     agentIgnore,
			IsTerminal:      isTerminal,
			CreatePr:        createPR,
			WipLimit:        wipLimit,
			WipLimitHard:    wipLimitHard,
			VerifyMode:      verifyMode,
			VerifyCommand:   verifyCmd,
			PrFeedbackLabel: strings.TrimSpace(l.PRFeedbackLabel),
		})
		if err != nil {
			Err(w, http.StatusInternalServerError, err.Error())
			return
		}
		cfg, err := resolveYAMLAutonomy(l, gates[l.Name])
		if err != nil {
			Err(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := saveLabelAutonomy(ctx, tq, created.ID, cfg); err != nil {
			Err(w, http.StatusInternalServerError, err.Error())
			return
		}
		if l.DesignGate != nil && *l.DesignGate {
			if err := tq.SetWorkflowLabelDesignGate(ctx, gen.SetWorkflowLabelDesignGateParams{DesignGate: 1, ID: created.ID}); err != nil {
				Err(w, http.StatusInternalServerError, err.Error())
				return
			}
		}
	}

	if err := recordAutonomyChanges(ctx, tq, wfID, renameStoredLabels(oldLabels, plan.Renames), middleware.ActorFromContext(ctx), "workflow YAML update"); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}

	if err := tq.DeleteWorkflowTransitions(ctx, wfID); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, t := range in.Transitions {
		if _, err := tq.CreateWorkflowTransition(ctx, gen.CreateWorkflowTransitionParams{
			ID:            uuid.NewString(),
			WorkflowID:    wfID,
			FromLabel:     t.From,
			ToLabel:       t.To,
			TriggerType:   t.TriggerType,
			Path:          t.Path,
			AgentConfigID: nonEmptyPtr(t.AgentConfig),
		}); err != nil {
			Err(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	wf, err := tq.UpdateWorkflowDesignSettings(ctx, gen.UpdateWorkflowDesignSettingsParams{
		ID: wfID, Kind: kind, DesignTargetWorkflowID: targetID, DesignTargetLabel: in.DesignTargetLabel, DesignSavePath: savePath,
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}

	if err := tx.Commit(); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	recheckPendingAutonomy("")

	resp, err := h.buildResponse(r, wf)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	JSON(w, http.StatusOK, resp)
}

// ImportWorkflowYAML creates a new workflow from an uploaded YAML body.
func (h *WorkflowsHandler) ImportWorkflowYAML(w http.ResponseWriter, r *http.Request) {
	var in yamlWorkflow
	if err := yaml.NewDecoder(r.Body).Decode(&in); err != nil {
		Err(w, http.StatusBadRequest, "invalid yaml: "+err.Error())
		return
	}
	if in.Name == "" {
		Err(w, http.StatusBadRequest, "name is required")
		return
	}
	if len(in.Labels) == 0 {
		Err(w, http.StatusBadRequest, noLabelsMsg)
		return
	}
	for _, l := range in.Labels {
		if l.RenamedFrom != "" {
			Err(w, http.StatusBadRequest, "renamed_from is only valid when updating an existing workflow")
			return
		}
	}
	if err := in.validate(); err != nil {
		Err(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx := r.Context()
	if err := h.checkAgentConfigs(ctx, in.Transitions); err != nil {
		Err(w, http.StatusBadRequest, err.Error())
		return
	}

	// Enforce name uniqueness on import
	if _, err := h.q.GetWorkflowByName(ctx, in.Name); err == nil {
		Err(w, http.StatusBadRequest, "a workflow with that name already exists")
		return
	}

	kind := in.Kind
	if kind == "" {
		kind = workflow.KindBuild
	}
	savePath := in.DesignSavePath
	if savePath == "" {
		savePath = workflow.DefaultDesignSavePath
	}
	dLabels, dTrans, err := in.designRows()
	if err != nil {
		Err(w, http.StatusBadRequest, err.Error())
		return
	}
	wfID := uuid.NewString()
	targetID, err := validateDesignSettings(ctx, h.q, wfID, kind, dLabels, dTrans, in.DesignTargetWorkflow, in.DesignTargetLabel)
	if err != nil {
		Err(w, http.StatusBadRequest, err.Error())
		return
	}
	_, err = h.q.CreateWorkflow(ctx, gen.CreateWorkflowParams{
		ID:          wfID,
		Name:        in.Name,
		Description: in.Description,
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	wf, err := h.q.UpdateWorkflowDesignSettings(ctx, gen.UpdateWorkflowDesignSettingsParams{
		ID: wfID, Kind: kind, DesignTargetWorkflowID: targetID, DesignTargetLabel: in.DesignTargetLabel, DesignSavePath: savePath,
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}

	gates := in.gateSet()
	for _, l := range in.Labels {
		agentIgnore := int64(0)
		if l.AgentIgnore {
			agentIgnore = 1
		}
		isTerminal := int64(0)
		if l.IsTerminal {
			isTerminal = 1
		}
		createPR := int64(0)
		if l.CreatePR {
			createPR = 1
		}
		wipLimitHard := int64(0)
		if l.WipLimitHard {
			wipLimitHard = 1
		}
		var wipLimit *int64
		if l.WipLimit != nil {
			v := int64(*l.WipLimit)
			wipLimit = &v
		}
		verifyMode, verifyCmd, err := resolveLabelVerify(l.Name, l.VerifyMode, l.VerifyCommand)
		if err != nil {
			Err(w, http.StatusBadRequest, err.Error())
			return
		}
		created, err := h.q.CreateWorkflowLabel(ctx, gen.CreateWorkflowLabelParams{
			ID:              uuid.NewString(),
			WorkflowID:      wfID,
			Name:            l.Name,
			DisplayName:     strings.TrimSpace(l.DisplayName),
			Color:           l.Color,
			SortOrder:       int64(l.SortOrder),
			AgentIgnore:     agentIgnore,
			IsTerminal:      isTerminal,
			CreatePr:        createPR,
			WipLimit:        wipLimit,
			WipLimitHard:    wipLimitHard,
			VerifyMode:      verifyMode,
			VerifyCommand:   verifyCmd,
			PrFeedbackLabel: strings.TrimSpace(l.PRFeedbackLabel),
		})
		if err != nil {
			Err(w, http.StatusInternalServerError, err.Error())
			return
		}
		cfg, err := resolveYAMLAutonomy(l, gates[l.Name])
		if err != nil {
			Err(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := saveLabelAutonomy(ctx, h.q, created.ID, cfg); err != nil {
			Err(w, http.StatusInternalServerError, err.Error())
			return
		}
		if l.DesignGate != nil && *l.DesignGate {
			if err := h.q.SetWorkflowLabelDesignGate(ctx, gen.SetWorkflowLabelDesignGateParams{DesignGate: 1, ID: created.ID}); err != nil {
				Err(w, http.StatusInternalServerError, err.Error())
				return
			}
		}
	}

	for _, t := range in.Transitions {
		if _, err := h.q.CreateWorkflowTransition(ctx, gen.CreateWorkflowTransitionParams{
			ID:            uuid.NewString(),
			WorkflowID:    wfID,
			FromLabel:     t.From,
			ToLabel:       t.To,
			TriggerType:   t.TriggerType,
			AgentConfigID: nonEmptyPtr(t.AgentConfig),
			Path:          t.Path,
		}); err != nil {
			Err(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	resp, err := h.buildResponse(r, wf)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	JSON(w, http.StatusCreated, resp)
}

func nonEmptyPtr(s *string) *string {
	if s == nil || *s == "" {
		return nil
	}
	return s
}

// checkAgentConfigs rejects transitions that reference an unknown agent config.
func (h *WorkflowsHandler) checkAgentConfigs(ctx context.Context, ts []yamlTransition) error {
	for _, t := range ts {
		if id := nonEmptyPtr(t.AgentConfig); id != nil {
			if _, err := h.q.GetAgentConfig(ctx, *id); err != nil {
				return fmt.Errorf("agent_config %q not found", *id)
			}
		}
	}
	return nil
}

// presentKeys returns the top-level mapping keys present in a YAML document,
// including keys whose value is null (a struct decode cannot tell those from
// absent keys).
func presentKeys(n *yaml.Node) map[string]bool {
	out := map[string]bool{}
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	if n.Kind != yaml.MappingNode {
		return out
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		out[n.Content[i].Value] = true
	}
	return out
}

// mergeStoredDesign applies the keep-if-absent rule of PUT /workflows/{id}/yaml:
// design settings left out of the document keep their stored values; removing
// them takes an explicit kind: build, a null/empty value, or design_gate: false.
func mergeStoredDesign(in yamlWorkflow, present map[string]bool, cur gen.Workflow, oldLabels []gen.WorkflowLabel) (yamlWorkflow, error) {
	explicitBuild := present["kind"] && in.Kind == workflow.KindBuild
	if !present["kind"] || in.Kind == "" {
		in.Kind = cur.Kind
	}
	if in.Kind == "" {
		in.Kind = workflow.KindBuild
	}
	if explicitBuild {
		// import semantics: nothing is carried over from the stored design
		return in, nil
	}
	if !present["design_target_workflow"] && cur.DesignTargetWorkflowID != nil {
		id := *cur.DesignTargetWorkflowID
		in.DesignTargetWorkflow = &id
	}
	if !present["design_target_label"] && cur.DesignTargetLabel != nil {
		l := *cur.DesignTargetLabel
		in.DesignTargetLabel = &l
	}
	if !present["design_save_path"] && cur.DesignSavePath != "" {
		in.DesignSavePath = cur.DesignSavePath
	}
	if in.Kind != workflow.KindDesign {
		return in, nil
	}
	// Carry stored gate flags (by label name) unless some label sets one.
	for _, l := range in.Labels {
		if l.DesignGate != nil && *l.DesignGate {
			return in, nil
		}
	}
	stored := map[string]bool{}
	for _, l := range oldLabels {
		if l.DesignGate != 0 {
			stored[l.Name] = true
		}
	}
	labels := make([]yamlLabel, len(in.Labels))
	copy(labels, in.Labels)
	carried := map[string]bool{}
	for i, l := range labels {
		if l.DesignGate == nil {
			src := l.Name
			if l.RenamedFrom != "" && !stored[src] {
				src = l.RenamedFrom
			}
			if stored[src] {
				t := true
				labels[i].DesignGate = &t
				carried[src] = true
			}
		}
	}
	in.Labels = labels
	for name := range stored {
		if carried[name] {
			continue
		}
		explicitFalse := false
		for _, l := range in.Labels {
			if l.Name == name && l.DesignGate != nil && !*l.DesignGate {
				explicitFalse = true
			}
		}
		if !explicitFalse {
			return in, fmt.Errorf("design gate label %q was renamed or removed; set design_gate: true on the label that should be the approval gate (or kind: build to turn design off)", name)
		}
	}
	return in, nil
}
