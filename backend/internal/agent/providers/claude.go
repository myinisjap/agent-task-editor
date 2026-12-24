package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/agentuser"
)

// ClaudeRunner runs the claude CLI in headless mode (-p + stream-json).
type ClaudeRunner struct {
	// Path to the claude binary. Defaults to "claude" (resolved via PATH).
	BinaryPath string
	MCP        *MCPManager
	// UploadDir is the server-side directory where task attachments are stored.
	// Reserved for future use.
	UploadDir string
	// BackendURL lets the create_subtask MCP tool post children live to the
	// backend REST API (same container). Set from server config. The bearer
	// token is a per-run scoped one minted in MCPManager.Prepare.
	BackendURL string
	// PriceResolver resolves model to USD-per-1M pricing for the mid-run cost
	// watchdog (see cost_watchdog.go). claude's own
	// terminal total_cost_usd is authoritative and always used for the final
	// persisted Result.CostUSD — this resolver is only consulted to *project*
	// cost from incremental token usage while the run is still in flight.
	// nil falls back to the hardcoded pricing table (defaultPriceResolver).
	PriceResolver PriceResolver
}

func (r *ClaudeRunner) binary() string {
	if r.BinaryPath != "" {
		return r.BinaryPath
	}
	return "claude"
}

const (
	claudeBuiltinTools         = "Edit,Read,Bash"
	claudeReadOnlyBuiltinTools = "Read,Bash"
)

// buildClaudeArgs constructs the CLI argument list for the claude binary
// given the run input, whether the task-editor MCP sidecar is enabled, and
// the (optional) prepared MCP config. Extracted as a standalone function so
// the arg-construction logic (in particular the --max-turns default/override
// behavior) can be unit tested without spawning a subprocess.
func buildClaudeArgs(input agent.RunInput, sidecarEnabled bool, mcpCfg *MCPRunConfig) ([]string, error) {
	var extraServerNames []string
	for _, name := range input.AgentConfig.EnabledMCPServers {
		if name == "" || name == "task-editor" {
			continue
		}
		extraServerNames = append(extraServerNames, name)
	}

	// --tools removes built-ins from the model's toolset; --allowedTools only
	// auto-approves. Review fan-out passes and PR reviews get a read-only set
	// (no role field exists on AgentConfig, so planning/review configs keep
	// the normal set). Under --bare the CLI (2.1.325) only sends Bash, Edit and
	// Read (Write/Glob/Grep/Skill are absent even when requested; see
	// claude_capture_test.go), so only those are requested.
	builtins := claudeBuiltinTools
	if input.ReviewPass != nil || input.PRReview != nil {
		builtins = claudeReadOnlyBuiltinTools
	}
	allowedTools := builtins
	if sidecarEnabled {
		allowedTools += ",mcp__task-editor__get_task_transitions,mcp__task-editor__signal_complete,mcp__task-editor__request_human,mcp__task-editor__update_task_notes,mcp__task-editor__store_info,mcp__task-editor__resolve_comment"
		// create_subtask is only registered by the sidecar when this config
		// opted in; allow-list it in the same case, otherwise the CLI blocks
		// the call with "haven't granted it yet" even though the tool exists.
		if input.AgentConfig.SubtasksEnabled {
			allowedTools += ",mcp__task-editor__create_subtask"
		}
	}
	// Allow tools from each selected MCP server. Claude Code supports
	// server-level wildcarding via the bare "mcp__<server>" entry; this has
	// not been independently verified against a live CLI run and should be
	// double-checked if MCP tool calls are unexpectedly blocked.
	for _, name := range extraServerNames {
		allowedTools += ",mcp__" + name
	}

	settingsJSON, err := buildClaudeSettingsJSON(input.AgentConfig.EnabledPlugins, input.AgentConfig.CommandAllowlist, input.AgentConfig.CommandDenylist)
	if err != nil {
		return nil, fmt.Errorf("build claude settings: %w", err)
	}

	maxTurns := input.AgentConfig.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 50
	}

	// A resumed session already contains the task context (title, description,
	// notes) as prior conversation turns, so only the new information (human
	// reply, feedback, open review comments) is sent as the next message.
	prompt := buildPrompt(input)
	if input.ResumeSessionID != "" {
		prompt = buildResumePrompt(input)
	}

	args := []string{
		"-p", prompt,
		"--system-prompt", buildSystemPrompt(input) + claudeSkillsSection(input),
		"--output-format", "stream-json",
		"--verbose",
		"--allowedTools", allowedTools,
		"--max-turns", strconv.FormatInt(maxTurns, 10),
		"--bare",
		"--settings", settingsJSON,
		"--tools", builtins,
		"--setting-sources", "user",
		"--system-prompt-snapshot", "off",
		// Always strict: a repo's .mcp.json must never load, even without
		// --mcp-config (then no MCP servers are available).
		"--strict-mcp-config",
	}
	if input.ResumeSessionID != "" {
		args = append(args, "--resume", input.ResumeSessionID)
	}
	if input.AgentConfig.Model != "" {
		args = append(args, "--model", input.AgentConfig.Model)
	}
	if v, ok := claudeEffort(input.AgentConfig.Effort); ok {
		args = append(args, "--effort", v)
	}
	// PermissionMode is an explicit per-agent-config choice; empty (unset)
	// omits the flag entirely, leaving the claude CLI's own default
	// ("auto", a cloud safety classifier) in place — byte-identical to the
	// spawn args before this field existed. See AgentConfig.PermissionMode.
	// NOTE: permissions.deny (commandDenylist, above) is still enforced even
	// under "bypassPermissions" — verified empirically against a live claude
	// binary (v2.1.238): a denylisted Bash command was refused
	// (permission_denied event, populated permission_denials) despite
	// --permission-mode bypassPermissions. bypassPermissions only skips the
	// interactive *approval* prompt; it does not override an explicit deny
	// rule.
	if input.AgentConfig.PermissionMode != "" {
		args = append(args, "--permission-mode", input.AgentConfig.PermissionMode)
	}
	// Design runs write to DESIGN_OUT, outside the (read-only) cwd, and read
	// related-repo checkouts.
	if input.DesignOutDir != "" {
		args = append(args, "--add-dir", input.DesignOutDir)
		for _, c := range input.DesignCheckouts {
			if c.Dir != input.RepoPath {
				args = append(args, "--add-dir", c.Dir)
			}
		}
	}
	if mcpCfg != nil {
		args = append(args, "--mcp-config", mcpCfg.ConfigFile)
	}
	return args, nil
}

func (r *ClaudeRunner) Run(ctx context.Context, input agent.RunInput, logCh chan<- agent.LogEntry) (agent.Result, error) {
	// The agent-user claude reads ~/.claude/.credentials.json, which the host
	// may have rewritten owner-only since the last run.
	if home, err := os.UserHomeDir(); err == nil {
		agentuser.ShareClaudeConfig(home)
	}

	// Set up MCP sidecar if manager is configured. Additionally, if the agent
	// config has user-selected Claude MCP servers (from ~/.claude.json), merge
	// their raw config entries into the same --mcp-config file — even if the
	// task-editor sidecar itself is disabled — so selections still take effect.
	var mcpCfg *MCPRunConfig
	var extraServerNames []string
	for _, name := range input.AgentConfig.EnabledMCPServers {
		if name == "" || name == "task-editor" {
			continue
		}
		extraServerNames = append(extraServerNames, name)
	}

	sidecarEnabled := r.MCP != nil && r.MCP.ServerBinary != ""
	if sidecarEnabled || len(extraServerNames) > 0 {
		home, _ := os.UserHomeDir()
		extraServers := rawMCPServerConfigsFrom(home, extraServerNames)

		mgr := r.MCP
		if mgr == nil {
			// No task-editor sidecar configured, but the user selected MCP
			// servers — still produce an --mcp-config file with just those.
			mgr = &MCPManager{}
		}
		var err error
		mcpCfg, err = mgr.Prepare(input.RunID, input.Transitions, input.OpenReviewComments, extraServers, &SubtaskEnv{
			BackendURL:  r.BackendURL,
			TaskID:      input.Task.ID,
			Enabled:     input.AgentConfig.SubtasksEnabled,
			MaxSubtasks: input.AgentConfig.MaxSubtasks,
			CrossRepo:   agent.CrossRepoSubtasksAllowed(input),
			PRReview:    input.PRReview,
			ReviewPass:  input.ReviewPass != nil,
		})
		if err != nil {
			return agent.Result{Status: "failed"}, fmt.Errorf("prepare mcp: %w", err)
		}
		defer mcpCfg.Cleanup()
	}

	res, info, err := r.runAttempt(ctx, input, sidecarEnabled, mcpCfg, logCh)
	if info.costExceeded != nil {
		// The cost watchdog killed this attempt — never retry as a cold
		// start (that would just start spending against the same
		// already-exhausted budget again).
		res.CostWarned = info.costWarned
		res.SessionCostUSD = info.sessionCostUSD
		return res, err
	}
	// NOTE: when the resume below falls back to a cold start, the failed
	// first attempt's partial usage is dropped. That attempt produced no
	// stream output (see shouldFallBackToColdStart), so there is nothing to
	// record except a resumeError run that never started a conversation.
	if input.ResumeSessionID != "" && shouldFallBackToColdStart(info) {
		// The --resume target most likely no longer exists (session expired,
		// CLI updated, state moved). Non-fatal: retry once from a cold start
		// with the full prompt.
		logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("could not resume session %s — starting a fresh session", input.ResumeSessionID), At: time.Now()}
		input.ResumeSessionID = ""
		res, info, err = r.runAttempt(ctx, input, sidecarEnabled, mcpCfg, logCh)
	}
	res.CostWarned = info.costWarned
	res.SessionCostUSD = info.sessionCostUSD
	return res, err
}

// attemptInfo carries the signals runAttempt observed that Run needs to decide
// whether a failed --resume attempt should be retried as a cold start.
type attemptInfo struct {
	// sawStream is true once at least one well-formed stream-json line arrived —
	// evidence the CLI actually started a conversation.
	sawStream bool
	// resumeError is true when the output carried an explicit
	// session-not-found signal for the --resume target.
	resumeError bool
	// exitedWithError is true when the subprocess exited non-zero (for any reason).
	exitedWithError bool
	// costWarned is true if the mid-run cost watchdog crossed the warning
	// threshold at any point during this attempt.
	costWarned bool
	// costExceeded is set when the watchdog cancelled the subprocess because
	// projected cost crossed the effective budget. Run() must not retry a
	// resume/cold-start fallback when this is set.
	costExceeded *agent.ErrCostBudgetExceeded
	// costExceededUsage carries the run's own cumulative token usage (and
	// this run's own incremental cost, i.e. costExceeded.SpentUSD minus the
	// watchdog's prior-spend baseline — NOT the full task-wide projection) at
	// the moment the watchdog cancelled the subprocess. The killed run never
	// reaches its terminal "result" event, so this is the only usage/cost
	// data available to persist — without it, the run's agent_runs row would
	// record cost_usd=0 despite having genuinely spent money, and
	// SumTaskCost (which the pre-dispatch budget guard and dashboards read)
	// would silently undercount, letting a kill/resume/re-kill cycle
	// repeatedly overspend the same "budget".
	costExceededUsage *runUsage
	// sessionCostUSD is the cumulative session cost to store as the baseline
	// for the next resume of this session (0 if there is none). Normally it
	// is the CLI's terminal total_cost_usd for the whole session, before
	// ownSessionCost subtracted earlier runs. When the run ended without that
	// final figure (cancelled, steered, timed out, killed) it is
	// ResumeSessionCostUSD (when the same session was resumed) plus this
	// run's own estimate from the price table; with an unpriced model it is
	// just the carried-over baseline, so the next run's total-minus-baseline
	// absorbs this run's real share: nothing is lost and nothing repeats.
	// Run copies it onto Result.SessionCostUSD.
	sessionCostUSD float64
}

// ownSessionCost returns u with CostUSD reduced to this run's own share.
// claude's terminal total_cost_usd covers the whole session, so on a resumed
// session it also counts every earlier run resumed into it; recording it as
// is made each resumed run's cost_usd the running session total and
// over-counted task, daily and monthly spend. The earlier runs' share is
// input.ResumeSessionCostUSD (the total the previous run of the session
// reported). A cold start, or a resume that fell back to a new session, keeps
// the total. The second return value is the unadjusted session total.
// With no final usage (the run ended without a result event) it returns
// (nil, 0); runAttempt then records an estimate from the running token totals
// and derives the session baseline itself (see attemptInfo.sessionCostUSD).
func ownSessionCost(u *runUsage, input agent.RunInput, session string) (*runUsage, float64) {
	if u == nil || u.CostUSD <= 0 {
		return u, 0
	}
	total := u.CostUSD
	if input.ResumeSessionID == "" || session != input.ResumeSessionID {
		return u, total
	}
	own := *u
	own.CostUSD = max(0, total-input.ResumeSessionCostUSD)
	return &own, total
}

// shouldFallBackToColdStart reports whether a resumed attempt failed in a way
// that points at the resume itself: either the CLI said the session doesn't
// exist, or it exited with an error before producing any stream output.
func shouldFallBackToColdStart(info attemptInfo) bool {
	if info.resumeError {
		return true
	}
	return info.exitedWithError && !info.sawStream
}

func (r *ClaudeRunner) runAttempt(ctx context.Context, input agent.RunInput, sidecarEnabled bool, mcpCfg *MCPRunConfig, logCh chan<- agent.LogEntry) (agent.Result, attemptInfo, error) {
	var info attemptInfo

	args, err := buildClaudeArgs(input, sidecarEnabled, mcpCfg)
	if err != nil {
		return agent.Result{Status: "failed"}, info, err
	}

	timeoutSecs := input.AgentConfig.TimeoutSecs
	if timeoutSecs <= 0 {
		timeoutSecs = 600
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSecs)*time.Second)
	defer cancel()

	env := mergeEnv(providerBaseEnv(claudeEnvAllowlist), input.AgentConfig.Env)
	env = withDesignEnv(env, input)
	env, err = CredentialEnv("claude", env, input.AgentConfig.Env, CLIEnvOptions{})
	if err != nil {
		return agent.Result{Status: "failed"}, info, err
	}
	env = withGitIdentityEnv(ctx, env, input)
	// Force-disabled: the CLI self-updating mid-run inside a container we
	// version and rebuild ourselves (CLAUDE_CLI_VERSION in backend/Dockerfile)
	// would silently drift the running binary away from what's pinned, and
	// surfaces as an "update available" warning in every chat/task run
	// regardless. Appended last so it always wins over any operator-set
	// DISABLE_AUTOUPDATER in the backend's own env.
	env = append(env, "DISABLE_AUTOUPDATER=1")

	if err := checkArgvLimits("claude", args, input); err != nil {
		return agent.Result{Status: "failed"}, info, err
	}
	runBinary, runArgs, env, err := applyRuntime(input.Runtime, r.binary(), sanitizeArgs(args), env)
	if err != nil {
		return agent.Result{Status: "failed"}, info, err
	}
	cmd := newCLICommand(runCtx, runBinary, runArgs...)
	cmd.Dir = input.RepoPath
	cmd.Env = agentuser.Env(env) // HOME etc. of the agent account when isolated

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return agent.Result{Status: "failed"}, info, fmt.Errorf("stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return agent.Result{Status: "failed"}, info, fmt.Errorf("stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return agent.Result{Status: "failed"}, info, fmt.Errorf("start claude: %w", err)
	}

	logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("started claude pid=%d", cmd.Process.Pid), At: time.Now()}
	if v, ok := claudeEffort(input.AgentConfig.Effort); ok {
		// The claude CLI only warns (does not error) on an unsupported model
		// or an org-restricted effort level, silently falling back to the
		// default — logging what was actually requested here lets an
		// operator cross-reference against the CLI's own stderr warning
		// (see effort.go) if the effect looks wrong.
		logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("requested effort=%s", v), At: time.Now()}
	}

	var (
		wg                  sync.WaitGroup
		outcome             string
		finalText           string
		sessionID           string
		rateLimited         bool
		rateLimitMsg        string
		transient           bool
		maxTurnsHit         bool
		usage               *runUsage
		cumInputTokens      int64
		cumOutputTokens     int64
		cumCacheReadTokens  int64
		cumCacheWriteTokens int64
		seenMessageIDs      map[string]bool
		stdoutTruncated     bool
		stderrTruncated     bool
		mu                  sync.Mutex
	)
	wg.Add(2)

	// Mid-run cost watchdog: projects total task cost (prior spend + this
	// run's cumulative token usage) as assistant-message usage events arrive,
	// and cancels the subprocess if the projection crosses the effective
	// budget. Inert (Price lookups skipped entirely) when input.CostBudgetUSD
	// is 0 (no cap configured). See cost_watchdog.go.
	//
	// The watchdog starts with the configured model, but the model the CLI
	// reports on the stream-json "system"/"init" event wins whenever it has a
	// price (see observeReportedModel): the configured name is often a short
	// alias (sonnet/opus/haiku) with no price row, or empty. Without this the
	// watchdog would stay inert for the whole run.
	watchdog := newCostWatchdog(input.CostBudgetUSD, input.CostSpentUSD, input.CostWarnRatio, r.PriceResolver, input.AgentConfig.Model)

	// Stream stdout (stream-json lines)
	go func() {
		defer wg.Done()
		// ponytail: dev-only raw capture to review/improve parsing. Set
		// AGENT_RAW_LOG_DIR to dump every stdout line verbatim to
		// <dir>/<runID>.jsonl. Off by default; no DB, no product surface.
		rawDump := openRawDump(input.RunID)
		defer rawDump.Close()
		scanErr := scanLines(stdout, func(line string) {
			if line == "" {
				return
			}
			rawDump.WriteLine(line)
			ev := classifyStreamJSON(line)
			logCh <- ev.Entry
			mu.Lock()
			if ev.Outcome != "" {
				outcome = ev.Outcome
			}
			if ev.IsResult && ev.ResultText != "" {
				finalText = ev.ResultText
			}
			if ev.Model != "" {
				// Price by the model the CLI reports (see the watchdog
				// comment above).
				if watchdog.observeReportedModel(context.Background(), ev.Model) {
					logCh <- agent.LogEntry{Type: agent.LogSystem, Content: watchdog.unpricedMessage(), At: time.Now()}
				}
			}
			if ev.Usage != nil {
				if ev.IsResult {
					// Authoritative final total — replaces any running
					// projection built from assistant-message deltas.
					usage = ev.Usage
				} else {
					// Assistant-message usage is per-turn, not cumulative —
					// sum it to build the running total the watchdog projects
					// against. total_cost_usd is never set on these, so the
					// watchdog derives cost from tokens via the pricing table.
					//
					// Claude Code can split one API message into several
					// "assistant" events sharing the same message.id, each
					// repeating that message's *full* usage — count each
					// distinct message.id's usage exactly once, or a split
					// message would multiply its tokens into the running
					// total. An event with no message.id (older CLI
					// versions, or a message type that never had the field)
					// is always counted, matching the pre-dedup behavior.
					count := true
					if ev.MessageID != "" {
						if seenMessageIDs == nil {
							seenMessageIDs = make(map[string]bool)
						}
						if seenMessageIDs[ev.MessageID] {
							count = false
						} else {
							seenMessageIDs[ev.MessageID] = true
						}
					}
					if count {
						cumInputTokens += ev.Usage.InputTokens
						cumOutputTokens += ev.Usage.OutputTokens
						cumCacheReadTokens += ev.Usage.CacheReadInputTokens
						cumCacheWriteTokens += ev.Usage.CacheCreationInputTokens
					}
					if watchdog.active() {
						if watchdog.checkPriced(context.Background()) {
							logCh <- agent.LogEntry{Type: agent.LogSystem, Content: watchdog.unpricedMessage(), At: time.Now()}
						}
						if projected, warn, exceeded := watchdog.observe(context.Background(), cumInputTokens, cumCacheReadTokens, cumCacheWriteTokens, cumOutputTokens); warn || exceeded {
							if warn {
								info.costWarned = true
								logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("cost watchdog: projected run cost ($%.2f) has crossed the warning threshold (budget $%.2f)", projected, input.CostBudgetUSD), At: time.Now()}
							}
							if exceeded {
								info.costExceeded = &agent.ErrCostBudgetExceeded{SpentUSD: projected, BudgetUSD: input.CostBudgetUSD}
								// This run's own incremental cost is the
								// projection minus the watchdog's prior-spend
								// baseline (input.CostSpentUSD) — projected
								// includes cost already recorded by earlier
								// runs, which must not be double-counted here.
								info.costExceededUsage = &runUsage{
									InputTokens:              cumInputTokens,
									OutputTokens:             cumOutputTokens,
									CacheReadInputTokens:     cumCacheReadTokens,
									CacheCreationInputTokens: cumCacheWriteTokens,
									CostUSD:                  projected - input.CostSpentUSD,
								}
								logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("cost watchdog: projected run cost ($%.2f) has crossed the budget ($%.2f) — cancelling run", projected, input.CostBudgetUSD), At: time.Now()}
								cancel()
							}
						}
					}
				}
			}
			if ev.SessionID != "" {
				sessionID = ev.SessionID
				info.sawStream = true
			}
			if isResumeErrorLine(line) {
				info.resumeError = true
			}
			mu.Unlock()
			// Prefer the structured classification from the typed "result"
			// event. Raw-line sniffing (ClassifyLine) is reserved for lines
			// that never parsed as stream-json: a successfully-parsed
			// assistant/tool_use/tool_result/etc. event has already been
			// classified by the typed path above, and its Content is the
			// agent's own prose or file contents — re-sniffing it is pure
			// false-positive surface (e.g. a diff hunk header containing
			// "429"). See errclass.go and issue #335.
			class := ev.Class
			if class == agent.ClassNone && !ev.Parsed {
				class = agent.ClassifyLine(line)
			}
			switch class {
			case agent.ClassRateLimit:
				mu.Lock()
				rateLimited = true
				if ev.ResultText != "" {
					rateLimitMsg = ev.ResultText
				}
				mu.Unlock()
			case agent.ClassTransient:
				mu.Lock()
				transient = true
				mu.Unlock()
			case agent.ClassMaxTurns:
				mu.Lock()
				maxTurnsHit = true
				mu.Unlock()
			}
		})
		if scanErr != nil {
			mu.Lock()
			stdoutTruncated = true
			mu.Unlock()
		}
	}()

	// Stream stderr
	go func() {
		defer wg.Done()
		scanErr := scanLines(stderr, func(line string) {
			logCh <- agent.LogEntry{Type: agent.LogStderr, Content: line, At: time.Now()}
			if isResumeErrorLine(line) {
				mu.Lock()
				info.resumeError = true
				mu.Unlock()
			}
			switch agent.ClassifyLine(line) {
			case agent.ClassRateLimit:
				mu.Lock()
				rateLimited = true
				mu.Unlock()
			case agent.ClassTransient:
				mu.Lock()
				transient = true
				mu.Unlock()
			}
		})
		if scanErr != nil {
			mu.Lock()
			stderrTruncated = true
			mu.Unlock()
		}
	}()

	wg.Wait()
	err = cmd.Wait()
	info.exitedWithError = err != nil

	mu.Lock()
	finalUsage := usage
	finalSession := sessionID
	truncated := stdoutTruncated || stderrTruncated
	partialIn, partialOut, partialRead, partialWrite := cumInputTokens, cumOutputTokens, cumCacheReadTokens, cumCacheWriteTokens
	mu.Unlock()
	finalUsage, info.sessionCostUSD = ownSessionCost(finalUsage, input, finalSession)

	// A run that ends without the CLI's terminal result event (cancelled,
	// steered, timed out, killed) still burned the tokens seen so far. Record
	// them from the running totals, priced from the price table with a
	// context that survives the cancellation that likely ended this run, and
	// flag the run unpriced when the model has no price.
	var partial bool
	var partialKnown bool
	if finalUsage == nil && partialIn+partialOut+partialRead+partialWrite > 0 {
		partial = true
		est, known := estimateClaudeCostUSD(context.WithoutCancel(ctx), r.PriceResolver, watchdog.model, partialIn, partialRead, partialWrite, partialOut)
		partialKnown = known
		finalUsage = &runUsage{
			InputTokens: partialIn, OutputTokens: partialOut,
			CacheReadInputTokens: partialRead, CacheCreationInputTokens: partialWrite,
			CostUSD: est,
		}
		base := 0.0
		if input.ResumeSessionID != "" && finalSession == input.ResumeSessionID {
			base = input.ResumeSessionCostUSD
		}
		info.sessionCostUSD = base + est
	}
	applyFinal := func(res *agent.Result) {
		applyUsage(res, finalUsage)
		if partial {
			res.PricedModel = watchdog.model
			res.CostUnknown = !partialKnown
		}
	}

	if info.costExceeded != nil {
		// The watchdog already cancelled the subprocess (via cancel() in the
		// scan loop above); err here is just the resulting context-cancelled
		// exit, which we deliberately don't classify as transient/rate-limit —
		// a budget stop must escalate to waiting_human, not retry.
		logCh <- agent.LogEntry{Type: agent.LogSystem, Content: "claude run stopped: mid-run cost budget exceeded", At: time.Now()}
		res := agent.Result{Status: "failed", SessionID: finalSession}
		// A killed run never reaches its terminal "result" event, so
		// finalUsage is always nil here — persist the watchdog's own
		// cumulative-usage/incremental-cost snapshot instead, or the run
		// would record cost_usd=0 despite having genuinely spent money (see
		// attemptInfo.costExceededUsage).
		applyUsage(&res, info.costExceededUsage)
		if info.costExceededUsage != nil {
			// costExceededUsage.CostUSD is this run's own share, so the
			// session baseline is what was already recorded plus that.
			base := 0.0
			if input.ResumeSessionID != "" && finalSession == input.ResumeSessionID {
				base = input.ResumeSessionCostUSD
			}
			info.sessionCostUSD = base + info.costExceededUsage.CostUSD
		}
		return res, info, info.costExceeded
	}

	if truncated {
		// A single line exceeded the scan buffer limit — the rest of that
		// stream was dropped from the point the cap was hit. Surface it as a
		// visible warning rather than letting the run silently report
		// "completed" with missing output (see scan.go for detail).
		logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("claude output stream truncated: a single line exceeded the %d-byte scan limit (bufio.ErrTooLong) — run output is incomplete", maxScanLineBytes), At: time.Now()}
		res := agent.Result{Status: "failed", SessionID: finalSession}
		applyFinal(&res)
		return res, info, &agent.ErrTransient{Cause: fmt.Errorf("claude output truncated at scan buffer limit")}
	}

	if err != nil && runCtx.Err() == context.DeadlineExceeded {
		logCh <- agent.LogEntry{Type: agent.LogSystem, Content: "agent timed out", At: time.Now()}
		// A timeout is ambiguous — it could be a genuinely stuck/looping agent
		// or a transient hang (e.g. network stall). Treat it as transient so
		// it counts against the task's bounded retry budget instead of
		// retrying forever unconditionally, but don't require an infra
		// signal to have been seen in the logs.
		res := agent.Result{Status: "failed", SessionID: finalSession}
		applyFinal(&res)
		return res, info, &agent.ErrTransient{Cause: fmt.Errorf("claude run timed out")}
	}
	if err != nil {
		logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("claude exited: %v", err), At: time.Now()}
		mu.Lock()
		rl := rateLimited
		rlMsg := rateLimitMsg
		tr := transient
		mu.Unlock()
		if rl {
			message := "claude CLI 429: Request rejected by API rate limit"
			if rlMsg != "" {
				message = rlMsg
			}
			resetAt := parseClaudeResetTime(rlMsg, time.Now())
			if !resetAt.IsZero() {
				logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("claude rate limit resets at %s (retrying then)", resetAt.Format(time.RFC3339)), At: time.Now()}
			}
			res := agent.Result{Status: "failed", SessionID: finalSession}
			applyFinal(&res)
			return res, info, &agent.ErrRateLimit{ResetAt: resetAt, Message: message}
		}
		if tr {
			res := agent.Result{Status: "failed", SessionID: finalSession}
			applyFinal(&res)
			return res, info, &agent.ErrTransient{Cause: fmt.Errorf("claude CLI exited with transient infra error: %w", err)}
		}
	}

	// claude exits 0 on error_max_turns (unlike auth errors/crashes, which
	// exit non-zero), so this must be checked regardless of err — otherwise
	// the MCP/outcome fallthrough below would report the run as a normal
	// "completed" result and the turn cap would silently have no effect.
	mu.Lock()
	mth := maxTurnsHit
	mu.Unlock()
	if mth {
		logCh <- agent.LogEntry{Type: agent.LogSystem, Content: "claude hit its configured max-turns limit", At: time.Now()}
		res := agent.Result{Status: "failed", SessionID: finalSession}
		applyFinal(&res)
		configuredMaxTurns := input.AgentConfig.MaxTurns
		if configuredMaxTurns <= 0 {
			configuredMaxTurns = 50
		}
		return res, info, &agent.ErrMaxTurns{MaxTurns: int(configuredMaxTurns)}
	}

	// MCP result takes priority; fall back to OUTCOME text parsing if the
	// agent completed without calling signal_complete.
	if mcpCfg != nil {
		r := mcpCfg.ReadResult()
		if r.Outcome == "" && outcome != "" {
			r.Outcome = outcome
		}
		r.FinalText = finalText
		// ReadResult() (the MCP sidecar result file) has no knowledge of
		// token usage/cost — that only comes from the CLI's stream-json
		// "result" message — so merge it in here.
		applyFinal(&r)
		r.SessionID = finalSession
		// Any non-zero exit from the claude binary means something went wrong
		// (e.g. auth error, crash, bad config). Even if a signal_complete outcome
		// was recorded, a non-zero exit overrides it — the agent may have signalled
		// before crashing, or the exit code may reflect an internal SDK error.
		if err != nil {
			if r.Outcome != "" {
				logCh <- agent.LogEntry{Type: agent.LogSystem, Content: exitErrorOutcomeMsg("claude", r.Outcome), At: time.Now()}
			}
			failed := agent.Result{Status: "failed", SessionID: finalSession}
			applyFinal(&failed)
			return failed, info, nil
		}
		return r, info, nil
	}

	// Non-zero exit means the agent failed regardless of any parsed outcome.
	// For example, claude exits 1 on auth errors, crashes, or internal failures.
	if err != nil {
		if outcome != "" {
			logCh <- agent.LogEntry{Type: agent.LogSystem, Content: exitErrorOutcomeMsg("claude", outcome), At: time.Now()}
		}
		failed := agent.Result{Status: "failed", SessionID: finalSession}
		applyFinal(&failed)
		return failed, info, nil
	}
	res := agent.Result{Status: "completed", Outcome: outcome, FinalText: finalText, SessionID: finalSession}
	applyFinal(&res)
	return res, info, nil
}

// buildClaudeSettingsJSON builds the JSON payload passed via --settings,
// defaulting every plugin installed on this machine to disabled and then
// enabling only those explicitly selected in enabledPlugins. If plugin
// discovery fails or returns nothing, falls back to a minimal settings
// object that just enables the selected plugins, so explicit selections
// still take effect even without a full inventory.
//
// commandAllowlist/commandDenylist, if non-empty, are translated into
// Claude Code's native "permissions.allow"/"permissions.deny" settings keys
// using "Bash(pattern)" entries — the same syntax Claude Code's
// --allowedTools/--disallowedTools flags accept. This is best-effort
// defense-in-depth (matched by the Claude CLI itself, not by this codebase),
// not a full sandbox.
//
// IMPORTANT (verified against a live claude binary, v2.1.198): "permissions.deny"
// reliably blocks matching Bash commands — commandDenylist is fully enforced.
// However "permissions.allow" only *auto-approves* matching commands and does
// NOT act as an exclusive allowlist: because the bare "Bash" tool is already
// granted via --allowedTools (required for the agent to run any command at
// all), a command that matches no commandAllowlist pattern is still permitted
// to run under permission-mode "default"/bypassPermissions — it is simply not
// auto-approved. There is currently no known claude CLI mechanism to make Bash
// itself default-deny while allowing only specific patterns. commandAllowlist
// is therefore NOT an effective restriction for the claude provider today; only
// commandDenylist should be relied on. See docs/providers/claude.md for detail.
func buildClaudeSettingsJSON(enabledPlugins, commandAllowlist, commandDenylist []string) (string, error) {
	selected := make(map[string]bool, len(enabledPlugins))
	for _, id := range enabledPlugins {
		if id != "" {
			selected[id] = true
		}
	}

	enabled := map[string]bool{}
	installed, err := ListInstalledClaudePlugins()
	if err == nil && len(installed) > 0 {
		for _, p := range installed {
			enabled[p.ID] = selected[p.ID]
		}
		// In case a selected plugin isn't in the discovered inventory (e.g. installed
		// after last discovery, or discovery is stale), still explicitly enable it.
		for id, on := range selected {
			if on {
				enabled[id] = true
			}
		}
	} else {
		for id, on := range selected {
			if on {
				enabled[id] = true
			}
		}
	}

	payload := map[string]any{"enabledPlugins": enabled}

	if len(commandAllowlist) > 0 || len(commandDenylist) > 0 {
		permissions := map[string]any{}
		if len(commandAllowlist) > 0 {
			allow := make([]string, 0, len(commandAllowlist))
			for _, p := range commandAllowlist {
				if p == "" {
					continue
				}
				allow = append(allow, "Bash("+p+")")
			}
			if len(allow) > 0 {
				permissions["allow"] = allow
			}
		}
		if len(commandDenylist) > 0 {
			deny := make([]string, 0, len(commandDenylist))
			for _, p := range commandDenylist {
				if p == "" {
					continue
				}
				deny = append(deny, "Bash("+p+")")
			}
			if len(deny) > 0 {
				permissions["deny"] = deny
			}
		}
		if len(permissions) > 0 {
			payload["permissions"] = permissions
		}
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// envOverridesKey reports whether the user-supplied env sets key (given
// upper-case) to a non-empty value, matching the key case-insensitively.
func envOverridesKey(userEnv map[string]string, key string) bool {
	for k, v := range userEnv {
		if strings.EqualFold(k, key) && strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// dropInheritedEnv removes the named keys from env unless the user-supplied
// env sets them itself (those entries are the operator's explicit choice).
func dropInheritedEnv(env []string, userEnv map[string]string, keys ...string) []string {
	userSet := map[string]bool{}
	for k := range userEnv {
		userSet[strings.ToUpper(k)] = true
	}
	drop := map[string]bool{}
	for _, k := range keys {
		if !userSet[k] {
			drop[k] = true
		}
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if drop[strings.ToUpper(name)] {
			continue
		}
		out = append(out, kv)
	}
	return out
}
