package providers

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

// TestBuildQwenArgs_Resume verifies ResumeSessionID is passed via --resume,
// and omitted when empty.
func TestBuildQwenArgs_Resume(t *testing.T) {
	args := buildQwenArgs(agent.RunInput{Task: agent.Task{Title: "t"}, AgentConfig: agent.AgentConfig{}, ResumeSessionID: "s1"}, nil)
	if got := findFlagValue(args, "--resume"); got != "s1" {
		t.Fatalf("expected --resume s1, got %q (args=%v)", got, args)
	}
	none := buildQwenArgs(agent.RunInput{Task: agent.Task{Title: "t"}, AgentConfig: agent.AgentConfig{}}, nil)
	if findFlagValue(none, "--resume") != "" {
		t.Fatalf("did not expect --resume when ResumeSessionID empty, args=%v", none)
	}
}

// TestBuildQwenArgs_ResumeSendsCondensedPrompt verifies that a resumed run
// sends buildResumePrompt's condensed content (new information only) instead
// of the full task prompt — mirrors
// TestBuildClaudeArgs_ResumeSession (claude_test.go).
func TestBuildQwenArgs_ResumeSendsCondensedPrompt(t *testing.T) {
	reply := "use approach B"
	input := agent.RunInput{
		Task:            agent.Task{Title: "Fix the bug", Description: "long description"},
		AgentConfig:     agent.AgentConfig{},
		ResumeSessionID: "sess-1",
		HumanReply:      &reply,
	}
	prompt := buildQwenPrompt(input)
	if !strings.Contains(prompt, "RESPONSE FROM HUMAN") || !strings.Contains(prompt, "use approach B") {
		t.Errorf("resume prompt should carry the human reply, got %q", prompt)
	}
	if strings.Contains(prompt, "Task: Fix the bug") {
		t.Errorf("resume prompt should not repeat the full task context, got %q", prompt)
	}
}

// TestBuildQwenArgs_NoResumeFlagOnColdStart verifies the full task prompt
// (not the condensed resume prompt) is sent when ResumeSessionID is empty.
func TestBuildQwenArgs_NoResumeFlagOnColdStart(t *testing.T) {
	reply := "use approach B"
	input := agent.RunInput{
		Task:        agent.Task{Title: "Fix the bug", Description: "long description"},
		AgentConfig: agent.AgentConfig{},
		HumanReply:  &reply,
	}
	prompt := buildQwenPrompt(input)
	if !strings.Contains(prompt, "RESPONSE FROM HUMAN") || !strings.Contains(prompt, "Task: Fix the bug") {
		t.Errorf("cold prompt should carry both the reply and the task, got %q", prompt)
	}
}

// TestBuildQwenArgs_MaxTurnsDefault verifies that when AgentConfig.MaxTurns
// is unset (zero), the constructed args default --max-session-turns to 50
// (matching the claude provider's fallback behavior).
func TestBuildQwenArgs_MaxTurnsDefault(t *testing.T) {
	args := buildQwenArgs(agent.RunInput{
		Task:        agent.Task{Title: "t"},
		AgentConfig: agent.AgentConfig{},
	}, nil)
	if got := findFlagValue(args, "--max-session-turns"); got != "50" {
		t.Fatalf("expected default --max-session-turns 50, got %q (args=%v)", got, args)
	}
}

// TestBuildQwenArgs_MaxTurnsConfigured verifies that a custom
// AgentConfig.MaxTurns value is passed through to the --max-session-turns
// flag instead of the hardcoded default.
func TestBuildQwenArgs_MaxTurnsConfigured(t *testing.T) {
	args := buildQwenArgs(agent.RunInput{
		Task:        agent.Task{Title: "t"},
		AgentConfig: agent.AgentConfig{MaxTurns: 7},
	}, nil)
	if got := findFlagValue(args, "--max-session-turns"); got != "7" {
		t.Fatalf("expected --max-session-turns 7, got %q (args=%v)", got, args)
	}
}

// countFlagOccurrences counts how many times flag appears in args followed
// by exactly value (used since --allowed-tools may be repeated).
func countFlagOccurrences(args []string, flag, value string) int {
	n := 0
	for i, a := range args {
		if a == flag && i+1 < len(args) && args[i+1] == value {
			n++
		}
	}
	return n
}

// TestBuildQwenArgs_CommandAllowlist_NotWired verifies that CommandAllowlist
// is intentionally NOT translated into --allowed-tools entries (that flag
// only bypasses confirmation and is moot under --approval-mode yolo; see
// qwen.go and docs/providers/qwen_code.md).
func TestBuildQwenArgs_CommandAllowlist_NotWired(t *testing.T) {
	args := buildQwenArgs(agent.RunInput{
		Task: agent.Task{Title: "t"},
		AgentConfig: agent.AgentConfig{
			CommandAllowlist: []string{"git *", "npm test"},
		},
	}, nil)
	for i, a := range args {
		if a == "--allowed-tools" {
			t.Fatalf("expected no --allowed-tools flags from CommandAllowlist (unwired), found one at index %d in args=%v", i, args)
		}
	}
}

// TestBuildQwenArgs_CommandDenylist verifies that each CommandDenylist
// pattern is appended as a run_shell_command(pattern) entry to
// --exclude-tools — qwen's shell tool is named run_shell_command, not Bash
// (verified against the 0.25.2 bundle's SHELL_TOOL_NAMES/
// doesToolInvocationMatch; see qwen.go and docs/providers/qwen_code.md) — and
// that a trailing "*" wildcard (the shared cross-provider glob convention,
// e.g. "git *") is stripped to the literal prefix qwen's own match semantics
// actually use, while a pattern with no trailing "*" (e.g. "npm test") is
// passed through unchanged as an exact-match pattern.
func TestBuildQwenArgs_CommandDenylist(t *testing.T) {
	args := buildQwenArgs(agent.RunInput{
		Task: agent.Task{Title: "t"},
		AgentConfig: agent.AgentConfig{
			CommandDenylist: []string{"git *", "npm test"},
		},
	}, nil)
	if countFlagOccurrences(args, "--exclude-tools", "run_shell_command(git)") != 1 {
		t.Fatalf("expected one --exclude-tools run_shell_command(git) entry, got args=%v", args)
	}
	if countFlagOccurrences(args, "--exclude-tools", "run_shell_command(npm test)") != 1 {
		t.Fatalf("expected one --exclude-tools run_shell_command(npm test) entry, got args=%v", args)
	}
	for i, a := range args {
		if a == "--exclude-tools" && i+1 < len(args) && strings.HasPrefix(args[i+1], "Bash(") {
			t.Fatalf("did not expect a Bash(...) --exclude-tools entry (qwen's shell tool is run_shell_command, not Bash), found %q at index %d in args=%v", args[i+1], i, args)
		}
	}
}

// TestBuildQwenArgs_CommandDenylist_BlankPatternSkipped verifies that blank
// entries in CommandDenylist are skipped (mirrors the allowlist guard).
func TestBuildQwenArgs_CommandDenylist_BlankPatternSkipped(t *testing.T) {
	args := buildQwenArgs(agent.RunInput{
		Task: agent.Task{Title: "t"},
		AgentConfig: agent.AgentConfig{
			CommandDenylist: []string{"", "git *", ""},
		},
	}, nil)
	if countFlagOccurrences(args, "--exclude-tools", "run_shell_command()") != 0 {
		t.Fatalf("expected blank denylist pattern to be skipped, got args=%v", args)
	}
	if countFlagOccurrences(args, "--exclude-tools", "run_shell_command(git)") != 1 {
		t.Fatalf("expected one --exclude-tools run_shell_command(git) entry, got args=%v", args)
	}
	n := 0
	for _, a := range args {
		if a == "--exclude-tools" {
			n++
		}
	}
	if n != 1+len(qwenExcludedBuiltinTools) {
		t.Fatalf("expected one denylist plus the built-in --exclude-tools flags, got %d in args=%v", n, args)
	}
}

// TestQwenDenylistArg verifies the pattern-normalization rules qwenDenylistArg
// applies when translating a shared cross-provider "*"-wildcard glob pattern
// into the literal prefix qwen's doesToolInvocationMatch actually compares
// against (exact match, or whitespace-delimited prefix match — no glob
// expansion).
func TestQwenDenylistArg(t *testing.T) {
	cases := []struct {
		pattern string
		want    string
	}{
		{"git *", "git"},
		{"rm -rf *", "rm -rf"},
		{"npm test", "npm test"},
		{"git*", "git"},
		{"*", "*"}, // bare wildcard has no literal-prefix equivalent; passed through
	}
	for _, c := range cases {
		if got := qwenDenylistArg(c.pattern); got != c.want {
			t.Errorf("qwenDenylistArg(%q) = %q, want %q", c.pattern, got, c.want)
		}
	}
}

// TestBuildQwenArgs_NoCommandFilters_NoExtraFlags verifies that with no
// allowlist/denylist and no mcpCfg, neither --allowed-tools nor
// --exclude-tools appear.
func TestBuildQwenArgs_NoCommandFilters_NoExtraFlags(t *testing.T) {
	args := buildQwenArgs(agent.RunInput{
		Task:        agent.Task{Title: "t"},
		AgentConfig: agent.AgentConfig{},
	}, nil)
	for i, a := range args {
		if a == "--allowed-tools" || (a == "--exclude-tools" && !slices.Contains(qwenExcludedBuiltinTools, args[i+1])) {
			t.Fatalf("expected no --allowed-tools/--exclude-tools flags without mcpCfg/filters, found %q at index %d in args=%v", a, i, args)
		}
	}
}

// TestBuildQwenArgs_Images verifies task attachments copied into the
// worktree's .task_attachments/ are referenced from the prompt text as
// @-prefixed tokens (qwen has no --image flag — verified against 0.25.2's
// --help output; its headless -p mode instead resolves @path references via
// the same at-command processor the interactive CLI uses, embedding images
// as inlineData content parts — see qwen.go's qwenImageAtRefs), missing
// copies are skipped, and duplicate attachments are only referenced once.
func TestBuildQwenArgs_Images(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".task_attachments"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"a.png", "b.jpg"} {
		if err := os.WriteFile(filepath.Join(dir, ".task_attachments", f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	prompt := buildQwenPrompt(agent.RunInput{
		Task:        agent.Task{Title: "t", Attachments: []string{"task1/a.png", "task1/missing.png", "task1/b.jpg", "task1/a.png"}},
		AgentConfig: agent.AgentConfig{},
		RepoPath:    dir,
	})
	if !strings.Contains(prompt, "@.task_attachments/a.png") {
		t.Fatalf("expected prompt to reference @.task_attachments/a.png, prompt=%q", prompt)
	}
	if !strings.Contains(prompt, "@.task_attachments/b.jpg") {
		t.Fatalf("expected prompt to reference @.task_attachments/b.jpg, prompt=%q", prompt)
	}
	// buildPrompt's own plain-text "ATTACHED IMAGES" listing (see prompt.go)
	// still names every attachment including the missing one, by design —
	// only the @-prefixed at-command reference (which qwen actually resolves
	// to file content) must skip a copy that isn't present in the worktree.
	if strings.Contains(prompt, "@.task_attachments/missing.png") {
		t.Fatalf("did not expect an @-prefixed reference to the missing attachment copy, prompt=%q", prompt)
	}
	if n := strings.Count(prompt, "@.task_attachments/a.png"); n != 1 {
		t.Fatalf("expected the duplicate a.png attachment referenced exactly once, got %d, prompt=%q", n, prompt)
	}
}

// TestBuildQwenArgs_NoAttachmentsNoImageRefs verifies no @-prefixed image
// reference is appended to the prompt without attachments.
func TestBuildQwenArgs_NoAttachmentsNoImageRefs(t *testing.T) {
	prompt := buildQwenPrompt(agent.RunInput{Task: agent.Task{Title: "t"}, RepoPath: t.TempDir()})
	if strings.Contains(prompt, "@") {
		t.Fatalf("did not expect an @-prefixed reference in the prompt, prompt=%q", prompt)
	}
}

// TestQwenRunner_ErrorMaxTurns verifies that a subtype:"error_max_turns"
// stream-json result — which qwen, like claude, may emit with exit code 0 —
// drives Run to return *agent.ErrMaxTurns rather than reporting a normal
// "completed" result. Reuses the claude_test.go TestMain subprocess-helper
// pattern via a separate QWEN_TEST_HELPER env var.
func TestQwenRunner_ErrorMaxTurns(t *testing.T) {
	runner := &QwenRunner{BinaryPath: os.Args[0]}
	logCh := make(chan agent.LogEntry, 256)

	input := agent.RunInput{
		RunID: "qwen-test-run",
		Task:  agent.Task{ID: "task-1", Title: "test task"},
		AgentConfig: agent.AgentConfig{
			Env:         map[string]string{"QWEN_TEST_HELPER": "error_max_turns"},
			TimeoutSecs: 10,
			MaxTurns:    9,
		},
		RepoPath: os.TempDir(),
	}

	type outcome struct {
		r   agent.Result
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		r, err := runner.Run(context.Background(), input, logCh)
		close(logCh)
		ch <- outcome{r, err}
	}()
	for range logCh {
	}
	res := <-ch

	var mt *agent.ErrMaxTurns
	if e, ok := res.err.(*agent.ErrMaxTurns); ok {
		mt = e
	}
	if mt == nil {
		t.Fatalf("want *agent.ErrMaxTurns, got err=%v (%T)", res.err, res.err)
	}
	if mt.MaxTurns != 9 {
		t.Errorf("want MaxTurns=9, got %d", mt.MaxTurns)
	}
	if res.r.Status != "failed" {
		t.Errorf("want Status=failed, got %q", res.r.Status)
	}
	if res.r.SessionID != "qwen-max-turns-session" {
		t.Errorf("want session id preserved, got %q", res.r.SessionID)
	}
	if res.r.InputTokens != 30 || res.r.OutputTokens != 40 {
		t.Errorf("want usage preserved (30/40), got (%d/%d)", res.r.InputTokens, res.r.OutputTokens)
	}
}

// TestQwenRunner_MaxSessionTurns_StderrDetection verifies that qwen's real
// 0.25.2 behavior — printing "Reached max session turns for this session...."
// to stderr and exiting non-zero (FatalTurnLimitedError, exit code 53),
// without ever emitting a stream-json result with subtype:"error_max_turns"
// — still drives Run to return *agent.ErrMaxTurns and escalate to
// waiting_human, rather than being treated as a genuine failure (which
// would exhaust the task's retry budget before escalating). See errclass.go
// and qwen.go's stderr scan loop.
func TestQwenRunner_MaxSessionTurns_StderrDetection(t *testing.T) {
	runner := &QwenRunner{BinaryPath: os.Args[0]}
	logCh := make(chan agent.LogEntry, 256)

	input := agent.RunInput{
		RunID: "qwen-test-run",
		Task:  agent.Task{ID: "task-1", Title: "test task"},
		AgentConfig: agent.AgentConfig{
			Env:         map[string]string{"QWEN_TEST_HELPER": "max_session_turns_stderr"},
			TimeoutSecs: 10,
			MaxTurns:    5,
		},
		RepoPath: os.TempDir(),
	}

	type outcome struct {
		r   agent.Result
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		r, err := runner.Run(context.Background(), input, logCh)
		close(logCh)
		ch <- outcome{r, err}
	}()
	for range logCh {
	}
	res := <-ch

	var mt *agent.ErrMaxTurns
	if !errors.As(res.err, &mt) {
		t.Fatalf("want *agent.ErrMaxTurns, got err=%v (%T)", res.err, res.err)
	}
	if mt.MaxTurns != 5 {
		t.Errorf("want MaxTurns=5, got %d", mt.MaxTurns)
	}
	if res.r.Status != "failed" {
		t.Errorf("want Status=failed, got %q", res.r.Status)
	}
	// Usage from the one assistant message that was emitted before the
	// stderr line/exit must still be preserved (so the run isn't recorded
	// as having spent $0 despite having consumed tokens).
	if res.r.InputTokens != 30 || res.r.OutputTokens != 40 {
		t.Errorf("want usage preserved (30/40), got (%d/%d)", res.r.InputTokens, res.r.OutputTokens)
	}
}

// TestQwenRunner_RateLimit_PreservesUsage is a regression test for the bug
// where qwen.go's rate-limit return path built a bare
// agent.Result{Status, CostWarned} — dropping SessionID and usage entirely —
// so a run that had already spent money before hitting its rate limit was
// persisted as free (cost_usd=0), defeating max_cost_usd budget accounting
// and the global daily/monthly cost-ceiling aggregates that sum
// agent_runs.cost_usd across every terminal status. Mirrors
// TestClaudeRunner_RateLimit_PreservesUsage in claude_test.go.
func TestQwenRunner_RateLimit_PreservesUsage(t *testing.T) {
	runner := &QwenRunner{BinaryPath: os.Args[0]}
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		for range logCh {
		}
	}()
	result, err := runner.Run(context.Background(), qwenHelperInput("rate_limit_with_usage"), logCh)
	close(logCh)

	var rl *agent.ErrRateLimit
	if e, ok := err.(*agent.ErrRateLimit); ok {
		rl = e
	}
	if rl == nil {
		t.Fatalf("want *agent.ErrRateLimit, got err=%v (%T)", err, err)
	}
	if result.Status != "failed" {
		t.Errorf("want Status=failed, got %q", result.Status)
	}
	if result.SessionID != "qwen-rate-limit-usage-session" {
		t.Errorf("want SessionID preserved, got %q", result.SessionID)
	}
	if result.InputTokens != 700 {
		t.Errorf("want InputTokens=700, got %d", result.InputTokens)
	}
	if result.OutputTokens != 350 {
		t.Errorf("want OutputTokens=350, got %d", result.OutputTokens)
	}
	if result.CostUSD != 3.5 {
		t.Errorf("want CostUSD=3.5, got %v", result.CostUSD)
	}
}

// TestQwenRunner_ProseContaining429DoesNotMisclassify mirrors
// TestClaudeRunner_ProseContaining429DoesNotMisclassify in claude_test.go —
// regression coverage for issue #335 on qwen.go, which reuses claude's
// stream-json parser (see parse_qwen.go). A successfully-parsed "assistant"
// event whose prose contains a diff hunk header ("@@ -429,7 +429,9 @@") and
// the word "timeout" must not latch rateLimited/transient; Run must return
// the genuine failure signalled by the terminal "result" event instead.
func TestQwenRunner_ProseContaining429DoesNotMisclassify(t *testing.T) {
	runner := &QwenRunner{BinaryPath: os.Args[0]}
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		for range logCh {
		}
	}()
	result, err := runner.Run(context.Background(), qwenHelperInput("prose_with_429"), logCh)
	close(logCh)

	var rl *agent.ErrRateLimit
	if errors.As(err, &rl) {
		t.Fatalf("want genuine failure, got misclassified as *ErrRateLimit: %v", err)
	}
	var te *agent.ErrTransient
	if errors.As(err, &te) {
		t.Fatalf("want genuine failure, got misclassified as *ErrTransient: %v", err)
	}
	if result.Status != "failed" {
		t.Errorf("want Status=failed, got %q", result.Status)
	}
}

// TestQwenRunner_TransientError_PreservesUsage mirrors
// TestQwenRunner_RateLimit_PreservesUsage above for the transient-exit
// return path (a non-429 infra error, e.g. ECONNRESET) — same bug, same fix.
func TestQwenRunner_TransientError_PreservesUsage(t *testing.T) {
	runner := &QwenRunner{BinaryPath: os.Args[0]}
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		for range logCh {
		}
	}()
	result, err := runner.Run(context.Background(), qwenHelperInput("transient_with_usage"), logCh)
	close(logCh)

	var te *agent.ErrTransient
	if !errors.As(err, &te) {
		t.Fatalf("want *agent.ErrTransient, got err=%v (%T)", err, err)
	}
	if result.Status != "failed" {
		t.Errorf("want Status=failed, got %q", result.Status)
	}
	if result.SessionID != "qwen-transient-usage-session" {
		t.Errorf("want SessionID preserved, got %q", result.SessionID)
	}
	if result.InputTokens != 600 {
		t.Errorf("want InputTokens=600, got %d", result.InputTokens)
	}
	if result.OutputTokens != 120 {
		t.Errorf("want OutputTokens=120, got %d", result.OutputTokens)
	}
	if result.CostUSD != 1.9 {
		t.Errorf("want CostUSD=1.9, got %v", result.CostUSD)
	}
}

// TestQwenRunner_Timeout_PreservesUsage is a regression test for the bug
// where qwen.go's timeout return path (runCtx.Err() ==
// context.DeadlineExceeded) built a bare agent.Result{Status, CostWarned}
// without calling applyUsage — so a run that had already spent money before
// wedging and hitting its configured TimeoutSecs was persisted as free
// (cost_usd=0). The fake CLI here prints a terminal "result" event carrying
// usage/cost and then hangs well past the configured timeout, so it's still
// alive (and gets killed via context deadline) when TimeoutSecs elapses.
func TestQwenRunner_Timeout_PreservesUsage(t *testing.T) {
	runner := &QwenRunner{BinaryPath: os.Args[0]}
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		for range logCh {
		}
	}()
	input := qwenHelperInput("timeout_with_usage")
	input.AgentConfig.TimeoutSecs = 1

	type outcome struct {
		r   agent.Result
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		r, err := runner.Run(context.Background(), input, logCh)
		close(logCh)
		ch <- outcome{r, err}
	}()

	var res outcome
	select {
	case res = <-ch:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for Run to return — configured TimeoutSecs likely failed to cancel the subprocess")
	}

	var te *agent.ErrTransient
	if !errors.As(res.err, &te) {
		t.Fatalf("want *agent.ErrTransient, got err=%v (%T)", res.err, res.err)
	}
	if res.r.Status != "failed" {
		t.Errorf("want Status=failed, got %q", res.r.Status)
	}
	if res.r.SessionID != "qwen-timeout-usage-session" {
		t.Errorf("want SessionID preserved, got %q", res.r.SessionID)
	}
	if res.r.InputTokens != 250 {
		t.Errorf("want InputTokens=250, got %d", res.r.InputTokens)
	}
	if res.r.OutputTokens != 75 {
		t.Errorf("want OutputTokens=75, got %d", res.r.OutputTokens)
	}
	if res.r.CostUSD != 1.25 {
		t.Errorf("want CostUSD=1.25, got %v", res.r.CostUSD)
	}
}

// TestQwenRunner_CostWatchdogKillsRun mirrors
// TestClaudeRunner_CostWatchdogKillsRun: verifies qwen's mid-run cost
// watchdog wiring (see qwen.go, cost_watchdog.go) cancels a subprocess whose
// projected cost crosses a tiny configured CostBudgetUSD, returning
// *agent.ErrCostBudgetExceeded rather than a plain failure.
func TestQwenRunner_CostWatchdogKillsRun(t *testing.T) {
	runner := &QwenRunner{
		BinaryPath:    os.Args[0],
		PriceResolver: fakePriceResolver{inPer1M: 10, outPer1M: 10, known: true},
	}
	logCh := make(chan agent.LogEntry, 256)

	input := qwenHelperInput("cost_watchdog_kill")
	input.CostBudgetUSD = 1.00
	input.CostWarnRatio = 0.8

	type outcome struct {
		r   agent.Result
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		r, err := runner.Run(context.Background(), input, logCh)
		close(logCh)
		ch <- outcome{r, err}
	}()
	for range logCh {
	}

	var res outcome
	select {
	case res = <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Run to return — watchdog likely failed to cancel the subprocess")
	}

	var ce *agent.ErrCostBudgetExceeded
	if !errors.As(res.err, &ce) {
		t.Fatalf("want *agent.ErrCostBudgetExceeded, got err=%v (%T)", res.err, res.err)
	}
	if ce.BudgetUSD != 1.00 {
		t.Errorf("want BudgetUSD=1.00, got %v", ce.BudgetUSD)
	}
	if ce.SpentUSD <= ce.BudgetUSD {
		t.Errorf("want SpentUSD (%v) to exceed BudgetUSD (%v)", ce.SpentUSD, ce.BudgetUSD)
	}
	if res.r.Status != "failed" {
		t.Errorf("want Status=failed, got %q", res.r.Status)
	}
	if !res.r.CostWarned {
		t.Error("want CostWarned=true — crossing the budget also crosses the warn ratio")
	}
	if res.r.SessionID != "qwen-cost-watchdog-session" {
		t.Errorf("want session id preserved from the assistant message, got %q", res.r.SessionID)
	}
	// Regression coverage: a killed run never reaches its terminal "result"
	// event, so the persisted Result must come from the watchdog's own
	// cumulative-usage snapshot (costExceededUsage in qwen.go's Run), not
	// from applyUsage(nil) silently leaving everything at zero — otherwise
	// SumTaskCost (which the pre-dispatch budget guard reads) would
	// undercount a mid-run-killed run's real spend.
	if res.r.InputTokens != 1_000_000 {
		t.Errorf("want InputTokens=1,000,000 (from the assistant-message usage), got %d", res.r.InputTokens)
	}
	if res.r.OutputTokens != 1_000_000 {
		t.Errorf("want OutputTokens=1,000,000 (from the assistant-message usage), got %d", res.r.OutputTokens)
	}
	// $10/1M input + $10/1M output * 1M each = $20; CostSpentUSD defaults to
	// 0 in this test (qwenHelperInput doesn't set it), so this run's own
	// incremental cost equals the full projection.
	if res.r.CostUSD != 20.0 {
		t.Errorf("want CostUSD=20.0 (this run's own incremental cost, not left at 0), got %v", res.r.CostUSD)
	}
}

// TestQwenRunner_CostWatchdogKillsRun_SubtractsPriorSpend verifies that when
// a task already has prior recorded spend (input.CostSpentUSD > 0, e.g. from
// an earlier run on the same task), the killed run's own persisted CostUSD
// is only its *own* incremental cost — the watchdog's projected total minus
// the prior-spend baseline — not the full task-wide projection. Getting this
// wrong would double-count prior runs' cost every time SumTaskCost sums
// cost_usd across all of a task's runs.
func TestQwenRunner_CostWatchdogKillsRun_SubtractsPriorSpend(t *testing.T) {
	runner := &QwenRunner{
		BinaryPath:    os.Args[0],
		PriceResolver: fakePriceResolver{inPer1M: 10, outPer1M: 10, known: true},
	}
	logCh := make(chan agent.LogEntry, 256)

	input := qwenHelperInput("cost_watchdog_kill")
	// Budget 25, 6 already spent by prior runs on this task -> only $19 of
	// headroom, well below the $20 this run's own usage will project.
	input.CostBudgetUSD = 25.00
	input.CostSpentUSD = 6.00
	input.CostWarnRatio = 0.8

	type outcome struct {
		r   agent.Result
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		r, err := runner.Run(context.Background(), input, logCh)
		close(logCh)
		ch <- outcome{r, err}
	}()
	for range logCh {
	}

	var res outcome
	select {
	case res = <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Run to return — watchdog likely failed to cancel the subprocess")
	}

	var ce *agent.ErrCostBudgetExceeded
	if !errors.As(res.err, &ce) {
		t.Fatalf("want *agent.ErrCostBudgetExceeded, got err=%v (%T)", res.err, res.err)
	}
	// ce.SpentUSD is the task-wide projection (prior 6 + this run's 20 = 26).
	if ce.SpentUSD != 26.0 {
		t.Errorf("want ErrCostBudgetExceeded.SpentUSD=26.0 (prior 6 + this run's 20), got %v", ce.SpentUSD)
	}
	// res.r.CostUSD must be only this run's own incremental cost (26 - 6 =
	// 20), not the task-wide 26 -- SumTaskCost will separately add the prior
	// runs' own persisted 6.
	if res.r.CostUSD != 20.0 {
		t.Errorf("want Result.CostUSD=20.0 (this run's own cost, prior spend subtracted out), got %v", res.r.CostUSD)
	}
}

// --- Subprocess lifecycle tests (generalized from claude_test.go's
// CLAUDE_TEST_HELPER re-exec harness — see TestMain in claude_test.go) ---

func qwenHelperInput(mode string) agent.RunInput {
	return agent.RunInput{
		RunID:       "qwen-test-run",
		Task:        agent.Task{ID: "task-1", Title: "test task"},
		AgentConfig: agent.AgentConfig{Env: map[string]string{"QWEN_TEST_HELPER": mode}, TimeoutSecs: 10},
		RepoPath:    os.TempDir(),
	}
}

func TestQwenRunner_Binary_DefaultsAndOverrides(t *testing.T) {
	var r QwenRunner
	if got := r.binary(); got != "qwen" {
		t.Errorf("binary() = %q, want default %q", got, "qwen")
	}
	r.BinaryPath = "/opt/qwen"
	if got := r.binary(); got != "/opt/qwen" {
		t.Errorf("binary() = %q, want override %q", got, "/opt/qwen")
	}
}

func TestQwenRunner_Run_Exit0Success(t *testing.T) {
	runner := &QwenRunner{BinaryPath: os.Args[0]}
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		for range logCh {
		}
	}()
	result, err := runner.Run(context.Background(), qwenHelperInput("exit0_success"), logCh)
	close(logCh)
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if result.Status != "completed" {
		t.Errorf("Status = %q, want completed", result.Status)
	}
	if result.Outcome != "success" {
		t.Errorf("Outcome = %q, want success", result.Outcome)
	}
	if result.InputTokens != 5 || result.OutputTokens != 7 {
		t.Errorf("usage = %d/%d, want 5/7", result.InputTokens, result.OutputTokens)
	}
}

// recordingPriceResolver wraps fakePriceResolver and additionally records
// the model it was asked to price, so tests can assert which model string
// qwen.go actually resolved pricing against (e.g. the fallback to the
// assistant message's message.model when AgentConfig.Model is unset).
type recordingPriceResolver struct {
	fakePriceResolver
	onPrice func(model string)
}

func (r recordingPriceResolver) Price(ctx context.Context, model string) (float64, float64, bool) {
	if r.onPrice != nil {
		r.onPrice(model)
	}
	return r.fakePriceResolver.Price(ctx, model)
}

// TestQwenRunner_Run_EstimatesCostFromTokens_ConfiguredModel verifies that
// when the result carries no total_cost_usd (qwen's result event never has
// one — see docs/providers/qwen_code.md), Result.CostUSD is estimated from
// the result's usage via the runner's PriceResolver, using
// AgentConfig.Model when it's set.
func TestQwenRunner_Run_EstimatesCostFromTokens_ConfiguredModel(t *testing.T) {
	runner := &QwenRunner{
		BinaryPath:    os.Args[0],
		PriceResolver: fakePriceResolver{inPer1M: 3, outPer1M: 15, known: true},
	}
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		for range logCh {
		}
	}()
	input := qwenHelperInput("exit0_success")
	input.AgentConfig.Model = "claude-sonnet-4-5"
	result, err := runner.Run(context.Background(), input, logCh)
	close(logCh)
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	// exit0_success's result usage is 5 input / 7 output tokens.
	want := (5.0/1_000_000)*3 + (7.0/1_000_000)*15
	if result.CostUSD != want {
		t.Errorf("CostUSD = %v, want %v (estimated from tokens via PriceResolver)", result.CostUSD, want)
	}
	if result.CostUnknown {
		t.Error("CostUnknown = true, want false (model was known to the resolver)")
	}
}

// TestQwenRunner_Run_EstimatesCostFromTokens_ModelFromAssistantMessage
// verifies that when AgentConfig.Model is left empty, the model used to
// price the run is instead taken from the stream-json "assistant" message's
// message.model field (the only structural source — qwen's result event
// carries no model field) rather than silently estimating with an empty
// model string (which would always report CostUnknown).
func TestQwenRunner_Run_EstimatesCostFromTokens_ModelFromAssistantMessage(t *testing.T) {
	var gotModel string
	runner := &QwenRunner{
		BinaryPath: os.Args[0],
		PriceResolver: recordingPriceResolver{
			fakePriceResolver: fakePriceResolver{inPer1M: 1, outPer1M: 2, known: true},
			onPrice:           func(model string) { gotModel = model },
		},
	}
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		for range logCh {
		}
	}()
	// AgentConfig.Model deliberately left unset.
	result, err := runner.Run(context.Background(), qwenHelperInput("exit0_success_no_cost_known_model"), logCh)
	close(logCh)
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if gotModel != "qwen3-coder-plus" {
		t.Errorf("want pricing resolved against the assistant message's model %q, got %q", "qwen3-coder-plus", gotModel)
	}
	want := (1_000_000.0/1_000_000)*1 + (1_000_000.0/1_000_000)*2
	if result.CostUSD != want {
		t.Errorf("CostUSD = %v, want %v", result.CostUSD, want)
	}
	if result.CostUnknown {
		t.Error("CostUnknown = true, want false")
	}
}

// TestQwenRunner_Run_CachedTokensPricedAtCachedRate verifies that when the
// result's usage carries cache_read_input_tokens (verified against
// @qwen-code/qwen-code 0.25.2's computeUsageFromMetrics), those tokens are
// billed at the resolver's cached rate rather than the full input rate.
func TestQwenRunner_Run_CachedTokensPricedAtCachedRate(t *testing.T) {
	runner := &QwenRunner{
		BinaryPath: os.Args[0],
		PriceResolver: fakeCachedPriceResolver{
			fakePriceResolver: fakePriceResolver{inPer1M: 2, outPer1M: 8, known: true},
			cachedPer1M:       0.5,
			cachedKnown:       true,
		},
	}
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		for range logCh {
		}
	}()
	input := qwenHelperInput("exit0_success_cached_tokens")
	input.AgentConfig.Model = "some-model"
	result, err := runner.Run(context.Background(), input, logCh)
	close(logCh)
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	// 1,000,000 input tokens, 800,000 of which are cached: 200k at $2/1M +
	// 800k at $0.5/1M + 1,000,000 output at $8/1M.
	want := (200_000.0/1_000_000)*2 + (800_000.0/1_000_000)*0.5 + (1_000_000.0/1_000_000)*8
	if result.CostUSD != want {
		t.Errorf("CostUSD = %v, want %v (cached tokens priced at cached rate)", result.CostUSD, want)
	}
}

// TestQwenRunner_Run_UnknownModel_CostUnknownFlag verifies that when no
// model is known at all (AgentConfig.Model unset and no assistant message
// to source one from) and the result carries no total_cost_usd, the run
// reports CostUnknown rather than a misleading CostUSD=0.
func TestQwenRunner_Run_UnknownModel_CostUnknownFlag(t *testing.T) {
	runner := &QwenRunner{BinaryPath: os.Args[0]} // nil PriceResolver -> defaultPriceResolver
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		for range logCh {
		}
	}()
	result, err := runner.Run(context.Background(), qwenHelperInput("exit0_success_cached_tokens"), logCh)
	close(logCh)
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if result.CostUSD != 0 {
		t.Errorf("CostUSD = %v, want 0 (model unknown)", result.CostUSD)
	}
	if !result.CostUnknown {
		t.Error("CostUnknown = false, want true (tokens consumed but no model known)")
	}
}

func TestQwenRunner_Run_Exit1NoOutputIsFailed(t *testing.T) {
	runner := &QwenRunner{BinaryPath: os.Args[0]}
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		for range logCh {
		}
	}()
	result, err := runner.Run(context.Background(), qwenHelperInput("exit1_no_output"), logCh)
	close(logCh)
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if result.Status != "failed" {
		t.Errorf("Status = %q, want failed", result.Status)
	}
}

// TestQwenRunner_Run_Exit1WithOutcome_ExitCodeWins verifies qwen's runner
// now matches claude's stricter rule (see TestClaudeExitCode1_IsFailed): a
// non-zero exit always overrides to Status=failed, even when the stream
// carried a parsed success outcome. Previously qwen let a non-empty parsed
// outcome win over the exit code, which meant a run that signalled success
// and then crashed (mid-turn auth expiry, panic during teardown) was
// persisted as "completed" and the task moved forward on an unverified
// result — this test now pins down the corrected, safer behavior.
func TestQwenRunner_Run_Exit1WithOutcome_ExitCodeWins(t *testing.T) {
	runner := &QwenRunner{BinaryPath: os.Args[0]}
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		for range logCh {
		}
	}()
	result, err := runner.Run(context.Background(), qwenHelperInput("exit1_with_outcome"), logCh)
	close(logCh)
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if result.Status != "failed" {
		t.Errorf("Status = %q, want failed (non-zero exit overrides parsed outcome)", result.Status)
	}
}

// TestQwenRunner_Run_TimeoutKillsProcess verifies the context-cancel/timeout
// branch (shared by every CLI provider) actually kills a hung process and
// returns *agent.ErrTransient instead of hanging.
func TestQwenRunner_Run_TimeoutKillsProcess(t *testing.T) {
	runner := &QwenRunner{BinaryPath: os.Args[0]}
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		for range logCh {
		}
	}()
	input := qwenHelperInput("")
	input.AgentConfig.Env["HANG_TEST_HELPER"] = "30"
	input.AgentConfig.TimeoutSecs = 1

	start := time.Now()
	result, err := runner.Run(context.Background(), input, logCh)
	close(logCh)
	elapsed := time.Since(start)

	if elapsed > 10*time.Second {
		t.Fatalf("Run took %s, want the 1s timeout to kill the process quickly", elapsed)
	}
	var te *agent.ErrTransient
	if !errors.As(err, &te) {
		t.Fatalf("want *agent.ErrTransient, got %v", err)
	}
	if result.Status != "failed" {
		t.Errorf("Status = %q, want failed", result.Status)
	}
}

// TestQwenRunner_Run_OversizedLineTruncation mirrors
// TestClaude_OversizedLine_Truncation in claude_test.go — proves the shared
// scanLines helper (scan.go) fixes the silent-truncation bug for qwen too: a
// stdout line exceeding the scan buffer cap must surface a visible LogSystem
// warning and end the run with a non-"completed" status, promptly (not
// wedged until the outer timeout).
func TestQwenRunner_Run_OversizedLineTruncation(t *testing.T) {
	runner := &QwenRunner{BinaryPath: os.Args[0]}
	logCh := make(chan agent.LogEntry, 256)

	type outcome struct {
		r   agent.Result
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		r, err := runner.Run(context.Background(), qwenHelperInput("oversized_line"), logCh)
		close(logCh)
		ch <- outcome{r, err}
	}()
	logs := drainLogs(logCh)

	var res outcome
	select {
	case res = <-ch:
	case <-time.After(8 * time.Second):
		t.Fatal("timed out waiting for Run to return — oversized line likely wedged the run instead of failing promptly")
	}

	if res.r.Status == "completed" {
		t.Errorf("want Status != completed (output was truncated), got %q", res.r.Status)
	}
	if res.err == nil {
		t.Error("want a non-nil error signalling the truncated run, got nil")
	}

	var sawTruncationLog bool
	for _, e := range logs {
		if e.Type == agent.LogSystem && (contains(e.Content, "truncated") || contains(e.Content, "scan limit")) {
			sawTruncationLog = true
		}
	}
	if !sawTruncationLog {
		t.Errorf("expected a LogSystem entry warning about the truncated output stream, got logs: %v", logs)
	}
}

// TestQwenRunner_Run_ResumeMissingFallsBackToColdStart verifies a resume
// whose session no longer exists is retried once as a fresh session,
// mirroring TestCodexRunner_Run_ResumeMissingFallsBackToColdStart
// (codex_test.go) and claude.go's shouldFallBackToColdStart fallback.
func TestQwenRunner_Run_ResumeMissingFallsBackToColdStart(t *testing.T) {
	runner := &QwenRunner{BinaryPath: os.Args[0]}
	input := qwenHelperInput("resume_missing")
	input.ResumeSessionID = "gone-session"
	logCh := make(chan agent.LogEntry, 256)
	wait := collectLogs(logCh)
	result, err := runner.Run(context.Background(), input, logCh)
	close(logCh)
	logs := wait()
	if err != nil || result.Status != "completed" || result.Outcome != "success" {
		t.Fatalf("Run = (%+v, %v), want completed/success after a cold start", result, err)
	}
	if result.SessionID != "qwen-fresh-session" {
		t.Errorf("SessionID = %q, want the fresh session", result.SessionID)
	}
	var sawNote bool
	for _, l := range logs {
		if strings.Contains(l.Content, "starting a fresh session") {
			sawNote = true
		}
	}
	if !sawNote {
		t.Error("expected a log line explaining the cold start")
	}
}

func runQwenFixture(t *testing.T, mode, fixture string) (agent.Result, time.Duration, error) {
	t.Helper()
	abs, err := filepath.Abs("testdata/" + fixture)
	if err != nil {
		t.Fatal(err)
	}
	input := qwenHelperInput(mode)
	input.AgentConfig.Env["QWEN_TEST_FIXTURE"] = abs
	runner := &QwenRunner{BinaryPath: os.Args[0]}
	logCh := make(chan agent.LogEntry, 256)
	wait := collectLogs(logCh)
	start := time.Now()
	res, runErr := runner.Run(context.Background(), input, logCh)
	close(logCh)
	wait()
	return res, time.Since(start), runErr
}

func TestQwenRunner_RetryStreamEvent_ReturnsRateLimitFast(t *testing.T) {
	res, el, err := runQwenFixture(t, "retry_429_stream", "qwen_retry_429.ndjson")
	var rl *agent.ErrRateLimit
	if !errors.As(err, &rl) {
		t.Fatalf("err = %v, want ErrRateLimit", err)
	}
	if el > 5*time.Second {
		t.Errorf("took %v, want fast cancel", el)
	}
	if res.SessionID != "qwen-retry-session" {
		t.Errorf("SessionID = %q", res.SessionID)
	}
}

func TestQwenRunner_Retry429Stderr_ReturnsRateLimitFast(t *testing.T) {
	_, el, err := runQwenFixture(t, "retry_429_stderr", "qwen_retry_bare.ndjson")
	var rl *agent.ErrRateLimit
	if !errors.As(err, &rl) {
		t.Fatalf("err = %v, want ErrRateLimit", err)
	}
	if el > 5*time.Second {
		t.Errorf("took %v, want fast cancel", el)
	}
}

func TestQwenRunner_ErrorResultConnection_Transient(t *testing.T) {
	for _, mode := range []string{"error_result_exit1", "error_result_exit0"} {
		res, _, err := runQwenFixture(t, mode, "qwen_error_result.ndjson")
		var tr *agent.ErrTransient
		if !errors.As(err, &tr) {
			t.Fatalf("%s: err = %v, want ErrTransient", mode, err)
		}
		if res.InputTokens != 10 {
			t.Errorf("%s: usage not preserved: %+v", mode, res)
		}
	}
}

func TestQwenRunner_Run_ResumeMissingV029FallsBackToColdStart(t *testing.T) {
	runner := &QwenRunner{BinaryPath: os.Args[0]}
	input := qwenHelperInput("resume_missing_v029")
	input.ResumeSessionID = "gone-session"
	logCh := make(chan agent.LogEntry, 256)
	wait := collectLogs(logCh)
	result, err := runner.Run(context.Background(), input, logCh)
	close(logCh)
	wait()
	if err != nil || result.Status != "completed" || result.Outcome != "success" || result.SessionID != "qwen-fresh-session" {
		t.Fatalf("Run = (%+v, %v)", result, err)
	}
}

func TestQwenRunner_Run_SubtypeSuccessWithoutMarker_NoOutcome(t *testing.T) {
	runner := &QwenRunner{BinaryPath: os.Args[0]}
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		for range logCh {
		}
	}()
	result, err := runner.Run(context.Background(), qwenHelperInput("exit0_subtype_success_no_marker"), logCh)
	close(logCh)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "completed" || result.Outcome != "" {
		t.Errorf("want completed with empty outcome, got %q/%q", result.Status, result.Outcome)
	}
	if !strings.Contains(result.FinalText, "could not finish") {
		t.Errorf("FinalText = %q", result.FinalText)
	}
}
