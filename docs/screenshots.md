# Regenerating README/docs Screenshots and the Hero GIF

`docs/img/` holds the screenshots and hero GIF used in `README.md` and
`docs/overview.md`. This doc is the runbook for retaking them after a UI
change — read it before starting so you don't rediscover the same gotchas.

## 1. Start an isolated demo instance

Never capture screenshots against your normal dev DB — the Dashboard
aggregates cost/run stats across **all** repos in the database, so a real
instance leaks real cost figures, real task titles, and real history into a
public screenshot.

```bash
DB_PATH=demo-screenshots.db ./dev.sh dev
```

This gives you a completely empty board on a throwaway SQLite file (git-
ignored; delete it any time).

## 2. Seed demo data

```bash
./scripts/seed-demo.sh
```

Creates a disposable git repo at `~/code_projects/demo-repo` (must live under
`REPO_BASE_DIR` — a path like `/tmp/...` gets rejected by the backend),
registers it, and creates 6 tasks spread one-per-column across the default
workflow (`not_ready`, `plan`, `work`, `testing`, `review`, `done`). Re-run any
time; it wipes and rebuilds the demo repo from scratch.

## 3. Get one task with a real agent run (logs + diff)

The Task Detail, Logs, and Diff screenshots need a task with genuine run
history — don't hand-fabricate `agent_runs`/`agent_logs` rows, it's fragile
and the UI will look subtly wrong. Instead run a real (cheap) dispatch:

1. Create an agent config targeting `work`, using a task description that
   actually matches the toy demo repo's `src/app.py` (a Python file with one
   `greet()` function) — e.g. "add a `farewell(name)` function". A task
   description that doesn't match the repo (e.g. referencing Go tests) just
   produces a "task doesn't match repo" run with an empty diff.

   ```bash
   curl -s -X POST http://localhost:8080/api/v1/agents -H "Content-Type: application/json" -d '{
     "name": "demo-claude-work",
     "provider_config_id": "<provider-config-id>",
     "labels": ["work"],
     "system_prompt": "Make one minimal, real code change addressing the task description, then call signal_complete."
   }'
   ```

   Create a provider config first via Settings → Providers (or `POST /api/v1/provider-configs`) and pass its ID as `provider_config_id`.

2. Move the task to `work` (drag it in the UI, or `PATCH /tasks/{id}/label`).
   The dispatcher sweeps every 5s and picks it up automatically.

3. Add one inline review comment so the Diff screenshot shows the "inline
   comment" feature the README calls out:

   ```bash
   curl -s -X POST "http://localhost:8080/api/v1/tasks/$TASK/review-comments" \
     -H "Content-Type: application/json" -d '{
       "file_path": "src/app.py", "side": "new",
       "start_line": 4, "end_line": 5,
       "quoted_text": "def farewell(name):\n    return f\"Goodbye, {name}!\"",
       "body": "Nice, matches the existing style. Can we add a docstring too?"
     }'
   ```

4. **Check the worktree for stray files before screenshotting the diff.** If
   you (or any Claude Code session) `cd` into
   `<demo-repo>/.ate-worktrees/<task-id>/` while a HUD/statusline hook is
   active, it can write files (e.g. `.omc/state/...`) into that directory,
   and the app's auto-commit-per-run will sweep them into the diff — showing
   up as noise (and a real session transcript path!) in the Diff/Logs
   screenshot. `rm -rf .omc && git rm -r --cached .omc 2>/dev/null; echo
   ".omc/" > .gitignore && git commit -am "cleanup"` in the worktree, or
   just don't `cd` into worktrees from an active Claude Code session.

## 4. Capture the static screenshots

**URLs assume the Vite dev server** (`./dev.sh dev`, step 1), which serves the
app at base `/` — hence `http://localhost:5173/board` and
`http://localhost:5173/tasks/<id>`. If you instead capture against the
*built* app behind nginx (`./dev.sh start` / docker compose), the frontend is
served under the `/tasks/` base path (`frontend/vite.config.ts`), so every
route gains that prefix: `http://localhost:5173/tasks/board`,
`http://localhost:5173/tasks/tasks/<id>`. Stick to `./dev.sh dev` unless you
have a reason not to.

Most pages (`board`, Home at `/`, `health`, `workflow`, task detail's default
Overview tab) load fine with a plain single-shot headless capture:

```bash
google-chrome --headless --disable-gpu --no-sandbox --window-size=1440,900 \
  --screenshot=docs/img/board.png http://localhost:5173/board
```

Note: Home (the control room) lives at `/`; `/dashboard` redirects to it. Until
first-run setup is complete `/` redirects to the Board, so to capture Home set
`localStorage['board.onboarding.dismissed']='true'` first. Insights are two
routes, `/dashboard/usage` (Cost & Usage) and `/dashboard/performance` (Agent
Performance). Capture them with the same single-shot approach:
`docs/img/dashboard.png` (now showing Home), `docs/img/dashboard-usage.png`,
`docs/img/dashboard-performance.png`.

The task detail page's **Logs** and **Diff** tabs are plain `useState`, not a
URL param — a single-shot load always lands on Overview. Use
`scripts/cdp_shot.py` instead, which drives headless Chrome over the
DevTools Protocol to click a tab by its visible text before capturing:

```bash
pip install --user websocket-client requests   # or use a venv
python3 scripts/cdp_shot.py "http://localhost:5173/tasks/$TASK" "Logs" docs/img/task-logs.png
python3 scripts/cdp_shot.py "http://localhost:5173/tasks/$TASK" "Diff" docs/img/diff-viewer.png
```

Gotchas already worked out in that script:
- **Never send `Page.enable`.** The live pages (Home, task detail) hold an
  open WebSocket and repaint continuously, so `Page.enable`'s lifecycle/frame
  event stream saturates the single devtools socket and
  `Page.captureScreenshot` never gets its response — it looks exactly like a
  hang, on every page, with no error. `Runtime.enable` alone is enough to
  evaluate the click. This is the single most time-consuming trap here.
- Open the page as a **launch argument**, not `about:blank` + `Page.navigate`.
  Without `Page.enable`, navigating a blank target can leave the capture
  waiting on a frame that never arrives.
- Filter `/json` to `type == "page"` targets; the list also carries devtools
  and service-worker targets whose sockets never produce a screenshot.
- Animations are frozen (one injected `animation:none` stylesheet) before
  capturing, so Home's pulse/ticker can't repaint mid-capture.
- Needs `--headless=new`, not legacy `--headless` — the old mode's
  `Page.captureScreenshot` can hang forever on this stack.
- Needs `--remote-allow-origins=*` — Chrome otherwise rejects the devtools
  websocket handshake as a foreign origin.

**`pkill -f` footgun**: if you ever clean up a stray headless Chrome process
with `pkill -f "remote-debugging-port=9333"` (or any pattern that appears
verbatim in your *own* shell command), `pkill -f` matches against full
command lines — including the invoking shell's own argv — and can kill your
current shell/session instead of (or in addition to) the target. Prefer
`pkill -f` patterns that can't match your own invocation, or target by PID.

**Chat (`docs/img/chat.png`)**: the interactive terminal is a real PTY over a
WebSocket (`/api/v1/chat/sessions/{id}/terminal`), not reachable by
`cdp_shot.py`'s click-then-capture approach — drive it with an interactive
browser tool instead (click the session in the sidebar to attach, type a
real question, wait for the reply, then screenshot). Two gotchas:
- Under `./dev.sh dev`, the Vite dev-server proxy needs `ws: true` on the
  `/api` entry in `vite.config.ts`, not just on `/ws` — without it the
  terminal WebSocket silently never connects (blank pane, no error). Fixed
  in this repo; if you ever see a blank Chat pane in local dev, this is the
  first thing to check.
- The Claude CLI's welcome banner shows your real name, account
  email/org, and a `claude.ai/code/session_...` URL — blur those three
  lines before publishing, same as the Health page paths below.

## 4b. Set up the autonomy-dial shots

`docs/img/autonomy-gate.png` and `docs/img/should-have-asked.png` need a gate
with autonomy switched on, plus a task the policy actually approved.

1. Put autonomy on the `review` gate. The only write path that round-trips
   the block is the YAML update:

   ```bash
   curl -s "$API/workflows/$WF/export.yaml" > /tmp/wf.yaml
   # under `- name: review`, add:
   #   autonomy:
   #     mode: on_flags
   #     ask_on: [migration, auth_or_security, dependencies, tests_removed, ci_config]
   #     hold: 10m
   #     max_cost_usd: 5
   curl -s -X PUT "$API/workflows/$WF/yaml" \
     -H "Content-Type: application/yaml" --data-binary @/tmp/wf.yaml
   ```

2. Give the demo repo a verify command (otherwise the gate panel shows a
   "no verify command" warning, and "verify must pass" can't stop anything):
   `PATCH /repos/{id}` with `{"verify_command": "python3 -m py_compile src/app.py"}`.

3. Create agent configs for `plan`/`work`/`testing`/`agent-review` so the
   Pipeline graph shows staffed stages instead of amber "No agent" chips, then
   let the task from step 3 run all the way to `review`. The policy records a
   pending approval with a countdown — capture Home **now** for the
   "Auto-approving" section, then wait out the hold (10m) for the
   "Approved for you today" row and the **Should have asked** button.

`/pipeline/overview?gate=review` deep-links straight to the gate panel, so it
needs no clicking — a plain single-shot capture gets it.

## 4c. Design tab and approval panel shots

Output files: `docs/img/design-tab.png` and `docs/img/design-approve.png`.
They are not committed until someone captures them, and no doc links to them yet.

Setup:

1. Staff the Design workflow: Get Started, then apply the Designer and Design
   critic templates (give Designer an Opus provider config).
2. Optionally set `design_kit_paths` on the demo repo (see [designs.md](designs.md#design-kit)).
3. File a task in the **Design** workflow and move it from `idea` to `design`.
   Wait for designer, critic, then `design-review`. Request changes once so
   there is a rev 2 for the Compare view and changed dots.

Capture (`cdp_shot.py <url> [click-text] <out>`, 1440x900):

```bash
# Design tab; clicking a mockup row shows the sandboxed viewer
python3 scripts/cdp_shot.py "http://localhost:5173/tasks/$TASK?tab=design" "<mockup filename>" docs/img/design-tab.png
# Approval panel; clicking Approve only opens the drawer, it does not approve
python3 scripts/cdp_shot.py "http://localhost:5173/tasks/$TASK" "Approve" docs/img/design-approve.png
```

Blur local paths in the rail and logs (section 5).

## 5. Blur any leaked local paths

Screenshots of the Health page and agent logs will contain real absolute
paths (`/home/<you>/...`) from wherever the demo repo/backend happen to live
on your machine. Box-blur those specific regions rather than reshooting with
a different path:

```python
from PIL import Image, ImageFilter
img = Image.open("docs/img/health.png")
box = (x0, y0, x1, y1)  # find via a quick crop/inspect
img.paste(img.crop(box).filter(ImageFilter.GaussianBlur(radius=8)), box)
img.save("docs/img/health.png")
```

## 6. Capture the hero GIF

Two ways, depending on whether you have an interactive browser tool.

### Scripted (works headless, no extension)

A page-tour GIF — Board → task Logs → Diff → Home → Design tab with a mockup → Pipeline autonomy gate panel → Settings → Health (every provider CLI with Sign in) —
needs no drag-and-drop, so plain CDP can drive it: capture one PNG per view
(same no-`Page.enable` rules as above), then assemble with ImageMagick:

```bash
convert -delay 200 -loop 0 f000.png f001.png f002.png f003.png f004.png \
  -coalesce -layers OptimizeTransparency docs/img/hero-demo.gif
```

`-delay 200` is 2s per frame. Capture every frame at the same window size —
mismatched sizes make ImageMagick pad frames and the GIF jumps. Avoid
`-layers Optimize` on duplicate "dwell" frames: it rewrites them as 1x1
deltas, so dwell has to come from `-delay`, not repeated frames. Keep the
result under ~500KB.

Note the frames are only as good as the demo data: the gate panel's backtest
and Home's "Approved for you today" are empty until a policy approval has
actually happened (step 4b).

### Interactive (for drag-and-drop and Approve)

A GIF showing real interaction — dragging a card between columns, clicking
Approve — needs an interactive browser; use the `claude-in-chrome`
extension's `gif_creator` tool:

1. `start_recording`
2. Drag a task from one column into an agent-triggered column (e.g.
   `review-plan` → `work`)
3. Navigate to a task that already has completed logs + diff (no need to
   wait for a fresh dispatch — reuse the one from step 3 above) and click
   through Logs → Diff
4. Click **Approve** to move it to `done`
5. `stop_recording`, then `export` with `download: true`

This produces a real ~10-15s sequence without waiting through a live 30-60s
agent dispatch for the recording itself.

## 7. Wire into the docs

Screenshots referenced from `README.md` and `docs/overview.md` use
`docs/img/*.png` and `docs/img/hero-demo.gif` — keep filenames stable so
re-running this process is a drop-in replacement, no doc edits needed unless
you're adding a new shot. New in 4c: `docs/img/design-tab.png`, `docs/img/design-approve.png`.
