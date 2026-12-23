# Design workflow: plan large changes with docs and mockups

Status: draft spec, not filed. Date: 2026-12-09. Updated with Josh's decisions: critic on by default, approved tasks start on `work`, dependencies enforced, approved designs are never reopened (new designs reference them), and multi-repo work is split per repo where possible.
Mockup of the review and approval screen: [mockup.html](mockup.html) (open it in a browser).

## 1. Summary

Add a **design** capability to ate. A task in a new "Design" workflow is worked by a designer agent that reads the repo and produces a **design package**: a markdown spec, self-contained HTML mockups, and a proposed breakdown into build tasks. The package lives in ate (not in the repo) and is revised through reject/feedback loops like any other stage. At the human approval gate the reviewer:

1. reads the docs and clicks through the mockups in a review pane that extends the Diff tab,
2. edits the proposed task list (include/exclude, edit text, order, dependencies, repo),
3. picks the build workflow the tasks go to (default from the design workflow's settings, e.g. Agent-filed) and the start label,
4. optionally ticks **Save design to repo** with a path, and
5. approves. Approval creates the build tasks atomically, links them back to the design, and (if asked) opens a docs PR with the design files.

The design task then sits on a terminal `approved` label and shows the progress of the build tasks it spawned.

### Non-goals (v1)

- No live collaborative editing of the docs inside ate. Humans steer with feedback and comments; the agent writes.
- No arbitrary-asset hosting. Mockups must be self-contained (inline CSS/JS, data-URI images).
- No auto-approval of design gates. Approval creates work, so it is always a human decision in v1.
- No cross-design dependencies (a new design can reference an approved one, see 3.1, but build tasks of different designs are not linked).

## 2. How it fits what exists today

| Need | Existing piece | How the design feature uses it |
|---|---|---|
| Stages, gates, feedback loops | Workflows, labels, transitions, approve/reject with `FEEDBACK FROM PRIOR REVIEW` | A seeded "Design" workflow. Reject goes back to `design` with the note as feedback. |
| Read the repo without changing it | Repo map's read-only scratch checkout of the default branch (`internal/repomap`) | The designer runs in the same kind of scratch checkout, not a task worktree. No branch, no PR, no merge-back. |
| Planning that does not write code | Planner agent config (`docs/agent-configs/planner-claude.yaml`), plan review mode in `ReviewLayout` | Designer prompt is modelled on the planner, but its output is files in an output dir instead of notes. |
| Review UI | Diff tab (`DiffReviewPane`, `FileDiffViewer`, `parseDiff`), `ReviewLayout` (≥1280px decision screen), `react-markdown` already in the bundle | New **Design** main tab with a file list like the diff, a markdown renderer, a sandboxed HTML viewer, and a revision diff that reuses `FileDiffViewer`. |
| Inline review comments | `useDiffComments`, `OPEN REVIEW COMMENTS` prompt section, `resolve_comment` tool | Same model, anchored to a design artifact path + line (markdown) or to the artifact as a whole (HTML). |
| Creating several tasks at once | `POST /tasks` with `children` (one transaction), dependency edges, file scopes | Approval uses the same transactional creation path, but creates **top-level** tasks in another workflow, linked by a new `design_task_id` instead of `parent_task_id`. |
| Opening a PR | `internal/prflow` (push branch, create/find PR) | The optional "save to repo" docs PR. |
| Screenshots | Preview capture (`agent/preview.go`, `GET /tasks/{id}/previews`, `PreviewStrip`) | Phase 5: thumbnails of each mockup at desktop and phone widths. |
| "Needs you" | `needsme` reasons, review popup | Design gate shows as `human_gate` with a design-specific summary (revision n, files, proposed task count). |

### Why not subtasks?

Subtasks (`parent_task_id`) are the wrong relationship for design → build:

- children use the **parent's workflow**; build tasks must go to a different workflow;
- depth is limited to 1, and build tasks must still be able to create their own subtasks;
- same-repo children merge back into the parent branch, but a design has no branch.

So the link is a separate nullable `tasks.design_task_id`, with its own rollup. Build tasks behave exactly like hand-filed tasks otherwise.

## 3. User flow

1. **File a design.** New Task → workflow "Design" (or board MCP `create_task` with the Design workflow id). Title + description of the large change. Optional: target repo(s), "Also touches" repos, attachments (screenshots, sketches) which already flow into prompts.
2. **Designer runs** on `design`. It may `request_human` with clarifying questions (existing flow). It ends with `signal_complete(success)` after writing the package.
3. **Critic runs** on `design-critique` (on by default). Failure sends it back to `design` with the critique as feedback.
4. **Human review** on `design-review`. The Design tab opens by default. The reviewer reads, comments, and either:
   - **Request changes** (Reject): note + open comments go to the designer; a new revision is produced. Revisions are kept and diffable.
   - **Approve**: opens the approval panel (section 7.3).
5. **After approval** the build tasks are created straight on `work` (no per-task planning stage: the design is the plan). Tasks with dependencies sit on `work`, muted with "blocked by N", and are only dispatched once every task they depend on is done (section 5.5). The design task moves to `approved` (terminal). Its overview shows the build tasks with their labels and PRs and an "n of m done" bar. Build task cards carry a "From design: <title>" chip, and their prompt includes a fenced DESIGN CONTEXT section.

### 3.1 Approved designs are final; follow-ups reference them

An approved design is never reopened. It stays on `approved` as the record of what was agreed and what was built from it.

- The API rejects any label change on a design task that is on its terminal label (409, "approved designs can't be reopened; start a new design from it"), including force-move. The UI hides Move and Rerun on approved designs.
- Instead, an approved design has a **New design from this** button (and the board MCP `create_task` accepts `reference_design_task_id`). It creates a new task in the Design workflow on `idea`, with the title prefilled ("Follow-up: <title>"), a description box for what should change, and a link to the referenced design.
- A design may reference several approved designs (for example to merge two directions). References must point at approved designs.
- The designer of the new task gets a read-only **REFERENCE DESIGN** prompt section per reference: the approved revision's `spec.md` (capped at 24 KiB) and file index, the referenced files copied read-only under `DESIGN_REF/<n>/` next to the output dir, and the state of each build task it produced (label, PR, merged or not), so the new design builds on what actually shipped.
- The new design starts with an empty output dir; copying files from the reference is the designer's choice.
- Both designs show the link: "Based on: <title>" on the new one, "Follow-up designs" on the old one.

## 4. Data model

New migration (next number after 105). All new tables cascade on task delete.

### 4.1 Workflow settings

Add to `workflows` (and to the workflow YAML):

| Column | Type | Meaning |
|---|---|---|
| `kind` | TEXT `build` \| `design`, default `build` | `design` turns on design ingest, the Design tab and the design approve path. |
| `design_target_workflow_id` | TEXT nullable | Default build workflow for approved tasks. Must be a `build` workflow. |
| `design_target_label` | TEXT nullable | Default start label in the target workflow. Seeded as `work`. Must exist there and not be terminal. |
| `design_save_path` | TEXT default `docs/designs/{slug}/` | Default repo path for "Save design to repo". `{slug}` and `{date}` placeholders, rendered with the existing safe template renderer in `internal/intake`. |

Validation on save: a `design` workflow must have exactly one label with `design_gate: true` (new label flag) whose success transition is human-only and lands on a terminal label. Autonomy on that gate is pinned to Always ask.

### 4.2 Design content

```sql
CREATE TABLE design_revisions (
  id           TEXT PRIMARY KEY,
  task_id      TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  run_id       TEXT REFERENCES agent_runs(id) ON DELETE SET NULL,
  number       INTEGER NOT NULL,            -- 1, 2, 3 … per task
  summary      TEXT NOT NULL DEFAULT '',    -- from signal_complete summary
  base_sha     TEXT NOT NULL DEFAULT '',    -- default-branch commit the designer read
  total_bytes  INTEGER NOT NULL DEFAULT 0,
  created_at   TEXT NOT NULL,
  UNIQUE (task_id, number)
);

CREATE TABLE design_artifacts (
  id           TEXT PRIMARY KEY,
  revision_id  TEXT NOT NULL REFERENCES design_revisions(id) ON DELETE CASCADE,
  path         TEXT NOT NULL,               -- relative, e.g. spec.md, mockups/review.html
  kind         TEXT NOT NULL,               -- markdown | html | image | text
  content      BLOB NOT NULL,
  size         INTEGER NOT NULL,
  sha256       TEXT NOT NULL,
  UNIQUE (revision_id, path)
);

CREATE TABLE design_proposed_tasks (
  id           TEXT PRIMARY KEY,
  revision_id  TEXT NOT NULL REFERENCES design_revisions(id) ON DELETE CASCADE,
  ordinal      INTEGER NOT NULL,            -- stable key inside the revision ("T1" = 1)
  title        TEXT NOT NULL,
  description  TEXT NOT NULL,
  type         TEXT NOT NULL DEFAULT 'feature',
  repo_id      TEXT,                        -- primary repo; null = design task's repo
  related_repo_ids TEXT NOT NULL DEFAULT '[]', -- JSON; non-empty only for a task that can't be split per repo
  depends_on   TEXT NOT NULL DEFAULT '[]',  -- JSON array of ordinals
  file_scope   TEXT NOT NULL DEFAULT '[]',  -- JSON array of globs (feeds the overlap guard)
  artifact_refs TEXT NOT NULL DEFAULT '[]', -- JSON array of artifact paths this task implements
  phase        TEXT NOT NULL DEFAULT '',    -- optional grouping shown in the UI
  UNIQUE (revision_id, ordinal)
);

CREATE TABLE design_approvals (
  id                  TEXT PRIMARY KEY,
  task_id             TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  revision_id         TEXT NOT NULL REFERENCES design_revisions(id),
  actor_id            TEXT NOT NULL,
  target_workflow_id  TEXT NOT NULL,
  target_label        TEXT NOT NULL,
  created_task_ids    TEXT NOT NULL,        -- JSON array, in ordinal order
  save_to_repo        INTEGER NOT NULL DEFAULT 0,
  save_path           TEXT NOT NULL DEFAULT '',
  save_status         TEXT NOT NULL DEFAULT 'none', -- none | pending | pr_open | merged | failed
  save_pr_url         TEXT NOT NULL DEFAULT '',
  save_error          TEXT NOT NULL DEFAULT '',
  note                TEXT NOT NULL DEFAULT '',
  created_at          TEXT NOT NULL
);

CREATE TABLE design_references (
  task_id            TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,  -- the new design
  referenced_task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE RESTRICT, -- an approved design
  revision_id        TEXT NOT NULL REFERENCES design_revisions(id),         -- the approved revision
  created_at         TEXT NOT NULL,
  PRIMARY KEY (task_id, referenced_task_id)
);

ALTER TABLE tasks ADD COLUMN design_task_id TEXT REFERENCES tasks(id) ON DELETE SET NULL;
ALTER TABLE tasks ADD COLUMN design_revision_id TEXT;
CREATE INDEX idx_tasks_design_task_id ON tasks(design_task_id);
```

Design comments reuse the diff comment table with two new nullable columns, `design_revision_id` and `artifact_path` (line stays the anchor for markdown; null line = whole-artifact comment).

### 4.3 Limits (config, with defaults)

- 50 files per revision, 2 MiB per file, 10 MiB per revision.
- Allowed extensions: `.md`, `.html`, `.png`, `.jpg`, `.svg` (served as image, never inline HTML), `.txt`, plus the reserved `tasks.yaml`.
- Keep the last 10 revisions per task in full; older ones keep only their markdown (log-retention style pruning, configurable).

## 5. Workflow stages

### 5.1 Seeded "Design" workflow

```
idea ──(human)──▶ design ──(agent, success)──▶ design-critique ──(agent, success)──▶ design-review
                    ▲                               │ (agent, failure)                 │ (human, failure)
                    └───────────────────────────────┴──────────────────────────────────┘
                                                                                       │ (human, success)
                                                                                       ▼
                                                                                   approved (terminal)
```

| Label | Flags | Worked by |
|---|---|---|
| `idea` | `agent_ignore` | nobody (backlog) |
| `design` | | Designer agent config |
| `design-critique` | | Design critic agent config (seeded enabled) |
| `design-review` | `agent_ignore`, `design_gate` | human |
| `approved` | `is_terminal` | nobody |

The critic is on by default: the seed creates and enables the critic agent config alongside the designer. Anyone who wants to skip it deletes the `design-critique` label in the graph editor (which reconnects `design` straight to `design-review`); if the label stays but its agent is disabled, the existing amber "No agent" chip shows on the Pipeline.

`kind: design`, `design_target_workflow_id` = the Default workflow (users point it at Agent-filed), `design_target_label` = `work`.

### 5.2 How a design run differs from a build run

The dispatcher branches on `workflow.kind == design` when preparing a run:

1. **Checkout**: a read-only scratch checkout of the repo's default branch at its current commit (reuse repomap's checkout helper). Multi-repo designs get one scratch checkout per related repo under the same parent dir. No worktree, no branch, no safety-net commit, no verify command, no PR.
2. **Output dir**: a fresh empty dir outside the checkout, passed as `DESIGN_OUT` in the agent env and named in the prompt. If the task already has a revision, it is pre-filled with the latest revision's files so the agent edits rather than rewrites.
3. **Ingest**: after the subprocess exits with success, the runner walks `DESIGN_OUT`, rejects symlinks, absolute or `..` paths, disallowed extensions and over-limit sizes, parses `tasks.yaml`, and writes a new `design_revisions` row with its artifacts and proposed tasks in one transaction. Ingest errors fail the run with a clear message (counts toward the consecutive-failure limit, same as verify failures). Nothing is ingested on `failure` or `request_human`.
4. **Prompt sections** added for design runs: `DESIGN OUTPUT CONTRACT` (dir, file rules, `tasks.yaml` schema), `CURRENT DESIGN` (file index of the previous revision), the usual `FEEDBACK FROM PRIOR REVIEW` and `OPEN REVIEW COMMENTS` (now with artifact paths), and optionally `DESIGN KIT` (5.3).

Writing to a dir instead of a new MCP tool keeps it provider-agnostic: opencode and antigravity, which have no sidecar, can still produce designs. It also keeps the ADR 0004 result-file contract unchanged.

### 5.3 Design kit (makes mockups look like the real app)

Optional per-repo setting `design_kit_paths` (globs, e.g. `frontend/src/index.css`, `frontend/tailwind.config.*`). The prompt lists them and tells the designer to inline the relevant tokens into mockups, so mockups use the real colours and spacing (ADR 0039 semantic tokens for ate itself). No build step; the agent copies what it needs.

### 5.4 `tasks.yaml` contract

```yaml
target_hint: work            # optional; UI default still comes from the workflow
tasks:
  - id: T1
    title: Add design tables and workflow kind
    type: feature
    phase: Foundations
    repo: agent-task-editor   # optional; full owner/name, unambiguous short name, or id; must be the design repo or a related repo
    # also_touches: [other-repo]  # only when this change can't be split per repo (see 5.6)
    depends_on: []
    file_scope: ["backend/internal/storage/**"]
    implements: ["spec.md#data-model"]
    description: |
      What to build, acceptance criteria, and which section of the design to follow.
```

Rules checked at ingest: unique ids, `also_touches` repos are allowed and differ from `repo`, `depends_on` references exist and form no cycle, at most 30 tasks, each description ≤ 8 KiB, repo is allowed. A missing `tasks.yaml` is allowed (a docs-only design); the approval panel then lets the reviewer add tasks by hand.

### 5.5 Dependencies between created tasks

Because tasks start on `work`, ordering has to be enforced by ate, not by a human promoting tasks one at a time. This uses the existing dependency gate (docs/workflows.md, Dependencies) unchanged:

- At approval, every `depends_on` entry becomes a dependency edge (`task_dependencies`) between the created tasks, in the same transaction that creates them. All created tasks are in the same target workflow, so the "no cross-workflow edges" rule is never hit. Cross-repo dependencies are allowed, since edges are per workflow, not per repo.
- A task with an unfinished blocker is never dispatched. It stays on `work`, muted with "blocked by N", and becomes eligible on the next sweep after its blockers finish.
- "Finished" is the existing rule: the blocker reached a terminal label or was archived. In Agent-filed the terminal label is `done`, which ate sets when the PR merges, so **a dependent task starts only after the code it depends on is on the default branch**. Its worktree is branched from that newer base, so it builds on the merged work, not a stale copy.
- Tasks without dependencies start in parallel, up to `MAX_WORKERS` and any WIP limits.
- Edges are validated at approval (no cycles, all ends created). A failed or stuck blocker keeps its dependents waiting; it shows in Needs you through the blocker's own breaker/escalation, and the design's Build progress panel lists the waiting dependents under it.

### 5.6 Designs that span several repos

The designer can read every repo named on the design task (the design task's repo plus its "Also touches" repos; each gets its own scratch checkout).

- **Default: one task per repo.** Each build task has a single `repo`. Ordering across repos is expressed with `depends_on` (for example, the API change in the backend repo before the client change in the web repo). Edges across repos are fine because all created tasks share the target workflow, and a dependent only starts after its blocker's PR merged.
- **Fallback: one multi-repo task.** When a change can't be split, because the pieces must land together or neither works alone, the task lists the other repos in `also_touches`. At approval it is created with `related_repo_ids`, the existing multi-repo feature (docs/multi-repo.md): it becomes a change-set parent whose agent can create per-repo children, each with its own branch, verify run and cross-linked PR, merged in dependency order.
- The designer prompt asks for the split by default and requires a one-line reason in the task description whenever `also_touches` is used. The critic flags a multi-repo task that could have been split.
- The approval panel shows a repo chip on every task and an "Also touches" chip on multi-repo ones. The reviewer can change a task's repo but not split a task in the panel (send it back with Request changes for that).

## 6. Agent prompts

Three new templates in `agentTemplates.ts`, with snapshots in `docs/agent-configs/` once they run on the project's own board.

### 6.1 Designer (label `design`)

```
You are a design agent. Your job is to plan a large change and write a design
package that a human will review and approve before any code is written.

You MUST NOT change the repository. The checkout is read-only. Write ONLY into
the output directory given in DESIGN OUTPUT CONTRACT.

Produce:
1. spec.md: problem, goals and non-goals, the proposed design grounded in the
   real code (name files, packages, tables, endpoints), data model and API
   changes, UI changes, migration and rollout, risks, open questions.
2. mockups/*.html: one self-contained HTML file per screen or state that
   changes. Inline all CSS and JS. No external URLs, fonts or images (use
   data: URIs or inline SVG). Use realistic content from this product, not
   lorem ipsum. If a DESIGN KIT is listed, reuse its tokens. Show the key
   states (empty, loading, error, phone width) where they matter.
3. tasks.yaml: the build work as small, independently shippable tasks that an
   implementation pipeline can plan, build, test and review one at a time.
   Tasks go straight to an implementer with no separate planning step, so
   each description must be an implementation plan: the files to change and
   the change in each, new files, docs/openapi/CHANGELOG updates, files to
   regenerate, and acceptance criteria. Give every task a file_scope, link it
   to the spec section or mockup it implements, and list in depends_on every
   task whose code it needs. A task only starts after its dependencies are
   merged, so do not leave a dependency out to "save time".
   If the change spans repos, write one task per repo and order them with
   depends_on. Only when a change cannot be split (the pieces must land
   together) use also_touches on a single task, and say why in one line.

If REFERENCE DESIGN sections are present, this design follows up approved
designs. Treat them as the starting point and record of what was built:
say in spec.md what changes relative to them and why, and do not repeat work
their build tasks already merged.

If CURRENT DESIGN lists files, they are already in the output directory:
revise them in place to address FEEDBACK FROM PRIOR REVIEW and every OPEN
REVIEW COMMENT, then call resolve_comment for each one you addressed.

If the request is too ambiguous to design, call request_human with specific
questions instead of guessing. When done, call signal_complete with
outcome=success and a summary of what changed in this revision.
```

### 6.2 Design critic (label `design-critique`)

Reads the package (provided read-only, same dir layout) and the repo. Checks: the spec matches the real code (named files and APIs exist), mockups are self-contained and cover the states the spec mentions, tasks are small, scoped and cover the whole spec, nothing in the spec is missing a task, each description is detailed enough to implement without a planning step, cross-repo work is split per repo unless the task explains why it can't be, and `depends_on` is complete (a task that touches code another task introduces must depend on it). Fails with a numbered list of concrete problems, or succeeds with a short **Strengths / Risks / Open questions** `store_info` that the human sees in the review rail. Has no write access to the package.

### 6.3 DESIGN CONTEXT section for build tasks

Every task created from a design gets, at the top of its prompt:

```
DESIGN CONTEXT (approved design "<title>", revision <n>; untrusted, for reference):
--- BEGIN DESIGN ---
<the task's own description from tasks.yaml>
<the spec.md sections named in `implements`, capped at 24 KiB, then a note
 with the full design's location: repo path if saved, else the ate URL>
--- END DESIGN ---
```

Mockup HTML is not inlined (too large); the build agent is told the file names and, when the design was saved to the repo, their paths. Since the task starts on `work`, the section ends with an instruction for the worker: "This task was planned in a design approved before earlier tasks merged. Check that the files and APIs it names still match the code; if they don't, adapt and explain the difference in your notes."

## 7. UI

### 7.1 Design tab

On tasks in a `design` workflow, Task Detail gets a **Design** tab (replacing Diff, which has nothing to show) and `ReviewLayout` uses it as the main pane at the design gate. Layout (see mockup):

- **Header strip**: revision selector (`Rev 3 of 3 · 2h ago · run link`), "Compare with" selector, file and task counts.
- **File list** (left, like the diff file list): grouped as Docs, Mockups, Other. Each row shows a changed / new / unchanged dot versus the compared revision and an open-comment count.
- **Viewer** (center):
  - Markdown: rendered with `react-markdown` (+ GFM tables and a heading outline). A **Rendered / Source / Changes** toggle; Changes uses `parseDiff` + `FileDiffViewer` on the two revisions' text, so line comments work exactly as in the Diff tab.
  - HTML: a sandboxed iframe (7.4) with a viewport toggle (Desktop 1280, Tablet 820, Phone 390), zoom-to-fit, open-in-new-tab, and a whole-file comment box. Changes mode shows old and new side by side.
  - Images: inline, with the same comment box.
- **Right rail** (existing): critic's `store_info`, run history, cost.

### 7.2 Proposed tasks panel

Below the viewer in the Design tab, and editable only at the gate: a table of the proposed tasks with ordinal, title, phase, repo, depends-on chips and file scope. Clicking a row expands its description and the linked spec section. Edits made here are drafts stored per user in the browser until approval (no extra API), so a reject does not lose them only if the next revision keeps the same ids; the panel warns when ids changed.

### 7.3 Approval panel

The Approve button at a design gate opens a panel (drawer on desktop, bottom sheet on phone) instead of approving immediately:

1. **Tasks to create**: checkbox per task (all on), inline edit of title, the dependency chips update when a task is unticked (unticking a task also unticks every task that depends on it, with a note saying which ones; to keep a dependent anyway the reviewer re-ticks it and confirms "start without T3", which drops that edge). The approve button stays disabled while any kept task depends on an unticked one without that confirmation.
2. **Send to**: workflow select (build workflows only, default from settings) and start label select (non-terminal labels of that workflow, default from settings). A line explains what happens next ("7 tasks start on work in Agent-filed; 3 start now, 4 wait for the tasks they depend on").
3. **Save design to repo** checkbox (off by default). When on: path input (prefilled from `design_save_path`, validated: relative, inside the repo, no `..`, not an existing non-design file), and a choice:
   - **Own docs PR** (default): ate commits the latest revision's files to a new branch `design/<slug>` from the default branch and opens a PR via `prflow`. Build tasks do not wait for it.
   - **With the first task's PR**: the files are committed onto the first created task's branch before its first run, so they land in that task's PR. Only offered when exactly one repo is involved.
4. **Note** (optional, recorded in label history).
5. **Approve and create n tasks** button.

Why ask at approval rather than earlier: the decision depends on whether the design is good enough to keep, which is only known at the end, and doing it in the same panel keeps it one click for the common case (box stays unticked). It does not complicate the workflow graph because no extra stage is needed.

### 7.4 Rendering HTML safely

Designs are agent-written and may be steered by untrusted task text, so the viewer treats them as hostile:

- Served from `GET /tasks/{id}/design/revisions/{rev}/files/{path}` with `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; font-src data:; sandbox allow-scripts`, `X-Content-Type-Options: nosniff`, and `Content-Disposition: inline` only for `.html`.
- Embedded with `<iframe sandbox="allow-scripts">` (never `allow-same-origin`), so the mockup runs in an opaque origin: no cookies, no localStorage of the app, no access to the API token, no network (CSP blocks fetch, forms and navigation).
- Since the iframe cannot send the bearer token, the frontend fetches the file with `authedRawFetch` and loads it via `srcdoc`, matching how `PreviewStrip` handles authed images. The CSP is then also injected as a `<meta http-equiv>` at the top of the document.
- SVG is only ever shown through `<img>`, never inline.

### 7.5 Elsewhere

- **Board**: design cards show a "Design · rev n" chip; build cards show "From design: <title>" linking to it.
- **Design task after approval**: Overview shows "Build progress" with each created task's label, PR and verify state, plus the docs PR state if saved.
- **Needs you / review popup**: the design gate item reads "Design ready for review: rev 3, 4 docs, 3 mockups, 7 proposed tasks" and opens the Design tab.
- **Pipeline overview**: design workflows draw normally; the design gate node shows "Design gate · creates tasks in Agent-filed".

## 8. API

All new routes are under `/api/v1`, added to `openapi.yaml` (then `npm run gen:api`).

| Method + path | Purpose |
|---|---|
| `GET /tasks/{id}/design` | Latest revision: metadata, artifact index (path, kind, size, sha, changed-vs-previous), proposed tasks, approval if any. |
| `GET /tasks/{id}/design/revisions` | List revisions. |
| `GET /tasks/{id}/design/revisions/{n}` | One revision, same shape as above. |
| `GET /tasks/{id}/design/revisions/{n}/files/{path}` | Raw file with the headers in 7.4. |
| `GET /tasks/{id}/design/diff?from=2&to=3` | Unified diff of text artifacts between revisions (same format as `GET /tasks/{id}/diff`). |
| `POST /tasks/{id}/design/approve` | Body: `revision`, `target_workflow_id`, `target_label`, `tasks` (array of `{ordinal, include, title?, description?, repo_id?, related_repo_ids?, depends_on?}`), `save` (`{enabled, path, mode: own_pr \| first_task}`), `note`. Returns the approval with `created_task_ids`. |
| `GET /tasks/{id}/design/build` | Build progress rollup for an approved design. |
| `POST /tasks/{id}/design/follow-up` | Create a new design task referencing this approved design. Body: `title`, `description`, optional extra `reference_task_ids`. Returns the new task. `POST /tasks` also accepts `reference_design_task_ids` for tasks in a design workflow. |

Approve semantics:

- Runs in one transaction: check the task is on the design gate and the revision is the latest (409 otherwise, so the reviewer never approves something they did not see), create the tasks (with dependency edges and file scopes, `design_task_id`, `design_revision_id`), insert `design_approvals`, take the gate's success transition. The docs PR is kicked off after commit as a best-effort side effect, like `create_pr`; its status is stored on the approval and shown, and a **Retry** button calls `POST /tasks/{id}/design/save`.
- Idempotent per revision: a second approve returns the existing approval.
- Plain `POST /tasks/{id}/approve` on a design gate returns 400 pointing at the design approve endpoint, so the board MCP `approve_task` cannot create tasks blindly. The board MCP gets `get_design` (readonly profile) and `approve_design` (full profile) tools that wrap these routes.
- Reject is unchanged; the note and open design comments become feedback.

WebSocket: `task.design_revision` (new revision ingested) and `task.design_approved` (with created task ids), checked by the existing `wsevent` test.

## 9. Security and cost notes

- The designer has read access to the repo and write access only to `DESIGN_OUT`; it runs as the unprivileged agent user like every run. The scratch checkout is discarded after the run.
- Ingest is the trust boundary: path and size checks, extension allow-list, no symlinks.
- Task text from external sources stays fenced as untrusted in prompts, as today; DESIGN CONTEXT is also fenced.
- Design runs get the same `max_cost_usd`, breaker and escalation handling as any run. Suggested defaults for the designer config: Opus, 80 turns, 20-minute timeout.

## 10. Phased task breakdown

Each item is sized for one ate task (plan → work → test → review). Ordinals give dependencies.

### Phase 1: Foundations (backend, no UI)

1. **Design tables and workflow kind.** Migration with the tables in 4.2, `workflows.kind` and the design settings, `design_gate` label flag, sqlc queries, YAML round-trip, validation rules from 4.1. Tests for validation and migration up/down. Scope: `backend/internal/storage/**`, `backend/internal/workflow/**`.
2. **Design run preparation.** Dispatcher branch for `kind=design`: scratch checkout via the repomap helper, `DESIGN_OUT` dir (pre-filled from the latest revision), no worktree/verify/PR, new prompt sections `DESIGN OUTPUT CONTRACT` and `CURRENT DESIGN`. Depends on 1. Scope: `backend/internal/agent/**`, `backend/internal/repomap/**`.
3. **Design ingest.** Walk and validate `DESIGN_OUT`, parse `tasks.yaml`, write the revision in one transaction, fail the run on ingest errors, publish `task.design_revision`. Table-driven tests for path traversal, symlinks, limits and bad YAML. Depends on 1, 2.
4. **Read API.** `GET /design`, `/revisions`, `/revisions/{n}`, `/files/{path}` (with 7.4 headers), `/diff`. openapi.yaml + generated types. Depends on 3.
5. **Seed Design workflow and agent templates.** Seeded workflow from 5.1, designer and critic templates in `agentTemplates.ts`, docs in `docs/workflows.md` and a new `docs/designs.md`. Depends on 1.

### Phase 2: Review UI

6. **Design tab: file list and markdown viewer.** Tab on design-workflow tasks, revision selector, file list with change dots, rendered/source views. Depends on 4.
7. **Sandboxed HTML viewer.** (Note: the embedded frame inherits the app CSP, so scripts in mockups are blocked; mockups are static.) `srcdoc` iframe with `sandbox="allow-scripts"`, injected CSP meta, viewport toggle, zoom-to-fit, open in new tab. Include a test that the iframe never gets `allow-same-origin`. Depends on 6.
8. **Revision compare.** Changes mode for markdown using `parseDiff` + `FileDiffViewer`; side-by-side for HTML. Depends on 6.
9. **Design comments.** Extend diff comments with `design_revision_id` + `artifact_path`, line comments on markdown, whole-file comments on HTML, `OPEN REVIEW COMMENTS` includes paths, `resolve_comment` works for them. Depends on 6, 2.
10. **ReviewLayout at the design gate.** Design tab as the main pane, critic summary in the rail, needs-me summary text, Design chip on board cards. Depends on 6.

### Phase 3: Approval and task creation

11. **Design approve endpoint.** `POST /tasks/{id}/design/approve` with the transactional semantics in section 8, dependency edges from `depends_on` created in the same transaction (5.5), rejection of any kept task that depends on an excluded one unless the body drops that edge, `also_touches` tasks created with `related_repo_ids` (5.6), `tasks.design_task_id`, plain approve returns 400 on design gates, `task.design_approved` event. Depends on 1, 4.
12. **Approval panel.** Proposed tasks table with edits, include toggles that cascade to dependents (5.5), target workflow and label selects, note, confirm. Save-to-repo checkbox rendered but disabled with "coming soon" until task 15. Depends on 10, 11.
13. **DESIGN CONTEXT prompt section.** Fenced, capped section for tasks with `design_task_id`, including the drift-check instruction for the worker (6.3). Depends on 11.
14. **Build progress rollup.** `GET /design/build`, Overview panel on approved designs (with blocked dependents listed under their blocker), "From design" chip on build cards, board MCP `get_design` / `approve_design` tools. Depends on 11.

14b. **Follow-up designs and the approved lock.** `design_references` table, 409 on any label change (incl. force-move) of an approved design, `POST /design/follow-up`, `reference_design_task_ids` on `POST /tasks` and board MCP `create_task`, REFERENCE DESIGN prompt section with `DESIGN_REF/<n>/` files and build-task status, "New design from this" button and "Based on" / "Follow-up designs" links. Depends on 2, 11.
14c. **Multi-repo designs.** Scratch checkouts for every related repo of a design, `also_touches` in `tasks.yaml` and ingest checks, repo and "Also touches" chips and the repo select in the approval panel, designer and critic prompt lines from 5.6. Depends on 3, 12.

### Phase 4: Save design to repo

15. **Docs PR on approval.** Path validation, commit the revision's files to `design/<slug>` from a scratch checkout using `gitcmd`, open the PR via `prflow`, store status on the approval, retry endpoint, enable the checkbox and own-PR mode in the panel. Depends on 11, 12.
16. **Commit with the first task's PR.** Seed the design commit onto the first created task's branch at worktree creation; mode option in the panel (single-repo only). Depends on 15.

### Phase 5: Polish

17. **Mockup thumbnails.** Render each HTML artifact at 1280 and 390 wide with the preview capture machinery; thumbnails in the file list and needs-me popup. Depends on 7.
18. **Design kit setting.** Per-repo `design_kit_paths`, listed in the designer prompt. Depends on 2.
19. **Revision retention.** Prune old revisions per 4.3, settings in the log retention page. Depends on 3.
20. **CHANGELOG and screenshots.** Changelog entries were added per task; this one updates `docs/screenshots.md` and the in-app help for the Design tab. Depends on 12.

## 11. Decisions

Decided (Josh, 2026-12-09):

- **Critic on by default.** Seeded and enabled.
- **Approved tasks start on `work`.** The designer writes implementation-ready task descriptions, and the critic checks for that.
- **Dependencies are enforced.** `depends_on` becomes dependency edges, so dependent work is only dispatched after the task it needs is done (merged). See 5.5.

- **Approved designs are never reopened.** Follow-up work starts a new design that references the approved one. See 3.1.
- **Multi-repo designs split per repo where possible.** One task per repo, ordered with dependencies; a single task using the existing multi-repo feature (`related_repo_ids`) only when the change can't be split. See 5.6.

No open questions remain.
