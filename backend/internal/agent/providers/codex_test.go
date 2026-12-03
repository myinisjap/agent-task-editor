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

// containsArg reports whether v is present in args.
func containsArg(args []string, v string) bool {
	return slices.Contains(args, v)
}

// TestBuildCodexArgs_Basic verifies the core exec/non-interactive flags are
// always present, and the prompt is the final positional argument.
func TestBuildCodexArgs_Basic(t *testing.T) {
	args := buildCodexArgs(agent.RunInput{
		Task:        agent.Task{Title: "t"},
		AgentConfig: agent.AgentConfig{},
	})
	if args[0] != "exec" {
		t.Fatalf("expected first arg to be the exec subcommand, got %v", args)
	}
	if !containsArg(args, "--json") {
		t.Fatalf("expected --json for structured output, args=%v", args)
	}
	if !containsArg(args, "--dangerously-bypass-approvals-and-sandbox") {
		t.Fatalf("expected --dangerously-bypass-approvals-and-sandbox for unattended runs, args=%v", args)
	}
	if !containsArg(args, "--skip-git-repo-check") {
		t.Fatalf("expected --skip-git-repo-check, args=%v", args)
	}
	if args[len(args)-1] == "" {
		t.Fatalf("expected a non-empty trailing prompt argument, args=%v", args)
	}
}

// TestBuildCodexArgs_Model verifies a configured model is passed via --model.
func TestBuildCodexArgs_Model(t *testing.T) {
	args := buildCodexArgs(agent.RunInput{
		Task:        agent.Task{Title: "t"},
		AgentConfig: agent.AgentConfig{Model: "gpt-5-codex"},
	})
	if got := findFlagValue(args, "--model"); got != "gpt-5-codex" {
		t.Fatalf("expected --model gpt-5-codex, got %q (args=%v)", got, args)
	}
}

// TestBuildCodexArgs_NoModel verifies no --model flag is added when unset.
func TestBuildCodexArgs_NoModel(t *testing.T) {
	args := buildCodexArgs(agent.RunInput{
		Task:        agent.Task{Title: "t"},
		AgentConfig: agent.AgentConfig{},
	})
	if containsArg(args, "--model") {
		t.Fatalf("did not expect --model flag when Model is unset, args=%v", args)
	}
}

// TestBuildCodexArgs_Effort verifies AgentConfig.Effort is translated into a
// `-c model_reasoning_effort="<level>"` override, with xhigh/max clamped
// down to high (codex only accepts minimal|low|medium|high), and omitted
// entirely when unset.
func TestBuildCodexArgs_Effort(t *testing.T) {
	t.Run("unset omits the override", func(t *testing.T) {
		args := buildCodexArgs(agent.RunInput{
			Task:        agent.Task{Title: "t"},
			AgentConfig: agent.AgentConfig{},
		})
		if containsArg(args, "-c") {
			t.Fatalf("did not expect a -c model_reasoning_effort override when Effort is unset, args=%v", args)
		}
	})

	cases := []struct {
		level string
		want  string
	}{
		{"low", `model_reasoning_effort="low"`},
		{"medium", `model_reasoning_effort="medium"`},
		{"high", `model_reasoning_effort="high"`},
		{"xhigh", `model_reasoning_effort="high"`},
		{"max", `model_reasoning_effort="high"`},
	}
	for _, c := range cases {
		t.Run(c.level, func(t *testing.T) {
			args := buildCodexArgs(agent.RunInput{
				Task:        agent.Task{Title: "t"},
				AgentConfig: agent.AgentConfig{Effort: c.level},
			})
			if got := findFlagValue(args, "-c"); got != c.want {
				t.Fatalf("expected -c %s, got %q (args=%v)", c.want, got, args)
			}
		})
	}
}

// TestBuildCodexArgs_Resume verifies the `resume <id>` subcommand is inserted
// after the exec flags and before the trailing prompt (codex's resume is a
// subcommand, not an appendable flag like other providers).
func TestBuildCodexArgs_Resume(t *testing.T) {
	args := buildCodexArgs(agent.RunInput{
		Task:            agent.Task{Title: "t"},
		AgentConfig:     agent.AgentConfig{},
		ResumeSessionID: "sess-123",
	})
	ri := slices.Index(args, "resume")
	if ri < 0 {
		t.Fatalf("expected a resume subcommand, args=%v", args)
	}
	if args[ri+1] != "sess-123" {
		t.Fatalf("expected session id right after resume, args=%v", args)
	}
	if ji := slices.Index(args, "--json"); ji < 0 || ji > ri {
		t.Fatalf("expected --json flag before resume subcommand, args=%v", args)
	}
	if args[len(args)-1] == "resume" || args[len(args)-1] == "sess-123" {
		t.Fatalf("expected prompt as final arg, not the resume id, args=%v", args)
	}
}

// TestBuildCodexArgs_ResumeSendsOnlyResumePrompt verifies a resume sends only
// the resume prompt, not the task prompt or system-prompt suffix.
func TestBuildCodexArgs_ResumeSendsOnlyResumePrompt(t *testing.T) {
	input := agent.RunInput{
		Task:            agent.Task{Title: "t", Description: "UNIQUE-DESC-XYZ"},
		AgentConfig:     agent.AgentConfig{SystemPrompt: "UNIQUE-SYSPROMPT-XYZ"},
		ResumeSessionID: "sess-123",
	}
	args := buildCodexArgs(input)
	last := codexPrompt(input)
	if last != buildResumePrompt(input) {
		t.Fatalf("stdin prompt = %q, want resume prompt", last)
	}
	for _, bad := range []string{"UNIQUE-DESC-XYZ", "UNIQUE-SYSPROMPT-XYZ"} {
		if strings.Contains(last, bad) {
			t.Errorf("resume prompt contains %q", bad)
		}
	}
	if ri := slices.Index(args, "resume"); ri < 0 || args[ri+1] != "sess-123" || ri+2 != len(args)-1 || args[len(args)-1] != "-" {
		t.Errorf("unexpected argv order: %v", args)
	}
	input.ResumeSessionID = ""
	if !strings.Contains(codexPrompt(input), "UNIQUE-DESC-XYZ") {
		t.Errorf("cold start prompt missing description")
	}
}

// TestClassifyCodexJSON_ErrorItemMessage verifies error items are read from
// "message" (codex >=0.173), falling back to "text".
func TestClassifyCodexJSON_ErrorItemMessage(t *testing.T) {
	auth := "unexpected status 401 Unauthorized: Missing bearer or basic authentication in header"
	for _, field := range []string{"message", "text"} {
		line := `{"type":"item.completed","item":{"id":"i1","type":"error","` + field + `":"` + auth + `"}}`
		entry, _, _, class, _, _ := classifyCodexJSON(line)
		if entry.Type != agent.LogSystem {
			t.Errorf("%s: entry.Type = %q, want system", field, entry.Type)
		}
		if class != agent.ClassAuth {
			t.Errorf("%s: class = %q, want auth", field, class)
		}
	}
	benign := "Falling back from WebSockets to HTTPS transport"
	line := `{"type":"item.completed","item":{"type":"error","message":"` + benign + `"}}`
	entry, _, _, class, _, _ := classifyCodexJSON(line)
	if entry.Type != agent.LogSystem || class != agent.ClassifyLine(benign) {
		t.Errorf("benign: type=%q class=%q", entry.Type, class)
	}
}

// TestBuildCodexArgs_NoResume verifies no resume subcommand when unset.
func TestBuildCodexArgs_NoResume(t *testing.T) {
	args := buildCodexArgs(agent.RunInput{Task: agent.Task{Title: "t"}, AgentConfig: agent.AgentConfig{}})
	if containsArg(args, "resume") {
		t.Fatalf("did not expect a resume subcommand when ResumeSessionID is empty, args=%v", args)
	}
}

// TestCodexMCPConfigArgs verifies the sidecar entry renders as `-c`
// overrides matching the shape `codex mcp list` reads back (verified against
// codex 0.163.0), with one override per env var in sorted order.
func TestCodexMCPConfigArgs(t *testing.T) {
	got := codexMCPConfigArgs("task-editor", mcpServerEntry{
		Command: "/opt/mcp-server",
		Args:    []string{"--x"},
		Env:     map[string]string{"RUN_ID": "abc", "TRANSITIONS": `[{"to":"review"}]`},
	})
	want := []string{
		"-c", `mcp_servers.task-editor.command="/opt/mcp-server"`,
		"-c", `mcp_servers.task-editor.args=["--x"]`,
		"-c", `mcp_servers.task-editor.env.RUN_ID="abc"`,
		"-c", `mcp_servers.task-editor.env.TRANSITIONS="[{\"to\":\"review\"}]"`,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("codexMCPConfigArgs =\n%q\nwant\n%q", got, want)
	}
}

// TestCodexMCPConfigArgs_NoEnv verifies an empty args list and no env
// overrides when the entry has none.
func TestCodexMCPConfigArgs_NoEnv(t *testing.T) {
	got := codexMCPConfigArgs("b", mcpServerEntry{Command: "/bin/x"})
	want := []string{"-c", `mcp_servers.b.command="/bin/x"`, "-c", `mcp_servers.b.args=[]`}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// TestTOMLString verifies only TOML-defined escapes are emitted (strconv.Quote
// would emit \a / \x.., which TOML rejects) and Unicode passes through.
func TestTOMLString(t *testing.T) {
	cases := map[string]string{
		`plain`:         `"plain"`,
		`a"b\c`:         `"a\"b\\c"`,
		"tab\tnl\ncr\r": `"tab\tnl\ncr\r"`,
		"bell\a\x7f":    `"bell\u0007\u007F"`,
		"héllo ✓":       `"héllo ✓"`,
	}
	for in, want := range cases {
		if got := tomlString(in); got != want {
			t.Errorf("tomlString(%q) = %s, want %s", in, got, want)
		}
	}
}

// TestBuildCodexArgs_ConfigArgs verifies config overrides sit with the
// exec-level flags, before the prompt.
func TestBuildCodexArgs_ConfigArgs(t *testing.T) {
	args := buildCodexArgs(agent.RunInput{Task: agent.Task{Title: "t"}}, "-c", "a=1")
	ci := slices.Index(args, "a=1")
	if ci < 1 || args[ci-1] != "-c" || ci == len(args)-1 {
		t.Fatalf("expected -c a=1 among the flags before the prompt, args=%v", args)
	}
}

// TestClassifyCodexJSON_ThreadStarted verifies the thread_id is surfaced as
// the session id.
func TestClassifyCodexJSON_ThreadStarted(t *testing.T) {
	line := `{"type":"thread.started","thread_id":"019f3f4b-e798-7812-8d18-cfd4ab5ade09"}`
	entry, _, _, class, sid, _ := classifyCodexJSON(line)
	if sid != "019f3f4b-e798-7812-8d18-cfd4ab5ade09" {
		t.Errorf("session id = %q, want the thread_id", sid)
	}
	if class != agent.ClassNone {
		t.Errorf("class = %q, want none", class)
	}
	if entry.Type != agent.LogSystem {
		t.Errorf("entry.Type = %q, want system", entry.Type)
	}
}

// TestClassifyCodexJSON_TurnCompleted verifies token usage is extracted.
func TestClassifyCodexJSON_TurnCompleted(t *testing.T) {
	line := `{"type":"turn.completed","usage":{"input_tokens":15,"cached_input_tokens":0,"output_tokens":25,"reasoning_output_tokens":5}}`
	_, outcome, usage, class, _, _ := classifyCodexJSON(line)
	if outcome != "" {
		t.Errorf("outcome = %q, want empty (turn.completed isn't terminal)", outcome)
	}
	if usage == nil || usage.InputTokens != 15 || usage.OutputTokens != 25 {
		t.Errorf("usage = %+v, want input=15 output=25", usage)
	}
	if class != agent.ClassNone {
		t.Errorf("class = %q, want none", class)
	}
}

// TestClassifyCodexJSON_TurnFailed verifies a turn.failed event yields a
// failure outcome and a classification derived from the error message.
func TestClassifyCodexJSON_TurnFailed(t *testing.T) {
	line := `{"type":"turn.failed","error":{"message":"unexpected status 401 Unauthorized: Missing bearer or basic authentication in header"}}`
	_, outcome, _, class, _, _ := classifyCodexJSON(line)
	if outcome != "failure" {
		t.Errorf("outcome = %q, want failure", outcome)
	}
	if class != agent.ClassAuth {
		t.Errorf("class = %q, want auth", class)
	}
}

// TestClassifyCodexJSON_TurnFailedGenuine verifies a turn.failed event whose
// message carries no recognizable infra/auth signal classifies as genuine.
func TestClassifyCodexJSON_TurnFailedGenuine(t *testing.T) {
	line := `{"type":"turn.failed","error":{"message":"the model declined to continue"}}`
	_, _, _, class, _, _ := classifyCodexJSON(line)
	if class != agent.ClassGenuine {
		t.Errorf("class = %q, want genuine", class)
	}
}

// TestClassifyCodexJSON_AgentMessageCompleted verifies a completed
// agent_message item is scanned for an OUTCOME marker.
func TestClassifyCodexJSON_AgentMessageCompleted(t *testing.T) {
	line := `{"type":"item.completed","item":{"id":"item_0","type":"agent_message","text":"All done. OUTCOME: success"}}`
	entry, outcome, _, _, _, _ := classifyCodexJSON(line)
	if outcome != "success" {
		t.Errorf("outcome = %q, want success", outcome)
	}
	if entry.Type != agent.LogStdout {
		t.Errorf("entry.Type = %q, want stdout", entry.Type)
	}
}

// TestClassifyCodexJSON_AgentMessageStartedNoOutcome verifies an in-progress
// (item.started) agent_message is NOT scanned for an outcome (only the
// terminal item.completed event should resolve one).
func TestClassifyCodexJSON_AgentMessageStartedNoOutcome(t *testing.T) {
	line := `{"type":"item.started","item":{"id":"item_0","type":"agent_message","text":"OUTCOME: success"}}`
	_, outcome, _, _, _, _ := classifyCodexJSON(line)
	if outcome != "" {
		t.Errorf("outcome = %q, want empty for an in-progress item", outcome)
	}
}

// TestClassifyCodexJSON_CommandExecution verifies command_execution items map
// to agent.LogToolCall (in-progress) / agent.LogToolResult (completed).
func TestClassifyCodexJSON_CommandExecution(t *testing.T) {
	started := `{"type":"item.started","item":{"id":"item_1","type":"command_execution","command":"ls","status":"in_progress"}}`
	entry, _, _, _, _, _ := classifyCodexJSON(started)
	if entry.Type != agent.LogToolCall {
		t.Errorf("entry.Type = %q, want tool_call", entry.Type)
	}

	completed := `{"type":"item.completed","item":{"id":"item_1","type":"command_execution","command":"ls","aggregated_output":"a.txt","exit_code":0,"status":"completed"}}`
	entry, _, _, class, _, _ := classifyCodexJSON(completed)
	if entry.Type != agent.LogToolResult {
		t.Errorf("entry.Type = %q, want tool_result", entry.Type)
	}
	if class != agent.ClassNone {
		t.Errorf("class = %q, want none for a successful command", class)
	}

	failed := `{"type":"item.completed","item":{"id":"item_1","type":"command_execution","command":"curl x","aggregated_output":"connection reset by peer","exit_code":1,"status":"failed"}}`
	_, _, _, class, _, _ = classifyCodexJSON(failed)
	if class != agent.ClassTransient {
		t.Errorf("class = %q, want transient for a connection-reset failure", class)
	}
}

// TestClassifyCodexJSON_McpToolCall verifies mcp_tool_call items map to
// agent.LogToolCall/agent.LogToolResult and classify failures from the error message.
func TestClassifyCodexJSON_McpToolCall(t *testing.T) {
	completed := `{"type":"item.completed","item":{"id":"item_2","type":"mcp_tool_call","server":"task-editor","tool":"signal_complete","status":"failed","error":{"message":"429 rate limit"}}}`
	entry, _, _, class, _, _ := classifyCodexJSON(completed)
	if entry.Type != agent.LogToolResult {
		t.Errorf("entry.Type = %q, want tool_result", entry.Type)
	}
	if class != agent.ClassRateLimit {
		t.Errorf("class = %q, want rate_limit", class)
	}
}

// TestClassifyCodexJSON_NonJSONLine verifies interleaved plain-text log lines
// (Codex mixes Rust tracing ERROR lines into stdout) degrade to a raw stdout
// entry rather than erroring.
func TestClassifyCodexJSON_NonJSONLine(t *testing.T) {
	line := `2026-07-08T01:16:07.304228Z ERROR codex_api::endpoint::responses_websocket: failed to connect to websocket`
	entry, outcome, usage, class, sid, _ := classifyCodexJSON(line)
	if entry.Type != agent.LogStdout || entry.Content != line {
		t.Errorf("unexpected entry for non-JSON line: %+v", entry)
	}
	if outcome != "" || usage != nil || class != agent.ClassNone || sid != "" {
		t.Errorf("expected all-zero extras for non-JSON line, got %q %v %q %q", outcome, usage, class, sid)
	}
}

// --- Subprocess lifecycle tests (generalized from claude_test.go's
// CLAUDE_TEST_HELPER re-exec harness — see TestMain in claude_test.go) ---

// codexHelperInput builds a minimal RunInput sufficient for CodexRunner.Run,
// passing the helper mode via Env so the re-exec'd test binary knows which
// fake-CLI behavior to emit.
func codexHelperInput(mode string) agent.RunInput {
	return agent.RunInput{
		RunID:       "codex-test-run",
		Task:        agent.Task{ID: "task-1", Title: "test task"},
		AgentConfig: agent.AgentConfig{Env: map[string]string{"CODEX_TEST_HELPER": mode}, TimeoutSecs: 10},
		RepoPath:    os.TempDir(),
	}
}

func TestCodexRunner_Binary_DefaultsAndOverrides(t *testing.T) {
	var r CodexRunner
	if got := r.binary(); got != "codex" {
		t.Errorf("binary() = %q, want default %q", got, "codex")
	}
	r.BinaryPath = "/opt/codex"
	if got := r.binary(); got != "/opt/codex" {
		t.Errorf("binary() = %q, want override %q", got, "/opt/codex")
	}
}

func TestCodexRunner_Run_Exit0Success(t *testing.T) {
	runner := &CodexRunner{BinaryPath: os.Args[0]}
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		for range logCh {
		}
	}()
	result, err := runner.Run(context.Background(), codexHelperInput("exit0_success"), logCh)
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
	if result.SessionID != "thread-1" {
		t.Errorf("SessionID = %q, want thread-1", result.SessionID)
	}
	if result.InputTokens != 10 || result.OutputTokens != 20 {
		t.Errorf("usage = %d/%d, want 10/20", result.InputTokens, result.OutputTokens)
	}
}

// TestCodexRunner_Run_PricesTokensAgainstResolver is the regression test for
// issue #245 (codex_cli cost budgets never trip, because codex never priced
// its captured tokens — see classifyCodexJSON/applyUsage before this fix).
// With a PriceResolver that recognizes the configured model, Run must price
// the "turn.completed" event's 10/20 input/output tokens (see
// codexHelperInput("exit0_success") above) into a non-zero CostUSD and
// leave CostUnknown false — the same estimation path qwen uses
// (applyUsageWithCost, providers/pricing.go).
func TestCodexRunner_Run_PricesTokensAgainstResolver(t *testing.T) {
	runner := &CodexRunner{
		BinaryPath:    os.Args[0],
		PriceResolver: fakePriceResolver{inPer1M: 10, outPer1M: 20, known: true},
	}
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		for range logCh {
		}
	}()
	input := codexHelperInput("exit0_success")
	input.AgentConfig.Model = "priced-model"
	result, err := runner.Run(context.Background(), input, logCh)
	close(logCh)
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	// 10 input tokens * $10/1M + 20 output tokens * $20/1M = 0.0001 + 0.0004 = 0.0005
	wantCost := (float64(10)/1_000_000)*10 + (float64(20)/1_000_000)*20
	if result.CostUSD != wantCost {
		t.Errorf("CostUSD = %v, want %v (priced from 10/20 tokens)", result.CostUSD, wantCost)
	}
	if result.CostUSD <= 0 {
		t.Error("expected a non-zero CostUSD for a run against a priced model")
	}
	if result.CostUnknown {
		t.Error("expected CostUnknown=false when the model is in the pricing table")
	}
}

// TestCodexRunner_Run_UnpricedModelFlagsCostUnknown covers the other half of
// #245's acceptance criteria: a run whose cost cannot be determined must be
// flagged, not silently reported as $0. With a PriceResolver that doesn't
// recognize the configured model (known=false), Run must leave CostUSD at 0
// but set CostUnknown=true, since tokens were genuinely consumed.
func TestCodexRunner_Run_UnpricedModelFlagsCostUnknown(t *testing.T) {
	runner := &CodexRunner{
		BinaryPath:    os.Args[0],
		PriceResolver: fakePriceResolver{known: false},
	}
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		for range logCh {
		}
	}()
	input := codexHelperInput("exit0_success")
	input.AgentConfig.Model = "some-unpriced-model"
	result, err := runner.Run(context.Background(), input, logCh)
	close(logCh)
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if result.CostUSD != 0 {
		t.Errorf("CostUSD = %v, want 0 for an unpriced model", result.CostUSD)
	}
	if !result.CostUnknown {
		t.Error("expected CostUnknown=true for a run with consumed tokens against an unpriced model")
	}
	if result.InputTokens != 10 || result.OutputTokens != 20 {
		t.Errorf("usage = %d/%d, want 10/20 (tokens still recorded even when unpriced)", result.InputTokens, result.OutputTokens)
	}
}

// TestCodexRunner_Run_FailurePathPersistsPricedCost verifies that a run
// whose turn reports usage before ultimately failing (exit1 with
// turn.completed usage followed by turn.failed, resolving Status=failed —
// see TestCodexRunner_Run_Exit1WithTurnFailed) still prices whatever usage
// was captured, mirroring qwen's equivalent failure-path coverage. Before
// the #245 fix, codex captured tokens but never priced them on any path,
// including this one; a run that failed after spending money still needs an
// accurate CostUSD/CostUnknown so the pre-dispatch budget guard sees the
// real accumulated spend.
func TestCodexRunner_Run_FailurePathPersistsPricedCost(t *testing.T) {
	runner := &CodexRunner{
		BinaryPath:    os.Args[0],
		PriceResolver: fakePriceResolver{inPer1M: 10, outPer1M: 20, known: true},
	}
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		for range logCh {
		}
	}()
	input := codexHelperInput("exit1_with_usage")
	input.AgentConfig.Model = "priced-model"
	result, err := runner.Run(context.Background(), input, logCh)
	close(logCh)
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if result.Status != "failed" {
		t.Errorf("Status = %q, want failed", result.Status)
	}
	if result.InputTokens != 10 || result.OutputTokens != 20 {
		t.Errorf("usage = %d/%d, want 10/20", result.InputTokens, result.OutputTokens)
	}
	wantCost := (float64(10)/1_000_000)*10 + (float64(20)/1_000_000)*20
	if result.CostUSD != wantCost {
		t.Errorf("CostUSD = %v, want %v (priced even on a failed run)", result.CostUSD, wantCost)
	}
}

// TestCodexRunner_Run_WithMCP_PassesConfigOverrides verifies that with an
// MCP manager configured, the sidecar reaches codex as `-c mcp_servers.*`
// overrides and CODEX_HOME is not replaced (a per-run CODEX_HOME hid the
// user's `codex login`, failing every ChatGPT-login run). The fake binary
// (mode "assert_mcp_args" in TestMain) exits 1 unless both hold.
func TestCodexRunner_Run_WithMCP_PassesConfigOverrides(t *testing.T) {
	runner := &CodexRunner{
		BinaryPath: os.Args[0],
		MCP:        &MCPManager{ServerBinary: "/opt/mcp-server"}, // written into the overrides, never executed
	}
	logCh := make(chan agent.LogEntry, 256)
	var logs []agent.LogEntry
	done := make(chan struct{})
	go func() {
		for e := range logCh {
			logs = append(logs, e)
		}
		close(done)
	}()
	result, err := runner.Run(context.Background(), codexHelperInput("assert_mcp_args"), logCh)
	close(logCh)
	<-done
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if result.Status != "completed" || result.Outcome != "success" {
		t.Fatalf("Run result = %+v, want completed/success; logs %v", result, logs)
	}
}

// TestCodexRunner_Run_Exit1WithTurnFailed verifies a non-zero exit whose
// stream carries a "turn.failed" event surfaces Status=failed. codex's
// turn.failed event resolves a non-empty outcome ("failure"), but a non-zero
// exit always overrides to Status=failed regardless of any parsed outcome
// (parity with claude's runner — see TestClaudeExitCode1_IsFailed — a
// non-zero exit means the run's outcome is unverified).
func TestCodexRunner_Run_Exit1WithTurnFailed(t *testing.T) {
	runner := &CodexRunner{BinaryPath: os.Args[0]}
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		for range logCh {
		}
	}()
	result, err := runner.Run(context.Background(), codexHelperInput("exit1"), logCh)
	close(logCh)
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if result.Status != "failed" {
		t.Errorf("Status = %q, want failed", result.Status)
	}
}

// TestCodexRunner_Run_Exit1NoOutcomeIsFailed verifies that a non-zero exit
// with no parsed outcome at all (e.g. the process crashed before emitting a
// terminal event) is reported as Status=failed.
func TestCodexRunner_Run_Exit1NoOutcomeIsFailed(t *testing.T) {
	runner := &CodexRunner{BinaryPath: os.Args[0]}
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		for range logCh {
		}
	}()
	input := codexHelperInput("")
	input.AgentConfig.Env["CODEX_TEST_HELPER"] = "" // no case in TestMain -> falls through to real test run
	// Instead of relying on a TestMain case, directly exercise a binary that
	// exits 1 with no stdout at all via /bin/false-equivalent: reuse the test
	// binary but with an unrecognized helper mode so it runs `go test` (not
	// desired) — so instead point BinaryPath at a real "false" command that
	// always exits 1 with no output, independent of the re-exec harness.
	runner.BinaryPath = "false"
	result, err := runner.Run(context.Background(), input, logCh)
	close(logCh)
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if result.Status != "failed" {
		t.Errorf("Status = %q, want failed", result.Status)
	}
}

// TestCodexRunner_Run_TimeoutKillsProcess verifies that when AgentConfig's
// timeout elapses while the (fake) CLI is still running, Run returns an
// *agent.ErrTransient rather than hanging forever. Regression coverage for
// the previously-untested context-cancel/timeout branch shared by every CLI
// provider (see codex.go's runCtx, context.WithTimeout).
func TestCodexRunner_Run_TimeoutKillsProcess(t *testing.T) {
	runner := &CodexRunner{BinaryPath: os.Args[0]}
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		for range logCh {
		}
	}()
	input := codexHelperInput("")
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

// TestCodexRunner_Run_OversizedLineTruncation mirrors
// TestClaude_OversizedLine_Truncation in claude_test.go — proves the shared
// scanLines helper (scan.go) fixes the silent-truncation bug for codex too:
// a stdout line exceeding the scan buffer cap must surface a visible
// LogSystem warning and end the run with a non-"completed" status, promptly
// (not wedged until the outer timeout).
func TestCodexRunner_Run_OversizedLineTruncation(t *testing.T) {
	runner := &CodexRunner{BinaryPath: os.Args[0]}
	logCh := make(chan agent.LogEntry, 256)

	type outcome struct {
		r   agent.Result
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		r, err := runner.Run(context.Background(), codexHelperInput("oversized_line"), logCh)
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

// TestBuildCodexArgs_Images verifies task attachments copied into the
// worktree's .task_attachments/ are passed as --image=<path> (the = form, so
// codex's variadic -i/--image can't swallow the prompt), missing copies are
// skipped, and the prompt stays the final argument.
func TestBuildCodexArgs_Images(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".task_attachments"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"a.png", "b.jpg"} {
		if err := os.WriteFile(filepath.Join(dir, ".task_attachments", f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	args := buildCodexArgs(agent.RunInput{
		Task:        agent.Task{Title: "t", Attachments: []string{"task1/a.png", "task1/missing.png", "task1/b.jpg", "task1/a.png"}},
		AgentConfig: agent.AgentConfig{},
		RepoPath:    dir,
	})
	var imgs []string
	for _, a := range args {
		if strings.HasPrefix(a, "--image") {
			imgs = append(imgs, a)
		}
	}
	want := []string{"--image=.task_attachments/a.png", "--image=.task_attachments/b.jpg"}
	if !slices.Equal(imgs, want) {
		t.Fatalf("image args = %v, want %v (all args %v)", imgs, want, args)
	}
	if strings.HasPrefix(args[len(args)-1], "--image") {
		t.Fatalf("expected prompt as final arg, args=%v", args)
	}
}

// TestBuildCodexArgs_ImagesAfterResume verifies images follow the resume
// subcommand, since `codex exec resume` takes its own --image for the prompt
// sent after resuming.
func TestBuildCodexArgs_ImagesAfterResume(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".task_attachments"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".task_attachments", "a.png"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	args := buildCodexArgs(agent.RunInput{
		Task:            agent.Task{Title: "t", Attachments: []string{"task1/a.png"}},
		RepoPath:        dir,
		ResumeSessionID: "sess-123",
	})
	ri := slices.Index(args, "resume")
	ii := slices.Index(args, "--image=.task_attachments/a.png")
	if ri < 0 || ii < 0 || ii < ri {
		t.Fatalf("expected --image after the resume subcommand, args=%v", args)
	}
}

// TestBuildCodexArgs_NoAttachmentsNoImages verifies no --image flag without
// attachments.
func TestBuildCodexArgs_NoAttachmentsNoImages(t *testing.T) {
	args := buildCodexArgs(agent.RunInput{Task: agent.Task{Title: "t"}, RepoPath: t.TempDir()})
	for _, a := range args {
		if strings.HasPrefix(a, "--image") {
			t.Fatalf("did not expect an --image arg, args=%v", args)
		}
	}
}

// collectLogs drains a log channel in the background; the returned func
// waits for the channel to close and returns everything sent on it.
func collectLogs(ch <-chan agent.LogEntry) func() []agent.LogEntry {
	var logs []agent.LogEntry
	done := make(chan struct{})
	go func() {
		logs = drainLogs(ch)
		close(done)
	}()
	return func() []agent.LogEntry { <-done; return logs }
}

// TestCodexRunner_Run_MaxTurnsStopsRun verifies the runner enforces max_turns
// itself (codex has no flag for it): once completed tool steps pass the cap
// the process is stopped and *agent.ErrMaxTurns is returned with the steps
// reported as turns used, without waiting for the run timeout.
func TestCodexRunner_Run_MaxTurnsStopsRun(t *testing.T) {
	runner := &CodexRunner{BinaryPath: os.Args[0]}
	input := codexHelperInput("max_turns")
	input.AgentConfig.MaxTurns = 2
	input.AgentConfig.TimeoutSecs = 20
	logCh := make(chan agent.LogEntry, 256)
	wait := collectLogs(logCh)
	start := time.Now()
	result, err := runner.Run(context.Background(), input, logCh)
	close(logCh)
	wait()
	var mt *agent.ErrMaxTurns
	if !errors.As(err, &mt) || mt.MaxTurns != 2 {
		t.Fatalf("err = %v, want *agent.ErrMaxTurns{2}", err)
	}
	if result.TurnsUsed != 3 {
		t.Errorf("TurnsUsed = %d, want 3", result.TurnsUsed)
	}
	if result.SessionID != "thread-mt" {
		t.Errorf("SessionID = %q, want thread-mt", result.SessionID)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("run took %v; the cap should stop it immediately", elapsed)
	}
}

// TestCodexRunner_Run_ResumeMissingFallsBackToColdStart verifies a resume
// whose thread has no session file is retried once as a fresh session.
func TestCodexRunner_Run_ResumeMissingFallsBackToColdStart(t *testing.T) {
	runner := &CodexRunner{BinaryPath: os.Args[0]}
	input := codexHelperInput("resume_missing")
	input.ResumeSessionID = "gone-thread"
	logCh := make(chan agent.LogEntry, 256)
	wait := collectLogs(logCh)
	result, err := runner.Run(context.Background(), input, logCh)
	close(logCh)
	logs := wait()
	if err != nil || result.Status != "completed" || result.Outcome != "success" {
		t.Fatalf("Run = (%+v, %v), want completed/success after a cold start", result, err)
	}
	if result.SessionID != "thread-new" {
		t.Errorf("SessionID = %q, want the fresh thread", result.SessionID)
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

// TestCodexRunner_Run_PricesCachedTokens verifies turn.completed's
// cached_input_tokens are billed at the model's cached rate.
func TestCodexRunner_Run_PricesCachedTokens(t *testing.T) {
	runner := &CodexRunner{BinaryPath: os.Args[0]}
	input := codexHelperInput("cached_usage")
	input.AgentConfig.Model = "gpt-4o"
	logCh := make(chan agent.LogEntry, 256)
	wait := collectLogs(logCh)
	result, err := runner.Run(context.Background(), input, logCh)
	close(logCh)
	wait()
	if err != nil {
		t.Fatal(err)
	}
	// 0.2M uncached at $2.50 + 0.8M cached at $1.25 + 0.1M output at $10.
	if want := 0.5 + 1.0 + 1.0; result.CostUSD < want-1e-9 || result.CostUSD > want+1e-9 {
		t.Errorf("CostUSD = %v, want %v", result.CostUSD, want)
	}
	if result.TurnsUsed != 1 {
		t.Errorf("TurnsUsed = %d, want 1", result.TurnsUsed)
	}
}

// TestCodexRunner_Run_UnsetModelPricedFromRollout verifies a run whose config
// leaves the model unset is priced against the model codex recorded in its
// session file, instead of being flagged cost-unknown.
func TestCodexRunner_Run_UnsetModelPricedFromRollout(t *testing.T) {
	home := t.TempDir()
	writeCodexRollout(t, home, "thread-cu", `{"type":"turn_context","payload":{"model":"gpt-4o"}}`+"\n")
	runner := &CodexRunner{BinaryPath: os.Args[0]}
	input := codexHelperInput("cached_usage")
	input.AgentConfig.Env["CODEX_HOME"] = home
	logCh := make(chan agent.LogEntry, 256)
	wait := collectLogs(logCh)
	result, err := runner.Run(context.Background(), input, logCh)
	close(logCh)
	logs := wait()
	if err != nil {
		t.Fatal(err)
	}
	if result.CostUnknown || result.CostUSD < 2.5-1e-9 || result.CostUSD > 2.5+1e-9 {
		t.Errorf("result = %+v, want cost 2.5 priced as gpt-4o", result)
	}
	var sawNote bool
	for _, l := range logs {
		if strings.Contains(l.Content, `default model "gpt-4o"`) {
			sawNote = true
		}
	}
	if !sawNote {
		t.Error("expected a log line naming the model codex used")
	}
}

func TestMCPSidecarEnv_CrossRepoFlag(t *testing.T) {
	in := agent.RunInput{AgentConfig: agent.AgentConfig{SubtasksEnabled: true}}
	if _, ok := mcpSidecarEnv(in, "u", "t", "r")["CROSS_REPO_SUBTASKS_ENABLED"]; ok {
		t.Error("flag set without cross-repo")
	}
	in.AgentConfig.CrossRepoSubtasksEnabled = true
	if mcpSidecarEnv(in, "u", "t", "r")["CROSS_REPO_SUBTASKS_ENABLED"] != "1" {
		t.Error("flag missing")
	}
	in.AgentConfig.SubtasksEnabled = false
	if _, ok := mcpSidecarEnv(in, "u", "t", "r")["CROSS_REPO_SUBTASKS_ENABLED"]; ok {
		t.Error("flag set without subtasks")
	}
}

func TestMCPSidecarEnv_CrossRepoFlagFromRelatedRepos(t *testing.T) {
	in := agent.RunInput{AgentConfig: agent.AgentConfig{SubtasksEnabled: true}, Task: agent.Task{RelatedRepoIDs: []string{"r2"}}}
	if mcpSidecarEnv(in, "u", "t", "r")["CROSS_REPO_SUBTASKS_ENABLED"] != "1" {
		t.Error("task naming related repos must expose repo_id")
	}
}

func TestBuildCodexArgs_DisablesUnboundedRetries(t *testing.T) {
	for _, resume := range []string{"", "sess-1"} {
		args := buildCodexArgs(agent.RunInput{
			Task:            agent.Task{Title: "t"},
			ResumeSessionID: resume,
		}, "-c", "a=b")
		i := slices.Index(args, "--disable")
		if i < 0 || i+1 >= len(args) || args[i+1] != "unbounded_connection_retries" {
			t.Fatalf("resume=%q: want --disable unbounded_connection_retries, got %v", resume, args)
		}
		if ri := slices.Index(args, "resume"); resume != "" && ri < i {
			t.Fatalf("--disable must precede resume, got %v", args)
		}
	}
}

func TestCodexRequiredSidecarArgs(t *testing.T) {
	got := codexRequiredSidecarArgs("task-editor", 900)
	want := []string{
		"-c", "mcp_servers.task-editor.required=true",
		"-c", "mcp_servers.task-editor.startup_timeout_sec=30",
		"-c", "mcp_servers.task-editor.tool_timeout_sec=900",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func runCodexHelperCollect(t *testing.T, mode string) (agent.Result, []agent.LogEntry, error) {
	t.Helper()
	runner := &CodexRunner{BinaryPath: os.Args[0]}
	logCh := make(chan agent.LogEntry, 256)
	var logs []agent.LogEntry
	done := make(chan struct{})
	go func() {
		for e := range logCh {
			logs = append(logs, e)
		}
		close(done)
	}()
	res, err := runner.Run(context.Background(), codexHelperInput(mode), logCh)
	close(logCh)
	<-done
	return res, logs, err
}

func TestCodexRunner_Run_RequiredMCPFailureIsGenuine(t *testing.T) {
	for _, mode := range []string{"required_mcp_fail", "required_mcp_fail_timeout"} {
		res, logs, err := runCodexHelperCollect(t, mode)
		if err == nil {
			t.Fatalf("%s: expected error", mode)
		}
		var te *agent.ErrTransient
		var rl *agent.ErrRateLimit
		if errors.As(err, &te) || errors.As(err, &rl) {
			t.Fatalf("%s: must be genuine, got %v", mode, err)
		}
		if !strings.Contains(err.Error(), "task-editor") {
			t.Errorf("%s: error should name the sidecar: %v", mode, err)
		}
		if res.Status != "failed" {
			t.Errorf("%s: status = %q", mode, res.Status)
		}
		found := false
		for _, l := range logs {
			if l.Type == agent.LogSystem && strings.Contains(l.Content, "task-editor MCP sidecar") {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: no system log naming the sidecar: %v", mode, logs)
		}
	}
}

func TestCodexRunner_Run_ConnectionFailedIsTransient(t *testing.T) {
	_, _, err := runCodexHelperCollect(t, "connection_failed")
	var te *agent.ErrTransient
	if !errors.As(err, &te) {
		t.Fatalf("want *agent.ErrTransient, got %v", err)
	}
}
