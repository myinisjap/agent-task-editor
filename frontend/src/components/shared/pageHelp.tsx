// Centralized help-modal copy for every page. Each export is the <section>
// children rendered inside a <HelpModal title="…">…</HelpModal> on that
// page. Keeping copy here avoids bloating each page component.

const EXAMPLE_WORKFLOW_YAML = `name: My Workflow
description: Optional description
labels:
  - name: backlog
    color: "#6B7280"
    sort_order: 0
    agent_ignore: true
  - name: in-progress
    color: "#F59E0B"
    sort_order: 1
  - name: done
    color: "#10B981"
    sort_order: 2
    is_terminal: true
transitions:
  - from: backlog
    to: in-progress
    trigger: human
  - from: in-progress
    to: done
    trigger: agent
    path: success
  - from: done
    to: in-progress
    trigger: human`

export function WorkflowHelp() {
  return (
    <>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Overview</h3>
        <p>
          A workflow is a state machine made up of <strong>labels</strong> (the columns on the board)
          and <strong>transitions</strong> (the allowed moves between labels). Tasks start on a label
          and can only move to another label if a matching transition is defined — any other move is
          rejected.
        </p>
      </section>

      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Labels</h3>
        <ul className="flex flex-col gap-1 list-disc list-inside">
          <li><code className="bg-surface-sunken rounded px-1 font-mono">name</code> — unique identifier within the workflow</li>
          <li><code className="bg-surface-sunken rounded px-1 font-mono">color</code> — hex color used on the board (e.g. <code className="bg-surface-sunken rounded px-1 font-mono">#RRGGBB</code>); empty is allowed, anything else is rejected</li>
          <li><code className="bg-surface-sunken rounded px-1 font-mono">sort_order</code> — column order on the board</li>
          <li><code className="bg-surface-sunken rounded px-1 font-mono">agent_ignore</code> — agents cannot move tasks here; the dispatcher skips tasks already on this label</li>
          <li><code className="bg-surface-sunken rounded px-1 font-mono">is_terminal</code> — marks the task as complete; no further transitions</li>
          <li><code className="bg-surface-sunken rounded px-1 font-mono">create_pr</code> — entering this label pushes the branch and auto-opens a GitHub PR (needs a GitHub remote and gh auth); at most one label per workflow may set this</li>
          <li><code className="bg-surface-sunken rounded px-1 font-mono">verify_mode</code> / <code className="bg-surface-sunken rounded px-1 font-mono">verify_command</code> — per-label override of the repo&apos;s verify command (set on the Repos page), applied when a run on this label reports success. Omit (or <code className="bg-surface-sunken rounded px-1 font-mono">inherit</code>) to use the repo command; <code className="bg-surface-sunken rounded px-1 font-mono">custom</code> (with a <code className="bg-surface-sunken rounded px-1 font-mono">verify_command</code>) replaces it; <code className="bg-surface-sunken rounded px-1 font-mono">disabled</code> skips verification on this label</li>
          <li><code className="bg-surface-sunken rounded px-1 font-mono">pr_feedback_label</code> — optional label ghsync moves a task to when it ingests PR feedback (CI failure, merge conflict, review comments) instead of the failure path; needs a human transition from this label to it</li>
        </ul>
        <p>
          Tasks created without an explicit label — GitHub Issue imports, scheduled tasks, and API
          creates that omit one — land on the workflow's <strong>human-gate label</strong>: the
          lowest <code className="bg-surface-sunken rounded px-1 font-mono">sort_order</code>{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">agent_ignore</code> label (falling back
          to the first label if none is marked <code className="bg-surface-sunken rounded px-1 font-mono">agent_ignore</code>),
          so a human promotes them before an agent picks them up. There is no reserved label name — in
          the default workflow this happens to be <code className="bg-surface-sunken rounded px-1 font-mono">not_ready</code>.
        </p>
      </section>

      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Transitions</h3>
        <ul className="flex flex-col gap-1 list-disc list-inside">
          <li><code className="bg-surface-sunken rounded px-1 font-mono">from</code> / <code className="bg-surface-sunken rounded px-1 font-mono">to</code> — source and destination label names</li>
          <li><code className="bg-surface-sunken rounded px-1 font-mono">trigger</code> — <code className="bg-surface-sunken rounded px-1 font-mono">agent</code>, <code className="bg-surface-sunken rounded px-1 font-mono">human</code>, or <code className="bg-surface-sunken rounded px-1 font-mono">both</code>: who is allowed to make this move</li>
          <li><code className="bg-surface-sunken rounded px-1 font-mono">path</code> — <code className="bg-surface-sunken rounded px-1 font-mono">success</code> or <code className="bg-surface-sunken rounded px-1 font-mono">failure</code>: which outcome this transition represents, used by the Approve/Reject actions</li>
        </ul>
        <p>Only transitions you define are allowed — a task can never skip to a label with no matching transition.</p>
      </section>

      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">YAML Example</h3>
        <pre className="bg-surface-sunken rounded p-3 font-mono text-xs text-fg overflow-x-auto whitespace-pre">
{EXAMPLE_WORKFLOW_YAML}
        </pre>
      </section>

      <p className="text-xs text-fg-subtle">
        For the full reference — including the default workflow, Approve/Reject semantics, and engine
        rules — see <code className="bg-surface-sunken rounded px-1 font-mono">docs/workflows.md</code> in the repo.
      </p>
    </>
  )
}

export function HomeHelp() {
  return (
    <>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Home</h3>
        <p>
          The control room: a live picture of the active workflow, what is waiting on you, what
          the agents are doing and what today is costing. The pill at the top shows whether
          dispatch is running or paused (a paused provider or a tripped spend cap), and how many
          worker slots are in use. &ldquo;Workers n / m&rdquo; is the agent runs running now across
          all workflows over the global worker limit (MAX_WORKERS). Each running task uses one
          worker; review passes run inside that one run, so they do not use more.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Scene</h3>
        <p>
          The band across the top shows task counts per station as an Office, a Robots crew or a
          Factory line. Stations that are human gates are highlighted in pink while tasks wait
          there. On short or narrow screens the scene starts collapsed into a slim pipeline
          strip; the toggle expands it again and remembers your choice.
        </p>
        <p>
          &ldquo;Agent working&rdquo; counts only tasks whose agent run is running now; the other
          tasks in agent stages (queued, starting, blocked, paused or held back) are shown as
          &ldquo;N waiting&rdquo;. A task whose agent asked a question counts as waiting on human.
          In a workflow shown stage by stage, a stage shows its total plus how many are running.
          Characters work at a desk only while their run is running, so &ldquo;Agent working&rdquo;
          for the shown workflow is at most the Workers n.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Needs you</h3>
        <p>
          Everything waiting on you, grouped as Decide, Answer and Fix setup, oldest first. N is
          the same count as the badge on Home in the navigation. Click a row to open it in the review
          popup: approve, request changes, reply, retry or fix without leaving Home. j/k or
          ↑/↓ move, a approves, r requests changes (or focuses the reply), ↵ opens the full task
          page, Esc closes. Below, Auto-approving rows count down to an automatic approval (h or Hold keeps it for you) and Approved for you today lists the last 24h of policy approvals with Undo; neither counts. Ages over 30 minutes turn amber. When something new arrives the panel is tinted and the page edge pulses pink (no pulse with reduced motion).
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Running now</h3>
        <p>
          Active agent runs with a live timer and, underneath, the tool call each is running now. Dashed &ldquo;Free slot&rdquo; rows show how many
          more runs the worker limit allows. When several repos are busy their per-repo
          concurrency is listed underneath.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Today</h3>
        <p>
          Today&rsquo;s spend (always shown, whether or not a cap is set) and, when a cap is set, the spend
          against the global spend cap (with a marker for the projected total). &ldquo;Today&rdquo; is the UTC calendar day,
          the same day the spend cap and the Usage page&rsquo;s daily table use, and spend counts every run that used
          tokens, including cancelled and interrupted ones. Runs with no known price show as &ldquo;unknown&rdquo; or
          &ldquo;+ n unpriced&rdquo; instead of $0.00. Also the number of tasks done today and the verify pass rate (&ndash; when nothing was verified), plus your Claude 5-hour, weekly and monthly-credit usage (whichever your account has).
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Recent activity</h3>
        <p>
          The bar along the bottom lists the last three events since you opened the page (task
          moves, agent results, verify results, PR conflicts, new items for you, provider pauses),
          each with its time. It starts empty and is not saved. On phones only the latest shows.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Screen</h3>
        <p>Home asks the browser to keep the screen awake while it is visible, so it works as a wall display.</p>
      </section>
    </>
  )
}

export function UsageHelp() {
  return (
    <>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Monthly credits</h3>
        <p>
          One row per provider account with a monthly credit limit (set on the Providers page).
          Spend is tracked from this app's own run costs, per usage pool, so configs that share an
          account share one total; when they have different limits the smallest non-zero limit
          applies. The allowance resets on the configured day (UTC midnight). Amber from 80%, red
          at 100%. Runs with unknown cost (unpriced models) count as $0 and are flagged (&ldquo;+ n unpriced&rdquo;),
          so treat the figure as a lower bound. Once used up, new work skips that account and falls back to
          the next provider; with no fallback, tasks wait with a "credit limit" reason until the reset.
          Runs already in progress finish.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Claude usage</h3>
        <p>
          Live utilization of your Claude account's 5-hour and weekly rate-limit windows and,
          for Team/Enterprise accounts, its monthly credit limit (shown as $used / $limit). Windows
          your account doesn't have are hidden. Fetched from Anthropic using the login in{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">~/.claude</code>; hidden when
          unavailable.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Cost estimates</h3>
        <p>
          <strong>One definition of spend:</strong> every total on this page (cost, by day, by provider,
          by repo, by task), the spend caps, the monthly credits and the Performance table count every run
          that used tokens, whatever its ending: completed, failed, waiting, cancelled, interrupted or still
          running. Days are UTC calendar days, the same as the spend cap. Providers are the ones each run
          really used, so a fallback run is credited to the fallback. Runs with no recorded provider (older
          runs, or a provider that was deleted) are in an <strong>Unattributed</strong> row so the parts add
          up to the total. A run with no known price shows as &ldquo;unknown&rdquo; or &ldquo;+ n unpriced&rdquo;, never as
          $0.00.
        </p>
        <p>
          Per-provider and per-model cost breakdowns, sourced differently per provider. The{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">claude</code> and{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">opencode</code> CLIs report their
          own authoritative cost (which may be legitimately $0 under a subscription plan). The{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">codex_cli</code> provider has no
          cost figure of their own, so their tokens are priced from the table you configure on the{' '}
          <strong>Pricing</strong> page instead. The{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">qwen_code</code> CLI reports tokens
          but no cost, so they are priced from the same table. A claude or qwen run that ended before
          the CLI reported its final figure (cancelled, steered, timed out) keeps the tokens seen so far,
          priced from the table. A run whose model isn't in the pricing table is flagged "cost unknown"
          rather than silently shown as $0.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Global spend ceiling</h3>
        <p>
          If <code className="bg-surface-sunken rounded px-1 font-mono">MAX_DAILY_COST_USD</code> and/or{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">MAX_MONTHLY_COST_USD</code> are set
          on the server, this section shows spend-vs-cap bars and a burn-rate forecast for the
          current day/month. Crossing a cap <strong>halts new dispatch</strong> — runs already in
          flight are left to finish, but no new agent run will start until spend drops back under
          the cap (or the window rolls over).
        </p>
      </section>
    </>
  )
}

export function PerformanceHelp() {
  return (
    <>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Breaking down by version</h3>
        <p>
          Use <strong>Break down by</strong> to split each agent config's rows by config version
          (every behavioural edit to the config is a new version, and runs are tagged with the
          version they were dispatched with), provider config, repo or task type. Rows with fewer
          than 5 tasks done are greyed out as low-sample. Runs from before version history show as
          "unversioned".
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Outcome quality</h3>
        <p>
          <strong>Success rate measures whether a run exited cleanly — it does not measure whether
          the work stuck.</strong> A config with a high success rate but a high rework rate finishes
          confidently and then gets bounced back; that's worse than a config with a lower success
          rate but little rework. These metrics answer "did the work stick":
        </p>
        <ul className="list-disc list-inside space-y-1">
          <li>
            <strong>Cost to done</strong> — average total spend across every run of a task
            (including failed and retried ones), from creation until it reached a terminal label.
          </li>
          <li>
            <strong>Rework rate</strong> — the percentage of finished tasks that moved backward
            into a label they'd already occupied at least once (bounced back for more work),
            attributed to whichever run caused the bounce-back.
          </li>
          <li>
            <strong>Human-touch rate</strong> — the percentage of finished tasks that needed at
            least one human-triggered move along the way, not just a final approval.
          </li>
          <li>
            <strong>Review burden</strong> — average review comments received per finished task.
          </li>
          <li>
            <strong>Escalation rate</strong> — the percentage of a config's finished runs that
            ended waiting on a human instead of completing.
          </li>
        </ul>
        <p>
          Every rate is shown with its sample size (n); rates computed from fewer than 10 tasks or
          runs are flagged as low-sample and should be treated with caution — a config with 2 tasks
          at 100% is not more reliable than one with 200 tasks at 85%. Use the repo filter to check
          whether a config's numbers hold up on a specific codebase, since aggregate numbers can
          hide a config that's excellent on one repo and poor on another.
        </p>
        <p>
          <strong>Attribution:</strong> “Tasks done” and every rate derived from it attribute a task
          to its <em>last</em> run's agent config, except rework's numerator, which is attributed to
          whichever run caused the bounce-back.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Agent config performance</h3>
        <p>
          Aggregated stats per agent config: number of runs, success rate, average/P90 run
          duration, and average runs per task. Success rate is still useful for spotting a flaky
          or crashing config, but it's a weaker signal than the outcome-quality metrics above —
          use it alongside them, not instead of them.
        </p>
        <p>
          The table counts every run that used tokens (so its rows add up to the Usage total), including
          cancelled and interrupted runs, which are shown as their own counts. Runs of an agent config that
          was later deleted share a “Deleted agent” row; the provider column lists every provider the
          runs really used. <strong>P90 duration and turns leave out cancelled and interrupted runs on
          purpose</strong>, as they stopped early.
        </p>
        <p>
          Success rate shows completed/failed/waiting-human counts. “Avg runs/task” counts{' '}
          <code>agent_runs</code> rows per done task (dispatch/retry cycles), not the internal LLM
          turns within a run that “Max turns” caps; each done task's credit is split across every
          config that contributed a run. The retry snapshot is attributed entirely to a task's last
          run's config and reflects its current retry counter, which resets to 0 on success or
          escalation to a human; it is not a lifetime count.
        </p>
      </section>
    </>
  )
}

export function BoardHelp() {
  return (
    <>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Columns &amp; cards</h3>
        <p>
          Each column is a workflow <strong>label</strong>. Dragging a card to another column
          attempts the matching <strong>transition</strong> — only moves defined in the active
          workflow are allowed; anything else is rejected. Use the workflow picker in the header
          to switch which workflow's board you're viewing.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Fitting the board</h3>
        <p>
          Empty columns shrink to a narrow strip (hover or drag over one to expand it), and
          terminal columns like Done start collapsed to a count — click to expand; your choice is
          remembered per workflow. <strong>Group by repo</strong> splits the board into one
          swimlane per repo and is kept in the URL.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Agents pick up work automatically</h3>
        <p>
          Any label with an agent-triggered transition is watched by the dispatcher: once a task
          lands there (and the label isn't marked <code className="bg-surface-sunken rounded px-1 font-mono">agent_ignore</code>),
          an agent run is created automatically using the agent config bound to that label. Human
          gated columns wait for you to Approve/Reject instead.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Filters &amp; bulk actions</h3>
        <p>
          Use the search box and repo/type/git-state filters to narrow the board. The{' '}
          <strong>Archived</strong> toggle switches between the normal board and archived tasks.
          Select multiple cards (shift-click for a range) to pause, resume, archive/unarchive
          (unarchive only shows while the Archived toggle is on), or move them together via the
          bulk action bar.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Creating a task</h3>
        <p>
          Use "+ Add Task" on the board to open the new-task form. You choose the repo, workflow,
          type, and optionally start from a saved template (see the <strong>Templates</strong>{' '}
          page).
        </p>
      </section>
    </>
  )
}

export function ChatHelp() {
  return (
    <>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">What this is</h3>
        <p>
          An interactive terminal session with an AI provider, running against a repo of your
          choice — useful for ad-hoc exploration, debugging, or one-off requests outside the
          task/workflow pipeline. Sessions are independent of tasks: nothing here moves a task
          between labels or triggers the dispatcher.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Starting a session</h3>
        <p>
          Pick a repo and a provider config in "New terminal", then start chatting. Each session
          keeps its own scrollback and can be resumed later from the session list on the left.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">On mobile</h3>
        <p>
          A key bar sits under the terminal with the keys a phone keyboard lacks — Esc, Tab,
          Shift+Tab (mode switching in the Claude CLI), arrows, Home/End and page up/down. Scroll
          it sideways for more. <strong>Ctrl</strong> is sticky: tap it, then type a letter on your
          keyboard to send Ctrl+that key (Ctrl+R, Ctrl+A, …); tap it again to cancel.
        </p>
      </section>
    </>
  )
}

export function AgentsHelp() {
  return (
    <>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Experiments</h3>
        <p>
          Try a candidate config on a share (1–90%) of the tasks that newly reach this agent&apos;s
          label while the rest keep the current config. A task keeps its arm for every later run.
          Compare first-pass success, rework, human-touch, cost to done and duration per arm
          (flagged &quot;not enough data&quot; under 10 done tasks per arm), then <strong>Stop</strong>{' '}
          or <strong>Promote</strong> the candidate as the agent&apos;s new version. One experiment
          runs per agent.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">History</h3>
        <p>
          Each behavioural change (prompt, provider, fallbacks, ladder, effort, limits, permissions,
          plugins/MCP, command lists) is saved as a numbered version with its author and an optional
          change note. Renaming, relabelling, enabling or reordering priority does not create a
          version. Expand a version to see the prompt diff against the previous one, or restore it
          as a new version.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">What an agent config is</h3>
        <p>
          An agent config binds a set of workflow <strong>labels</strong> to a{' '}
          <strong>provider config</strong> (see the Providers page) plus its own settings: system
          prompt, token/turn limits, timeout, retries, and optional plugins/MCP servers or command
          allow/deny lists. When a task lands on one of its labels, the dispatcher uses this config
          to run the agent.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Labels &amp; transitions</h3>
        <p>
          The labels you assign here must exist in a workflow, and only labels reachable by an{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">agent</code>-triggered transition
          actually get picked up automatically — configure the workflow's transitions on the{' '}
          <strong>Workflows</strong> page.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Budgets, subtasks &amp; effort</h3>
        <p>
          <code className="bg-surface-sunken rounded px-1 font-mono">max_cost_usd</code> sets a per-task
          spending cap, cumulative across all of a task's runs (pre-dispatch guard on every provider; a mid-run kill switch too, on
          providers that support it — see the <strong>Pricing</strong> page's help). Enabling{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">subtasks_enabled</code> lets the
          agent split its work into child tasks via the <code className="bg-surface-sunken rounded px-1 font-mono">create_subtask</code>{' '}
          MCP tool, up to <code className="bg-surface-sunken rounded px-1 font-mono">max_subtasks</code>; the separate{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">cross_repo_subtasks_enabled</code> flag also lets it target another
          repo (that child gets its own branch and PR).{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">effort</code> is a reasoning-effort
          hint that's silently ignored on providers that don't support it.
        </p>
        <p>
          Support for all of these — plus turn limits and the command allow/deny lists — varies a
          lot by provider (e.g. the command{' '}
          <strong>allowlist doesn't effectively restrict</strong>{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">claude</code> — use the denylist
          there instead, and <code className="bg-surface-sunken rounded px-1 font-mono">opencode</code>'s
          allow/deny lists and turn cap rely on its own unverified permission/config semantics).
          The form surfaces inline warnings when a setting won't do what you'd expect for the
          selected provider; see the Capability Matrix in{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">docs/agents.md</code> for the full
          picture.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Templates</h3>
        <p>
          Use "Templates" in the sidebar to start from a pre-filled config (planner, coder,
          reviewer, etc.) instead of building one from scratch.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Permission mode (claude)</h3>
        <p>
          Controls which <code className="bg-surface-sunken rounded px-1 font-mono">--permission-mode</code>{' '}
          the claude CLI runs under for this agent's task runs. Leaving it unset keeps the CLI's own
          default (currently <code className="bg-surface-sunken rounded px-1 font-mono">auto</code>) — a
          cloud safety classifier that can transiently deny harmless commands (e.g.{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">gofmt</code>) when that classifier is
          unavailable. <code className="bg-surface-sunken rounded px-1 font-mono">bypassPermissions</code>{' '}
          skips approval prompts entirely, which is useful for unattended runs.
        </p>
        <p>
          The command denylist stays enforced in every mode, including{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">bypassPermissions</code> — verified
          against a live claude CLI, a denylisted command is still refused even with approval prompts
          bypassed. It is still a guardrail, not a sandbox: it matches command prefixes, so an agent
          can get around it with <code className="bg-surface-sunken rounded px-1 font-mono">sh -c</code>,{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">env</code>, an interpreter or a
          script, and it won't contain an untrusted or prompt-injected agent.
        </p>
      </section>
    </>
  )
}

export function ProvidersHelp() {
  return (
    <>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">What a provider config is</h3>
        <p>
          A provider config is the reusable provider/model/credentials triple — which provider CLI
          or API to use, which model, and the environment variables (e.g. an API key) needed to
          authenticate it. Agent configs and Chat sessions reference a provider config by id, so
          the same credentials can be shared across many agents instead of duplicated.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Provider types</h3>
        <ul className="flex flex-col gap-1 list-disc list-inside">
          <li><code className="bg-surface-sunken rounded px-1 font-mono">claude</code> — the Claude Code CLI, authenticated via its own login/session</li>
          <li><code className="bg-surface-sunken rounded px-1 font-mono">qwen_code</code>, <code className="bg-surface-sunken rounded px-1 font-mono">codex_cli</code>, <code className="bg-surface-sunken rounded px-1 font-mono">opencode</code> — other CLI-based providers</li>
        </ul>
        <p>
          The <code className="bg-surface-sunken rounded px-1 font-mono">anthropic</code> and{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">llm</code> providers were{' '}
          <strong>removed</strong> in v0.17.0. Configs still on them fail at dispatch — switch them to a
          supported provider.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Checking readiness</h3>
        <p>
          After saving a config, check the <strong>Health</strong> page to confirm its credentials
          and CLI/API are reachable before assigning it to an agent.
        </p>
      </section>
    </>
  )
}

export function PricingHelp() {
  return (
    <>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">What this configures</h3>
        <p>
          USD price per 1M input/output tokens. It's the sole cost source for the{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">codex_cli</code> provider, which
          reports no cost of its own. The{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">claude</code> and{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">opencode</code> CLIs report their
          own authoritative final cost and never read this table for that. However,{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">claude</code> and{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">qwen_code</code> both use this table
          for their <strong>mid-run cost watchdog</strong> — the kill switch that cancels a run once
          projected spend crosses its budget. It prices a run by the model the CLI reports (the
          short names <code className="bg-surface-sunken rounded px-1 font-mono">sonnet</code>,{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">opus</code> and{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">haiku</code> have no row of their own).
          If neither the reported nor the configured model is priced here, the watchdog can't enforce
          the limit; the run log says so, and only the pre-dispatch guard still applies, even though the final reported
          cost for <code className="bg-surface-sunken rounded px-1 font-mono">claude</code> is unaffected.
        </p>
        <p>
          The optional <strong>cached</strong> and <strong>cache write</strong> $/1M columns price
          prompt-cache hits and first-time cache writes separately from the regular input rate —
          cache reads are typically far cheaper than a full input token and cache writes somewhat
          more expensive. Leaving either empty bills those tokens at the regular input price.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Fallback behavior</h3>
        <p>
          Matching is exact, then exact after removing one trailing date (<code className="bg-surface-sunken rounded px-1 font-mono">-20251101</code>,{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">-2024-08-06</code>) or{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">[1m]</code> suffix. A new version never takes an older model's
          price. A row here wins over a built-in row for the same id.
        </p>
        <p>
          A model with no row here falls back to an internal, approximate hardcoded table. A run
          whose model matches neither is flagged "cost unknown" in its run history rather than
          silently showing $0. Models that ran with no price (from runs recorded since this was added)
          are listed in a warning panel above the table with an "Add row" shortcut. Changes take effect on the
          next run — no restart needed. Saving the table also prices runs that were flagged "cost unknown" for a
          model that now has a price, from their stored tokens (older runs without a token split are
          priced at the full input rate, which can overestimate), so tasks blocked by them can be
          retried.
        </p>
      </section>
    </>
  )
}

export function ReposHelp() {
  return (
    <>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Registering a repo</h3>
        <p>
          A repo is a local directory path that agents run against — their working directory is
          set to this path. If <code className="bg-surface-sunken rounded px-1 font-mono">REPO_BASE_DIR</code>{' '}
          is set on the server, only paths inside it can be registered.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Lessons</h3>
        <p>
          The <strong>Lessons</strong> button on a repo opens short notes (max 300 characters)
          that are shown to future agent runs on that repo. Add, edit, retire or delete them there.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Skills</h3>
        <p>
          <strong>Edit</strong> a repo and pick <strong>Skills</strong> to attach library skills repo-wide:
          they are copied into the worktree for every agent run on this repo. Manage the library under
          Settings → Skills.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Agent runtime (toolchain pins)</h3>
        <p>
          The <strong>Agent runtime</strong> section pins the language versions agent runs use for
          this repo (go, node, python, rust, ruby, java, godot), installed on demand via{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">mise</code> and cached across repos.
          Leave it empty and nothing changes — runs use the server image's built-in toolchain
          exactly as before. If a pinned toolchain can't be installed, the task escalates to{' '}
          <em>Waiting for human</em> instead of silently running on the wrong version.
        </p>
        <p>
          <strong>Detect from repo</strong> (edit form only) scans the repo root and its immediate
          subdirectories for version-pin files (<code className="bg-surface-sunken rounded px-1 font-mono">go.mod</code>,{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">.nvmrc</code>,{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">.python-version</code>, …) and
          pre-fills suggestions — it never saves on its own. It only reads dedicated version-pin
          files, so a node project without an{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">.nvmrc</code>/<code className="bg-surface-sunken rounded px-1 font-mono">.node-version</code>{' '}
          detects nothing for node: add one, or type the version manually. Pins apply to task runs
          and chat sessions alike; the agent CLI itself always runs on the app's bundled Node.js.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">GitHub integration</h3>
        <p>
          Set a <code className="bg-surface-sunken rounded px-1 font-mono">remote_url</code> pointing at
          GitHub to enable PR auto-open on a workflow's{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">create_pr</code> label, issue import,
          and PR-review auto-transition. These need <code className="bg-surface-sunken rounded px-1 font-mono">gh</code>{' '}
          auth (<code className="bg-surface-sunken rounded px-1 font-mono">gh auth login</code> or{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">GITHUB_TOKEN</code>) — check the{' '}
          <strong>Health</strong> page to confirm it's configured.
        </p>
        <p>
          <code className="bg-surface-sunken rounded px-1 font-mono">issue_writeback_enabled</code> posts
          the task's status back as a comment on the source GitHub issue (under{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">issue_writeback_label</code> if set).{' '}
          <code className="bg-surface-sunken rounded px-1 font-mono">pr_review_auto_transition_enabled</code>{' '}
          lets review comments left on an agent-opened PR auto-transition the task back for rework
          instead of waiting for a human to move it. <code className="bg-surface-sunken rounded px-1 font-mono">max_concurrent_runs</code>{' '}
          caps how many agent runs this repo allows at once, regardless of how many tasks are ready.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Issue sync</h3>
        <p>
          Turning on "Import GitHub Issues" periodically creates board tasks from open issues
          (optionally filtered to one label) in the repo's assigned workflow — and keeps them in
          sync afterward. If the issue's title, body, or labels change upstream, the task is
          updated to match (subject to the update policy below); if the issue closes or loses the
          filter label, the task is flagged rather than silently left behind.
        </p>
        <p>
          The label filter here is deprecated in favor of <strong>Intake Rules</strong>{' '}
          (Settings → Intake Rules), which can match on more than one label and shape the
          resulting task (template, priority, target label, cost budget) rather than just
          filtering which issues come in. It's still honoured for one more release; existing
          values were migrated into equivalent rules automatically.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Keeping tasks in sync (update policy)</h3>
        <p>
          <code className="bg-surface-sunken rounded px-1 font-mono">issue_sync_update_policy</code>{' '}
          controls when upstream edits are allowed to overwrite the task:
        </p>
        <ul className="flex flex-col gap-1 list-disc list-inside">
          <li><strong>gate</strong> (default) — only while the task is still in the workflow's human-gate column; once it moves past that, the task is frozen even if the issue keeps changing.</li>
          <li><strong>always</strong> — upstream edits apply no matter where the task currently sits.</li>
          <li><strong>never</strong> — drift is still detected, but nothing is written to the task.</li>
        </ul>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Closed or unlabeled issue action</h3>
        <p>
          <code className="bg-surface-sunken rounded px-1 font-mono">issue_sync_gone_action</code>{' '}
          decides what happens when the source issue closes or stops matching the label filter:
        </p>
        <ul className="flex flex-col gap-1 list-disc list-inside">
          <li><strong>flag</strong> (default) — just marks the task so you can see it needs a look; no other action taken.</li>
          <li><strong>archive</strong> — also archives the task.</li>
          <li><strong>move</strong> — also moves the task to <code className="bg-surface-sunken rounded px-1 font-mono">issue_sync_gone_label</code>.</li>
        </ul>
        <p>
          A task with a currently running agent is always just flagged, never archived or moved —
          it's re-checked on the next sweep once the run finishes.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Issue comment sync</h3>
        <p>
          <code className="bg-surface-sunken rounded px-1 font-mono">issue_comment_sync_enabled</code>{' '}
          (off by default) ingests the source issue's comment thread onto the task, so the
          pre-work discussion isn't invisible to the agent. Only comments from people with write
          access to the repo are ingested, and this app's own write-back comments are always
          filtered out. Comments follow the same update policy as field sync above (frozen once
          the task leaves the gate column, by default). Ingested comments are passed to the agent
          as clearly marked untrusted context — never treated as instructions.
        </p>
      </section>
    </>
  )
}

export function TemplatesHelp() {
  return (
    <>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">What templates are for</h3>
        <p>
          A template is a reusable title/description/type preset for recurring shapes of work
          (e.g. "Upgrade dependency"). It pre-fills the "New Task" form so you don't retype the
          same boilerplate every time. Pick a Workflow to have tasks from the template use it;
          leave it on Default to use the repo/board default.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Recurring schedules</h3>
        <p>
          A template can also be attached to a cron schedule against a repo, so a new task is
          created automatically on that schedule — no human has to click "New Task". Deleting a
          template also deletes any schedules that use it.
        </p>
      </section>
    </>
  )
}

export function IntakeRulesHelp() {
  return (
    <>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">What intake rules are for</h3>
        <p>
          A rule matches an incoming imported issue or a firing schedule (source, repo, labels,
          title/body pattern, issue author association) and applies shaping to the task it
          creates: a template, priority, target label, workflow override, and/or cost budget.
          Rules are evaluated first-match-wins, in the order shown below — the first enabled rule
          whose conditions all hold wins, and no rule after it is considered.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">The auto-start safety gate</h3>
        <p>
          Imported issues land on the workflow's human-review gate label by default, so a person
          promotes them before an agent ever runs — the mitigation for untrusted imported issue
          content. A rule can target a different, agent-triggerable label instead (skipping that
          review step), but only when it also restricts the issue author's association to
          OWNER, MEMBER, or COLLABORATOR. The form blocks saving a rule that would auto-start
          without that constraint.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">issue_sync_label is deprecated</h3>
        <p>
          The old per-repo "only import issues with this label" setting still controls which
          issues are fetched for one more release, but an intake rule with a matching
          match_labels condition is the way to both filter and shape new work going forward.
          Existing issue_sync_label values were migrated into equivalent rules automatically.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Preview</h3>
        <p>
          "Preview matches" checks a rule (saved or still being edited) against the repo's most
          recently imported tasks, using the exact same matching logic the importer and
          scheduler use at runtime — so what you see previewed is what will actually happen.
        </p>
      </section>
    </>
  )
}

export function TaskDetailHelp() {
  return (
    <>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Tabs</h3>
        <p>
          <strong>Overview</strong> — title/description, metadata (label, type, branch, git
          state, PR link, priority, cost budget), attachments, run history, label history,
          subtasks, and dependencies. <strong>Logs</strong> — a summary of the selected run
          (outcome and why, agent/model, duration, cost, files changed, commands and tests)
          followed by its steps grouped into collapsible sections, ending with the next step.
          Turn on Debug to see every raw event. <strong>Diff</strong> — the
          in-flight or last run's file diff, with inline review comments.
        </p>
        <p>
          On design-workflow tasks the <strong>Design</strong> tab replaces Diff. Pick a
          revision (and <em>Compare with</em> another) at the top. Files are grouped into Docs,
          Mockups and Other, with dots for changed, new and unchanged. Markdown opens Rendered
          or as Source, with a Changes mode. Mockups render in a sandboxed frame with a
          Desktop / Tablet / Phone toggle, zoom-to-fit and open in a new tab. The proposed tasks
          table is read-only.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Review layout</h3>
        <p>
          On wide screens (1280px and up), a task waiting at a human gate shows{' '}
          <strong>Approve</strong> / <strong>Request changes</strong> in the header, with the
          diff (or the plan, on plan-review labels) beside the review brief, verification and
          runs. Approve reads "Approve and open PR" when the next label opens a PR. On tablets the
          brief stacks above the diff; on phones a compact brief sits at the top and
          Approve / Request changes are pinned at the bottom.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Design review and approval</h3>
        <p>
          At the design gate the review screen opens on the Design tab. The rail shows the
          critic&apos;s notes and Revisions (with the cost of each run). <strong>Approve</strong>{' '}
          opens the approval panel instead of approving at once. In it, tick the tasks to create
          (unticking a task also unticks its dependents; re-ticking one asks to start it without
          its blocker and drops that dependency), edit titles and descriptions (drafts are saved
          in this browser), choose the target workflow and start label, and add an optional note.
        </p>
        <p>
          Approving creates the tasks with their dependencies and moves the design to approved.
          Approved designs are final, so a follow-up is a new design.{' '}
          <strong>Request changes</strong> sends it back to design with your feedback for the next
          revision. Save to repo is not available yet.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Details</h3>
        <p>
          Dependencies, force move, label history and source comments live under the collapsed{' '}
          <strong>Details</strong> toggle. Force move bypasses the workflow's rules for a stuck task.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Run history &amp; retries</h3>
        <p>
          Every dispatch of this task is its own <strong>run</strong>, shown oldest-first. A
          failed or escalated run doesn't erase progress — the task's next run reuses context
          (and, where the provider supports it, resumes the same provider-side session) rather
          than starting cold. Click a run to view its logs.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Approve / Reject</h3>
        <p>
          Shown when the task is waiting on a human-triggered transition. <strong>Approve</strong>{' '}
          moves the task forward on its <code className="bg-surface-sunken rounded px-1 font-mono">success</code>{' '}
          path. <strong>Reject</strong> requires a note explaining what's wrong and moves the task
          on its <code className="bg-surface-sunken rounded px-1 font-mono">failure</code> path — the
          note is injected into the next run's prompt as feedback.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Diff review comments</h3>
        <p>
          Leave an inline comment on a line in the Diff tab to flag something for the agent. Open
          comments are passed to the next run as context it's expected to address; resolving one
          yourself (or having the agent resolve it via its tools) marks it done without waiting
          for a new run.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Subtasks &amp; dependencies</h3>
        <p>
          If the assigned agent config has subtasks enabled, it can split this task into children
          via the <code className="bg-surface-sunken rounded px-1 font-mono">create_subtask</code> MCP
          tool — shown in the Subtasks panel. Dependencies let a task declare it must wait on
          another task reaching a terminal label before the dispatcher will pick it up.
        </p>
      </section>
    </>
  )
}

export function HealthHelp() {
  return (
    <>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">What this checks</h3>
        <p>
          Provider readiness — the <code className="bg-surface-sunken rounded px-1 font-mono">claude</code>{' '}
          and <code className="bg-surface-sunken rounded px-1 font-mono">codex_cli</code> CLI logins,
          and any leftover configs on removed providers — plus
          supporting infrastructure: GitHub auth for PRs/issue sync, the configured repo base
          directory, the MCP sidecar the task-editor tools depend on, automatic local backups,
          database size, and the app's own version/update-available status. Green means ready;
          yellow/red need attention before you run a task with that provider.
        </p>
        <p>
          Problems are tiered: only a paused provider shows a banner; other problems show as a
          counted dot on Settings. Advice (backups, repo base directory, update checks, database
          size) can be snoozed with &quot;Don&apos;t remind me&quot;. API authentication is a
          security warning and can&apos;t be snoozed.
        </p>
        <p>
          When a spend cap is reached, a provider is paused, or an account is at its usage limit,
          a &quot;Work is stopped&quot; card at the top says what is stopped or held up and offers
          Resume or Sign in where that helps.
        </p>
      </section>
      <section className="flex flex-col gap-1.5">
        <h3 className="text-fg font-semibold">Fixing a red/yellow row</h3>
        <p>
          Follow the message shown on the row — it usually points at a missing credential, an
          unauthenticated CLI, or a misconfigured path. Re-run "Refresh" after fixing it to
          confirm.
        </p>
      </section>
    </>
  )
}
