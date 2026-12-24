package handlers

import (
	"context"
	"fmt"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"net/http"
	"strconv"
	"strings"
)

// parseIfMatchRevision reads the record revision the client loaded from the
// If-Match header ("5", 5, W/"5"). present is false when the header is missing
// or "*" (no check, as MCP and scripts behave). ok is false (and a 400 has been
// written) when the value does not parse.
func parseIfMatchRevision(w http.ResponseWriter, r *http.Request) (rev int64, present, ok bool) {
	raw := strings.TrimSpace(r.Header.Get("If-Match"))
	if raw == "" || raw == "*" {
		return 0, false, true
	}
	raw = strings.TrimPrefix(raw, "W/")
	raw = strings.Trim(raw, `"`)
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		Err(w, http.StatusBadRequest, "If-Match must be a record revision number")
		return 0, false, false
	}
	return n, true, true
}

// writeStaleRevision answers 409 for a save made against an older revision.
// The body has no "stages" array, so it is not mistaken for a stage conflict.
func writeStaleRevision(w http.ResponseWriter, what string, current int64) {
	JSON(w, http.StatusConflict, map[string]any{
		"error":            fmt.Sprintf("This %s was changed since you loaded it", what),
		"code":             "stale_revision",
		"current_revision": current,
	})
}

// setETag sets the record revision as a strong ETag.
func setETag(w http.ResponseWriter, rev int64) {
	w.Header().Set("ETag", `"`+strconv.FormatInt(rev, 10)+`"`)
}

// The lock* helpers take SQLite's write lock with a no-op UPDATE as the first
// statement of the transaction (nothing is read first, so no stale snapshot and
// no SQLITE_BUSY_SNAPSHOT), then compare the stored revision with the one the
// client loaded. They write the 404/409/500 response and return false when the
// caller must stop. Because the lock is held until commit, the check and the
// write are atomic. Pass present=false to take the lock without a check.

func lockCheckWorkflow(ctx context.Context, tq *gen.Queries, w http.ResponseWriter, id string, rev int64, present bool) bool {
	n, err := tq.LockWorkflowRow(ctx, id)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return false
	}
	if n == 0 {
		Err(w, http.StatusNotFound, "workflow not found")
		return false
	}
	if !present {
		return true
	}
	cur, err := tq.GetWorkflow(ctx, id)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return false
	}
	if cur.Revision != rev {
		writeStaleRevision(w, "workflow", cur.Revision)
		return false
	}
	return true
}

func lockCheckRepo(ctx context.Context, tq *gen.Queries, w http.ResponseWriter, id string, rev int64, present bool) (gen.Repo, bool) {
	n, err := tq.LockRepoRow(ctx, id)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return gen.Repo{}, false
	}
	if n == 0 {
		Err(w, http.StatusNotFound, "repo not found")
		return gen.Repo{}, false
	}
	cur, err := tq.GetRepo(ctx, id)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return gen.Repo{}, false
	}
	if present && cur.Revision != rev {
		writeStaleRevision(w, "repo", cur.Revision)
		return cur, false
	}
	return cur, true
}

func lockCheckAgent(ctx context.Context, tq *gen.Queries, w http.ResponseWriter, id string, rev int64, present bool) (gen.AgentConfig, bool) {
	n, err := tq.LockAgentConfigRow(ctx, id)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return gen.AgentConfig{}, false
	}
	if n == 0 {
		Err(w, http.StatusNotFound, "agent config not found")
		return gen.AgentConfig{}, false
	}
	cur, err := tq.GetAgentConfig(ctx, id)
	if err != nil {
		Err(w, http.StatusInternalServerError, err.Error())
		return gen.AgentConfig{}, false
	}
	if present && cur.Revision != rev {
		writeStaleRevision(w, "agent", cur.Revision)
		return cur, false
	}
	return cur, true
}
