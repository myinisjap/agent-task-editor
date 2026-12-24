# 0043 — Record revisions and If-Match for stale saves

Status: accepted

## Context
Editors send back whole records loaded earlier, so an older copy could overwrite newer changes (another tab, MCP). `updated_at` has one-second resolution and cannot detect two saves in the same second.

## Decision
- `agent_configs`, `workflows` and `repos` get an integer `revision` that every config write bumps in the same statement (no triggers: SQLite `RETURNING` does not show AFTER-trigger writes).
- Clients send the revision they loaded as `If-Match`. It works for the YAML route (body is YAML) and matches the pricing endpoint. No header means no check, so MCP and scripts are unchanged.
- The check is atomic by lock-then-compare: the first statement of the write transaction is a no-op `UPDATE ... SET revision = revision` that takes SQLite's write lock; then the row is read, compared and written. This avoids sqlc extra-param problems (ADR 0020) and `SQLITE_BUSY_SNAPSHOT`.
- A stale save returns `409 {code: "stale_revision", current_revision}`; the UI keeps the draft and offers "Load the newer version" or "Save anyway" (re-sent with the current revision).
- Small actions use `PATCH /agents/{id}` (enabled, add/remove labels) so they change only their own field.

## Consequences
Every new write path on these tables must bump the revision (guarded by a test). Clone-status writes do not bump. Tasks have no revision; the task card sends only changed fields.
