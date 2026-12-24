package handlers

import (
	"database/sql"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/middleware"
	"github.com/myinisjap/agent-task-editor/backend/internal/autonomy"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

// validLabelColor matches the CSS hex color literal forms (#rgb, #rrggbb,
// #rrggbbaa). Workflow label colors are interpolated into raw SVG markup by
// the dashboard's factory visualization (frontend/src/components/factoryMachines.ts)
// and rendered with dangerouslySetInnerHTML, so accepting arbitrary strings
// here is an HTML/CSS injection vector reachable via a shared or imported
// workflow YAML (see #343). Reject anything that isn't a hex color.
var validLabelColor = regexp.MustCompile(`^#[0-9a-fA-F]{3,8}$`)

// validateLabelColor accepts an empty color (meaning "use the UI default")
// or a hex color literal, and rejects everything else.
func validateLabelColor(name, color string) error {
	if color == "" {
		return nil
	}
	if !validLabelColor.MatchString(color) {
		return fmt.Errorf("label %q: color must be a hex color like #RRGGBB", name)
	}
	return nil
}

// maxLabelDisplayName caps the optional UI title of a label.
const maxLabelDisplayName = 64

// validateLabelDisplayName trims the display name and rejects over-long ones.
func validateLabelDisplayName(name, display string) (string, error) {
	display = strings.TrimSpace(display)
	if utf8.RuneCountInString(display) > maxLabelDisplayName {
		return "", fmt.Errorf("label %q: display_name must be at most %d characters", name, maxLabelDisplayName)
	}
	return display, nil
}

type WorkflowsHandler struct {
	q  *gen.Queries
	db *sql.DB
}

func NewWorkflowsHandler(q *gen.Queries, db *sql.DB) *WorkflowsHandler {
	return &WorkflowsHandler{q: q, db: db}
}

type workflowResponse struct {
	gen.Workflow
	Labels      []workflowLabelResponse  `json:"labels"`
	Transitions []gen.WorkflowTransition `json:"transitions"`
	IsDefault   bool                     `json:"is_default"`
}

func (h *WorkflowsHandler) buildResponse(r *http.Request, wf gen.Workflow) (workflowResponse, error) {
	labels, err := h.q.ListWorkflowLabels(r.Context(), wf.ID)
	if err != nil {
		return workflowResponse{}, err
	}
	transitions, err := h.q.ListWorkflowTransitions(r.Context(), wf.ID)
	if err != nil {
		return workflowResponse{}, err
	}
	out := make([]workflowLabelResponse, len(labels))
	for i, l := range labels {
		out[i] = workflowLabelResponse{WorkflowLabel: l, Autonomy: autonomyJSON(l)}
	}
	defaultID, _ := storage.DefaultWorkflowID(r.Context(), h.q) // best-effort
	return workflowResponse{Workflow: wf, Labels: out, Transitions: transitions, IsDefault: defaultID != "" && wf.ID == defaultID}, nil
}

// List returns a page of workflows, newest first, each with its labels and
// transitions. Query parameters:
//   - limit: page size (default 200, capped at 500)
//   - after: cursor (the id of the last workflow from the previous page)
//
// The body is a plain JSON array. When more workflows remain, the id to pass
// as the next ?after= cursor is returned in the X-Next-Cursor header. The
// workflow rows are paged first, then buildResponse's per-row label/
// transition fan-out only runs over the trimmed page.
func (h *WorkflowsHandler) List(w http.ResponseWriter, r *http.Request) {
	limit := parsePageLimit(r.URL.Query().Get("limit"), defaultConfigPageLimit, maxConfigPageLimit)
	wfs, err := h.q.ListWorkflowsPage(r.Context(), gen.ListWorkflowsPageParams{
		Column1: r.URL.Query().Get("after"),
		Limit:   int64(limit) + 1,
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(wfs) > limit {
		wfs = wfs[:limit]
		w.Header().Set("X-Next-Cursor", wfs[len(wfs)-1].ID)
	}
	var out []workflowResponse
	for _, wf := range wfs {
		resp, err := h.buildResponse(r, wf)
		if err != nil {
			Err(w, http.StatusInternalServerError, err.Error())
			return
		}
		out = append(out, resp)
	}
	JSON(w, http.StatusOK, out)
}

func (h *WorkflowsHandler) Get(w http.ResponseWriter, r *http.Request) {
	wf, err := h.q.GetWorkflow(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		Err(w, http.StatusNotFound, "workflow not found")
		return
	}
	resp, err := h.buildResponse(r, wf)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	setETag(w, wf.Revision)
	JSON(w, http.StatusOK, resp)
}

func (h *WorkflowsHandler) Create(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := decode(r, &body); err != nil || body.Name == "" {
		Err(w, http.StatusBadRequest, "name is required")
		return
	}

	// Enforce name uniqueness
	if _, err := h.q.GetWorkflowByName(r.Context(), body.Name); err == nil {
		Err(w, http.StatusBadRequest, "a workflow with that name already exists")
		return
	}

	wf, err := h.q.CreateWorkflow(r.Context(), gen.CreateWorkflowParams{
		ID:          uuid.NewString(),
		Name:        body.Name,
		Description: body.Description,
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	resp, err := h.buildResponse(r, wf)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	JSON(w, http.StatusCreated, resp)
}

func (h *WorkflowsHandler) Update(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		// Design workflow settings; omitted fields keep their current value.
		Kind                   *string `json:"kind"`
		DesignTargetWorkflowID *string `json:"design_target_workflow_id"`
		DesignTargetLabel      *string `json:"design_target_label"`
		DesignSavePath         *string `json:"design_save_path"`
		Labels                 []struct {
			Name         string `json:"name"`
			DisplayName  string `json:"display_name"`
			Color        string `json:"color"`
			SortOrder    int64  `json:"sort_order"`
			AgentIgnore  bool   `json:"agent_ignore"`
			IsTerminal   bool   `json:"is_terminal"`
			WipLimit     *int64 `json:"wip_limit"`
			WipLimitHard bool   `json:"wip_limit_hard"`
			// VerifyMode: inherit (default) | custom | disabled; see
			// resolveLabelVerify.
			VerifyMode      string `json:"verify_mode"`
			VerifyCommand   string `json:"verify_command"`
			PRFeedbackLabel string `json:"pr_feedback_label"`
			// RenamedFrom: the stored stage this label replaces; tasks, agents,
			// rules and settings move with it (ADR 0042). Input only.
			RenamedFrom string `json:"renamed_from"`
			// DesignGate marks the design approval gate; omitted keeps the
			// label's current flag (matched by name).
			DesignGate *bool `json:"design_gate"`
			// Autonomy is the optional per-gate policy; null/absent = ask.
			Autonomy *struct {
				Mode        string   `json:"mode"`
				AskOn       []string `json:"ask_on"`
				HoldSeconds *int     `json:"hold_seconds"`
				MaxCostUSD  *float64 `json:"max_cost_usd"`
			} `json:"autonomy"`
		} `json:"labels"`
		Transitions []struct {
			FromLabel     string  `json:"from_label"`
			ToLabel       string  `json:"to_label"`
			TriggerType   string  `json:"trigger_type"`
			AgentConfigID *string `json:"agent_config_id"`
			Path          *string `json:"path"`
		} `json:"transitions"`
	}
	if err := decode(r, &body); err != nil {
		Err(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// A missing labels field is not "keep the labels": the update below replaces
	// them all, so an empty list would wipe the workflow.
	if len(body.Labels) == 0 {
		Err(w, http.StatusBadRequest, noLabelsMsg)
		return
	}

	wfID := chi.URLParam(r, "id")
	ifRev, hasIfRev, ok := parseIfMatchRevision(w, r)
	if !ok {
		return
	}

	// Look up the current row first: this both 404s cleanly on a bad id and
	// lets omitted name/description fall back to their existing values
	// instead of being blanked out (an empty name would break
	// GetWorkflowByName("Default"), which resolveDefaultWorkflowID depends
	// on for task creation).
	current, err := h.q.GetWorkflow(r.Context(), wfID)
	if err != nil {
		Err(w, http.StatusNotFound, "workflow not found")
		return
	}
	name := current.Name
	if body.Name != "" {
		name = body.Name
	}
	description := current.Description
	if body.Description != "" {
		description = body.Description
	}

	// Enforce name uniqueness — allow keeping the same name for the same workflow
	if body.Name != "" {
		if existing, err := h.q.GetWorkflowByName(r.Context(), body.Name); err == nil && existing.ID != wfID {
			Err(w, http.StatusBadRequest, "a workflow with that name already exists")
			return
		}
	}

	// Validate label colors before opening the transaction, so a bad payload
	// never causes a half-applied delete/recreate of the labels (see #343).
	verifyModes := make([]string, len(body.Labels))
	verifyCmds := make([]string, len(body.Labels))
	displayNames := make([]string, len(body.Labels))
	autonomies := make([]autonomy.Config, len(body.Labels))
	var pfl []prFeedbackLabel
	for _, l := range body.Labels {
		pfl = append(pfl, prFeedbackLabel{l.Name, l.PRFeedbackLabel, l.AgentIgnore, l.IsTerminal})
	}
	var pft []prFeedbackTransition
	for _, t := range body.Transitions {
		pft = append(pft, prFeedbackTransition{t.FromLabel, t.ToLabel, t.TriggerType})
	}
	prFeedback, err := validateLabelPRFeedback(pfl, pft)
	if err != nil {
		Err(w, http.StatusBadRequest, err.Error())
		return
	}
	var gl []autoGateLabel
	for _, l := range body.Labels {
		gl = append(gl, autoGateLabel{l.Name, l.AgentIgnore, l.IsTerminal})
	}
	var gt []autoGateTransition
	for _, t := range body.Transitions {
		gt = append(gt, autoGateTransition{t.FromLabel, t.ToLabel, t.TriggerType})
	}
	gates := gateSet(gl, gt)
	prevLabels, err := h.q.ListWorkflowLabels(r.Context(), wfID)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	stageIn := make([]stageInput, len(body.Labels))
	for i, l := range body.Labels {
		stageIn[i] = stageInput{l.Name, l.RenamedFrom}
	}
	plan, err := planStageChanges(prevLabels, stageIn)
	if err != nil {
		Err(w, http.StatusBadRequest, err.Error())
		return
	}
	prevGate := map[string]bool{}
	for _, pl := range prevLabels {
		prevGate[pl.Name] = pl.DesignGate != 0
	}
	// A renamed stage keeps its design-gate flag when the request omits it.
	for _, l := range body.Labels {
		if l.RenamedFrom != "" && l.RenamedFrom != l.Name {
			prevGate[l.Name] = prevGate[l.RenamedFrom]
		}
	}
	isDesignGate := func(name string, set *bool) bool {
		if set != nil {
			return *set
		}
		return prevGate[name]
	}
	for i, l := range body.Labels {
		dn, err := validateLabelDisplayName(l.Name, l.DisplayName)
		if err != nil {
			Err(w, http.StatusBadRequest, err.Error())
			return
		}
		displayNames[i] = dn
		if err := validateLabelColor(l.Name, l.Color); err != nil {
			Err(w, http.StatusBadRequest, err.Error())
			return
		}
		mode, cmd, err := resolveLabelVerify(l.Name, l.VerifyMode, l.VerifyCommand)
		if err != nil {
			Err(w, http.StatusBadRequest, err.Error())
			return
		}
		verifyModes[i], verifyCmds[i] = mode, cmd
		var in *autonomy.Config
		if l.Autonomy != nil {
			in = &autonomy.Config{Mode: autonomy.Mode(l.Autonomy.Mode), AskOn: l.Autonomy.AskOn, HoldSeconds: autonomy.DefaultHoldSeconds, MaxCostUSD: l.Autonomy.MaxCostUSD}
			if l.Autonomy.HoldSeconds != nil {
				in.HoldSeconds = *l.Autonomy.HoldSeconds
			}
		}
		ac, err := resolveLabelAutonomy(l.Name, in, gates[l.Name], isDesignGate(l.Name, l.DesignGate))
		if err != nil {
			Err(w, http.StatusBadRequest, err.Error())
			return
		}
		autonomies[i] = ac
	}

	// Design settings: omitted fields keep the current value, then validate
	// what will actually be saved (labels and transitions are replaced).
	kind := current.Kind
	if body.Kind != nil {
		kind = *body.Kind
	}
	if kind == "" {
		kind = workflow.KindBuild
	}
	targetRef := current.DesignTargetWorkflowID
	if body.DesignTargetWorkflowID != nil {
		targetRef = body.DesignTargetWorkflowID
	}
	targetLabel := current.DesignTargetLabel
	if body.DesignTargetLabel != nil {
		targetLabel = body.DesignTargetLabel
	}
	savePath := current.DesignSavePath
	if body.DesignSavePath != nil {
		savePath = *body.DesignSavePath
	}
	if savePath == "" {
		savePath = workflow.DefaultDesignSavePath
	}
	designGates := make([]bool, len(body.Labels))
	dLabels := make([]gen.WorkflowLabel, len(body.Labels))
	for i, l := range body.Labels {
		designGates[i] = prevGate[l.Name]
		if l.DesignGate != nil {
			designGates[i] = *l.DesignGate
		}
		dLabels[i] = gen.WorkflowLabel{
			Name: l.Name, IsTerminal: boolInt(l.IsTerminal), AgentIgnore: boolInt(l.AgentIgnore),
			DesignGate: boolInt(designGates[i]), AutonomyMode: string(autonomies[i].Mode),
		}
	}
	dTrans := make([]gen.WorkflowTransition, len(body.Transitions))
	for i, t := range body.Transitions {
		dTrans[i] = gen.WorkflowTransition{FromLabel: t.FromLabel, ToLabel: t.ToLabel, TriggerType: t.TriggerType, Path: t.Path}
	}
	targetID, err := validateDesignSettings(r.Context(), h.q, wfID, kind, dLabels, dTrans, targetRef, targetLabel)
	if err == nil {
		err = checkNotTargeted(r.Context(), h.q, wfID, kind)
	}
	if err != nil {
		Err(w, http.StatusBadRequest, err.Error())
		return
	}

	// Rename plus replace labels and transitions atomically inside a single
	// transaction, so a failure partway through (e.g. the trigger_type CHECK
	// constraint, a duplicate (workflow_id, name)) rolls back the rename too
	// instead of leaving it committed against a DB state the client never
	// asked for.
	tx, err := h.db.BeginTx(r.Context(), nil)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer func() { _ = tx.Rollback() }()
	tq := gen.New(tx)
	if !lockCheckWorkflow(r.Context(), tq, w, wfID, ifRev, hasIfRev) {
		return
	}

	_, err = tq.UpdateWorkflow(r.Context(), gen.UpdateWorkflowParams{
		Name:        name,
		Description: description,
		ID:          wfID,
	})
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}

	oldLabels, err := tq.ListWorkflowLabels(r.Context(), wfID)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	if _, err := applyStageChanges(r.Context(), tq, wfID, plan, r.URL.Query().Get("confirm_remove") == "true"); err != nil {
		if !writeStageErr(w, err) {
			Err(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	if err := tq.DeleteWorkflowLabels(r.Context(), wfID); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	for i, l := range body.Labels {
		agentIgnore := int64(0)
		if l.AgentIgnore {
			agentIgnore = 1
		}
		isTerminal := int64(0)
		if l.IsTerminal {
			isTerminal = 1
		}
		wipLimitHard := int64(0)
		if l.WipLimitHard {
			wipLimitHard = 1
		}
		created, err := tq.CreateWorkflowLabel(r.Context(), gen.CreateWorkflowLabelParams{
			ID:              uuid.NewString(),
			WorkflowID:      wfID,
			Name:            l.Name,
			DisplayName:     displayNames[i],
			Color:           l.Color,
			SortOrder:       l.SortOrder,
			AgentIgnore:     agentIgnore,
			IsTerminal:      isTerminal,
			WipLimit:        l.WipLimit,
			WipLimitHard:    wipLimitHard,
			VerifyMode:      verifyModes[i],
			VerifyCommand:   verifyCmds[i],
			PrFeedbackLabel: prFeedback[i],
		})
		if err == nil {
			err = saveLabelAutonomy(r.Context(), tq, created.ID, autonomies[i])
		}
		if err == nil && designGates[i] {
			err = tq.SetWorkflowLabelDesignGate(r.Context(), gen.SetWorkflowLabelDesignGateParams{DesignGate: 1, ID: created.ID})
		}
		if err != nil {
			Err(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	if err := recordAutonomyChanges(r.Context(), tq, wfID, renameStoredLabels(oldLabels, plan.Renames), middleware.ActorFromContext(r.Context()), "workflow update"); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}

	if err := tq.DeleteWorkflowTransitions(r.Context(), wfID); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, t := range body.Transitions {
		if _, err := tq.CreateWorkflowTransition(r.Context(), gen.CreateWorkflowTransitionParams{
			ID:            uuid.NewString(),
			WorkflowID:    wfID,
			FromLabel:     t.FromLabel,
			ToLabel:       t.ToLabel,
			TriggerType:   t.TriggerType,
			AgentConfigID: t.AgentConfigID,
			Path:          t.Path,
		}); err != nil {
			Err(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	wf, err := tq.UpdateWorkflowDesignSettings(r.Context(), gen.UpdateWorkflowDesignSettingsParams{
		ID: wfID, Kind: kind, DesignTargetWorkflowID: targetID, DesignTargetLabel: targetLabel, DesignSavePath: savePath,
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

// Delete removes a workflow. Returns 404 if the workflow doesn't exist and
// 409 (with the referencing task count) if any task still references it —
// the tasks FK has no ON DELETE clause, so letting the DELETE hit the DB
// directly would otherwise surface as a raw 500 "FOREIGN KEY constraint
// failed".
func (h *WorkflowsHandler) Delete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := h.q.GetWorkflow(r.Context(), id); err != nil {
		Err(w, http.StatusNotFound, "workflow not found")
		return
	}
	if n, err := h.q.CountTasksByWorkflow(r.Context(), id); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	} else if n > 0 {
		Err(w, http.StatusConflict, fmt.Sprintf("workflow is used by %d task(s)", n))
		return
	}
	if err := h.q.DeleteWorkflow(r.Context(), id); err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
