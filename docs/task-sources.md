# Task Sources — Issue Import (GitHub; Gitea not supported yet)

> **Gitea is not supported yet.** The Gitea code exists but is incomplete and
> unsupported. Known problems: PR review comments are not ingested, PR
> checks/signals can be misread, and private HTTPS clones can fail.
> **Auto-merge is disabled on Gitea repos**: the server refuses it whatever the
> repo's `auto_merge_mode` is. Do not rely on Gitea.

Tasks are normally created by hand on the board, but they can also be
**imported from an external tracker**. **GitHub Issues** is the
supported source. A Gitea Issues importer also exists in the code, but Gitea
is not supported yet. A
background poller (`internal/tasksource`) sweeps every repo that has issue
sync enabled, creates a board task for each matching open issue, and keeps
existing tasks in step with their issue afterwards — see
[Keeping imported tasks in sync](#keeping-imported-tasks-in-sync).

Internally, issue import, PR-state sync (`internal/ghsync`), and PR
creation/write-back all go through a `Forge` interface
(`internal/forge`) rather than talking to a specific provider directly.
GitHub (via its REST API, `internal/ghclient`) and Gitea (via its REST API,
`internal/forge/gitea`) are the two implementations in the code. GitHub is the supported one;
Gitea is experimental and not supported yet. The seam exists so an additional self-hosted
forge (e.g. GitLab) can be added as another `forge.Forge` implementation
without changing `tasksource`/`ghsync`/write-back themselves. Tasks imported
from a given forge carry that forge's name in `tasks.source` (`"github"` or
`"gitea"`); `Importer.resolveSource` picks the right `Source` for each repo
per sweep based on which forge recognises its remote URL, so a single
importer handles repos on either forge side by side.

The (unsupported) Gitea integration is configured via environment variables rather than per-repo
UI fields, since which Gitea instance(s) exist is host-level configuration,
not something that varies per repo the way `issue_sync_label` does:

| Env var | Meaning |
|---|---|
| `GITEA_HOST` | **Gitea is not supported yet.** Enables the incomplete Gitea integration (a startup warning is logged; auto-merge is disabled for Gitea repos). Comma-separated host(s) this instance should recognise (e.g. `git.example.com` or `git.example.com,gitea.internal:3000`). With this unset, `GiteaIssues`/the Gitea `forge.Forge` are inert — no remotes match, and this is a safe no-op for anyone not running Gitea. |
| `GITEA_TOKEN` | A personal access token with repo read/write scope. |
| `GITEA_BASE_URL` | Optional override for the API base URL (defaults to `https://<first GITEA_HOST>`) — set this if the instance's API is reached at a different scheme/host/port than what appears in git remote URLs. |

See `internal/forge/gitea`'s package doc for the full detail on these.

These are passed through to the backend container by both `docker-compose.yml`
and `docker-compose.release.yml`, so set them in your shell or in the
repo-root `.env` file before running `./run.sh` / `./dev.sh`.

### Running the Gitea smoke test against a real instance

`internal/forge/gitea` is covered by ordinary httptest-server-backed unit
tests, which run as part of `go test ./...` with no external dependencies.
There is also an **opt-in** smoke test (`TestSmokeLiveInstance` in
`smoke_test.go`) that exercises the read-only surface (`AuthStatus`,
`ParseRepoName`, `ListOpenIssues`, `GetIssueComments`, `PRForBranch`,
`PRHead`) against a real, self-hosted Gitea instance. It never runs by
default — it's skipped unless explicitly opted into, so CI and local
`go test ./...` runs never require (or accidentally touch) a live Gitea
instance:

```bash
GITEA_SMOKE=1 \
GITEA_HOST=git.example.com \
GITEA_TOKEN=<token> \
GITEA_SMOKE_REPO=owner/repo \
go test ./internal/forge/gitea/... -run TestSmokeLiveInstance -v
```

Optionally set `GITEA_SMOKE_BRANCH` (defaults to `main`) to point
`PRForBranch`/`PRHead` at a specific branch. The test only performs
read-only calls — it never creates PRs, labels, or comments on the target
instance.

## Enabling it

Repos whose clone is not finished (still cloning, or failed) are skipped by issue import and PR review ingest until the clone succeeds.

Issue sync is configured **per repo** (Repos page in the UI, or the REST
API):

| Repo field | Meaning |
|---|---|
| `issue_sync_enabled` | `true` to turn the importer on for this repo |
| `issue_sync_label` | **Deprecated** (see [Intake routing rules](#intake-routing-rules) below) — only import open issues carrying this label (e.g. `agent-ok`). Empty = **all** open issues |

Two prerequisites are enforced when enabling:

1. **`remote_url`** must be set and point at a recognised forge — GitHub
   (issues fetched via the GitHub REST API; same auth as PR sync: `GH_TOKEN`/`GITHUB_TOKEN` or `gh auth login`
   or `GITHUB_TOKEN`), or (Gitea is not supported yet) a self-hosted Gitea instance whose host is listed
   in `GITEA_HOST` (see above).
2. **A workflow** must be assigned to the repo — imported issues become tasks
   in that workflow.

Via the API:

```bash
curl -X PATCH http://localhost:8080/api/v1/repos/<id> \
  -H "Content-Type: application/json" \
  -d '{"issue_sync_enabled": true, "issue_sync_label": "agent-ok"}'
```

## What gets imported

For each matching open issue the importer creates a task with:

- **title** — the issue title
- **description** — the issue body, plus an `Imported from <issue URL>` line
- **type** — a heuristic over the issue's labels: `bug`/`defect`/`regression`
  → `bug`; `chore`/`maintenance`/`dependencies`/`ci`/`refactor`/`cleanup` →
  `chore`; `spike`/`research`/`question`/`investigation` → `spike`; anything
  else → `feature`
- **label** — the repo workflow's human-gate label (the lowest `sort_order`
  `agent_ignore` label, or the first label if none is marked `agent_ignore`),
  same as manually created tasks, so nothing runs until a human moves the task
  into an agent-triggerable column. In the default workflow this is `not_ready`.
- **source / source_ref** — `github` / `owner/repo#123`, shown as a link back
  to the issue on the task detail page

Pull requests are never imported. Issues are fetched from the REST API
(`GET /repos/{owner}/{repo}/issues`, paginated), which *does* return pull
requests, so the importer drops any entry carrying a `pull_request` field.
The fetch is fully paginated — earlier versions capped it at 200 issues per
sweep and silently ignored the rest, which also meant reconciliation (below)
could mistake a truncated page for a closed issue.

New tasks for one repo's sweep are created inside a **single database
transaction** (one commit for the whole batch, not one per issue) and, if
any were created, a **single `task.created_bulk`** WebSocket event is
published for the repo instead of one `task.created` per issue (see
[websocket.md](websocket.md)). Both changes exist to keep a large first
import (or backlog catch-up) from repeatedly acquiring SQLite's write lock
and from flooding connected clients with one event — and one board refetch —
per issue.

## Intake routing rules

Issue import, and separately [cron schedules](task-templates.md#recurring-schedules),
both create tasks. Before intake rules, the only shaping either path could do
was land the task on the workflow's gate label (issue import) or a single
fixed `target_label` (schedules) — there was no way to say "an issue labeled
`bug` from repo X should get the triage template, priority 1, and start on
`work` instead of the gate." Intake rules (`/settings/intake-rules`, "Intake Rules" in
Settings) close that gap: a small match→apply table evaluated at
task-creation time for the `issue`, `schedule` and `webhook` sources (see [Intake webhooks](#intake-webhooks-signed-inbound-events)).

Rules are evaluated **first-match-wins**, in `sort_order` (then `created_at`)
order — the first *enabled* rule whose match conditions all hold applies, and
no rule after it is considered. This mirrors how the dispatcher walks agent
config `matchConfigs`.

**Match on:** source (`issue`, `schedule`, or `webhook` — `manual`/`subtask` are valid
values in the schema for forward-compatibility but not currently evaluated by
any code path), repo, incoming labels (any-of, case-insensitive), a Go
regexp against the title and/or body, and the issue's author association
(`OWNER`/`MEMBER`/`COLLABORATOR`/`CONTRIBUTOR`/`NONE`, any-of). Every
match field left empty matches "any" for that dimension; all specified
fields must hold together (AND across fields, OR within a list).

**Apply:** a template (supplies `type`, and the template's own description is
prepended to the composed issue description — the issue's own **title**
always wins, since an imported task must stay identifiable against its
source), a priority, a target label, a workflow override, and/or a per-task
cost budget (`max_cost_usd`). Every apply field left unset means "leave the
caller's existing default" — a rule only has to say what it actually wants
to change.

`apply_template_id` only applies to `issue`-sourced matches. A scheduled
task is always shaped from the schedule's own template (the one a human
picked when creating the schedule, see
[task-templates.md](task-templates.md)) — there is no "apply a different
template on top of the schedule's own" semantics to fall back to. A rule
with `match_source: "schedule"` and `apply_template_id` set is rejected at
create/update time (400) rather than silently doing nothing; the scheduler
also logs a warning and ignores it defensively in the unlikely case a rule
reaches it in that shape anyway (e.g. a direct database edit).

The matched rule's id is recorded on the task (`matched_rule_id`, surfaced on
the task detail page as "Intake rule") so "why did this task land here with
this label/priority" is answerable from the task itself, rather than
requiring rule-table archaeology.

### The auto-start safety gate

This is the single most important behaviour to understand before using
target-label overrides. Imported issues normally land on the workflow's
human-gate label (the lowest-`sort_order` `agent_ignore` label) specifically
so a human reviews and promotes the task before an agent ever runs on it —
that review step is the mitigation for imported issue *bodies* being
untrusted, attacker-influenced input (an issue can contain anything; treat it
the same way you'd treat any other externally-supplied text reaching an
agent's context).

A rule that sets `apply_target_label` to anything other than that gate label
**removes that mitigation** — the created task can start running unattended,
on content nobody has looked at. This is useful (it's the main reason to want
target-label overrides at all), but it is only permitted when the rule *also*
restricts `match_author_assoc` to a non-empty list drawn exclusively from
`OWNER`, `MEMBER`, `COLLABORATOR` — i.e. only issues from people who already
have write access to the repo can skip the human gate. The API rejects
(400) any rule that would combine an agent-triggerable target label with a
missing or untrusted author-association constraint, the UI blocks submitting
such a rule client-side with an inline warning, and the importer itself
defensively re-checks and falls back to the gate label (logging a warning)
if a rule somehow reaches it in an unsafe shape (e.g. a direct database
edit). This is enforced in exactly one place in the code
(`intake.AutoStartAllowed`) so the rule can never be re-implemented
inconsistently.

Cron schedules do **not** go through this gate: a schedule's `target_label`
is already a human-configured, validated value (see
[task-templates.md](task-templates.md)), not third-party content, so the
concern this gate exists for doesn't apply there. Concretely, a rule with
`match_source: "schedule"` may set `apply_target_label` to any
agent-triggerable label without an author-association constraint — the API
does not require one for schedule-sourced rules, and the UI does not show
the auto-start warning or block saving in that case. (Requiring an author
association on a schedule rule would be nonsensical: a schedule firing has
no author to check.) A rule's `target_label` for a matched schedule only
takes effect when the schedule's own `target_label` is left empty — the
schedule's own setting always wins when
present.

### Preview

The rule editor's "Preview matches" button evaluates a rule (saved or still
being edited) against the repo's most recently imported tasks (up to 50),
using the exact same matcher (`intake.Match`) the importer and scheduler
call at runtime, so what's previewed is guaranteed to match what actually
happens. It previews against already-imported task history rather than
making a live forge API call, so a repo with no import history yet previews
as empty.

### Relationship to `issue_sync_label`

`issue_sync_label` is now **deprecated** but still honoured for one more
release; it is not being replaced by rules in a single migration because the
two mechanisms operate at different points in the pipeline:

- `issue_sync_label` narrows the **fetch** — it controls which issues the
  importer's API query asks the forge for in the first place.
- Intake rules only run **after** fetch, on issues that were already going
  to be imported — they control how a fetched issue is *shaped* (template,
  priority, label, workflow, cost), not whether it's imported at all.

Concretely: for a repo that still has `issue_sync_label` set, that setting
continues to decide *what gets imported*; any matching rule decides *how the
resulting task looks*. The two layer rather than compete. This is
deliberate — making rules the sole gatekeeper for *what* gets imported would
mean a repo previously scoped to (say) `bug`-labeled issues would suddenly
start importing every open issue the moment a `bug`-matching rule replaced
its `issue_sync_label`, which is very much not what an operator moving from
one to the other would expect. A migration converts every repo's existing
`issue_sync_label` into an equivalent enabled rule
(`match_source: issue`, `match_repo_id: <repo>`, `match_labels: ["<label>"]`)
automatically, so the two mechanisms don't have to be reconciled by hand —
but until `issue_sync_label` is removed in a future release, clearing it on
a repo that still wants the same set of issues imported means adding an
equivalent fetch-time mechanism yourself (there isn't one yet); don't clear
it expecting the generated rule alone to keep the same issues out.

## Deduplication

`(source, source_ref)` is unique across tasks (enforced by a partial unique
index), so an issue is only ever imported **once**. A second sweep doesn't
create a duplicate task — it updates the existing one instead, subject to the
policy in the next section. Closing the issue or finishing the task does not
cause a re-import.

**Deleting** an imported task while its issue is still open and still
matches the filter *will* re-import it on the next sweep. To keep an issue
off the board, remove the filter label from the issue (or close it) instead
of deleting the task.

## Polling interval

The importer sweeps on a fixed interval, configurable via the
`ISSUE_SYNC_INTERVAL` env var / `issue_sync_interval` YAML key (Go duration
syntax, default `60s`).

## Keeping imported tasks in sync

Import is not a one-shot copy. Each sweep does three things beyond creating
tasks for new issues:

1. **Field updates** — an issue whose title, body, or labels changed upstream
   has those changes written to its task.
2. **Reconciliation** — a task whose issue no longer appears in the fetch (it
   was closed, or lost the filter label) is flagged rather than left sitting on
   the board indefinitely.
3. **Comment ingestion** (opt-in) — the issue's comment thread is read onto the
   task and passed to the agent as untrusted context.

All three are governed per repo:

| Repo field | Default | Meaning |
|---|---|---|
| `issue_sync_update_policy` | `gate` | When upstream field/comment changes are applied. `gate` = only while the task is still on the workflow's human-gate label; `always` = at any label; `never` = never |
| `issue_sync_gone_action` | `flag` | What happens when the issue closes or stops matching the filter. `flag` = record it only; `archive` = also archive the task; `move` = also move it to `issue_sync_gone_label` |
| `issue_sync_gone_label` | _(empty)_ | Destination label when the action is `move`. Required when setting `move` |
| `issue_comment_sync_enabled` | `0` | `1` to ingest the issue's comment thread |

#### Edits made in the board are kept

For every imported task the importer records a baseline: the shaped title,
description and type it last applied (set when the task is created and
whenever a held edit is applied or discarded). Each sweep compares the freshly
shaped issue text with the baseline, per field:

- Unchanged issue text: the task is left alone, whatever people edited. This
  covers edits in the UI, the API, MCP tools and intake-assistant answers.
- Changed issue text, field still equal to the baseline: the new text is
  applied (subject to `issue_sync_update_policy`).
- Changed issue text, field edited on the task too: nothing is overwritten.
  The new text is held as a pending source edit (apply or discard, as below).
  Fields that did not conflict still apply, so an issue title change lands
  even when only the description was edited.
- Applying or discarding a held edit moves the baseline to the issue text it
  came from, so the same text is not offered again.
- Changing an intake rule or template changes the shaped text without an issue
  change; it is treated like an issue change, so edits are protected the same
  way.
- Tasks imported before baselines existed have none. If the task matches the
  shaped text the baseline is recorded silently; if it differs, the issue text
  is held and the task is not overwritten.


#### Block after approval

Once a human has approved a task, an edit to the source issue no longer
overwrites the task's title, description or type, whatever
`issue_sync_update_policy` says (it matters in practice for `always`, which
would otherwise let anyone who can edit the issue change what an agent does
after a human signed off). A task counts as approved when its label history
contains a human-triggered move off a human-gate label (an `agent_ignore` label,
or a non-terminal label whose every outgoing transition is human-triggered; the
same rule as the Needs-you panel's "Decide" section). If the history cannot be read the
task is treated as approved. Before approval, behaviour is exactly as described
above.

Instead the importer stores the text it would have written (including any
intake-rule or template shaping) in the `task_source_pending` table, logs it at
info level, and publishes `task.updated`. The task then carries
`source_pending_update` (`title`, `description`, `type`, `created_at`) on
`GET /tasks` and `GET /tasks/{id}`, and the task detail page shows a notice
"The source issue changed, but this task was edited here" with the current and new text.
The Needs-you panel lists it under "Decide". A human then chooses:

- `POST /api/v1/tasks/{id}/source-update/apply` writes the held text to the task
  and clears it.
- `DELETE /api/v1/tasks/{id}/source-update` discards it. The same upstream text
  is not held again; a further edit is. If the issue is edited back to match
  the task, the held edit is dropped automatically.

Both return the task, or `409` when nothing is pending. A newer edit replaces an
unapplied one. Comment ingestion is unaffected.

```bash
curl -X PATCH http://localhost:8080/api/v1/repos/<id> \
  -H "Content-Type: application/json" \
  -d '{"issue_sync_update_policy": "gate", "issue_sync_gone_action": "flag", "issue_comment_sync_enabled": true}'
```

### Field updates and the freeze policy

On a sweep, a task's `title`, `description`, and `type` are compared against
its issue and rewritten when they differ — so an edited issue body propagates,
and relabelling an issue `bug` → `chore` upstream updates the task's type
through the same label heuristic used at import. Nothing else is touched: the
task's label, archived flag, and write-back state are never changed by a field
update.

The default `gate` policy exists because the board and the issue can both be
edited, and there is no sensible automatic merge when they disagree. Under
`gate`, upstream wins only while the task is still parked on the human-gate
label — untouched by a human and not yet picked up by an agent — which covers
the common case of an issue being refined before work starts. Once the task
moves, it's frozen and the board is authoritative. Set `always` if you'd rather
upstream keep winning, or `never` to make import a pure one-shot copy.

An unset or unrecognized value reads as `gate`.

### Reconciliation of closed or unlabeled issues

Each sweep also asks the reverse question: which previously-imported tasks for
this repo did *not* appear in the fetch? Since only open, filter-matching
issues come back, a closed issue — or one whose filter label was removed —
simply drops out, which is how it goes unnoticed.

Those tasks get `source_state = "gone"`, surfaced on the task detail page as a
warning badge beside the issue link. The repo's `issue_sync_gone_action` then
decides whether anything further happens.

The default is deliberately to **flag and stop**. An agent may be mid-run, and
a closed issue is not always a cancelled one — someone may have closed it by
mistake, or as a duplicate that still needs the work. Flagging makes the
situation visible and lets a human decide.

Three guarantees hold regardless of the configured action:

- **A task with an active agent run is only ever flagged**, never archived or
  moved, even under `archive` or `move`. It's re-evaluated on the next sweep
  once the run finishes.
- **Reconciliation never deletes a task or clears its `source`/`source_ref`.**
  It only sets state and optionally archives or moves, so the re-import
  behavior described under [Deduplication](#deduplication) is unchanged.
- **The flag is reversible.** If the issue is reopened or regains the filter
  label, the next sweep clears `source_state` automatically.

One caveat worth knowing: reconciliation infers "gone" from absence, so if a
GitHub call ever succeeds while returning nothing (an auth scope change, for
instance), every imported task for that repo would be flagged in one sweep.
With the default `flag` action that's cosmetic and self-correcting on the next
successful sweep. It's a reason to prefer `flag` over `archive`/`move` unless
you have a specific need.

### Issue comment ingestion

The issue thread is where clarification usually happens *before* work starts,
and it was previously invisible: PR review comments are ingested (see the
section below, which is subject to the same write-access filter as this one),
but nothing ever read the source issue. With
`issue_comment_sync_enabled`, each sweep reads the issue's comments into
`task_source_comments` (deduped by GitHub comment id), shows them on the task
detail page, and renders them into the agent's prompt under a
`SOURCE ISSUE COMMENTS` section.

Two filters apply, and both matter:

- **Write access only.** A comment is ingested only when its GitHub
  `author_association` is `OWNER`, `MEMBER`, or `COLLABORATOR`. Comments from
  outside contributors and drive-by accounts are skipped.
- **Our own write-backs are dropped.** Comments carrying the
  `<!-- agent-task-editor:writeback -->` marker this system posts are filtered
  out, so an agent never reads its own "a PR has been opened" notice back as
  human input.

Ingestion follows the same `issue_sync_update_policy` as field updates, so by
default comments stop flowing once the task leaves the gate label.

**This is a prompt-injection surface, and it is off by default for that
reason.** Without comment sync, injecting text into an agent prompt requires
filing or editing an issue that matches the sync filter. With it, anyone who
can comment on a synced issue can get text in front of an agent — a much lower
bar on a public repo, which is why ingestion is limited to authors with write
access. The rendered prompt section states explicitly that its contents are
data rather than instructions, wraps them in untrusted-content markers, and
strips the closing marker from every comment body so a comment can't forge the
delimiter and escape into trusted prompt context. Source comments are also
never passed to the MCP sidecar the way review comments are — there is no
resolve loop for them. See the notes on prompt trust boundaries in issue #79.

### Repeated events and the prompt budget

An intake webhook event whose dedupe key points at an open task is added to
that task as a source comment. If the same content arrives again it is counted
instead of stored again: the comment shows "seen N times, last at ..." (fields
`repeat_count` and `last_seen_at` on the comment). A repeat of the event that
created the task is counted on one "Same event as the task description."
comment. A repeat with different content is kept as a new comment.

The prompt has a budget for comments (24 KiB for the section, 4 KiB per
comment). Human comments come first, then automatic ones (intake webhooks and
`[bot]` accounts), each newest first; long comments are shortened and a line
says how many were left out. The full thread stays on the task page. If the
whole prompt is still over the 120 KiB command-line limit, the run escalates to
`waiting_human` with reason `prompt_too_large`, naming the biggest part; it is
not retried.

## Status write-back

Alongside issue import, a repo can opt in to writing task status back to the
GitHub issue an imported task originated from — so people watching the
tracker get a signal that an agent is already working on it, without having
to check the board.

| Repo field | Meaning |
|---|---|
| `issue_writeback_enabled` | `true` to turn write-back on for this repo's imported tasks |
| `issue_writeback_label` | Label applied when a task first leaves the human-gate label. Empty (default) = `agent-in-progress`. Must already exist on the GitHub repo. |

Only one prerequisite is enforced when enabling write-back:

1. **`remote_url`** must be set and point at GitHub, same as issue sync —
   write-back uses the GitHub REST API (same auth as import/PR sync).

Write-back is **independent of `issue_sync_enabled`** at the API/DB level —
you can enable one without the other. In practice they're used together,
since write-back only ever applies to tasks with a `source`/`source_ref`
(i.e. tasks the importer created); manually created tasks are never written
back to, even if they happen to reference an issue in their description.

Via the API:

```bash
curl -X PATCH http://localhost:8080/api/v1/repos/<id> \
  -H "Content-Type: application/json" \
  -d '{"issue_writeback_enabled": true}'
```

### Triggers

Three independent triggers fire the write-back actions below. Each is
best-effort: a failed GitHub API call is logged and swallowed, never surfaced to
the human clicking a button or blocking a background sweep.

1. **Task leaves the human-gate label** (optional intermediate signal) — the
   first time a task's label moves off the workflow's human-gate label (the
   lowest `sort_order` `agent_ignore` label — `not_ready` in the default
   workflow), agent- or human-triggered, the source issue gets a label via
   `gh issue edit --add-label <label>`. The label is **configurable per
   repo** via `repos.issue_writeback_label` (`PATCH /repos/{id}` with
   `{"issue_writeback_label": "..."}`, or the "In-progress label" field on
   the Repos page under the "Issue write-back" checkbox); an unset/blank
   value falls back to the default `agent-in-progress`
   (`writeback.InProgressLabel`). Either way, the label — default or
   custom — **must already exist on the GitHub repo**: if it doesn't, the
   GitHub API call fails — this is logged and ignored, and (unlike the two
   triggers below) is **not retried**: this is explicitly the optional
   signal, and retrying a call that's already failed on every future
   sweep/transition forever is worse than an occasional missed label.
2. **PR opened** — the first time a task gets a non-empty `pr_url`, the
   source issue gets a comment linking the PR
   (`gh issue comment --body "..."`).
3. **PR merged** — the first time a task's `git_state` becomes `pr_merged`,
   the source issue is closed with a comment linking the merged PR
   (`gh issue close --comment "..."`).

Triggers #2 and #3 fire from every code path that can move a task into that
state: the background `ghsync` PR-status sweep, the `POST
/tasks/{id}/pr` (`CreatePR`) and `POST /tasks/{id}/github-status`
(`GitHubStatus`) handlers, and — for the merged trigger only — the manual
`PATCH /tasks/{id}/git-state` (`UpdateGitState`) override, since a human
marking a task `pr_merged` by hand should still close the issue. Both are
safe to call unconditionally on every state (re)write, since the underlying
DB flag (see below) makes repeat calls a no-op; a failed GitHub API call leaves the
flag unset, so the next sweep or handler call naturally retries.

### Idempotency

What's already been written back is tracked on the **task row**, not by
scraping the issue's existing comments — three flags
(`writeback_in_progress_sent`, `writeback_pr_commented`, `writeback_closed`)
that each get set once their corresponding action has succeeded and never
reset. This is cheaper than an extra `gh issue view --comments` call on every
sweep, and survives a human editing or deleting the marker comment on
GitHub.

Because the flags live on the task row, **deleting an imported task and
letting it re-import** (see the Deduplication section above) resets them —
the new task row starts with all three flags unset. If the source issue
already carries an old marker comment from the deleted task, a second PR
against the re-imported task can produce a duplicate-looking comment/label
sequence on the same GitHub issue. This is a known, accepted edge case, in
the same spirit as the existing re-import caveat above — avoid deleting
imported tasks with write-back enabled once they have PR activity.

Comments posted by this feature include an HTML comment marker
(`<!-- agent-task-editor:writeback -->`) so a human glancing at the issue can
tell an agent-task-editor write-back apart from their own comments. This
marker plays no role in idempotency (which is DB-flag based, not
comment-scraping based) — it's purely for human legibility.

## Merged PRs finish the task

When the sweep (or a webhook) first sees a task's PR as merged, it deletes the
local branch and worktree and moves the task to its workflow's terminal label
(the first one in column order). The move is a forced move recorded in the
label history as "Forced move: PR merged", so it works even when the workflow
has no transition from the task's current column to the terminal one. It also
releases a run left waiting on a human, for example a fix-up run started after
a CI failure that the merge made moot. A task with a run still pending or
running is left where it is, the same as a manual move would be refused.
Nothing moves if the task is already on a terminal label or the workflow has
none.

## Review any PR (review-only)

An opt-in, per-repo path that gets an agent review posted on pull requests ATE
did not write. Off by default (`pr_review_enabled`); set on the repo edit form.

- **Filters.** Author association allowlist (default OWNER, MEMBER,
  COLLABORATOR; empty or unknown is rejected), optional forge label, skip
  drafts (default on). Bot authors and `ate-` head branches are always skipped.
- **Trigger.** GitHub `pull_request` webhook (subscribe to *Pull requests*)
  plus a polling sweep fallback. Gitea is not supported yet (polling only); draft comes from the
  `draft` field or a `WIP:`/`Draft:` title prefix, association from
  collaborator/owner checks.
- **Dedupe and re-review.** One task per PR (`source=github_pr`; `gitea_pr` exists but Gitea is not supported yet,
  `source_ref=owner/repo#N`). A new head commit moves the finished task back to
  `pr-review` and posts a new review listing resolved earlier findings.
- **Workflow.** Seeded "PR review": `pr-review` (agent) -> `done`, plus
  `needs-attention`. Create an agent config for label `pr-review` (not
  `review`, which is the Default workflow's human gate).
- **Comment-only, no push.** Reviews are COMMENT-type only. Review tasks never
  push or create PRs, and ghsync and write-back skip them.
- **Idempotent posting.** Via the outbox (`pr_review_post`) with a hidden
  `<!-- ate-pr-review:ID -->` marker checked before posting. Inline anchor
  failure falls back to a body-only review, then a single comment.
- **Untrusted content.** Title, body and diff are fenced (ADR 0014). The agent
  reports through the `submit_pr_review` MCP tool; otherwise run notes are used.

## PR review / GitHub Actions feedback ingestion

This is the reverse direction of the loop above: instead of writing task
status *to* GitHub, `internal/ghsync`'s sweep reads GitHub PR reviews, inline
review comments, check-run results, and merge-conflict status back *into* the
task, for any task with a branch and an open PR — not just imported ones.

On every sweep, for each task with a resolved PR number, the syncer:

1. **Fetches inline review comments** (`GET /repos/{repo}/pulls/{n}/comments`,
   paginated) and inserts any not already ingested (deduped by the GitHub
   comment id) as `task_review_comments` rows tagged `source: "github"`,
   `external_id: "<github comment id>"`. These flow through the exact same
   path as comments left in-app: the `OPEN REVIEW COMMENTS` prompt section on
   the next dispatch, and the MCP `resolve_comment` tool / API resolve
   endpoint to close them out.
2. **Fetches reviews** (`GET /repos/{repo}/pulls/{n}/reviews`) and, for any
   `CHANGES_REQUESTED` review submitted after the last-seen cursor, appends
   its body to a feedback block.
3. **Fetches failed/cancelled checks** (check runs + commit statuses for the head SHA)
   and, if the set of failing check names differs from what was last
   surfaced for the current head commit, appends their names/links to the
   same feedback block.
   For GitHub Actions checks that are `fail` (not cancelled), the job is also
   looked up (`GET /repos/{repo}/actions/jobs/{job_id}`, id parsed from the
   check's details URL) for the failed step names, and its log
   (`.../logs`) is reduced to an excerpt: the failing step's lines before
   `##[error]`, preferring test-failure lines (`--- FAIL`, `FAIL `, `×`,
   `_test.go:NN:`, `Error:`), with timestamps and ANSI codes stripped. It is
   capped at 6 KB per check and 12 KB total and fenced as
   `--- BEGIN CI LOG EXCERPT (untrusted command output) ---` / `--- END CI LOG EXCERPT ---`.
   This happens once per new failure set (never on repeat sweeps). A fetch
   failure, a non-GHA link, or a Gitea repo (not supported yet) falls back to the link-only form.
   The token needs `actions:read` (fine-grained PATs: "Actions: read");
   without it the log call 403s and feedback stays link-only.
4. **Checks whether the PR still merges cleanly** into its base branch
   (the single-PR `mergeable`/`base.ref` fields, folded into the head-SHA call
   the ingestion cursor already makes, so it costs no extra request)
   and appends a resolve-the-conflict note to the same block the first time a
   conflict is seen. See "Merge conflict detection" below.
5. If that combined block is non-empty, it's **appended** (not overwritten)
   to the task's current agent run's `Feedback` column — read-modify-write,
   so it never clobbers a note a human already left via Reject. This is the
   same column rendered under the `FEEDBACK FROM PRIOR REVIEW:` prompt
   section on the run's next dispatch.
   Ingested feedback is cleared once a later run that was handed it succeeds.

**Write access only.** Both inline review comments (step 1) and reviews (step
2) are ingested only from an author whose GitHub `author_association` is
`OWNER`, `MEMBER`, or `COLLABORATOR` — exactly the same filter, for exactly
the same reason, as [Issue comment ingestion](#issue-comment-ingestion)
above. An outside contributor can comment on (or request changes on) any
public repo's PR without write access to it; without this filter, that text
would land verbatim in the `OPEN REVIEW COMMENTS` / `FEEDBACK FROM PRIOR
REVIEW:` prompt sections — regions the agent is explicitly told to treat as
trusted instructions to act on — and, with `pr_review_auto_transition_enabled`
also on, could re-dispatch the agent against that content with no human in
the loop. Feedback and comments from authors without write access are
**dropped entirely, not fenced**: they never reach `task_review_comments` or
the run's `Feedback` column at all. Each drop is logged
(`ghsync: skipping ... from author without write access`) so an operator can
see why expected feedback didn't show up. Gitea (not supported yet), which has no
`author_association`-equivalent API field, derives the same COLLABORATOR/NONE
classification via a per-author collaborator-status check, mirroring how it
already does this for issue comments.

### Tracking / fresh-cycle-on-push

A per-task row in `task_pr_review_state` tracks a cursor (last-seen review
submission timestamp, a fingerprint of the last-surfaced failing checks, the
head commit + base branch a conflict was last surfaced at) plus the PR's head
commit SHA as of the last sweep. Re-sweeps only surface
reviews/checks newer than the cursor, so feedback is never duplicated across
sweeps.

When the PR's head SHA changes — i.e. the agent pushed a new commit — the
cursor resets, so reviews/checks against the new commit start a fresh
feedback cycle rather than being silently suppressed by the old cursor.
Already-ingested inline review comments are **not** purged or reset on a
push; they stay wherever they are until resolved (matching how locally-left
open review comments already behave across runs).

Every fetch is best-effort and independent: a GitHub API failure fetching reviews,
say, is logged and swallowed and does not prevent comments or checks from
still being ingested that sweep, mirroring the write-back error-handling
style above.

### Merge conflict detection

A PR that merged cleanly when it was opened can start conflicting later
without the task's branch changing at all — someone else merged something
into the base branch first. Because the sweep re-reads every non-terminal
PR-bearing task on each interval, it notices:

- **The task row** carries `pr_mergeable`: `mergeable`, `conflicting`,
  `unknown`, or empty before the first check. It's written only when the
  verdict changes, and each change publishes a
  [`task.pr_mergeable_changed`](websocket.md#taskpr_mergeable_changed) WS
  event; the board and task detail views render a conflict marker from it.
  `GET /tasks/{id}/github-status` refreshes it on demand too.
- **The agent** gets a feedback line telling it to update the branch against
  the latest base branch, resolve the conflicted files, and push.

`unknown` is normal and transient rather than an error: GitHub computes the
test merge asynchronously after every push to either branch, so a freshly
pushed PR reports `UNKNOWN` for a few seconds. Nothing is surfaced to the
agent on an `unknown` verdict, and the conflict cursor is left alone — that
way a verdict flapping `conflicting -> unknown -> conflicting` doesn't read
as a brand-new conflict each time.

The feedback is deduped on `"<head sha>|<base ref>"`, so:

| Situation | Surfaced again? |
|---|---|
| Same conflict, next sweep | No — already told the agent |
| Agent pushed, still conflicting | Yes — the resolution attempt failed |
| PR retargeted to a different base, still conflicting | Yes |
| Went `mergeable`, then conflicts again at the same commit | Yes — the cursor is cleared on a clean verdict |
| PR merged or closed while conflicting | No — the verdict is recorded, but a closed PR is nobody's problem |

### Auto-transition (opt-in)

| Repo field | Meaning |
|---|---|
| `pr_review_auto_transition_enabled` | `1` to auto-move a task back to work when new PR feedback lands |

The move is recorded in label history with trigger `human`, actor `pr-feedback-sync` and note `GitHub PR review feedback ingested`. Gate backtests, autonomy rule proposals and escape detection do not count it as a human rejection.

### Auto-merge when green (opt-in)


If a task already sits on a terminal label and its open PR is blocked by failed checks or a merge conflict, ghsync routes it to the PR fixer instead of leaving it stalled; see [Auto-merge in workflows.md](workflows.md#auto-merge).
By default the pipeline ends at "PR open" and you merge yourself. A repo can opt in to letting ATE merge the PR:

| Repo field | Meaning |
|---|---|
| `auto_merge_mode` | `off` (default) or `when_green` |
| `auto_merge_method` | `squash` (default), `merge` or `rebase` |
| `auto_merge_without_approval` | `false` (default, also for existing repos). `true` = merge PRs without anyone reviewing them: auto-merge proceeds at a human review gate without approval |

Auto-merge is GitHub-only: on a Gitea repo (not supported yet) it never runs, whatever the repo setting, and the task shows reason `forge_unsupported` ("Auto-merge is not available: Gitea is not supported yet"). Auto-merge is per repo (there is no per-label switch). It is re-evaluated whenever the task's PR state is refreshed (GitHub webhook, or the polling fallback), never in its own loop. A PR is merged only when **all** of these hold: the PR was opened for the task's branch and is open; it is not a draft and the forge reports it mergeable (no conflicts); every check on the head commit has passed (none pending or failed); no reviewer's latest decisive review is "changes requested"; the task has no live agent run and is not paused, archived or marked `always_ask`; and the task is where its workflow considers the PR ready. Concretely: a task sitting at a human review gate does not merge until it is approved (`awaiting_approval`, "waiting for your approval"), unless the repo enables `auto_merge_without_approval`. Approving moves the task on (normally to a terminal label, which counts as ready), after which an already-green PR merges, and a PR that turns green later merges too. A task in a working stage (an agent can still act on it) never merges (`in_progress`). After Request changes (or any other human decision that sends the task back) it does not merge until it has passed through review again (`rejected`), with or without `auto_merge_without_approval`. In a workflow without human gates the task is ready once it reaches a terminal label (or a label with no outgoing transitions), so a PR opened on an earlier agent label now waits until then. A PR-fixer reroute (a red PR on a terminal task) puts the task back in a working stage, so it needs approval again after the fix. The outbox re-checks all of this right before calling the forge, so a merge queued earlier cannot go through after a rejection. A repo that reports no checks at all is treated as having no CI after a ~3 minute grace period.

The merge goes through the side-effect outbox and is pinned to the evaluated head SHA, so a push between the check and the merge fails safely and is simply re-evaluated. If the forge refuses (branch protection, a required review) the failure is not retried: it shows in **Needs you** with the forge's message and Retry/Dismiss. CI failures and conflicts keep flowing through the PR-feedback path above. After the merge, the normal merged-PR sync moves the task to its terminal label and cleans up. The merge is recorded in label history with trigger `human` and reserved actor `auto-merge` (also reserved in `API_TOKENS`); like `pr-feedback-sync` it is not counted as a human decision.

Task Detail, the board card and the review header show "Auto-merge when green" with the blocking reason (for example "waiting for your approval") while the PR is not yet eligible.

**Change sets (ADR 0041 stage 6).** For a foreign child (a child in a different repo than its parent) two more conditions apply, both read from stored facts (no cross-repo forge call):

- **Order.** Merge order comes from `task_dependencies` edges between the children of one parent (the same edges the PR bodies render). The PR waits (`change_set_order`, "waiting for X to merge first") until every non-archived predecessor's PR is merged (`git_state` `pr_merged`). A predecessor in the parent's own repo (a home child) counts as merged when the **parent's** PR is merged, since its work lands through that PR. The parent's own PR is not gated in this stage.
- **Sibling red.** While any other foreign sibling's PR is closed unmerged, or its latest recorded checks at the current head failed, the PR is not auto-merged (`change_set_sibling_failed`). This reports before the order reason.

Both are blocking reasons shown like the others on Task Detail and the board card. The outbox merge re-checks them. Single-repo tasks and top-level tasks are unaffected.

> **Warning:** with no `verify_command`, or with a gate upstream on Auto, a PR can be opened and merged with no human involved. The repo edit form warns about both.

By default, newly-ingested PR feedback is surfaced in the prompt but the task
stays wherever a human put it — someone still has to click Reject (or
whatever the workflow's manual transition is) to send it back to an agent.
Setting `pr_review_auto_transition_enabled: true` on the repo skips that click:
the first time a sweep ingests new feedback for a task (a changes-requested
review, a new inline comment, a newly-failing check, or a newly-detected merge
conflict), the task is
transitioned along its workflow's "failure" human-transition path — the same
destination label a manual Reject would use. If no such transition is
defined from the task's current label, or the transition is otherwise
invalid (e.g. the task moved concurrently), this is logged and skipped; a
human can always still transition the task by hand. Requires `remote_url`,
same as issue write-back.

If the task's current label sets `pr_feedback_label`, the task moves to that label instead of the failure-path target (same actor and note in history). The workflow must have a `human` or `both` transition from the label to it (enforced on save). Board Reject is unaffected.

```yaml
labels:
  - name: review
    pr_feedback_label: pr-fix
transitions:
  - {from: review, to: pr-fix, trigger: human}
```

See [workflows.md](workflows.md).

Via the API:

```bash
curl -X PATCH http://localhost:8080/api/v1/repos/<id> \
  -H "Content-Type: application/json" \
  -d '{"pr_review_auto_transition_enabled": true}'
```

### Replying on review threads

Opt-in per repo, next to the other write-back settings (repo edit form, or
`review_reply_enabled` / `review_reply_resolve_enabled` on `PATCH /repos/{id}`;
both default off):

```sh
curl -X PATCH http://localhost:8080/api/v1/repos/<id> \
  -H 'Content-Type: application/json' \
  -d '{"review_reply_enabled": true, "review_reply_resolve_enabled": false}'
```

When an agent resolves an ingested review comment (the `resolve_comment` MCP
tool), ATE replies on the originating review thread with the agent's
resolution note, prefixed `**Agent (agent-task-editor):**`, capped at 1000
characters, plus the short SHA of the pushed head. Details:

- Only comments with a forge `source`/`external_id` that an **agent** resolved
  get a reply; comments made in ATE's diff viewer and human-resolved comments
  are untouched.
- The reply is posted through the side-effect outbox (`review_reply`) only once
  the task's branch head is on the PR; until then the effect retries with
  backoff (a failed effect shows on the task and can be retried), so a reply
  never points at code that is not on the PR.
- Each comment gets exactly one reply in its lifetime
  (`task_review_comments.reply_posted_at`), so retries never double-post.
- With `review_reply_resolve_enabled`, the thread is also marked resolved
  (GitHub, via GraphQL). This is best-effort: a failure is logged, not retried.
- Gitea (not supported yet) has no reply-in-thread API, so the reply is a PR conversation comment
  referencing the review comment id, and threads are never resolved.
- ATE's replies are recognised (recorded reply id, or a hidden marker in the
  body) and never re-ingested as review feedback.

### Change-set PR cross-links (multi-repo)

PRs that belong to a multi-repo change set (ADR 0041) are cross-linked so
reviewers see they belong together. A task is in a change set when it is a
foreign child, a home child of a parent that has a live foreign child, or such
a parent. Single-repo PRs (no foreign children) are unchanged.

- **Content.** The PR body gets a generated "Part of change set" section: the
  parent title and a board link, one line per member (repo, title, PR URL or
  "not opened yet", "(this PR)" on the current one), and the intended merge
  order when dependency edges between the children define one. Links are plain
  URLs, (Gitea is not supported yet).
- **Board link.** Built from `NOTIFY_BASE_URL` with the same rule as notification links (`<site>/tasks/tasks/<parent id>`; see Getting started).
  Without it the section shows the parent task id instead of a link.
- **Markers.** The section sits between `<!-- ate:change-set:begin -->` and
  `<!-- ate:change-set:end -->`. Text outside the markers is never touched;
  edits inside are overwritten. Titles are sanitised so they cannot break the
  markers.
- **Keeping siblings current.** When a task's PR opens, every member that has a
  PR (including itself) gets a `change_set_links` side effect through the
  outbox. It reads the PR body, replaces the section and edits the PR only if
  the result differs, so retries and duplicates are no-ops. A forge outage
  retries with backoff and never blocks the task. Known limit: a PR a human
  opens by hand is only linked once a sibling's PR opens through ATE.
- **Fallback.** If the forge refuses the edit (401/403/404/422) or the markers
  in the body are malformed, ATE posts one comment carrying a hidden marker
  (never a second one). That comment is not updated later; the board link
  shows the current state.
- A human edit racing the read-modify-write of the body could be lost (small window).

#### Merge order and partial merges

Merge order is the dependency edges between the children (e.g. the client depends on the API). Auto-merge enforces it (see above). **Manual merges are never blocked**, but a foreign child with an open PR whose predecessor has not merged shows a "Merge after: ..." warning next to its PR link (Task Detail) and on the board card; the Task API exposes it as `merge_order_pending` (always an array).

**Partial merge.** When at least one foreign child's PR is merged and at least one other has failed, the **parent** gets a needs-me entry with reason `change_set_partial` (listing which PRs merged and which did not), a `task.needs_human` event (reason `change_set_partial`, empty `run_id`) and the usual `needs_human` outbound webhook. The definition lives in one place (`internal/needsme`). A child counts as **failed** when it is not archived, sits on a terminal label, and either its PR was closed unmerged, or its PR never landed and its push / PR-creation side effect failed permanently. Nothing is stored: the entry is derived, so it clears by itself when you **rerun** the child (move it back to a work label; the usual feedback loop) or **close** it (archive it). The event is edge-triggered and deduplicated in memory, so after a server restart a still-partial parent can announce once more; the needs-me list is unaffected.

**Accepted risk.** ATE never reverts merged work and has no revert helper. If the API side merged and the client side failed, the repos stay out of sync until a human resolves it. Mitigation: make the first-merged side backward compatible (for example, merge the API change that accepts both old and new clients first) and encode that order with a dependency edge, so ATE merges that side first and an out-of-sync window is harmless.

**Known limits.** Rerunning a child whose PR was closed relies on the existing closed-PR behaviour (the terminal push is skipped while `git_state` is `pr_closed`, and closed PRs are not polled); if a rerun cannot open a fresh PR, reopen the PR on the forge or archive the child. A manual `git-state` edit announces the partial state but leaves `merge_status` to the next PR sync.

## GitHub webhook (optional)

By default `ghsync` polls GitHub every `GITHUB_SYNC_INTERVAL` (30s). A webhook
makes PR state (merged/closed, reviews, comments, CI results) refresh within a
couple of seconds of the event instead. Polling is never turned off: it is the
fallback for missed deliveries. While webhooks are arriving (one received in
the last 10 minutes) the sweep simply runs at 4x its normal interval.

**Error back-off.** The sweep decides once per repo, before visiting its tasks, whether the repo is in back-off. Only repo-wide errors (bad or missing token, a rate limit, repo not found, the forge unreachable, or a 403 from the basic PR lookup) stop the repo early and back it off, honouring the forge's rate-limit reset time (up to 1h). A task that fails by itself gets its own growing wait (up to 15 minutes) and does not delay the repo's other tasks; if every visited task fails the repo backs off too, and any success clears it. Webhook refreshes ignore both waits. `ate_ghsync_repos_backed_off` counts repos skipped in a sweep because of repo back-off. A 403 from reviews, review comments or checks (for example a fine-grained token without the Checks permission) is not repo-wide: only that call is skipped, for every task in the repo, for 30 minutes. It is logged once with the missing permission, then retried; PR state and merges are still picked up at the normal pace. 401, rate limits and an unreachable forge still stop the repo from any call. While checks or reviews cannot be read, auto-merge waits with reason `checks_unreadable` / `reviews_unreadable`.

Setup:

1. Pick a random secret and set `GITHUB_WEBHOOK_SECRET` on the backend
   (`.env` is passed through by both compose files). While it is unset the
   route returns 404.
2. In the GitHub repo (or org) go to **Settings > Webhooks > Add webhook**:
   - **Payload URL:** `https://<your-host>/api/v1/github/webhook` directly to
     the backend, or `https://<your-host>/tasks/api/v1/github/webhook` behind
     the bundled frontend nginx (its `/tasks/api/` location already proxies it;
     no nginx change is needed). GitHub must be able to reach this URL, so it
     usually needs a public hostname or tunnel.
   - **Content type:** `application/json` (form-encoded is rejected with 415).
   - **Secret:** the same value as `GITHUB_WEBHOOK_SECRET`.
   - **Events:** "Let me select individual events": **Pull requests**,
     **Pull request reviews**, **Pull request review comments**,
     **Issue comments**, **Check suites**, **Check runs**, **Statuses**.
3. If no `API_TOKEN`/`API_TOKENS` is set, the DNS-rebinding Host check applies
   to this route too; add the public hostname to `ALLOWED_HOSTS`.
4. Check **Recent Deliveries** in GitHub: a `ping` returns 200, real events
   202 (or 204 for ignored actions).

How it behaves: the route is outside bearer auth (GitHub cannot send the
token) and authenticated only by the `X-Hub-Signature-256` HMAC-SHA256 of the
body, compared in constant time; bad or missing signatures get 401. Bodies are
capped at 2 MB. The payload is used only to find the affected tasks (same
repository plus PR number, head branch, or head SHA); the actual state is
re-fetched through the same forge call and code path the poller uses, so a
spoofed or stale field cannot change task state. Responses are immediate and
the refresh runs in the background. Repeated `X-GitHub-Delivery` IDs are
dropped, and bursts of events for one task coalesce into a single refresh
(2s debounce). The `ate_github_webhook_events_total{event,result}` metric
counts deliveries.

Gitea is not supported yet and has no equivalent receiver.

## Intake webhooks (signed inbound events)

Outside systems (CI red on main, an error tracker, a security scanner,
Dependabot) can create board tasks by POSTing signed JSON events to an
**intake endpoint**. Create endpoints in Settings → Intake Rules → "Webhook
endpoints" (or via `/intake-endpoints`, see [api.md](api.md)).

```
POST /api/v1/intake/<endpoint_id>
Content-Type: application/json
X-ATE-Signature-256: sha256=<hex HMAC-SHA256 of the raw body, keyed with the endpoint secret>
```

The route is outside bearer auth (the sender can't hold your API token); the
HMAC, compared in constant time, is the authentication.

```bash
BODY='{"alert":{"title":"CI failed on main","url":"https://ci.example/run/1","id":"run-1"}}'
SIG=$(printf '%s' "$BODY" | openssl dgst -sha256 -hmac "$SECRET" | sed 's/^.* //')
curl -X POST http://localhost:8080/api/v1/intake/<endpoint_id> \
  -H 'Content-Type: application/json' -H "X-ATE-Signature-256: sha256=$SIG" -d "$BODY"
```

Responses: `201 {task_id, created}`, `200 {task_id, deduped}`, `400` (bad JSON or
not an object), `401` (missing/bad signature), `403` (endpoint disabled),
`404`, `413` (body over 256 KB), `415` (not `application/json`), `422` (no
workflow resolvable), `429` (rate limit, with `Retry-After`).

### Secret

The secret (`whsec_…`) is generated server-side and shown **once** on create
(and on "Rotate secret", which invalidates the old one immediately). It is never
returned by GET/LIST. Because HMAC verification needs the raw key, it is stored
in plaintext in the database (like provider env secrets), so protect your DB
and backups accordingly.

### Limits

256 KB body, `application/json` only, and 30 authenticated requests per
minute per endpoint (fixed one-minute window; requests with a bad signature do
not use the budget).

### Templates

`title_template`, `description_template` and `dedupe_key_template` use a tiny
`{{path.to.field}}` substitution (a leading dot, `{{.alert.title}}`, is
accepted; numeric segments index arrays, e.g. `{{items.0.name}}`). There are no
functions, conditionals or loops, so templates cannot execute anything.
Missing fields render as empty; objects/arrays render as compact JSON. Each
substituted value is capped at 4 KB; the title at 200 characters (newlines are
flattened), the description at 16 KB, the dedupe key at 512 bytes; templates
themselves are limited to 4 KB. An empty title falls back to
`Intake event: <endpoint name>`; an empty description template uses the
pretty-printed payload.

### Dedupe

If `dedupe_key_template` renders to a non-empty key matching an **open**
(non-archived, non-terminal-label) task from the same endpoint, no new task is
created: the event is appended to that task as an untrusted source comment
(shown to agents inside the same "untrusted external content" fence used for
imported issue comments). Once the task is archived or reaches a terminal label,
the next event creates a fresh task.

### Routing and safety

Created tasks have `source = "webhook"` and run through
[intake routing rules](#intake-routing-rules) with `match_source: webhook`
(title/body patterns match the rendered title and description; there are no
labels or author association). Payload text is untrusted, so tasks land on the
workflow's human-review gate label by default. Only the endpoint's own
`target_label` (set by an admin, like a schedule's) can start a task on an
agent-triggerable label. A rule's `apply_target_label` is honored only if it is
the gate label: webhook events have no author association, so the auto-start
check always fails closed. Rules may still set priority, cost budget,
template (type) and workflow.

## Task intake assistant

Whatever the source (UI, API, board MCP, issue import, intake webhook or schedule), new tasks get two layers of triage before an agent spends a planning run on them. Neither blocks creation, moves a task, edits it or archives it.

**1. Possible duplicates (deterministic, no model call).** `possible_duplicates` on `GET /tasks/{id}` and on the create response lists open, non-archived tasks in the same repo with a similar title/description. The measure is the Jaccard index of normalised token sets (lower-cased, filler words dropped, light plural/`-ing`/`-ed` stemming; a title alone or title plus the first 400 characters of the description): a match needs a score of at least 0.5 and at least 2 shared tokens. It is computed on read and never stored. The New Task modal shows "Possibly the same as: ..." links via the debounced `GET /tasks/similar?repo_id=&q=`; the board MCP `create_task` result lists them too.

**2. Assistant check (optional, off by default).** Choose a provider config under Settings > Intake rules > Task intake assistant (`PUT /settings/intake-assistant`) and enable it. Run it from the Intake card on a parked task ("Check task") or `POST /tasks/{id}/intake-check`; with "auto check" on, tasks that sit on a parked (`agent_ignore`) label such as `not_ready` are checked automatically within about a minute of creation. The model reads the task (fenced as untrusted data, ADR 0014) plus the repo's active lessons in a scratch directory with shell commands denied, like rule proposals, and returns a verdict (`ready` or `needs_detail`), up to 3 questions, a suggested type, a suggested workflow (only when several exist) and which duplicate candidates really are duplicates. The latest result and its cost are stored per task (`GET /tasks/{id}/intake-check`). The Intake card offers an inline answer box per question (appends to the description), one-click Apply for the suggested type and "Archive as duplicate"; the board card shows a "needs detail" chip, which is not part of the needs-you count.

### Recipe webhooks

The `ci-red-main` and `error-tracker-alert` [automation recipes](task-templates.md#automation-recipes)
create an intake endpoint, a `match_source: webhook` rule scoped to the repo (it matches the
rendered title and attaches the recipe's template), and the template itself. Titles,
descriptions and dedupe keys use the safe `{{path}}` renderer described above.

**CI red on the default branch** — payload fields `repository`, `branch`, `workflow`, `sha`,
`actor`, `run_url`; dedupe key `ci-red:{{repository}}:{{branch}}`, so while main stays red every
further failure is appended as an untrusted comment on the open task. Paste-ready GitHub Actions
step (the install result fills in the URL; add the endpoint secret as the repo secret
`ATE_INTAKE_SECRET`):

```yaml
- name: Report CI failure to Agent Task Editor
  if: failure() && github.ref == 'refs/heads/main'
  env:
    ATE_INTAKE_URL: https://ate.example.com/api/v1/intake/<endpoint-id>
    ATE_INTAKE_SECRET: ${{ secrets.ATE_INTAKE_SECRET }}
  run: |
    body=$(jq -nc \
      --arg repository "$GITHUB_REPOSITORY" --arg branch "$GITHUB_REF_NAME" \
      --arg workflow "$GITHUB_WORKFLOW" --arg sha "$GITHUB_SHA" --arg actor "$GITHUB_ACTOR" \
      --arg run_url "$GITHUB_SERVER_URL/$GITHUB_REPOSITORY/actions/runs/$GITHUB_RUN_ID" \
      '{repository:$repository,branch:$branch,workflow:$workflow,sha:$sha,actor:$actor,run_url:$run_url}')
    sig=$(printf '%s' "$body" | openssl dgst -sha256 -hmac "$ATE_INTAKE_SECRET" -hex | sed 's/^.* //')
    curl -fsS -X POST "$ATE_INTAKE_URL" -H "Content-Type: application/json" \
      -H "X-ATE-Signature-256: sha256=$sig" --data-binary "$body"
```

**Error-tracker alert** — expects a Sentry-style body (`data.event.title`, `.culprit`, `.web_url`,
`.issue_id`, `.exception.values.0…`); dedupe key `sentry:{{data.event.issue_id}}`. Sentry signs
with its own header, so route deliveries through a small relay that re-signs the raw body with
the endpoint secret as `X-ATE-Signature-256` (the install result shows the snippet).

Recipe endpoints leave `target_label` empty, so tasks land parked on the human-review label.
