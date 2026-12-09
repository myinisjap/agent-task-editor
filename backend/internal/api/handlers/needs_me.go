package handlers

import (
	"database/sql"
	"errors"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/middleware"
	"github.com/myinisjap/agent-task-editor/backend/internal/reviewbrief"
	"net/http"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/needsme"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// NeedsMeHandler serves GET /needs-me.
type NeedsMeHandler struct {
	q     *gen.Queries
	cache *reviewbrief.Cache
}

// SetBriefCache enables decision context (risk flags, summary, diff size, cost, verify result, preview count) on human_gate and auto_approving items. Nil-safe.
func (h *NeedsMeHandler) SetBriefCache(c *reviewbrief.Cache) {
	if h != nil {
		h.cache = c
	}
}

// NewNeedsMeHandler builds a NeedsMeHandler.
func NewNeedsMeHandler(q *gen.Queries) *NeedsMeHandler { return &NeedsMeHandler{q: q} }

type needsMeItem struct {
	TaskID     string  `json:"task_id"`
	TaskTitle  string  `json:"task_title"`
	RepoID     string  `json:"repo_id"`
	WorkflowID string  `json:"workflow_id"`
	Label      string  `json:"label"`
	Reason     string  `json:"reason"`
	Message    *string `json:"message,omitempty"`
	RunID      *string `json:"run_id,omitempty"`
	// EscalationReason is the waiting run's escalation code (see
	// agent_runs.escalation_reason); omitted when none was recorded.
	EscalationReason *string `json:"escalation_reason,omitempty"`
	Since            string  `json:"since"`
	// RiskFlags are the review-brief flag codes; only set for human_gate items
	// whose branch diff could be computed.
	RiskFlags []string `json:"risk_flags,omitempty"`
	// Decision context: human_gate items only, best effort (omitted when the
	// review brief could not be built).
	Summary      *string         `json:"summary,omitempty"`
	Changed      *needsMeChanged `json:"changed,omitempty"`
	CostUsd      *float64        `json:"cost_usd,omitempty"`
	CostUnknown  bool            `json:"cost_unknown,omitempty"`
	Verification *string         `json:"verification,omitempty"`
	PreviewCount int             `json:"preview_count,omitempty"`
	// DueAt and DecisionID are set for auto_approving items.
	DueAt      *string `json:"due_at,omitempty"`
	DecisionID string  `json:"decision_id,omitempty"`
	// ChangeSet lists merged and failed PRs; change_set_partial items only.
	ChangeSet *needsMeChangeSet `json:"change_set,omitempty"`
	// Design is set for design_gate items with at least one revision.
	Design *needsMeDesign `json:"design,omitempty"`
}

type needsMeDesign struct {
	Revision      int `json:"revision"`
	Docs          int `json:"docs"`
	Mockups       int `json:"mockups"`
	ProposedTasks int `json:"proposed_tasks"`
}

type needsMeChangeSetPR struct {
	TaskID string `json:"task_id"`
	Title  string `json:"title"`
	RepoID string `json:"repo_id"`
	PRURL  string `json:"pr_url,omitempty"`
	State  string `json:"state"`
}

type needsMeChangeSet struct {
	Merged []needsMeChangeSetPR `json:"merged"`
	Failed []needsMeChangeSetPR `json:"failed"`
}

func toNeedsMeChangeSet(cs *needsme.ChangeSetPartial) *needsMeChangeSet {
	conv := func(ps []needsme.ChangeSetPR) []needsMeChangeSetPR {
		out := make([]needsMeChangeSetPR, 0, len(ps))
		for _, p := range ps {
			out = append(out, needsMeChangeSetPR{TaskID: p.TaskID, Title: p.Title, RepoID: p.RepoID, PRURL: p.PRURL, State: p.State})
		}
		return out
	}
	return &needsMeChangeSet{Merged: conv(cs.Merged), Failed: conv(cs.Failed)}
}

type policyApprovalItem struct {
	TaskID     string `json:"task_id"`
	TaskTitle  string `json:"task_title"`
	RepoID     string `json:"repo_id"`
	WorkflowID string `json:"workflow_id"`
	Label      string `json:"label"`
	GateLabel  string `json:"gate_label"`
	ApprovedAt string `json:"approved_at"`
	Note       string `json:"note"`
	DecisionID string `json:"decision_id"`
	PRURL      string `json:"pr_url,omitempty"`
	Undoable   bool   `json:"undoable"`
	// Changed is the diff size, set when the branch diff could be computed.
	Changed *needsMeChanged `json:"changed,omitempty"`
}

type needsMeChanged struct {
	Files     int `json:"files"`
	Additions int `json:"additions"`
	Deletions int `json:"deletions"`
}

// List returns every task that needs a human, oldest first.
func (h *NeedsMeHandler) List(w http.ResponseWriter, r *http.Request) {
	items, err := needsme.Compute(r.Context(), h.q)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]needsMeItem, 0, len(items))
	for _, it := range items {
		v := needsMeItem{
			TaskID: it.TaskID, TaskTitle: it.TaskTitle, RepoID: it.RepoID, WorkflowID: it.WorkflowID, Label: it.Label,
			Reason: string(it.Reason), Since: it.Since.UTC().Format("2006-01-02T15:04:05Z"),
		}
		if it.Message != "" {
			m := it.Message
			v.Message = &m
		}
		if it.RunID != "" {
			id := it.RunID
			v.RunID = &id
		}
		if it.EscalationReason != "" {
			er := it.EscalationReason
			v.EscalationReason = &er
		}
		if it.Design != nil {
			v.Design = &needsMeDesign{Revision: it.Design.Revision, Docs: it.Design.Docs, Mockups: it.Design.Mockups, ProposedTasks: it.Design.ProposedTasks}
		}
		if it.ChangeSet != nil {
			v.ChangeSet = toNeedsMeChangeSet(it.ChangeSet)
		}
		if it.Reason == needsme.ReasonAutoApproving {
			v.DecisionID = it.DecisionID
			if it.DueAt != nil {
				d := it.DueAt.UTC().Format("2006-01-02T15:04:05Z")
				v.DueAt = &d
			}
		}
		if h.cache != nil && (it.Reason == needsme.ReasonHumanGate || it.Reason == needsme.ReasonAutoApproving) {
			if d, ok := h.decisionContext(r, it.TaskID); ok {
				v.RiskFlags = d.RiskFlags
				if d.Summary != "" {
					v.Summary = &d.Summary
				}
				v.Changed = d.Changed
				v.CostUsd = &d.CostUsd
				v.CostUnknown = d.CostUnknown
				v.Verification = &d.Verification
				v.PreviewCount = d.PreviewCount
			}
		}
		out = append(out, v)
	}
	recent, err := needsme.RecentPolicyApprovals(r.Context(), h.q, time.Now().UTC())
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return
	}
	approved := make([]policyApprovalItem, 0, len(recent))
	for _, it := range recent {
		pa := policyApprovalItem{
			TaskID: it.TaskID, TaskTitle: it.TaskTitle, RepoID: it.RepoID, WorkflowID: it.WorkflowID,
			Label: it.Label, GateLabel: it.GateLabel, ApprovedAt: it.ApprovedAt.UTC().Format("2006-01-02T15:04:05Z"),
			Note: it.Note, DecisionID: it.DecisionID, PRURL: it.PRURL, Undoable: it.Undoable,
		}
		if h.cache != nil {
			if d, ok := h.decisionContext(r, it.TaskID); ok {
				pa.Changed = d.Changed
			}
		}
		approved = append(approved, pa)
	}
	JSON(w, http.StatusOK, map[string]any{"items": out, "approved_by_policy": approved})
}

// decisionCtx is the review-brief-derived context for one human_gate item.
type decisionCtx struct {
	RiskFlags    []string
	Summary      string
	Changed      *needsMeChanged
	CostUsd      float64
	CostUnknown  bool
	Verification string
	PreviewCount int
}

// decisionContext builds the brief once (diff part cached) and derives the
// row context from it. ok=false on any problem: the list must never fail
// because of the brief.
func (h *NeedsMeHandler) decisionContext(r *http.Request, taskID string) (decisionCtx, bool) {
	log := middleware.LoggerFromContext(r.Context())
	task, err := h.q.GetTask(r.Context(), taskID)
	if err != nil {
		log.Debug("needs-me context: get task", "task_id", taskID, "err", err)
		return decisionCtx{}, false
	}
	b, err := h.cache.Build(r.Context(), h.q, task)
	if err != nil {
		log.Debug("needs-me context: build brief", "task_id", taskID, "err", err)
		return decisionCtx{}, false
	}
	d := decisionCtx{CostUsd: b.Runs.CostUsd, CostUnknown: b.Runs.CostUnknown, Verification: "not_run"}
	if b.DiffAvailable {
		d.Changed = &needsMeChanged{Files: b.Changed.Files, Additions: b.Changed.Additions, Deletions: b.Changed.Deletions}
		for _, fl := range b.Flags {
			d.RiskFlags = append(d.RiskFlags, fl.Code)
		}
	}
	if b.Verification != nil && b.Verification.Status != "" {
		d.Verification = b.Verification.Status
	}
	if b.AgentSummary != nil {
		d.Summary = reviewbrief.OneLine(b.AgentSummary.Text, 160)
	}
	if c, err := h.q.GetLatestPreviewCapture(r.Context(), taskID); err == nil {
		if imgs, err := h.q.ListPreviewImagesByCapture(r.Context(), c.ID); err == nil {
			d.PreviewCount = len(imgs)
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		log.Debug("needs-me context: preview capture", "task_id", taskID, "err", err)
	}
	return d, true
}
