# Design workflow

A **design** plans a large change before any code is written. A designer agent
writes a package (a spec, HTML mockups and a task breakdown); a critic agent
checks it; a human approves it. Full specification:
[designs/design-workflow/spec.md](designs/design-workflow/spec.md). Workflow
settings are documented in [workflows.md](workflows.md#design-workflows-kind-design).

> **Status.** The designer and critic runs, the Design tab, the approval panel,
> task creation on approval, build progress and the "From design" chip on build
> cards have all shipped. Not available yet: **Save design to repo** (own docs
> PR or with the first task's PR) and the pipeline gate caption.

## Filing a design

New Task → choose the **Design** workflow. The task starts on `idea` (agents
ignore it). Describe the change, then move it to `design` to start work.

## Staffing

Pipeline → Agents → Templates offers **Designer** and **Design critic**; Get
Started staffs both in one click. Templates cannot set a model, so give the
Designer an Opus provider config. Recommended Designer settings: 80 turns,
20 minutes (the template default). The critic is enabled by default; to skip it
delete the `design-critique` label (see workflows.md). These two templates have
no snapshot in [agent-configs/](agent-configs/README.md) yet.

## Stages

`idea` → `design` (designer writes the package) → `design-critique` (critic
checks it against the code) → `design-review` (human gate) → `approved`.
A failed critique sends the task back to `design`; so does a human rejecting at
`design-review`, with feedback for the next revision.

## The package

`spec.md` (problem, design grounded in real code, API/UI/migration, risks),
`mockups/*.html` (self-contained, no external assets) and `tasks.yaml` (small,
independently shippable tasks with `file_scope` and `depends_on`, each written
as an implementation plan). Format: spec §5.4.

## Design kit

Mockups look real when they use the app's real tokens. Set `design_kit_paths` on
a repo (Repos page, "Design kit paths", or `design_kit_paths` on `POST`/`PATCH
/repos`): newline-separated repo-relative globs such as `frontend/src/index.css`
and `frontend/tailwind.config.*`. Designer runs get a `DESIGN KIT` prompt section
listing the matching files and are told to inline the relevant tokens (CSS custom
properties, Tailwind theme values) into each mockup. There is no build step, so
mockups copy tokens rather than link to the files. Each repo on the design (the
main repo and every "Also touches" repo) uses its own setting. Limits: at most 20
globs (no absolute paths or `..`) and 50 listed files per repo; `.git` and
`node_modules` are skipped. Empty means no kit.

## Mockup thumbnails

After a design revision is ingested, each HTML artifact (up to 20) is rendered at 1280 and 390 px wide and shown in the Design tab file list (Mockups group) and in the Needs-you review popup for the design gate. Rendering runs in the background and never changes the run result.

- The artifacts are served from a loopback-only server with the same Content-Security-Policy as the HTML viewer, and the browser blocks all requests outside that server.
- It needs the preview browser ([runtime.md](runtime.md#preview-screenshots)) but not a repo preview command. Without the browser the capture is recorded as failed and no thumbnails appear.
- Thumbnails are stored as task preview images with routes like `design/r<N>/<path>`. Only the 3 newest captures are kept, so only the latest revision normally shows thumbnails.
- The HTML view itself is unaffected.

## Retries after a rejected output

If ingest rejects a run's output (for example a bad `tasks.yaml`), the rejected DESIGN_OUT is retained per task (symlinks skipped, same size limits) and the retry run starts with those files in DESIGN_OUT, taking precedence over the last stored revision. The prompt tells the agent to fix it in place. The copy is deleted when a revision ingests successfully, the task is deleted, or the retention sweep finds the task approved, archived, terminal or gone. See [backup.md](backup.md#rejected-design-output).

## Review and approval

Approval is a human action at `design-review`. Approved designs are final and
are never reopened. A follow-up is a new design that references the approved
one (spec §3.1), so the designer sees it as a REFERENCE DESIGN. Changes that
span repos are split into one task per repo where possible (spec §5.6).

### Reviewing a design

At `design-review` the task page opens on the Design tab. The right rail shows
the critic's latest notes and a Revisions list (one row per run with its cost,
plus a total); click a row to open that run's logs. Needs you lists the task as
"Design ready for review: rev N, X docs, Y mockups, Z proposed tasks" and its
review popup links to the Design tab. Board cards show a "Design · rev N" chip.

The **Design** tab replaces Diff on design tasks (`?tab=design` deep-links it).
Choose a revision and a "Compare with" revision at the top. Files are grouped
into Docs, Mockups and Other with changed/new/unchanged dots. Markdown has
Rendered and Source views plus a Changes mode. Mockups render in a sandboxed
frame with Desktop (1280), Tablet (820) and Phone (390) widths, zoom-to-fit and
open-in-new-tab; images show inline. Scripts in mockups do not run in the viewer (the embedded frame inherits the app's CSP, `script-src 'self'`); mockups should be static HTML/CSS. The proposed tasks table is read-only.

### Approving a design

**Approve** at the gate opens a drawer (a bottom sheet on phones) titled
"Approve design · Rev N":

- **Tasks to create:** tick the tasks to build. Unticking a task unticks its
  dependents; re-ticking one asks to start it without its blocker and drops that
  dependency edge. Titles and descriptions are editable and kept as browser
  drafts until approval.
- **Send to:** the target Workflow and Start label, with a line saying what will
  happen.
- **Keep the design:** Save to repo (own docs PR, or with the first task's PR).
- **Note (optional):** recorded in the task history.

The button reads "Approve and create N tasks" or "Approve without tasks". A
revision that was already approved shows "Already approved". What the approval
does on the server is described in [Where approved tasks go](#where-approved-tasks-go).

## Where approved tasks go

Each design workflow has a target workflow and start label. The seed uses
Default and `work`. To point it at another workflow (for example Agent-filed),
change the workflow settings or `design_target_workflow` in the workflow YAML.

Approval (from the panel above) is `POST /tasks/{id}/design/approve` (see [api.md](api.md)). In one
transaction it creates the kept proposed tasks in the target workflow on the
start label, adds a dependency edge for each `depends_on`, stores file scopes,
links `also_touches` repos as related repos (a multi-repo task), records the
approval and moves the design to its approved label. Excluding a task that a
kept task depends on is rejected unless the request drops that edge. Approving
the same revision again returns the existing approval. Approve design is the only way to take the gate's success transition:
"Move to", the command palette, dragging, bulk move, MCP `move_task` and forced moves
are all refused with 409, so a design can't be finished without its build tasks.
Plain approve on the
design gate is rejected, and design gates can't be set to Auto.

### Recovering a stranded design

A design that was moved to Approved before this rule existed (by "Move to",
the palette, a drag or the API) has no approval record and no build tasks.
Open it: a banner offers **Return to <gate>** (also in the command palette), or
`PATCH /tasks/{id}/label` to the gate label. Then use Approve design as usual.
A design with an approval record stays locked.

## Save design to repo

Tick "Save design to repo" in the approval panel to keep the design in git. After the approval commits, ate commits the revision's files under the path to a new branch `design/<slug>` (slug from the task title) off the default branch, pushes it and opens a docs PR. Build tasks don't wait for it.

- The path defaults to the workflow's `design_save_path` (`docs/designs/{slug}/`; `{slug}` and `{date}` are substituted, anything else stays literal). It must be relative to the repo, without `..` or `.git` segments, and must not overwrite an existing file that is not a design file (`.md`, `.html`, `.png`, `.jpg`, `.svg`, `.txt`, `tasks.yaml`).
- Saving is best-effort. The approved design shows the docs PR state (saving, open with a link, failed with the error). On failure use **Retry** (`POST /tasks/{id}/design/save`); the same branch is reused. The PR is not watched yet, so the state never becomes "merged" on its own.
- **With the first task's PR** (`mode: first_task`): offered only when every kept task is in the design's repo and none has related repos (validated server-side). No docs PR is opened. When the first created task's worktree is created, ate commits the files under the path onto that task's branch before its first run, so they land in its PR. Status: `waiting_task` then `committed`. This is best-effort: if the commit fails (for example the path now overwrites a non-design file) the status is `failed` and **Retry** opens a separate docs PR instead. If the first task never gets an agent run, no worktree is created and the files are not committed.

Design revisions are also trimmed to keep storage bounded; see [Design revision retention](backup.md#design-revision-retention).

## Build progress

Once a design is approved, its Overview tab shows a Build progress panel
(`GET /tasks/{id}/design/build`, see [api.md](api.md)): an "n of m done" bar
(done means archived or on a terminal label), one row per created task with its
label, PR link and verify result, and blocked tasks listed under the task that
blocks them ("waiting: ..."). A docs PR row appears when the docs save option
was used. The panel refetches on board events; it does not poll. Build task
cards on the board carry a "From design: <title>" chip that links back to the
design.

The board MCP exposes `get_design` (readonly profile: package, proposed tasks
and build progress) and `approve_design` (full profile); see
[board-mcp.md](board-mcp.md). `approve_design` does not expose the docs save
option.

## Commenting on designs

On the Design tab, select markdown **Source** view and use the `+` gutter button (or select lines) to leave a line comment. HTML mockups and images take whole-file comments through the "Comments on this file" box under the viewer; markdown files accept them too, and line comments left on other revisions are listed there with their revision. The file list shows a badge with each file's open-comment count. Open comments reach the designer's next run under OPEN REVIEW COMMENTS with the artifact path, line (or "whole file") and revision, and the designer resolves them with `resolve_comment`. Line comments in the Changes view are not wired up yet.

## Follow-up designs

Approved designs are never reopened. A design task on its terminal label can't be moved (force-move included), rerun, approved or rejected: the API answers `409` ("approved designs can't be reopened; start a new design from it") and the UI hides Move and Rerun. To change an approved design, start a new one from it.

On an approved design, **New design from this** (or `POST /tasks/{id}/design/follow-up`) creates a task in the same design workflow on its `idea` label, titled `Follow-up: <title>`, that references the approved revision. You can also reference approved designs when creating a task with `reference_design_task_ids` (`POST /tasks`, MCP `create_task`); anything that isn't an approved design is rejected. The Design tab shows **Based on** and **Follow-up designs** links.

When a design task with references runs, the designer gets a `REFERENCE DESIGN` section per reference: the approved revision, its file index, the states of the build tasks created from it (label, PR, done) and its `spec.md` capped at 24 KiB, marked as untrusted. The reference files are copied read-only under `DESIGN_REF/<n>/` next to `DESIGN_OUT`. `DESIGN_OUT` itself starts empty: the designer copies what it reuses.
