package boardtools

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Task dependencies: a task with an unsatisfied blocker is not dispatched to
// agents. These wrap the REST routes under /tasks/{id}/dependencies. Server
// validation text (cycle, cross-workflow, self-edge) is returned verbatim.

func init() {
	register(Tool{
		Name:        "list_dependencies",
		Description: "List a task's dependencies: blocked_by (tasks it waits on, each with satisfied=true once the blocker reached a terminal label) and blocking (tasks waiting on it). A task with an unsatisfied blocker is not dispatched to agents; humans can still move it.",
		InputSchema: obj(map[string]any{"task_id": str("Task ID")}, "task_id"),
		ReadOnly:    true,
		call: func(c *Client, args json.RawMessage) (string, bool) {
			id, errText := taskArg(args)
			if errText != "" {
				return errText, true
			}
			return c.getRaw("/api/v1/tasks/"+url.PathEscape(id)+"/dependencies", "list_dependencies")
		},
	})
	register(Tool{
		Name:        "add_dependency",
		Description: "Make a task wait on another: task_id will not be dispatched to agents until depends_on_task_id reaches a terminal label. Use it to queue multi-task work in order. Both tasks must be in the same workflow, the blocker's workflow needs a terminal label, and cycles and self-dependencies are rejected (the server's error text is returned).",
		InputSchema: obj(map[string]any{
			"task_id":            str("Task ID of the task that waits"),
			"depends_on_task_id": str("Task ID of the blocker it waits for"),
		}, "task_id", "depends_on_task_id"),
		call: (*Client).addDependency,
	})
	register(Tool{
		Name:        "remove_dependency",
		Description: "Remove a dependency so task_id no longer waits on the blocker. Idempotent: removing an edge that does not exist succeeds.",
		InputSchema: obj(map[string]any{
			"task_id":       str("Task ID of the task that waits"),
			"dependency_id": str("Task ID of the blocker to remove, i.e. the task_id of an entry in blocked_by from list_dependencies"),
		}, "task_id", "dependency_id"),
		call: (*Client).removeDependency,
	})
}

func (c *Client) addDependency(args json.RawMessage) (string, bool) {
	var a struct {
		TaskID    string `json:"task_id"`
		DependsOn string `json:"depends_on_task_id"`
	}
	_ = json.Unmarshal(args, &a)
	if strings.TrimSpace(a.TaskID) == "" || strings.TrimSpace(a.DependsOn) == "" {
		return "task_id and depends_on_task_id are required", true
	}
	body := map[string]any{"depends_on_task_id": a.DependsOn}
	if status, err := c.do(http.MethodPost, "/api/v1/tasks/"+url.PathEscape(a.TaskID)+"/dependencies", body, nil); err != nil {
		return fmt.Sprintf("add_dependency failed (%d): %s", status, err.Error()), true
	}
	return fmt.Sprintf("Task %s now depends on %s; it won't be dispatched until %s reaches a terminal label.", a.TaskID, a.DependsOn, a.DependsOn), false
}

func (c *Client) removeDependency(args json.RawMessage) (string, bool) {
	var a struct {
		TaskID string `json:"task_id"`
		DepID  string `json:"dependency_id"`
	}
	_ = json.Unmarshal(args, &a)
	if strings.TrimSpace(a.TaskID) == "" || strings.TrimSpace(a.DepID) == "" {
		return "task_id and dependency_id are required", true
	}
	if status, err := c.do(http.MethodDelete, "/api/v1/tasks/"+url.PathEscape(a.TaskID)+"/dependencies/"+url.PathEscape(a.DepID), nil, nil); err != nil {
		return fmt.Sprintf("remove_dependency failed (%d): %s", status, err.Error()), true
	}
	return fmt.Sprintf("Task %s no longer depends on %s.", a.TaskID, a.DepID), false
}
