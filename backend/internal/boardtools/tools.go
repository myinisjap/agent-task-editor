// Package boardtools implements the board-level MCP tools (list/create tasks,
// read runs, approve, reply, ...) as thin wrappers over the backend's REST API.
//
// It is shared by two MCP front ends:
//   - cmd/mcp-board, the stdio server a local chat client (or the in-app Chat
//     tab) launches, which reaches the API over real HTTP; and
//   - internal/remotemcp, the streamable-HTTP endpoint a remote client such as
//     a claude.ai custom connector talks to, which calls the API router
//     in-process.
//
// Each front end picks which tools it exposes (see StdioTools / RemoteTools).
// None of these tools is ever handed to the in-flow kanban agents; those only
// get the per-run sidecar (cmd/mcp-server).
package boardtools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// maxResultBytes caps a single tool result so a huge diff or log page can't
// flood the chat client's context.
const maxResultBytes = 100 << 10

// Doer sends one API request. *http.Client satisfies it; the remote MCP
// endpoint supplies an in-process implementation instead.
type Doer interface {
	Do(*http.Request) (*http.Response, error)
}

// Client calls the backend REST API on behalf of the tools.
type Client struct {
	// BaseURL is prefixed to every API path (e.g. "http://localhost:8080").
	// Empty is fine for an in-process Doer that ignores the host.
	BaseURL string
	// Token, when non-empty, is sent as "Authorization: Bearer <token>".
	Token string
	HTTP  Doer
}

// Tool is one MCP tool: its advertised definition plus its implementation.
type Tool struct {
	Name        string
	Description string
	InputSchema map[string]any
	// ReadOnly is surfaced as the MCP readOnlyHint annotation so clients can
	// skip confirmation for tools that change nothing.
	ReadOnly bool
	// Destructive is surfaced as destructiveHint: the tool can overwrite
	// existing configuration rather than only add to it.
	Destructive bool
	call        func(c *Client, args json.RawMessage) (string, bool)
}

// Def returns the tool's tools/list entry.
func (t Tool) Def() map[string]any {
	return map[string]any{
		"name":        t.Name,
		"description": t.Description,
		"inputSchema": t.InputSchema,
		"annotations": map[string]any{
			"readOnlyHint":    t.ReadOnly,
			"destructiveHint": t.Destructive,
			"openWorldHint":   false,
		},
	}
}

// StdioTools is the set cmd/mcp-board exposes: ticket creation only, as it
// always has.
var StdioTools = []string{"list_repos", "list_workflows", "create_task"}

// ReadOnlyRemoteTools is the remote MCP endpoint's default ("readonly")
// profile: it can only read the board. Text in run logs, diffs and task bodies
// is attacker-influenced, so nothing reachable from it may change state.
var ReadOnlyRemoteTools = []string{
	"list_repos", "list_workflows", "list_tasks", "get_task", "list_runs", "get_run_logs", "get_diff",
	"get_workflow", "list_agents", "get_repo", "get_repo_map", "detect_repo_runtime",
	"list_needs_me", "get_costs", "list_provider_configs", "get_agent", "list_templates", "list_schedules",
	"list_dependencies", "get_design",
}

// RemoteTools is the "full" remote MCP profile: ticket creation plus
// reading tasks/runs and unblocking agents that wait on a human.
var RemoteTools = append(slices.Clone(ReadOnlyRemoteTools),
	"create_task", "reply_to_run", "steer_run", "approve_task", "reject_task", "move_task", "archive_task",
	"cancel_run", "rerun_task", "create_pr", "add_dependency", "remove_dependency", "approve_design",
)

// AdminRemoteTools is the "admin" remote MCP profile: everything in
// RemoteTools plus board configuration, i.e. creating and editing workflows,
// onboarding repos, and recurring work (templates and schedules; a schedule
// creates agent work unattended). A repo's verify_command runs on the server, so this
// is a separate opt-in rather than part of "full".
var AdminRemoteTools = append(slices.Clone(RemoteTools),
	"create_workflow", "update_workflow", "add_repo", "update_repo", "suggest_verify_command",
	"create_agent", "update_agent",
	"create_template", "update_template", "create_schedule", "update_schedule",
	"list_recipes", "install_recipe", "try_verify_command",
)

// Select returns the tools with the given names, in that order. Unknown names
// panic: the lists above are fixed at compile time.
func Select(names []string) []Tool {
	out := make([]Tool, 0, len(names))
	for _, n := range names {
		t, ok := registry[n]
		if !ok {
			panic("boardtools: unknown tool " + n)
		}
		out = append(out, t)
	}
	return out
}

// Defs returns the tools/list entries for tools.
func Defs(tools []Tool) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		out = append(out, t.Def())
	}
	return out
}

// Call runs the named tool if it is in tools, returning (text, isError).
func (c *Client) Call(tools []Tool, name string, args json.RawMessage) (string, bool) {
	for _, t := range tools {
		if t.Name == name {
			if len(args) == 0 {
				args = json.RawMessage("{}")
			}
			return t.call(c, args)
		}
	}
	return "unknown tool: " + name, true
}

func obj(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }

var registry = map[string]Tool{}

func register(t Tool) { registry[t.Name] = t }

func init() {
	register(Tool{
		Name:        "list_repos",
		Description: "List the repositories configured on the board. Use this to find the repo_id to pass to create_task.",
		InputSchema: obj(map[string]any{}),
		ReadOnly:    true,
		call:        func(c *Client, _ json.RawMessage) (string, bool) { return c.listRepos() },
	})
	register(Tool{
		Name:        "list_workflows",
		Description: "List the workflows configured on the board, including each workflow's label (column) names. Use this to discover which labels a task can be created on (e.g. \"work\").",
		InputSchema: obj(map[string]any{}),
		ReadOnly:    true,
		call:        func(c *Client, _ json.RawMessage) (string, bool) { return c.listWorkflows() },
	})
	register(Tool{
		Name:        "create_task",
		Description: "Create a ticket on the board. By default the ticket lands on the \"work\" column so an agent starts on it immediately; pass a different label to stage it elsewhere (e.g. \"not_ready\"). If workflow_id is omitted, the board's default workflow is used (the one named \"Default\", else the alphabetically-first workflow other than the seeded \"PR review\" workflow). For a change that spans several repos, set repo_id to the primary repo and list the others in related_repo_ids (the planner then creates one child per repo) and/or give explicit children.",
		InputSchema: obj(map[string]any{
			"title":                     str("Short title of the ticket"),
			"description":               str("What the ticket should accomplish (markdown supported)"),
			"type":                      map[string]any{"type": "string", "enum": []string{"feature", "bug", "chore", "spike"}, "description": "Task type (default feature)"},
			"repo_id":                   str("ID of the repo the ticket belongs to (from list_repos)"),
			"workflow_id":               str("Workflow ID (from list_workflows); defaults to the board's default workflow when omitted"),
			"label":                     str("Column the ticket starts on (default \"work\"). Must be a label in the workflow."),
			"related_repo_ids":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Other repo ids (from list_repos) this change also touches. repo_id stays the primary repo; the planning agent creates one child per listed repo."},
			"reference_design_task_ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Approved design task ids this new design follows up (only for tasks in a design workflow; pass the design workflow_id and its start label, e.g. \"idea\"). Each must be an approved design; the designer gets them as read-only references."},
			"children":                  map[string]any{"type": "array", "description": "Child tasks to create now, one per repo (repo_id may equal the primary repo_id). They land on the workflow's human-gate label even when the parent starts on \"work\"; the parent waits for them.", "items": map[string]any{"type": "object", "properties": map[string]any{"repo_id": str("Repo the child belongs to"), "title": str("Child title"), "description": str("Child description")}, "required": []string{"repo_id", "title"}, "additionalProperties": false}},
		}, "title", "repo_id"),
		call: (*Client).createTask,
	})
	register(Tool{
		Name:        "list_tasks",
		Description: "List tasks on the board, newest first. Filter by free-text query, label (column), repo, or type. Archived tasks are excluded. Each entry includes the task's label, active run, PR URL and, when it can't be dispatched, why.",
		InputSchema: obj(map[string]any{
			"q":       str("Case-insensitive substring match against title and description"),
			"label":   str("Only tasks on this label/column (e.g. \"review\")"),
			"repo_id": str("Only tasks in this repo (from list_repos)"),
			"type":    map[string]any{"type": "string", "enum": []string{"feature", "bug", "chore", "spike"}},
			"limit":   map[string]any{"type": "integer", "description": "Max tasks to return (default 50, max 200)"},
		}),
		ReadOnly: true,
		call:     (*Client).listTasks,
	})
	register(Tool{
		Name:        "get_task",
		Description: "Get one task in full: description, label, agent notes, branch, PR URL, cost, its active/current run ids, and blocked_by_count / blocking_count (use list_dependencies for the detail).",
		InputSchema: obj(map[string]any{"task_id": str("Task ID")}, "task_id"),
		ReadOnly:    true,
		call: func(c *Client, args json.RawMessage) (string, bool) {
			a, err := taskArg(args)
			if err != "" {
				return err, true
			}
			return c.getRaw("/api/v1/tasks/"+url.PathEscape(a), "get_task")
		},
	})
	register(Tool{
		Name:        "list_runs",
		Description: "List a task's agent runs (newest first) with status, feedback, notes and cost. open_question holds the unanswered question while the run is the active waiting_human run (null otherwise). A run with status \"waiting_human\" is blocked on you; answer it with reply_to_run.",
		InputSchema: obj(map[string]any{"task_id": str("Task ID")}, "task_id"),
		ReadOnly:    true,
		call: func(c *Client, args json.RawMessage) (string, bool) {
			a, err := taskArg(args)
			if err != "" {
				return err, true
			}
			return c.getRaw("/api/v1/tasks/"+url.PathEscape(a)+"/runs", "list_runs")
		},
	})
	register(Tool{
		Name:        "get_run_logs",
		Description: "Get the most recent log entries of an agent run, oldest first. Use it to see what an agent did or why it failed.",
		InputSchema: obj(map[string]any{
			"task_id": str("Task ID"),
			"run_id":  str("Run ID (from list_runs or get_task); defaults to the task's current run"),
			"limit":   map[string]any{"type": "integer", "description": "Max log entries (default 100, max 500)"},
		}, "task_id"),
		ReadOnly: true,
		call:     (*Client).getRunLogs,
	})
	register(Tool{
		Name:        "get_diff",
		Description: "Get the task branch's changes as a unified diff against the ref it forked from. Empty if the agent hasn't started work yet.",
		InputSchema: obj(map[string]any{"task_id": str("Task ID")}, "task_id"),
		ReadOnly:    true,
		call:        (*Client).getDiff,
	})
	register(Tool{
		Name:        "reply_to_run",
		Description: "Answer an agent that is waiting on a human (a run with status \"waiting_human\") and let it continue. The task stays on its current label.",
		InputSchema: obj(map[string]any{
			"task_id": str("Task ID"),
			"message": str("Your answer to the agent's question"),
			"run_id":  str("The waiting run's ID; defaults to the task's active run"),
		}, "task_id", "message"),
		call: (*Client).replyToRun,
	})
	register(Tool{
		Name:        "steer_run",
		Description: "Send a steering note to an agent run that is currently running (status \"running\"): the run is interrupted gracefully and a follow-up run on the same task resumes the session with your note. Not a failure; use reply_to_run for a run that is waiting_human.",
		InputSchema: obj(map[string]any{
			"task_id": str("Task ID"),
			"message": str("The steering note for the agent"),
			"run_id":  str("The running run's ID; defaults to the task's active run"),
		}, "task_id", "message"),
		call: (*Client).steerRun,
	})
	register(Tool{
		Name:        "approve_task",
		Description: "Approve a task waiting for human review: moves it along the workflow's \"success\" human transition from its current label.",
		InputSchema: obj(map[string]any{
			"task_id": str("Task ID"),
			"note":    str("Optional note recorded with the transition"),
		}, "task_id"),
		call: func(c *Client, args json.RawMessage) (string, bool) {
			return c.transition(args, "approve", false)
		},
	})
	register(Tool{
		Name:        "reject_task",
		Description: "Reject a task waiting for human review: moves it along the workflow's \"failure\" human transition (or to to_label), with a note telling the agent what to fix.",
		InputSchema: obj(map[string]any{
			"task_id":  str("Task ID"),
			"note":     str("What's wrong / what the agent should change"),
			"to_label": str("Optional explicit destination label"),
		}, "task_id"),
		call: func(c *Client, args json.RawMessage) (string, bool) {
			return c.transition(args, "reject", true)
		},
	})
	register(Tool{
		Name:        "move_task",
		Description: "Move a task to another label/column. The move must be a transition the workflow allows. Moving onto an agent-triggerable label (e.g. \"work\") starts an agent run.",
		InputSchema: obj(map[string]any{
			"task_id":  str("Task ID"),
			"to_label": str("Destination label"),
			"note":     str("Optional note recorded with the transition"),
		}, "task_id", "to_label"),
		call: (*Client).moveTask,
	})
	register(Tool{
		Name:        "archive_task",
		Description: "Archive a task: hides it from the board and from list_tasks without deleting it, whatever label it is on. Pass archived=false to unarchive. Archiving also removes the task's worktree; the branch and history are kept.",
		InputSchema: obj(map[string]any{
			"task_id":  str("Task ID"),
			"archived": map[string]any{"type": "boolean", "description": "true to archive (default), false to unarchive"},
		}, "task_id"),
		call: (*Client).archiveTask,
	})
}

func taskArg(args json.RawMessage) (string, string) {
	var a struct {
		TaskID string `json:"task_id"`
	}
	_ = json.Unmarshal(args, &a)
	if strings.TrimSpace(a.TaskID) == "" {
		return "", "task_id is required"
	}
	return a.TaskID, ""
}

func (c *Client) listRepos() (string, bool) {
	var repos []struct {
		ID          string  `json:"id"`
		Name        string  `json:"name"`
		WorkflowID  *string `json:"workflow_id"`
		CloneStatus string  `json:"clone_status"`
	}
	if _, err := c.do(http.MethodGet, "/api/v1/repos", nil, &repos); err != nil {
		return "failed to list repos: " + err.Error(), true
	}
	out := make([]map[string]any, 0, len(repos))
	for _, r := range repos {
		wf := ""
		if r.WorkflowID != nil {
			wf = *r.WorkflowID
		}
		out = append(out, map[string]any{
			"id":           r.ID,
			"name":         r.Name,
			"workflow_id":  wf,
			"clone_status": r.CloneStatus,
		})
	}
	return marshal(out)
}

func (c *Client) listWorkflows() (string, bool) {
	var wfs []struct {
		ID        string `json:"id"`
		IsDefault bool   `json:"is_default"`
		Name      string `json:"name"`
		Labels    []struct {
			Name string `json:"name"`
		} `json:"labels"`
	}
	if _, err := c.do(http.MethodGet, "/api/v1/workflows", nil, &wfs); err != nil {
		return "failed to list workflows: " + err.Error(), true
	}
	out := make([]map[string]any, 0, len(wfs))
	for _, wf := range wfs {
		names := make([]string, 0, len(wf.Labels))
		for _, l := range wf.Labels {
			names = append(names, l.Name)
		}
		out = append(out, map[string]any{
			"id":         wf.ID,
			"is_default": wf.IsDefault,
			"name":       wf.Name,
			"labels":     names,
		})
	}
	return marshal(out)
}

func (c *Client) createTask(args json.RawMessage) (string, bool) {
	var a struct {
		Title                  string            `json:"title"`
		Description            string            `json:"description"`
		Type                   string            `json:"type"`
		RepoID                 string            `json:"repo_id"`
		WorkflowID             string            `json:"workflow_id"`
		Label                  string            `json:"label"`
		RelatedRepoIDs         []string          `json:"related_repo_ids"`
		ReferenceDesignTaskIDs []string          `json:"reference_design_task_ids"`
		Children               []json.RawMessage `json:"children"`
	}
	_ = json.Unmarshal(args, &a)
	if a.Title == "" {
		return "title is required", true
	}
	if a.RepoID == "" {
		return "repo_id is required (call list_repos to find it)", true
	}
	if a.Label == "" {
		a.Label = "work"
	}

	// workflow_id is optional: when omitted, the backend applies the board's
	// default workflow (the one named "Default", else the alphabetically-first
	// workflow).
	payload := map[string]any{
		"title":       a.Title,
		"description": a.Description,
		"type":        a.Type,
		"repo_id":     a.RepoID,
		"label":       a.Label,
	}
	if a.WorkflowID != "" {
		payload["workflow_id"] = a.WorkflowID
	}
	if len(a.RelatedRepoIDs) > 0 {
		payload["related_repo_ids"] = a.RelatedRepoIDs
	}
	if len(a.ReferenceDesignTaskIDs) > 0 {
		payload["reference_design_task_ids"] = a.ReferenceDesignTaskIDs
	}
	if len(a.Children) > 0 {
		payload["children"] = a.Children
	}
	var created struct {
		ID             string   `json:"id"`
		Label          string   `json:"label"`
		RelatedRepoIDs []string `json:"related_repo_ids"`
		Children       []struct {
			ID       string `json:"id"`
			RepoID   string `json:"repo_id"`
			RepoName string `json:"repo_name"`
			Title    string `json:"title"`
			Label    string `json:"label"`
		} `json:"children"`
		PossibleDuplicates []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"possible_duplicates"`
	}
	if status, err := c.do(http.MethodPost, "/api/v1/tasks", payload, &created); err != nil {
		return fmt.Sprintf("create_task failed (%d): %s", status, err.Error()), true
	}
	msg := fmt.Sprintf("Created task %s on label %q.", created.ID, created.Label)
	if len(created.PossibleDuplicates) > 0 {
		msg += " possible_duplicates (open tasks that look similar; the task was still created):"
		for _, d := range created.PossibleDuplicates {
			msg += fmt.Sprintf("\n- %s: %s", d.ID, d.Title)
		}
	}
	if len(created.RelatedRepoIDs) > 0 {
		msg += "\nAlso touches repos: " + strings.Join(created.RelatedRepoIDs, ", ")
	}
	if len(created.Children) > 0 {
		msg += "\nChildren:"
		for _, ch := range created.Children {
			repo := ch.RepoName
			if repo == "" {
				repo = ch.RepoID
			}
			msg += fmt.Sprintf("\n- %s (%s): %s on label %q", ch.ID, repo, ch.Title, ch.Label)
		}
	}
	return msg, false
}

func (c *Client) listTasks(args json.RawMessage) (string, bool) {
	var a struct {
		Q      string `json:"q"`
		Label  string `json:"label"`
		RepoID string `json:"repo_id"`
		Type   string `json:"type"`
		Limit  int    `json:"limit"`
	}
	_ = json.Unmarshal(args, &a)
	if a.Limit <= 0 {
		a.Limit = 50
	}
	if a.Limit > 200 {
		a.Limit = 200
	}
	qs := url.Values{}
	for k, v := range map[string]string{"q": a.Q, "label": a.Label, "repo_id": a.RepoID, "type": a.Type} {
		if v != "" {
			qs.Set(k, v)
		}
	}
	qs.Set("limit", strconv.Itoa(a.Limit))

	var tasks []struct {
		ID               string          `json:"id"`
		Title            string          `json:"title"`
		Type             string          `json:"type"`
		Label            string          `json:"label"`
		RepoID           string          `json:"repo_id"`
		ActiveAgentRunID *string         `json:"active_agent_run_id"`
		Paused           bool            `json:"paused"`
		GitState         string          `json:"git_state"`
		PrURL            string          `json:"pr_url"`
		UpdatedAt        string          `json:"updated_at"`
		BlockReason      json.RawMessage `json:"block_reason,omitempty"`
	}
	if _, err := c.do(http.MethodGet, "/api/v1/tasks?"+qs.Encode(), nil, &tasks); err != nil {
		return "failed to list tasks: " + err.Error(), true
	}
	return marshal(tasks)
}

func (c *Client) getRunLogs(args json.RawMessage) (string, bool) {
	var a struct {
		TaskID string `json:"task_id"`
		RunID  string `json:"run_id"`
		Limit  int    `json:"limit"`
	}
	_ = json.Unmarshal(args, &a)
	if a.TaskID == "" {
		return "task_id is required", true
	}
	if a.RunID == "" {
		var task struct {
			CurrentAgentRunID *string `json:"current_agent_run_id"`
		}
		if _, err := c.do(http.MethodGet, "/api/v1/tasks/"+url.PathEscape(a.TaskID), nil, &task); err != nil {
			return "failed to load task: " + err.Error(), true
		}
		if task.CurrentAgentRunID == nil {
			return "task has no runs yet", true
		}
		a.RunID = *task.CurrentAgentRunID
	}
	if a.Limit <= 0 {
		a.Limit = 100
	}
	if a.Limit > 500 {
		a.Limit = 500
	}
	var logs []struct {
		Timestamp string `json:"timestamp"`
		Type      string `json:"type"`
		Content   string `json:"content"`
	}
	path := fmt.Sprintf("/api/v1/tasks/%s/runs/%s/logs?limit=%d", url.PathEscape(a.TaskID), url.PathEscape(a.RunID), a.Limit)
	if _, err := c.do(http.MethodGet, path, nil, &logs); err != nil {
		return "failed to get run logs: " + err.Error(), true
	}
	return marshal(map[string]any{"run_id": a.RunID, "logs": logs})
}

func (c *Client) getDiff(args json.RawMessage) (string, bool) {
	id, errMsg := taskArg(args)
	if errMsg != "" {
		return errMsg, true
	}
	var d struct {
		Branch string `json:"branch"`
		Diff   string `json:"diff"`
	}
	if _, err := c.do(http.MethodGet, "/api/v1/tasks/"+url.PathEscape(id)+"/diff", nil, &d); err != nil {
		return "failed to get diff: " + err.Error(), true
	}
	if d.Diff == "" {
		return fmt.Sprintf("No changes yet on branch %q.", d.Branch), false
	}
	return truncate(fmt.Sprintf("Branch %s:\n%s", d.Branch, d.Diff)), false
}

func (c *Client) replyToRun(args json.RawMessage) (string, bool) {
	var a struct {
		TaskID  string `json:"task_id"`
		RunID   string `json:"run_id"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(args, &a)
	if a.TaskID == "" || strings.TrimSpace(a.Message) == "" {
		return "task_id and message are required", true
	}
	if a.RunID == "" {
		var task struct {
			ActiveAgentRunID *string `json:"active_agent_run_id"`
		}
		if _, err := c.do(http.MethodGet, "/api/v1/tasks/"+url.PathEscape(a.TaskID), nil, &task); err != nil {
			return "failed to load task: " + err.Error(), true
		}
		if task.ActiveAgentRunID == nil {
			return "task has no active run waiting for a reply", true
		}
		a.RunID = *task.ActiveAgentRunID
	}
	var res struct {
		RunID string `json:"run_id"`
	}
	path := fmt.Sprintf("/api/v1/tasks/%s/runs/%s/reply", url.PathEscape(a.TaskID), url.PathEscape(a.RunID))
	if status, err := c.do(http.MethodPost, path, map[string]any{"message": a.Message}, &res); err != nil {
		return fmt.Sprintf("reply_to_run failed (%d): %s", status, err.Error()), true
	}
	return fmt.Sprintf("Reply sent; the agent continues in run %s.", res.RunID), false
}

func (c *Client) steerRun(args json.RawMessage) (string, bool) {
	var a struct {
		TaskID  string `json:"task_id"`
		RunID   string `json:"run_id"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(args, &a)
	if a.TaskID == "" || strings.TrimSpace(a.Message) == "" {
		return "task_id and message are required", true
	}
	if a.RunID == "" {
		var task struct {
			ActiveAgentRunID *string `json:"active_agent_run_id"`
		}
		if _, err := c.do(http.MethodGet, "/api/v1/tasks/"+url.PathEscape(a.TaskID), nil, &task); err != nil {
			return "failed to load task: " + err.Error(), true
		}
		if task.ActiveAgentRunID == nil {
			return "task has no active run to steer", true
		}
		a.RunID = *task.ActiveAgentRunID
	}
	var res struct {
		Status string `json:"status"`
		RunID  string `json:"run_id"`
	}
	path := fmt.Sprintf("/api/v1/tasks/%s/runs/%s/steer", url.PathEscape(a.TaskID), url.PathEscape(a.RunID))
	if status, err := c.do(http.MethodPost, path, map[string]any{"message": a.Message}, &res); err != nil {
		return fmt.Sprintf("steer_run failed (%d): %s", status, err.Error()), true
	}
	return fmt.Sprintf("Steering note sent; run %s is being interrupted and a follow-up run will continue with it.", a.RunID), false
}

// transition drives approve/reject, which share a body shape.
func (c *Client) transition(args json.RawMessage, action string, allowTarget bool) (string, bool) {
	var a struct {
		TaskID  string `json:"task_id"`
		Note    string `json:"note"`
		ToLabel string `json:"to_label"`
	}
	_ = json.Unmarshal(args, &a)
	if a.TaskID == "" {
		return "task_id is required", true
	}
	body := map[string]any{"note": a.Note}
	if allowTarget && a.ToLabel != "" {
		body["to_label"] = a.ToLabel
	}
	var t struct {
		Label string `json:"label"`
	}
	if status, err := c.do(http.MethodPost, "/api/v1/tasks/"+url.PathEscape(a.TaskID)+"/"+action, body, &t); err != nil {
		return fmt.Sprintf("%s_task failed (%d): %s", action, status, err.Error()), true
	}
	return fmt.Sprintf("Task %s is now on %q.", a.TaskID, t.Label), false
}

func (c *Client) moveTask(args json.RawMessage) (string, bool) {
	var a struct {
		TaskID  string `json:"task_id"`
		ToLabel string `json:"to_label"`
		Note    string `json:"note"`
	}
	_ = json.Unmarshal(args, &a)
	if a.TaskID == "" || a.ToLabel == "" {
		return "task_id and to_label are required", true
	}
	var t struct {
		Label string `json:"label"`
	}
	body := map[string]any{"to_label": a.ToLabel, "note": a.Note}
	if status, err := c.do(http.MethodPatch, "/api/v1/tasks/"+url.PathEscape(a.TaskID)+"/label", body, &t); err != nil {
		return fmt.Sprintf("move_task failed (%d): %s", status, err.Error()), true
	}
	return fmt.Sprintf("Task %s is now on %q.", a.TaskID, t.Label), false
}

func (c *Client) archiveTask(args json.RawMessage) (string, bool) {
	a := struct {
		TaskID   string `json:"task_id"`
		Archived *bool  `json:"archived"`
	}{}
	_ = json.Unmarshal(args, &a)
	if strings.TrimSpace(a.TaskID) == "" {
		return "task_id is required", true
	}
	archived := a.Archived == nil || *a.Archived
	var t struct {
		Archived bool `json:"archived"`
	}
	body := map[string]any{"archived": archived}
	if status, err := c.do(http.MethodPatch, "/api/v1/tasks/"+url.PathEscape(a.TaskID)+"/archive", body, &t); err != nil {
		return fmt.Sprintf("archive_task failed (%d): %s", status, err.Error()), true
	}
	if t.Archived {
		return fmt.Sprintf("Task %s is archived.", a.TaskID), false
	}
	return fmt.Sprintf("Task %s is unarchived.", a.TaskID), false
}

// getRaw passes an API response body through as the tool result.
func (c *Client) getRaw(path, tool string) (string, bool) {
	var raw json.RawMessage
	if _, err := c.do(http.MethodGet, path, nil, &raw); err != nil {
		return tool + " failed: " + err.Error(), true
	}
	return truncate(string(raw)), false
}

// --- REST helpers ---

// do sends one request (JSON body when payload is non-nil) and decodes a 2xx
// JSON response into out. It returns the HTTP status alongside any error so
// callers can surface the backend's status code.
func (c *Client) do(method, path string, payload, out any) (int, error) {
	var body []byte
	contentType := ""
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return 0, err
		}
		body, contentType = data, "application/json"
	}
	respBody, status, err := c.send(method, path, contentType, body)
	if err != nil {
		return status, err
	}
	if out != nil {
		if err := json.Unmarshal(respBody, out); err != nil {
			return status, err
		}
	}
	return status, nil
}

// send performs one request with an optional raw body and returns the 2xx
// response body; a non-2xx status becomes an error carrying the backend's
// message.
func (c *Client) send(method, path, contentType string, body []byte) ([]byte, int, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, c.BaseURL+path, r)
	if err != nil {
		return nil, 0, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, fmt.Errorf("%s", apiError(respBody))
	}
	return respBody, resp.StatusCode, nil
}

// apiError pulls the {"error": "..."} message the backend returns, falling back
// to the raw body.
func apiError(body []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		return e.Error
	}
	return strings.TrimSpace(string(body))
}

func marshal(v any) (string, bool) {
	data, err := json.Marshal(v)
	if err != nil {
		return "failed to encode result: " + err.Error(), true
	}
	return truncate(string(data)), false
}

func truncate(s string) string {
	if len(s) <= maxResultBytes {
		return s
	}
	// Cutting at a byte offset can split a UTF-8 sequence; drop the fragment.
	return strings.ToValidUTF8(s[:maxResultBytes], "") + fmt.Sprintf("\n… [truncated, %d bytes total]", len(s))
}
