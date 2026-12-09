package boardtools

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Design workflow: a design task produces a package (artifacts plus proposed
// build tasks) and stops at a design gate; approving it creates the build
// tasks. These wrap the /tasks/{id}/design routes.

func init() {
	register(Tool{
		Name: "get_design",
		Description: "Get a design task's package: the latest revision (or a specific one via revision), its artifact index (paths, kinds, sizes; file content is not included), the proposed build tasks (ordinal, title, repo, depends_on ordinals) and the approval record if any. " +
			"For an approved design the result also has build progress: each created task's label, PR, verify status and unsatisfied blockers, plus docs PR state. Call this before approve_design to get the latest revision number.",
		InputSchema: obj(map[string]any{
			"task_id":  str("Design task ID"),
			"revision": map[string]any{"type": "integer", "description": "Revision number (default: latest)"},
		}, "task_id"),
		ReadOnly: true,
		call:     (*Client).getDesign,
	})
	register(Tool{
		Name: "approve_design",
		Description: "Approve a design revision at its design gate: creates the build tasks from the revision's proposed tasks (in the design workflow's target workflow and label) and moves the design task to its approved label. " +
			"This is the only way to approve a design gate; approve_task returns 400 there. revision must be the latest revision (see get_design). " +
			"Optionally override the target workflow/label or per-task fields via tasks (ordinal required; include=false drops a task; depends_on lists ordinals). Idempotent per revision. The server's error text is returned verbatim.",
		InputSchema: obj(map[string]any{
			"task_id":            str("Design task ID"),
			"revision":           map[string]any{"type": "integer", "description": "Revision number to approve; must be the latest"},
			"target_workflow_id": str("Override the build workflow tasks are created in"),
			"target_label":       str("Override the label tasks are created on"),
			"tasks": map[string]any{
				"type":        "array",
				"description": "Per-task overrides keyed by proposed-task ordinal",
				"items": obj(map[string]any{
					"ordinal":          map[string]any{"type": "integer", "description": "Proposed task ordinal"},
					"include":          map[string]any{"type": "boolean", "description": "false to skip this task (default true)"},
					"title":            str("Override title"),
					"description":      str("Override description"),
					"repo_id":          str("Override repo"),
					"related_repo_ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"depends_on":       map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "Ordinals this task waits on"},
				}, "ordinal"),
			},
			"note": str("Approval note recorded in history"),
		}, "task_id", "revision"),
		call: (*Client).approveDesign,
	})
}

func (c *Client) getDesign(args json.RawMessage) (string, bool) {
	var a struct {
		TaskID   string `json:"task_id"`
		Revision *int64 `json:"revision"`
	}
	_ = json.Unmarshal(args, &a)
	if strings.TrimSpace(a.TaskID) == "" {
		return "task_id is required", true
	}
	base := "/api/v1/tasks/" + url.PathEscape(a.TaskID) + "/design"
	path := base
	if a.Revision != nil {
		path += "/revisions/" + strconv.FormatInt(*a.Revision, 10)
	}
	var view json.RawMessage
	if _, err := c.do(http.MethodGet, path, nil, &view); err != nil {
		return "get_design failed: " + err.Error(), true
	}
	var probe struct {
		Approval json.RawMessage `json:"approval"`
	}
	_ = json.Unmarshal(view, &probe)
	build := json.RawMessage("null")
	if s := strings.TrimSpace(string(probe.Approval)); s != "" && s != "null" {
		var b json.RawMessage
		if _, err := c.do(http.MethodGet, base+"/build", nil, &b); err != nil {
			return "get_design failed: " + err.Error(), true
		}
		build = b
	}
	out, _ := json.Marshal(map[string]any{"design": view, "build": build})
	return truncate(string(out)), false
}

func (c *Client) approveDesign(args json.RawMessage) (string, bool) {
	var a struct {
		TaskID           string            `json:"task_id"`
		Revision         int64             `json:"revision"`
		TargetWorkflowID string            `json:"target_workflow_id"`
		TargetLabel      string            `json:"target_label"`
		Tasks            []json.RawMessage `json:"tasks"`
		Note             string            `json:"note"`
	}
	_ = json.Unmarshal(args, &a)
	if strings.TrimSpace(a.TaskID) == "" {
		return "task_id is required", true
	}
	if a.Revision < 1 {
		return "revision is required (call get_design for the latest revision number)", true
	}
	body := map[string]any{"revision": a.Revision}
	if a.TargetWorkflowID != "" {
		body["target_workflow_id"] = a.TargetWorkflowID
	}
	if a.TargetLabel != "" {
		body["target_label"] = a.TargetLabel
	}
	if len(a.Tasks) > 0 {
		body["tasks"] = a.Tasks
	}
	if a.Note != "" {
		body["note"] = a.Note
	}
	var ap struct {
		ID               string   `json:"id"`
		TargetWorkflowID string   `json:"target_workflow_id"`
		TargetLabel      string   `json:"target_label"`
		CreatedTaskIDs   []string `json:"created_task_ids"`
	}
	status, err := c.do(http.MethodPost, "/api/v1/tasks/"+url.PathEscape(a.TaskID)+"/design/approve", body, &ap)
	if err != nil {
		return fmt.Sprintf("approve_design failed (%d): %s", status, err.Error()), true
	}
	if status == http.StatusOK {
		return fmt.Sprintf("Revision %d of design %s was already approved; existing approval %s returned (%d tasks: %s).",
			a.Revision, a.TaskID, ap.ID, len(ap.CreatedTaskIDs), strings.Join(ap.CreatedTaskIDs, ", ")), false
	}
	return fmt.Sprintf("Approved revision %d of design %s: created %d tasks on label %q in workflow %s: %s",
		a.Revision, a.TaskID, len(ap.CreatedTaskIDs), ap.TargetLabel, ap.TargetWorkflowID, strings.Join(ap.CreatedTaskIDs, ", ")), false
}
