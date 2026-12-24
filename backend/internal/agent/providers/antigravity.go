package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/agentuser"
)

// AntigravityRunner runs Google's Antigravity CLI (`agy -p`) headless.
//
// Partly verified: written from the agy CHANGELOG (1.0.0–1.5.21) and then checked on agy 1.6.3
// (stream format, resume id, deny rules, skills, image reading). Remaining assumptions
// are marked "UNVERIFIED" in a comment, and docs/providers/antigravity.md
// lists them.
//
// Auth is the agent user's own Google sign-in (stored under ~/.gemini and/or
// the system keyring) or GEMINI_API_KEY / AGY_ADC_AUTH /
// GOOGLE_APPLICATION_CREDENTIALS. agy only uses GEMINI_API_KEY when settings carry
// modelProvider "gemini"; see agent.AntigravityUseGeminiKey for the precedence
// (config-env key wins; an inherited key only when no sign-in token exists;
// ADC never). HOME is deliberately NOT overridden so the
// login stays visible; per-run config goes through `--settings <file>`.
type AntigravityRunner struct {
	// BinaryPath of agy. Defaults to "agy" (resolved via PATH).
	BinaryPath string
	MCP        *MCPManager
	// UploadDir is unused: images are listed in the prompt by their
	// .task_attachments/ worktree path (agy's -p has no attach flag).
	UploadDir string
	// BackendURL lets create_subtask post to the backend REST API.
	BackendURL string
	// PriceResolver prices the run's tokens (agy reports no USD) and the mid-run
	// cost watchdog's projection.
	PriceResolver PriceResolver
	// SignedIn overrides the agy sign-in token check (tests); nil uses
	// agent.AntigravitySignedIn.
	SignedIn func() bool
}

func (r *AntigravityRunner) binary() string {
	if r.BinaryPath != "" {
		return r.BinaryPath
	}
	return "agy"
}

// antigravityMissingConvMarker: `--conversation <unknown id>` exits non-zero
// with `conversation "<id>" not found` (from the agy CHANGELOG).
func antigravityResumeMissing(line string) bool {
	l := strings.ToLower(line)
	return strings.Contains(l, `conversation "`) && strings.Contains(l, "not found")
}

// antigravityPermissionRule translates a shared "*"-glob command pattern into
// an agy permission rule. agy matches `command(<prefix>)` by strict prefix and
// `command(regex:<re>)` by regex, so globs are not usable verbatim:
//   - "regex:<re>" passes through as command(regex:<re>) (native agy rule).
//   - no "*": command(<pattern>); under agy this is a prefix match, so it is
//     broader than an exact match.
//   - a single trailing "*": the star and preceding whitespace are stripped
//     (as for qwen), giving a prefix rule: "git status*" -> command(git status).
//     A bare "*" becomes command(regex:^.*$).
//   - any other "*": an anchored regex, segments QuoteMeta'd and joined by
//     ".*": "git push * --force" -> command(regex:^git push .* --force$).
//
// Returns "" for empty input; callers skip those.
func antigravityPermissionRule(pattern string) string {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return ""
	}
	if strings.HasPrefix(pattern, "regex:") {
		return "command(" + pattern + ")"
	}
	n := strings.Count(pattern, "*")
	if n == 0 {
		return "command(" + pattern + ")"
	}
	if n == 1 && strings.HasSuffix(pattern, "*") {
		prefix := strings.TrimRight(strings.TrimSuffix(pattern, "*"), " \t")
		if prefix == "" {
			return "command(regex:^.*$)"
		}
		return "command(" + prefix + ")"
	}
	parts := strings.Split(pattern, "*")
	for i, seg := range parts {
		parts[i] = regexp.QuoteMeta(seg)
	}
	return "command(regex:^" + strings.Join(parts, ".*") + "$)"
}

// antigravitySettingsContent renders the per-run `--settings` JSON:
// permission allow/deny rules from the agent's command lists, plus (when
// withMCP) an `mcp(task-editor/*)` allow rule.
//
// agy 1.5.22 treats unknown --settings keys as fatal (`Error: --settings:
// unknown setting "mcpServers"`). Accepted keys: permissions, model,
// modelProvider, orchestrator, agentMode, enableTerminalSandbox,
// allowNonWorkspaceAccess, toolPermission, artifactReviewPolicy. MCP servers
// are read only from ~/.gemini/config/mcp_config.json or a plugin's
// mcp_config.json, so the sidecar is not wired; only `permissions` is emitted. modelProvider
// (when non-empty) makes agy use GEMINI_API_KEY.
func antigravitySettingsContent(allowlist, denylist []string, withMCP bool, modelProvider string) ([]byte, error) {
	perms := map[string]any{}
	allow := []string{}
	for _, p := range allowlist {
		if r := antigravityPermissionRule(p); r != "" {
			allow = append(allow, r)
		}
	}
	deny := []string{}
	for _, p := range denylist {
		if r := antigravityPermissionRule(p); r != "" {
			deny = append(deny, r)
		}
	}
	if withMCP {
		allow = append(allow, "mcp("+antigravityMCPServerName+"/*)")
	}
	if len(allow) > 0 {
		perms["allow"] = allow
	}
	if len(deny) > 0 {
		perms["deny"] = deny
	}
	payload := map[string]any{}
	if len(perms) > 0 {
		payload["permissions"] = perms
	}
	if modelProvider != "" {
		payload["modelProvider"] = modelProvider
	}
	return json.Marshal(payload)
}

// buildAntigravityArgs builds the `agy` argv. settingsPath may be "".
// agy has no system-prompt flag (UNVERIFIED), so the system prompt is
// appended to the -p text, as codex does. Images are listed in the prompt
// text by buildPrompt (.task_attachments/ paths).
func buildAntigravityArgs(input agent.RunInput, settingsPath string, toolsWired bool) []string {
	prompt := buildPrompt(input)
	if input.ResumeSessionID != "" {
		prompt = buildResumePrompt(input)
	}
	prompt += "\n\n" + buildSystemPrompt(input) + "\n\n" + agyToolNote(toolsWired)
	args := []string{
		"-p", prompt,
		"--output-format", "stream-json",
		"--dangerously-skip-permissions",
		// One issue report says agy does not adopt the cwd as its workspace.
		"--add-dir", input.RepoPath,
	}
	if input.DesignOutDir != "" {
		args = append(args, "--add-dir", input.DesignOutDir)
	}
	if settingsPath != "" {
		args = append(args, "--settings", settingsPath)
	}
	if input.AgentConfig.Model != "" {
		args = append(args, "--model", input.AgentConfig.Model)
	}
	if v, ok := antigravityEffort(input.AgentConfig.Effort); ok {
		args = append(args, "--effort", v)
	}
	if input.ResumeSessionID != "" {
		args = append(args, "--conversation", input.ResumeSessionID)
	}
	return args
}

// agyToolNote tells the model how (or whether) it can call the task-editor tools.
func agyToolNote(wired bool) string {
	if wired {
		return "The task-editor tools are served by the MCP server `task-editor`. Call them through your `call_mcp_tool` tool, for example `call_mcp_tool` with " +
			`{"ServerName":"task-editor","ToolName":"signal_complete","Arguments":{"outcome":"success","summary":"..."}}` +
			". Wherever these instructions name `mcp__task-editor__<tool>`, use ToolName `<tool>`. If the call fails, end your final response with exactly OUTCOME: success or OUTCOME: failure."
	}
	return "The task-editor MCP tools (mcp__task-editor__*) are NOT available in this run; do not try to call them. Report the result by ending your final response with exactly: OUTCOME: success or OUTCOME: failure."
}

// agyAttemptFlags reports recoverable startup failures seen during one attempt.
type agyAttemptFlags struct {
	resumeMissing   bool
	effortRejected  bool
	effortAvailable []string
	effortParsed    bool
}

var agyEffortRejectedRe = regexp.MustCompile(`(?i)has no "([^"]*)" effort(?:\s*\(available:\s*([^)]*)\))?`)

var agyEffortRank = []string{"low", "medium", "high", "xhigh", "max"}

func agyEffortRankOf(l string) int {
	for i, v := range agyEffortRank {
		if v == l {
			return i
		}
	}
	return -1
}

// antigravityEffortRejected detects agy's `<model> has no "<x>" effort
// (available: a, b)` startup error. ok is true when at least one known
// available level was parsed.
func antigravityEffortRejected(line string) (rejected bool, available []string, ok bool) {
	m := agyEffortRejectedRe.FindStringSubmatch(line)
	if m == nil {
		return false, nil, false
	}
	for _, p := range strings.Split(m[2], ",") {
		p = strings.ToLower(strings.TrimSpace(p))
		if agyEffortRankOf(p) >= 0 {
			available = append(available, p)
			ok = true
		}
	}
	return true, available, ok
}

// antigravityFallbackEffort picks the highest available level at or below
// requested, else the lowest available. "" means omit --effort.
func antigravityFallbackEffort(requested string, available []string) string {
	req := agyEffortRankOf(strings.ToLower(requested))
	best, bestRank := "", -1
	lowest, lowestRank := "", len(agyEffortRank)
	for _, a := range available {
		r := agyEffortRankOf(a)
		if r < 0 {
			continue
		}
		if r <= req && r > bestRank {
			best, bestRank = a, r
		}
		if r < lowestRank {
			lowest, lowestRank = a, r
		}
	}
	if best == "" {
		best = lowest
	}
	if best == strings.ToLower(requested) {
		return ""
	}
	return best
}

// Run executes agy. Two recoverable startup failures are each retried at most
// once, and the retries compose: an unsupported --effort level is retried with
// the best supported level (or none), and a missing --conversation is retried
// as a fresh conversation. Both fail before any model call, so retries are free.
func (r *AntigravityRunner) Run(ctx context.Context, input agent.RunInput, logCh chan<- agent.LogEntry) (agent.Result, error) {
	effortRetried, resumeRetried := false, false
	for {
		res, flags, err := r.runAttempt(ctx, input, logCh)
		if ctx.Err() != nil {
			return res, err
		}
		if flags.effortRejected && !effortRetried && input.AgentConfig.Effort != "" {
			effortRetried = true
			fb := ""
			if flags.effortParsed {
				fb = antigravityFallbackEffort(input.AgentConfig.Effort, flags.effortAvailable)
			}
			msg := fmt.Sprintf("agy model does not support effort %q; available levels could not be parsed; retrying without --effort", input.AgentConfig.Effort)
			if fb != "" {
				msg = fmt.Sprintf("agy model does not support effort %q (available: %s); retrying with --effort %s", input.AgentConfig.Effort, strings.Join(flags.effortAvailable, ", "), fb)
			} else if flags.effortParsed {
				msg = fmt.Sprintf("agy model does not support effort %q; retrying without --effort", input.AgentConfig.Effort)
			}
			logCh <- agent.LogEntry{Type: agent.LogSystem, Content: msg, At: time.Now()}
			input.AgentConfig.Effort = fb
			continue
		}
		if flags.resumeMissing && !resumeRetried && input.ResumeSessionID != "" {
			resumeRetried = true
			logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("agy has no conversation %q to resume; starting a fresh conversation", input.ResumeSessionID), At: time.Now()}
			input.ResumeSessionID = ""
			continue
		}
		return res, err
	}
}

func (r *AntigravityRunner) runAttempt(ctx context.Context, input agent.RunInput, logCh chan<- agent.LogEntry) (agent.Result, agyAttemptFlags, error) {
	var resumeMissing, effortRejected, effortParsed bool
	var effortAvailable []string
	// agy cannot take the sidecar via --settings, so it is wired through a
	// per-run workspace .agents/mcp_config.json (see below). If that fails the
	// outcome comes from the OUTCOME text marker.
	var mcpCfg *MCPRunConfig
	if r.MCP != nil && r.MCP.ServerBinary != "" {
		var err error
		mcpCfg, err = r.MCP.Prepare(input.RunID, input.Transitions, input.OpenReviewComments, nil, &SubtaskEnv{
			BackendURL:  r.BackendURL,
			TaskID:      input.Task.ID,
			Enabled:     input.AgentConfig.SubtasksEnabled,
			MaxSubtasks: input.AgentConfig.MaxSubtasks,
			CrossRepo:   agent.CrossRepoSubtasksAllowed(input),
			PRReview:    input.PRReview,
			ReviewPass:  input.ReviewPass != nil,
		})
		if err != nil {
			return agent.Result{Status: "failed"}, agyAttemptFlags{}, fmt.Errorf("prepare mcp: %w", err)
		}
		defer mcpCfg.Cleanup()
	}
	toolsWired := false
	if mcpCfg != nil && input.RepoPath != "" {
		entry := mcpServerEntry{Command: r.MCP.ServerBinary, Args: []string{}, Env: mcpCfg.Env}
		// Token revocation is left to mcpCfg.Cleanup (deferred above, runs after this one).
		wsCleanup, err := writeAgyWorkspaceMCP(input.RepoPath, antigravityMCPServerName, entry, func() {})
		if err != nil {
			// Degrade rather than fail: a broken FS or a repo-owned file should
			// not kill the run; the OUTCOME marker still works.
			msg := "agy: could not write .agents/mcp_config.json (" + err.Error() + "); task-editor tools disabled for this run, outcome via OUTCOME: marker"
			if errors.Is(err, errAgyRepoMCPConfig) {
				msg = "agy: repo has its own .agents/mcp_config.json; left untouched — task-editor tools disabled for this run, outcome via OUTCOME: marker"
			}
			logCh <- agent.LogEntry{Type: agent.LogSystem, Content: msg, At: time.Now()}
			mcpCfg.Cleanup()
			mcpCfg = nil
		} else {
			defer wsCleanup()
			toolsWired = true
		}
	} else if mcpCfg != nil {
		mcpCfg.Cleanup()
		mcpCfg = nil
	}

	env := mergeEnv(providerBaseEnv(antigravityEnvAllowlist), input.AgentConfig.Env)
	env, _ = CredentialEnv("antigravity", env, input.AgentConfig.Env, CLIEnvOptions{})
	signedIn := r.SignedIn
	useKey := agent.AntigravityUseGeminiKey(input.AgentConfig.Env, env, signedIn)
	modelProvider := ""
	if useKey {
		modelProvider = agent.AntigravityModelProviderGemini
		logCh <- agent.LogEntry{Type: agent.LogSystem, Content: "agy: using GEMINI_API_KEY (modelProvider=gemini)", At: time.Now()}
	}

	// Per-run settings dir (private; embeds the scoped sidecar token).
	settingsPath := ""
	if mcpCfg != nil || len(input.AgentConfig.CommandAllowlist) > 0 || len(input.AgentConfig.CommandDenylist) > 0 || useKey {
		content, err := antigravitySettingsContent(input.AgentConfig.CommandAllowlist, input.AgentConfig.CommandDenylist, mcpCfg != nil, modelProvider)
		if err != nil {
			return agent.Result{Status: "failed"}, agyAttemptFlags{}, fmt.Errorf("build agy settings: %w", err)
		}
		dir, err := os.MkdirTemp("", "ate-agy-")
		if err != nil {
			return agent.Result{Status: "failed"}, agyAttemptFlags{}, fmt.Errorf("create agy settings dir: %w", err)
		}
		defer func() { _ = os.RemoveAll(dir) }()
		if err := agentuser.ShareDir(dir, false); err != nil {
			return agent.Result{Status: "failed"}, agyAttemptFlags{}, fmt.Errorf("share agy settings dir: %w", err)
		}
		p := filepath.Join(dir, "settings.json")
		if err := os.WriteFile(p, content, 0600); err != nil {
			return agent.Result{Status: "failed"}, agyAttemptFlags{}, fmt.Errorf("write agy settings.json: %w", err)
		}
		if err := agentuser.ShareFile(p); err != nil {
			return agent.Result{Status: "failed"}, agyAttemptFlags{}, fmt.Errorf("share agy settings.json: %w", err)
		}
		settingsPath = filepath.Join(dir, "settings.json")
	}

	args := buildAntigravityArgs(input, settingsPath, toolsWired)

	timeoutSecs := input.AgentConfig.TimeoutSecs
	if timeoutSecs <= 0 {
		timeoutSecs = 600
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSecs)*time.Second)
	defer cancel()
	procCtx, stopProc := context.WithCancel(runCtx)
	defer stopProc()
	maxTurns := input.AgentConfig.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 50
	}

	env = withGitIdentityEnv(ctx, env, input)
	env = withDesignEnv(env, input)
	// Auto-updater off switch; must be exactly "true" ("1" still updates).
	// Appended last so it wins over operator env.
	env = append(env, antigravityDisableAutoUpdateEnv)
	if err := checkArgvLimits("antigravity", args, input); err != nil {
		return agent.Result{Status: "failed"}, agyAttemptFlags{}, err
	}
	runBinary, runArgs, env, err := applyRuntime(input.Runtime, r.binary(), sanitizeArgs(args), env)
	if err != nil {
		return agent.Result{Status: "failed"}, agyAttemptFlags{}, err
	}
	cmd := newCLICommand(procCtx, runBinary, runArgs...)
	cmd.Dir = input.RepoPath
	cmd.Env = agentuser.Env(env)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return agent.Result{Status: "failed"}, agyAttemptFlags{}, fmt.Errorf("stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return agent.Result{Status: "failed"}, agyAttemptFlags{}, fmt.Errorf("stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return agent.Result{Status: "failed"}, agyAttemptFlags{}, fmt.Errorf("start agy: %w", err)
	}
	logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("started agy pid=%d", cmd.Process.Pid), At: time.Now()}

	var (
		wg                sync.WaitGroup
		mu                sync.Mutex
		outcome           string
		sessionID         string
		model             string
		rateLimited       bool
		transient         bool
		agyErrored        bool
		resultStatus      string
		finishedReason    string
		usage             *runUsage
		stepUsage         agyStepUsage
		toolSteps         int64
		seenSteps         = map[string]bool{}
		maxTurnsHit       bool
		stdoutTruncated   bool
		stderrTruncated   bool
		costWarned        bool
		costExceeded      *agent.ErrCostBudgetExceeded
		costExceededUsage *runUsage
	)
	wg.Add(2)

	// Mid-run cost watchdog (see cost_watchdog.go): projects from the per-step
	// agent_response usage and prices by the model agy reports in init.model
	// when none is configured. Inert when no budget is set.
	watchdog := newCostWatchdog(input.CostBudgetUSD, input.CostSpentUSD, input.CostWarnRatio, r.PriceResolver, input.AgentConfig.Model)

	go func() {
		defer wg.Done()
		rawDump := openRawDump(input.RunID)
		defer rawDump.Close()
		scanErr := scanLines(stdout, func(line string) {
			if line == "" {
				return
			}
			rawDump.WriteLine(line)
			ev := classifyAgyJSON(line)
			logCh <- ev.Entry
			mu.Lock()
			if antigravityResumeMissing(line) {
				resumeMissing = true
			}
			if rej, av, ok := antigravityEffortRejected(line); rej && !effortRejected {
				effortRejected, effortAvailable, effortParsed = true, av, ok
			}
			if ev.ToolStep && (ev.StepKey == "" || !seenSteps[ev.StepKey]) {
				if ev.StepKey != "" {
					seenSteps[ev.StepKey] = true
				}
				toolSteps++
				if toolSteps > maxTurns && !maxTurnsHit {
					maxTurnsHit = true
					stopProc()
				}
			}
			if ev.Outcome != "" {
				outcome = ev.Outcome
			}
			if ev.SessionID != "" && (sessionID == "" || ev.IsResult) {
				sessionID = ev.SessionID
			}
			if ev.Model != "" {
				model = ev.Model
			}
			if ev.IsResult {
				resultStatus = ev.Status
				finishedReason = ev.FinishedReason
			}
			if ev.Usage != nil {
				usage = ev.Usage
			}
			if ev.StepUsage != nil {
				stepUsage.add(ev.StepUsage)
			}
			class := ev.Class
			if !ev.IsJSON {
				// Raw-line sniffing only for non-JSON lines (see issue #335).
				if strings.Contains(line, "AGY_ERROR") {
					agyErrored = true
				}
				if class == agent.ClassNone {
					class = agent.ClassifyLine(line)
				}
			}
			switch class {
			case agent.ClassRateLimit:
				rateLimited = true
			case agent.ClassTransient:
				transient = true
			}
			stepSum := stepUsage.sum
			haveStep := ev.StepUsage != nil
			mu.Unlock()
			if ev.Model != "" {
				if watchdog.observeReportedModel(context.Background(), ev.Model) {
					logCh <- agent.LogEntry{Type: agent.LogSystem, Content: watchdog.unpricedMessage(), At: time.Now()}
				}
			}
			if haveStep && watchdog.active() {
				if watchdog.checkPriced(context.Background()) {
					logCh <- agent.LogEntry{Type: agent.LogSystem, Content: watchdog.unpricedMessage(), At: time.Now()}
				}
				// agyUsage folds cache reads into InputTokens; observe expects
				// them additional to input.
				projected, warn, exceeded := watchdog.observe(context.Background(), stepSum.InputTokens-stepSum.CachedInputTokens, stepSum.CachedInputTokens, 0, stepSum.OutputTokens)
				if warn {
					mu.Lock()
					costWarned = true
					mu.Unlock()
					logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("cost watchdog: projected run cost ($%.2f) has crossed the warning threshold (budget $%.2f)", projected, input.CostBudgetUSD), At: time.Now()}
				}
				if exceeded {
					mu.Lock()
					first := costExceeded == nil
					if first {
						costExceeded = &agent.ErrCostBudgetExceeded{SpentUSD: projected, BudgetUSD: input.CostBudgetUSD}
						// This run's own cost excludes prior spend (CostSpentUSD).
						costExceededUsage = &runUsage{InputTokens: stepSum.InputTokens, OutputTokens: stepSum.OutputTokens, CachedInputTokens: stepSum.CachedInputTokens, CostUSD: projected - input.CostSpentUSD}
					}
					mu.Unlock()
					if first {
						logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("cost watchdog: projected run cost ($%.2f) has crossed the budget ($%.2f) - cancelling run", projected, input.CostBudgetUSD), At: time.Now()}
						stopProc()
					}
				}
			}
		})
		if scanErr != nil {
			mu.Lock()
			stdoutTruncated = true
			mu.Unlock()
		}
	}()

	go func() {
		defer wg.Done()
		scanErr := scanLines(stderr, func(line string) {
			logCh <- agent.LogEntry{Type: agent.LogStderr, Content: line, At: time.Now()}
			mu.Lock()
			defer mu.Unlock()
			if antigravityResumeMissing(line) {
				resumeMissing = true
			}
			if rej, av, ok := antigravityEffortRejected(line); rej && !effortRejected {
				effortRejected, effortAvailable, effortParsed = true, av, ok
			}
			if strings.Contains(line, "AGY_ERROR") {
				agyErrored = true
			}
			switch agent.ClassifyLine(line) {
			case agent.ClassRateLimit:
				rateLimited = true
			case agent.ClassTransient:
				transient = true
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

	mu.Lock()
	truncated := stdoutTruncated || stderrTruncated
	hitCap := maxTurnsHit
	steps := toolSteps
	finalUsage := usage
	if stepUsage.seen {
		finalUsage = &stepUsage.sum
	}
	finalSession := sessionID
	finalCostWarned, finalCostExceeded, finalCostExceededUsage := costWarned, costExceeded, costExceededUsage
	usedModel := model
	rl, tr := rateLimited, transient
	failedRun := err != nil || agyErrored || resultStatus == "ERROR"
	reason := finishedReason
	finalOutcome := outcome
	missing := agyAttemptFlags{resumeMissing: resumeMissing, effortRejected: effortRejected, effortAvailable: effortAvailable, effortParsed: effortParsed}
	mu.Unlock()

	priceRun := func(res *agent.Result) {
		m := input.AgentConfig.Model
		if m == "" {
			m = usedModel
		}
		// WithoutCancel: on steer/cancel the run ctx is already done, which
		// would starve the pricing lookup.
		applyUsageWithCost(context.WithoutCancel(ctx), res, finalUsage, r.PriceResolver, m)
		res.TurnsUsed = steps
	}
	fail := func() agent.Result {
		res := agent.Result{Status: "failed", SessionID: finalSession, CostWarned: finalCostWarned}
		priceRun(&res)
		return res
	}

	if finalCostExceeded != nil {
		// The watchdog cancelled the subprocess; escalate rather than
		// classify the resulting kill as transient/failed.
		logCh <- agent.LogEntry{Type: agent.LogSystem, Content: "agy run stopped: mid-run cost budget exceeded", At: time.Now()}
		res := agent.Result{Status: "failed", SessionID: finalSession, CostWarned: finalCostWarned}
		finalUsage = finalCostExceededUsage
		priceRun(&res)
		return res, missing, finalCostExceeded
	}
	if hitCap {
		logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("agy reached max_turns (%d tool steps); stopping the run", maxTurns), At: time.Now()}
		return fail(), missing, &agent.ErrMaxTurns{MaxTurns: int(maxTurns)}
	}
	if truncated {
		logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("agy output stream truncated: a single line exceeded the %d-byte scan limit (bufio.ErrTooLong) — run output is incomplete", maxScanLineBytes), At: time.Now()}
		return fail(), missing, &agent.ErrTransient{Cause: fmt.Errorf("agy output truncated at scan buffer limit")}
	}
	if (err != nil && runCtx.Err() == context.DeadlineExceeded) || reason == "print_timeout" {
		logCh <- agent.LogEntry{Type: agent.LogSystem, Content: "agent timed out", At: time.Now()}
		return fail(), missing, &agent.ErrTransient{Cause: fmt.Errorf("agy run timed out")}
	}
	if failedRun {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("agy exited: %v", err), At: time.Now()}
		} else {
			logCh <- agent.LogEntry{Type: agent.LogSystem, Content: "agy reported an error (AGY_ERROR / result status ERROR)", At: time.Now()}
		}
		if rl {
			return fail(), missing, &agent.ErrRateLimit{Message: "agy CLI: quota exhausted or rate limited"}
		}
		if tr {
			cause := err
			if cause == nil {
				cause = fmt.Errorf("agy reported a transient error")
			}
			return fail(), missing, &agent.ErrTransient{Cause: fmt.Errorf("agy CLI exited with transient infra error: %w", cause)}
		}
		// Non-zero exit / AGY_ERROR: failed regardless of any parsed outcome;
		// partial output is kept in the log.
		if mcpCfg != nil {
			if o := mcpCfg.ReadResult().Outcome; o != "" {
				finalOutcome = o
			}
		}
		if finalOutcome != "" {
			logCh <- agent.LogEntry{Type: agent.LogSystem, Content: exitErrorOutcomeMsg("agy", finalOutcome), At: time.Now()}
		}
		return fail(), missing, nil
	}

	// MCP result takes priority; fall back to OUTCOME text parsing.
	if mcpCfg != nil {
		res := mcpCfg.ReadResult()
		if res.Outcome == "" && finalOutcome != "" {
			res.Outcome = finalOutcome
		}
		priceRun(&res)
		res.SessionID = finalSession
		res.CostWarned = finalCostWarned
		return res, missing, nil
	}
	res := agent.Result{Status: "completed", Outcome: finalOutcome, SessionID: finalSession, CostWarned: finalCostWarned}
	priceRun(&res)
	return res, missing, nil
}

// antigravityMCPServerName is the sidecar's server name, matching the
// "task-editor" entry MCPManager.Prepare writes for claude/qwen.
const antigravityMCPServerName = "task-editor"

// antigravityDisableAutoUpdateEnv turns off agy's background updater. The value
// must be exactly "true"; "1" still starts the updater.
const antigravityDisableAutoUpdateEnv = "AGY_CLI_DISABLE_AUTO_UPDATE=true"
