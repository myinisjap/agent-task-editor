package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

// TestMain supports the subprocess helper pattern: when the test binary is
// re-invoked with CLAUDE_TEST_HELPER=1, it acts as a fake "claude" binary
// instead of running tests.
//
// This same TestMain is shared by every CLI provider test in this package
// (codex_test.go, gemini_test.go, qwen_test.go, opencode_test.go) because Go
// only allows one TestMain per package and all providers live in "providers".
// Each provider's fake-binary helper is keyed off its own env var
// (CODEX_TEST_HELPER, GEMINI_TEST_HELPER, QWEN_TEST_HELPER,
// OPENCODE_TEST_HELPER) to avoid collisions when a test only sets one of
// them. A shared "hang" mode (HANG_TEST_HELPER, in seconds) is used by the
// context-cancel/timeout tests across providers.
func TestMain(m *testing.M) {
	switch os.Getenv("CLAUDE_TEST_HELPER") {
	case "exit1":
		// Simulate: claude exits with code 1 (auth error, crash, etc.).
		// Emit a stream-json result line that looks like a success so we can
		// verify the exit code still wins over the parsed outcome.
		fmt.Println(`{"type":"result","subtype":"success","result":"OUTCOME: success"}`)
		os.Exit(1)
	case "exit1_no_output":
		// Simulate: claude exits with code 1 and no useful output.
		os.Exit(1)
	case "exit0_success":
		// Simulate: claude exits cleanly with a success outcome.
		fmt.Println(`{"type":"result","subtype":"success","result":"OUTCOME: success"}`)
		os.Exit(0)
	case "require_bare":
		if !slices.Contains(os.Args, "--bare") {
			os.Exit(1)
		}
		fmt.Println(`{"type":"result","subtype":"success","result":"OUTCOME: success"}`)
		os.Exit(0)
	case "exit0_subtype_success_no_marker":
		fmt.Println(`{"type":"result","subtype":"success","result":"Two tests still fail; I could not finish."}`)
		os.Exit(0)
	case "exit0_no_outcome":
		// Simulate: claude exits cleanly with no outcome (empty result).
		os.Exit(0)
	case "exit0_resumed_session_cost":
		// Simulate: a resumed session's terminal result, whose
		// total_cost_usd is the whole session's running total.
		fmt.Println(`{"type":"result","subtype":"success","result":"OUTCOME: success","session_id":"sess-resume","usage":{"input_tokens":10,"output_tokens":20},"total_cost_usd":0.95}`)
		os.Exit(0)
	case "exit0_success_with_usage":
		// Simulate: claude exits cleanly with a success outcome and a
		// result message carrying usage/total_cost_usd, as the real CLI
		// does — total_cost_usd here is authoritative and should be used
		// as-is rather than re-estimated.
		fmt.Println(`{"type":"result","subtype":"success","result":"OUTCOME: success","usage":{"input_tokens":111,"output_tokens":222},"total_cost_usd":0.05}`)
		os.Exit(0)
	case "session_limit_429":
		// Simulate: claude hits its session limit — the exact sample JSON
		// from the task, with a non-zero exit (as real 429s from the CLI do).
		fmt.Println(`{"type":"result","subtype":"success","is_error":true,"api_error_status":429,"duration_ms":844,"duration_api_ms":0,"num_turns":1,"result":"You've hit your session limit ` + "·" + ` resets 6pm (America/Chicago)","stop_reason":"stop_sequence","session_id":"16228fd1-bcd9-4dee-b14d-7537b3bce8ea","total_cost_usd":0,"usage":{"input_tokens":0,"output_tokens":0},"modelUsage":{},"permission_denials":[],"terminal_reason":"completed","fast_mode_state":"off","uuid":"044c12cd-40a6-4e81-8ee8-e7da2e1f9c23"}`)
		os.Exit(1)
	case "rate_limit_with_usage":
		// Like "session_limit_429", but the terminal "result" event carries
		// non-zero usage/total_cost_usd — a run that spent money before
		// hitting its rate limit. Regression coverage for the bug where
		// claude.go's rate-limit return path built a bare
		// agent.Result{Status, SessionID} without calling applyUsage,
		// silently dropping this usage and persisting the run as free.
		fmt.Println(`{"type":"result","subtype":"success","is_error":true,"api_error_status":429,"result":"You've hit your session limit ` + "·" + ` resets 6pm (America/Chicago)","session_id":"rate-limit-usage-session","total_cost_usd":4.5,"usage":{"input_tokens":1000,"output_tokens":500}}`)
		os.Exit(1)
	case "transient_with_usage":
		// Simulate: claude hits a transient infra error (e.g. an ECONNRESET)
		// after already reporting usage on its terminal "result" event, then
		// exits non-zero. Regression coverage for the same dropped-usage bug
		// on the transient-exit return path.
		fmt.Println(`{"type":"result","subtype":"success","is_error":true,"result":"ECONNRESET: connection reset by peer","session_id":"transient-usage-session","total_cost_usd":2.25,"usage":{"input_tokens":800,"output_tokens":150}}`)
		os.Exit(1)
	case "timeout_with_usage":
		// Simulate: claude reports usage on an assistant-message "result"-shaped
		// event that arrives *before* the run wedges (e.g. hangs waiting on a
		// tool call that never returns), so the process is still alive — and
		// gets killed via context deadline — when the configured TimeoutSecs
		// elapses. Regression coverage for the same dropped-usage bug on the
		// timeout return path (runCtx.Err() == context.DeadlineExceeded).
		fmt.Println(`{"type":"result","subtype":"success","session_id":"timeout-usage-session","total_cost_usd":1.75,"usage":{"input_tokens":300,"output_tokens":90}}`)
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "error_max_turns":
		// Simulate: claude exhausts its configured --max-turns and exits 0
		// (unlike auth errors/crashes, which exit non-zero) with a
		// subtype:"error_max_turns" result — the case that must NOT be
		// treated as a normal "completed" run.
		fmt.Println(`{"type":"result","subtype":"error_max_turns","is_error":true,"result":"reached max turns","session_id":"max-turns-session","total_cost_usd":0.01,"usage":{"input_tokens":10,"output_tokens":20}}`)
		os.Exit(0)
	case "partial_usage_hang":
		// Simulate: assistant usage streamed (1M in / 1M out) on session
		// "partial-session", then the process hangs until the test cancels it,
		// so no terminal "result" event ever arrives.
		fmt.Println(`{"type":"assistant","message":{"id":"m1","role":"assistant","usage":{"input_tokens":1000000,"output_tokens":1000000}},"session_id":"partial-session"}`)
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "alias_init_hang":
		// Configured model is a short alias; the CLI reports the real id on init.
		fmt.Println(`{"type":"system","subtype":"init","model":"claude-sonnet-4-6","session_id":"alias-session"}`)
		fmt.Println(`{"type":"assistant","message":{"id":"m1","role":"assistant","usage":{"input_tokens":1000000,"output_tokens":1000000}},"session_id":"alias-session"}`)
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "unpriced_init":
		fmt.Println(`{"type":"system","subtype":"init","model":"claude-mystery-9","session_id":"unpriced-session"}`)
		fmt.Println(`{"type":"assistant","message":{"id":"m1","role":"assistant","usage":{"input_tokens":1000,"output_tokens":1000}},"session_id":"unpriced-session"}`)
		fmt.Println(`{"type":"assistant","message":{"id":"m2","role":"assistant","usage":{"input_tokens":1000,"output_tokens":1000}},"session_id":"unpriced-session"}`)
		fmt.Println(`{"type":"result","subtype":"success","result":"OUTCOME: success","usage":{"input_tokens":2000,"output_tokens":2000},"total_cost_usd":0.01}`)
		os.Exit(0)
	case "cost_watchdog_kill":
		// Simulate: a long-running agent whose incremental per-turn usage
		// (assistant-message usage, real CLIs never report total_cost_usd on
		// these) projects well past its configured cost budget partway
		// through. The watchdog (see cost_watchdog.go) should cancel this
		// subprocess before it reaches the final "result" line below — the
		// test's RunInput sets a tiny CostBudgetUSD so a single assistant
		// message's tokens (priced via the test's fakePriceResolver) already
		// exceed it. Sleep briefly after each message so the scan goroutine
		// has time to observe usage and call cancel() before the process
		// would otherwise exit on its own, keeping the test deterministic
		// about *why* the process ended (watchdog kill, not a natural exit).
		fmt.Println(`{"type":"assistant","message":{"role":"assistant","usage":{"input_tokens":1000000,"output_tokens":1000000}},"session_id":"cost-watchdog-session"}`)
		time.Sleep(2 * time.Second)
		// Only reached if the watchdog failed to cancel the run in time.
		fmt.Println(`{"type":"result","subtype":"success","result":"OUTCOME: success","usage":{"input_tokens":1000000,"output_tokens":1000000},"total_cost_usd":100}`)
		os.Exit(0)
	case "cost_watchdog_model_fallback":
		// Simulate: AgentConfig.Model is empty (the operator left it unset),
		// so the CLI resolved its own default and reports it on the initial
		// "system"/"init" event. The watchdog must pick this up as a
		// pricing fallback (see watchdogModel's doc comment in claude.go) —
		// without it, the watchdog stays permanently inert for the whole
		// run and never prices the oversized assistant usage below.
		fmt.Println(`{"type":"system","subtype":"init","model":"claude-opus-4-5","session_id":"cost-watchdog-fallback-session"}`)
		fmt.Println(`{"type":"assistant","message":{"role":"assistant","usage":{"input_tokens":1000000,"output_tokens":1000000}},"session_id":"cost-watchdog-fallback-session"}`)
		time.Sleep(2 * time.Second)
		// Only reached if the watchdog failed to cancel the run in time.
		fmt.Println(`{"type":"result","subtype":"success","result":"OUTCOME: success","usage":{"input_tokens":1000000,"output_tokens":1000000},"total_cost_usd":100}`)
		os.Exit(0)
	case "cost_watchdog_cache_heavy":
		// Simulate a long-running agent whose usage is mostly prompt-cache
		// reads (cache_read_input_tokens) — typical of a real multi-turn
		// agent run once the system prompt/tool defs/history are cached.
		// Pricing these at the full input rate (the pre-fix behavior) would
		// project well past the configured budget below; pricing them at
		// their own, much lower, cache-read rate must NOT trip the kill
		// switch. Each of these assistant events repeats the same
		// message.id ("split message" handling, see assistantMessageID's doc
		// comment) with the *same* full-message usage — summing them
		// without dedup would double/triple count and incorrectly trigger
		// the watchdog despite the fix.
		for i := 0; i < 3; i++ {
			fmt.Println(`{"type":"assistant","message":{"id":"msg_dup_1","role":"assistant","usage":{"input_tokens":1000,"output_tokens":500,"cache_read_input_tokens":2000000,"cache_creation_input_tokens":0}},"session_id":"cost-watchdog-cache-session"}`)
		}
		time.Sleep(1 * time.Second)
		fmt.Println(`{"type":"result","subtype":"success","result":"OUTCOME: success","usage":{"input_tokens":1000,"output_tokens":500,"cache_read_input_tokens":2000000,"cache_creation_input_tokens":0},"total_cost_usd":0.65}`)
		os.Exit(0)
	case "oversized_line":
		// Simulate: a single stdout line (e.g. an assistant message quoting a
		// large file a tool Read/Wrote) exceeding the scan buffer limit
		// (see scan.go's maxScanLineBytes). Emitted well over that cap so the
		// scanner hits bufio.ErrTooLong regardless of the exact configured
		// limit. Followed by more output that must NOT be observed by the
		// runner — proving the truncation, rather than a parse error on this
		// specific line, is what's detected.
		fmt.Println(`{"type":"assistant","message":{"role":"assistant","content":"` + strings.Repeat("A", 9*1024*1024) + `"}}`)
		fmt.Println(`{"type":"result","subtype":"success","result":"OUTCOME: success"}`)
		os.Exit(0)
	case "prose_with_429":
		// Regression coverage for issue #335: a successfully-parsed
		// "assistant" stream-json event whose prose contains a diff hunk
		// header ("@@ -429,7 +429,9 @@") and the word "timeout" (e.g. the
		// agent quoting a file it edited), followed by a genuine failure —
		// a terminal "result" event with subtype:"error" carrying no
		// rate-limit/transient signal — and a non-zero exit. Before the fix,
		// the raw-line ClassifyLine fallback ran against this JSON line
		// regardless of it having already been parsed, latching
		// rateLimited/transient for the whole run; Run must return a
		// genuine failure here, NOT *ErrRateLimit / *ErrTransient.
		fmt.Println(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Applying patch:\n@@ -429,7 +429,9 @@ func foo() {\n+  const timeoutMs = 30_000 // socketTimeout\n"}]}}`)
		fmt.Println(`{"type":"result","subtype":"error","is_error":true,"result":"the task could not be completed"}`)
		os.Exit(1)
	}
	switch os.Getenv("CODEX_TEST_HELPER") {
	case "max_turns":
		// Three completed tool steps, then hang until killed: the runner
		// must stop it once the max_turns cap is passed.
		fmt.Println(`{"type":"thread.started","thread_id":"thread-mt"}`)
		for i := 0; i < 3; i++ {
			fmt.Printf("{\"type\":\"item.completed\",\"item\":{\"id\":\"c%d\",\"type\":\"command_execution\",\"status\":\"completed\"}}\n", i)
		}
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "resume_missing":
		// Fails like codex 0.163.0 when asked to resume a thread with no
		// session file; succeeds when started fresh.
		if slices.Contains(os.Args, "resume") {
			fmt.Fprintln(os.Stderr, "Error: thread/resume: thread/resume failed: no rollout found for thread id gone-thread (code -32600)")
			os.Exit(1)
		}
		fmt.Println(`{"type":"thread.started","thread_id":"thread-new"}`)
		fmt.Println(`{"type":"item.completed","item":{"id":"item_0","type":"agent_message","text":"OUTCOME: success"}}`)
		os.Exit(0)
	case "cached_usage":
		fmt.Println(`{"type":"thread.started","thread_id":"thread-cu"}`)
		fmt.Println(`{"type":"item.completed","item":{"id":"c0","type":"command_execution","status":"completed"}}`)
		fmt.Println(`{"type":"item.completed","item":{"id":"item_0","type":"agent_message","text":"OUTCOME: success"}}`)
		fmt.Println(`{"type":"turn.completed","usage":{"input_tokens":1000000,"cached_input_tokens":800000,"output_tokens":100000}}`)
		os.Exit(0)
	case "required_mcp_fail":
		fmt.Fprintln(os.Stderr, "ERROR codex_core::session: Failed to create session: required MCP servers failed to initialize: task-editor: handshaking with MCP server failed: Broken pipe (os error 32)")
		os.Exit(1)
	case "required_mcp_fail_timeout":
		fmt.Fprintln(os.Stderr, "Error: required MCP servers failed to initialize: task-editor: request timed out")
		os.Exit(1)
	case "connection_failed":
		fmt.Println(`{"type":"error","message":"Reconnecting... 5/5 (stream disconnected before completion: error sending request for url (https://api.openai.com/v1/responses))"}`)
		fmt.Println(`{"type":"turn.failed","error":{"message":"Connection failed: error sending request"}}`)
		os.Exit(1)
	case "assert_mcp_args":
		// Fails unless the MCP sidecar arrived as -c overrides and the
		// runner left CODEX_HOME alone (see
		// TestCodexRunner_Run_WithMCP_PassesConfigOverrides).
		joined := strings.Join(os.Args, "\n")
		if !strings.Contains(joined, "-c\nmcp_servers.task-editor.command=\"/opt/mcp-server\"") ||
			!strings.Contains(joined, "-c\nmcp_servers.task-editor.env.RUN_ID=\"codex-test-run\"") ||
			!strings.Contains(joined, "-c\nmcp_servers.task-editor.required=true") ||
			!strings.Contains(joined, "-c\nmcp_servers.task-editor.tool_timeout_sec=10") {
			fmt.Fprintf(os.Stderr, "missing mcp overrides in args: %q\n", os.Args)
			os.Exit(1)
		}
		if h, ok := os.LookupEnv("CODEX_HOME"); ok && strings.Contains(h, "ate-codex-home") {
			fmt.Fprintf(os.Stderr, "CODEX_HOME was replaced: %s\n", h)
			os.Exit(1)
		}
		fmt.Println(`{"type":"item.completed","item":{"id":"item_0","type":"agent_message","text":"OUTCOME: success"}}`)
		os.Exit(0)
	case "exit0_success":
		fmt.Println(`{"type":"thread.started","thread_id":"thread-1"}`)
		fmt.Println(`{"type":"item.completed","item":{"id":"item_0","type":"agent_message","text":"OUTCOME: success"}}`)
		fmt.Println(`{"type":"turn.completed","usage":{"input_tokens":10,"output_tokens":20}}`)
		os.Exit(0)
	case "exit1":
		fmt.Println(`{"type":"turn.failed","error":{"message":"unexpected status 401 Unauthorized"}}`)
		os.Exit(1)
	case "exit1_with_usage":
		// Like "exit1", but the turn reports usage before failing — a run
		// that spent tokens/money and then crashed must still have that
		// usage priced and persisted (see
		// TestCodexRunner_Run_FailurePathPersistsPricedCost; regression for
		// issue #245's fix not covering failure paths).
		fmt.Println(`{"type":"turn.completed","usage":{"input_tokens":10,"output_tokens":20}}`)
		fmt.Println(`{"type":"turn.failed","error":{"message":"unexpected status 401 Unauthorized"}}`)
		os.Exit(1)
	case "oversized_line":
		// Mirrors claude's "oversized_line" case above — proves the shared
		// scanLines helper (scan.go) fixes the same bug across every CLI
		// provider, not just claude.
		fmt.Println(`{"type":"item.completed","item":{"id":"item_0","type":"agent_message","text":"` + strings.Repeat("A", 9*1024*1024) + `"}}`)
		fmt.Println(`{"type":"item.completed","item":{"id":"item_1","type":"agent_message","text":"OUTCOME: success"}}`)
		os.Exit(0)
	}

	switch os.Getenv("GEMINI_TEST_HELPER") {
	case "exit0_success":
		fmt.Println(`{"type":"init","session_id":"gem-1","model":"auto"}`)
		fmt.Println(`{"type":"message","role":"assistant","content":"OUTCOME: success"}`)
		fmt.Println(`{"type":"result","status":"success","stats":{"input_tokens":10,"output_tokens":20}}`)
		os.Exit(0)
	case "exit1":
		fmt.Println(`{"type":"result","status":"error","error":{"type":"unknown","message":"boom"}}`)
		os.Exit(1)
	}

	// Qwen reuses this same subprocess-helper pattern (and the same
	// stream-json envelope/parser as claude — see parse_qwen.go), via a
	// separate env var so both providers' helper tests can share one
	// TestMain/binary.
	switch os.Getenv("QWEN_TEST_HELPER") {
	case "exit0_subtype_success_no_marker":
		fmt.Println(`{"type":"result","subtype":"success","result":"Two tests still fail; I could not finish."}`)
		os.Exit(0)
	case "exit0_success":
		fmt.Println(`{"type":"result","subtype":"success","result":"OUTCOME: success","usage":{"input_tokens":5,"output_tokens":7}}`)
		os.Exit(0)
	case "exit1_no_output":
		os.Exit(1)
	case "exit1_with_outcome":
		// qwen.go now matches claude's override: a non-zero exit code always
		// wins over any parsed outcome (see
		// TestQwenRunner_Run_Exit1WithOutcome_ExitCodeWins).
		fmt.Println(`{"type":"result","subtype":"success","result":"OUTCOME: success"}`)
		os.Exit(1)
	case "resume_missing":
		// Fails like a qwen CLI asked to resume a session it no longer has
		// (best-effort text match — see isResumeErrorLine); succeeds when
		// started fresh (--resume absent). Mirrors codex_test.go's identical
		// "resume_missing" helper mode.
		if slices.Contains(os.Args, "--resume") {
			fmt.Fprintln(os.Stderr, "Error: No conversation found with session ID: gone-session")
			os.Exit(1)
		}
		fmt.Println(`{"type":"result","subtype":"success","result":"OUTCOME: success","session_id":"qwen-fresh-session"}`)
		os.Exit(0)
	case "retry_429_stream", "retry_429_stderr", "error_result_exit1", "error_result_exit0":
		fx := os.Getenv("QWEN_TEST_FIXTURE")
		b, _ := os.ReadFile(fx)
		fmt.Print(string(b))
		switch os.Getenv("QWEN_TEST_HELPER") {
		case "retry_429_stream":
			time.Sleep(30 * time.Second)
		case "retry_429_stderr":
			fmt.Fprintln(os.Stderr, "Retrying in 60s (attempt 1/10): [API Error: 429 Too Many Requests]")
			time.Sleep(30 * time.Second)
		case "error_result_exit1":
			os.Exit(1)
		}
		os.Exit(0)
	case "resume_missing_v029":
		if slices.Contains(os.Args, "--resume") {
			fmt.Println(`{"type":"system","subtype":"init","session_id":"gone-session"}`)
			fmt.Fprintln(os.Stderr, "No saved session found with ID gone-session. Run `qwen --resume` to choose from available sessions.")
			os.Exit(1)
		}
		fmt.Println(`{"type":"result","subtype":"success","result":"OUTCOME: success","session_id":"qwen-fresh-session"}`)
		os.Exit(0)
	case "error_max_turns":
		// Simulate: qwen exhausts its configured --max-session-turns and
		// exits 0 (mirrors claude's error_max_turns behavior).
		fmt.Println(`{"type":"result","subtype":"error_max_turns","is_error":true,"result":"reached max turns","session_id":"qwen-max-turns-session","total_cost_usd":0.02,"usage":{"input_tokens":30,"output_tokens":40}}`)
		os.Exit(0)
	case "max_session_turns_stderr":
		// Simulate: qwen 0.25.2's actual behavior when --max-session-turns
		// is reached — handleMaxTurnsExceededError writes this exact
		// message to stderr and exits with FatalTurnLimitedError's code
		// (53). No stream-json "result" with subtype:"error_max_turns" is
		// ever emitted, unlike claude — see errclass.go and qwen.go.
		fmt.Println(`{"type":"assistant","message":{"role":"assistant","model":"qwen3-coder-plus","content":[{"type":"text","text":"working"}],"usage":{"input_tokens":30,"output_tokens":40}}}`)
		fmt.Fprintln(os.Stderr, "Reached max session turns for this session. Increase the number of turns by specifying maxSessionTurns in settings.json.")
		os.Exit(53)
	case "exit0_success_no_cost_known_model":
		// Simulate: qwen's result event carries usage but no total_cost_usd
		// (it never emits one — see docs/providers/qwen_code.md), with the
		// model named on the assistant message's message.model field —
		// AgentConfig.Model is left empty by the test's input, so pricing
		// must fall back to this structural source.
		fmt.Println(`{"type":"assistant","message":{"role":"assistant","model":"qwen3-coder-plus","content":[{"type":"text","text":"working"}],"usage":{"input_tokens":0,"output_tokens":0}}}`)
		fmt.Println(`{"type":"result","subtype":"success","result":"OUTCOME: success","session_id":"qwen-cost-est-session","usage":{"input_tokens":1000000,"output_tokens":1000000}}`)
		os.Exit(0)
	case "exit0_success_cached_tokens":
		// Simulate: qwen's result usage carries cache_read_input_tokens
		// (verified against 0.25.2's computeUsageFromMetrics) — a subset of
		// input_tokens that should be priced at the cached rate.
		fmt.Println(`{"type":"result","subtype":"success","result":"OUTCOME: success","session_id":"qwen-cached-session","usage":{"input_tokens":1000000,"output_tokens":1000000,"cache_read_input_tokens":800000}}`)
		os.Exit(0)
	case "rate_limit_with_usage":
		// Mirrors claude's "rate_limit_with_usage" helper mode above —
		// regression coverage for the same dropped-usage bug on qwen.go's
		// rate-limit return path.
		fmt.Println(`{"type":"result","subtype":"success","is_error":true,"result":"429 rate limited","session_id":"qwen-rate-limit-usage-session","total_cost_usd":3.5,"usage":{"input_tokens":700,"output_tokens":350}}`)
		os.Exit(1)
	case "transient_with_usage":
		// Mirrors claude's "transient_with_usage" helper mode above —
		// regression coverage for the same dropped-usage bug on qwen.go's
		// transient-exit return path.
		fmt.Println(`{"type":"result","subtype":"success","is_error":true,"result":"ECONNRESET: connection reset by peer","session_id":"qwen-transient-usage-session","total_cost_usd":1.9,"usage":{"input_tokens":600,"output_tokens":120}}`)
		os.Exit(1)
	case "timeout_with_usage":
		// Mirrors claude's "timeout_with_usage" helper mode above —
		// regression coverage for the same dropped-usage bug on qwen.go's
		// timeout return path (runCtx.Err() == context.DeadlineExceeded).
		fmt.Println(`{"type":"result","subtype":"success","session_id":"qwen-timeout-usage-session","total_cost_usd":1.25,"usage":{"input_tokens":250,"output_tokens":75}}`)
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "partial_usage_hang":
		fmt.Println(`{"type":"assistant","message":{"id":"m1","role":"assistant","usage":{"input_tokens":1000000,"output_tokens":1000000}},"session_id":"partial-session"}`)
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "cost_watchdog_kill":
		// Mirrors claude's "cost_watchdog_kill" helper mode above — qwen
		// shares the same stream-json envelope/watchdog wiring (see qwen.go).
		fmt.Println(`{"type":"assistant","message":{"role":"assistant","usage":{"input_tokens":1000000,"output_tokens":1000000}},"session_id":"qwen-cost-watchdog-session"}`)
		time.Sleep(2 * time.Second)
		// Only reached if the watchdog failed to cancel the run in time.
		fmt.Println(`{"type":"result","subtype":"success","result":"OUTCOME: success","usage":{"input_tokens":1000000,"output_tokens":1000000},"total_cost_usd":100}`)
		os.Exit(0)
	case "alias_init_hang":
		fmt.Println(`{"type":"system","subtype":"init","model":"claude-sonnet-4-6","session_id":"qwen-alias-session"}`)
		fmt.Println(`{"type":"assistant","message":{"id":"m1","role":"assistant","usage":{"input_tokens":1000000,"output_tokens":1000000}},"session_id":"qwen-alias-session"}`)
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "oversized_line":
		// Mirrors claude's "oversized_line" case above (same stream-json
		// envelope/parser as claude — see parse_qwen.go).
		fmt.Println(`{"type":"assistant","message":{"role":"assistant","content":"` + strings.Repeat("A", 9*1024*1024) + `"}}`)
		fmt.Println(`{"type":"result","subtype":"success","result":"OUTCOME: success"}`)
		os.Exit(0)
	case "prose_with_429":
		// Mirrors claude's "prose_with_429" case above — regression coverage
		// for issue #335 on qwen.go, which reuses the same stream-json
		// envelope/parser as claude (see parse_qwen.go).
		fmt.Println(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Applying patch:\n@@ -429,7 +429,9 @@ func foo() {\n+  const timeoutMs = 30_000 // socketTimeout\n"}]}}`)
		fmt.Println(`{"type":"result","subtype":"error","is_error":true,"result":"the task could not be completed"}`)
		os.Exit(1)
	}

	switch os.Getenv("OPENCODE_TEST_HELPER") {
	case "exit0_success":
		fmt.Println(`{"type":"text","sessionID":"oc-1","part":{"type":"text","text":"OUTCOME: success"}}`)
		fmt.Println(`{"type":"step_finish","sessionID":"oc-1","part":{"reason":"stop"}}`)
		os.Exit(0)
	case "exit1":
		os.Exit(1)
	case "oversized_line":
		// Mirrors claude's "oversized_line" case above — proves the shared
		// scanLines helper (scan.go) fixes the same bug for opencode too.
		fmt.Println(`{"type":"text","sessionID":"oc-1","part":{"type":"text","text":"` + strings.Repeat("A", 9*1024*1024) + `"}}`)
		fmt.Println(`{"type":"text","sessionID":"oc-1","part":{"type":"text","text":"OUTCOME: success"}}`)
		fmt.Println(`{"type":"step_finish","sessionID":"oc-1","part":{"reason":"stop"}}`)
		os.Exit(0)
	case "exit0_success_with_usage":
		// Simulate: opencode emits two step_finish events (one per step),
		// each carrying that step's own per-step cost/tokens delta (see
		// classifyOpencodeJSON's doc comment). The runner must sum them
		// across steps, not take only the last one — so the final Result
		// should reflect both step_finish events' numbers combined.
		fmt.Println(`{"type":"text","sessionID":"oc-1","part":{"type":"text","text":"working"}}`)
		fmt.Println(`{"type":"step_finish","sessionID":"oc-1","part":{"reason":"tool_calls","cost":0.01,"tokens":{"input":10,"output":20}}}`)
		fmt.Println(`{"type":"text","sessionID":"oc-1","part":{"type":"text","text":"OUTCOME: success"}}`)
		fmt.Println(`{"type":"step_finish","sessionID":"oc-1","part":{"reason":"stop","cost":0.05,"tokens":{"input":100,"output":200}}}`)
		os.Exit(0)
	case "max_turns":
		// More step_finish events than the cap, then hang until killed: the
		// runner must stop it once stepCount passes maxTurns (mirrors
		// codex's "max_turns" helper case above).
		fmt.Println(`{"type":"text","sessionID":"oc-mt","part":{"type":"text","text":"working"}}`)
		for i := 0; i < 4; i++ {
			fmt.Printf("{\"type\":\"step_finish\",\"sessionID\":\"oc-mt\",\"part\":{\"reason\":\"tool_calls\"}}\n")
		}
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "err_429_exit0":
		fmt.Println(`{"type":"error","sessionID":"oc-e","error":{"name":"APIError","data":{"message":"rate limited","statusCode":429,"isRetryable":true,"responseHeaders":{"Retry-After":"120"}}}}`)
		os.Exit(0)
	case "err_auth_exit0":
		fmt.Println(`{"type":"error","sessionID":"oc-e","error":{"name":"ProviderAuthError","data":{"providerID":"anthropic","message":"bad key"}}}`)
		os.Exit(0)
	case "err_503_exit0":
		fmt.Println(`{"type":"error","sessionID":"oc-e","error":{"name":"APIError","data":{"message":"overloaded","statusCode":503,"isRetryable":true}}}`)
		os.Exit(0)
	case "err_genuine_after_success":
		fmt.Println(`{"type":"text","sessionID":"oc-e","part":{"type":"text","text":"OUTCOME: success"}}`)
		fmt.Println(`{"type":"error","sessionID":"oc-e","error":{"name":"ContextOverflowError","data":{"message":"too long"}}}`)
		os.Exit(0)
	case "two_steps_no_outcome":
		fmt.Println(`{"type":"text","sessionID":"oc-s","part":{"type":"text","text":"working"}}`)
		fmt.Println(`{"type":"step_finish","sessionID":"oc-s","part":{"reason":"tool_calls"}}`)
		fmt.Println(`{"type":"step_finish","sessionID":"oc-s","part":{"reason":"tool_calls"}}`)
		os.Exit(0)
	case "two_steps_with_outcome":
		fmt.Println(`{"type":"step_finish","sessionID":"oc-s","part":{"reason":"tool_calls"}}`)
		fmt.Println(`{"type":"text","sessionID":"oc-s","part":{"type":"text","text":"OUTCOME: success"}}`)
		fmt.Println(`{"type":"step_finish","sessionID":"oc-s","part":{"reason":"stop"}}`)
		os.Exit(0)
	case "max_steps_message":
		// opencode's own config-side stop message (agent.<name>.steps
		// reached), exit 0 — proves the text-sniff detector sets
		// maxTurnsHit independently of the runner-side step_finish counter.
		fmt.Println(`{"type":"text","sessionID":"oc-ms","part":{"type":"text","text":"working"}}`)
		fmt.Println(`{"type":"step_finish","sessionID":"oc-ms","part":{"reason":"tool_calls"}}`)
		fmt.Fprintln(os.Stderr, "maximum steps for this agent have been reached")
		os.Exit(0)
	case "assert_mcp_config":
		// Fails unless OPENCODE_CONFIG_CONTENT carries the inline mcp block
		// built from MCPManager.Prepare's env (see
		// TestOpencodeRunner_Run_WithMCP_PassesInlineConfig).
		cc := os.Getenv("OPENCODE_CONFIG_CONTENT")
		if !strings.Contains(cc, `"task-editor"`) || !strings.Contains(cc, `"RUN_ID"`) {
			fmt.Fprintf(os.Stderr, "OPENCODE_CONFIG_CONTENT missing mcp task-editor block: %s\n", cc)
			os.Exit(1)
		}
		fmt.Println(`{"type":"text","sessionID":"oc-mcp","part":{"type":"text","text":"working"}}`)
		fmt.Println(`{"type":"step_finish","sessionID":"oc-mcp","part":{"reason":"stop"}}`)
		os.Exit(0)
	case "assert_outcome_in_config":
		// Fails unless OPENCODE_CONFIG_CONTENT carries the OUTCOME
		// instruction via the build agent's "prompt" field (see
		// TestOpencodeRunner_Run_SystemPromptReachesConfigContentEnv).
		cc := os.Getenv("OPENCODE_CONFIG_CONTENT")
		if !strings.Contains(cc, "OUTCOME: success") {
			fmt.Fprintf(os.Stderr, "OPENCODE_CONFIG_CONTENT missing OUTCOME instruction: %s\n", cc)
			os.Exit(1)
		}
		fmt.Println(`{"type":"text","sessionID":"oc-1","part":{"type":"text","text":"OUTCOME: success"}}`)
		fmt.Println(`{"type":"step_finish","sessionID":"oc-1","part":{"reason":"stop"}}`)
		os.Exit(0)
	case "resume_missing":
		// Fails like an opencode CLI asked to resume a session it no longer
		// has (best-effort text match — see isResumeErrorLine); succeeds
		// when started fresh (--session absent). Mirrors codex_test.go's /
		// the qwen helper's identical "resume_missing" mode.
		if slices.Contains(os.Args, "--session") {
			fmt.Fprintln(os.Stderr, "Error: session gone-session not found")
			os.Exit(1)
		}
		fmt.Println(`{"type":"text","sessionID":"oc-fresh","part":{"type":"text","text":"OUTCOME: success"}}`)
		fmt.Println(`{"type":"step_finish","sessionID":"oc-fresh","part":{"reason":"stop"}}`)
		os.Exit(0)
	}

	if secs := os.Getenv("HANG_TEST_HELPER"); secs != "" {
		var n int
		_, _ = fmt.Sscanf(secs, "%d", &n)
		if n <= 0 {
			n = 30
		}
		time.Sleep(time.Duration(n) * time.Second)
		os.Exit(0)
	}

	os.Exit(m.Run())
}

// helperRunner returns a ClaudeRunner whose binary re-invokes the current test
// binary as the given helper mode.
func helperRunner(mode string) *ClaudeRunner {
	return &ClaudeRunner{
		BinaryPath: os.Args[0], // re-invoke the test binary itself
	}
}

// makeInput builds a minimal RunInput sufficient for ClaudeRunner.Run.
func makeInput(mode string) agent.RunInput {
	return agent.RunInput{
		RunID: "test-run",
		Task:  agent.Task{ID: "task-1", Title: "test task"},
		AgentConfig: agent.AgentConfig{
			// Pass the mode via Env so the test binary knows which helper to be.
			Env:         map[string]string{"CLAUDE_TEST_HELPER": mode},
			TimeoutSecs: 10,
		},
		RepoPath: os.TempDir(),
	}
}

func drainLogs(logCh <-chan agent.LogEntry) []agent.LogEntry {
	var entries []agent.LogEntry
	for e := range logCh {
		entries = append(entries, e)
	}
	return entries
}

func runWithHelper(t *testing.T, mode string) (agent.Result, []agent.LogEntry) {
	t.Helper()
	runner := helperRunner(mode)
	logCh := make(chan agent.LogEntry, 256)

	// Run in a goroutine so we can drain logs concurrently.
	type outcome struct {
		r   agent.Result
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		r, err := runner.Run(context.Background(), makeInput(mode), logCh)
		close(logCh)
		ch <- outcome{r, err}
	}()

	logs := drainLogs(logCh)
	res := <-ch
	if res.err != nil {
		t.Fatalf("Run returned unexpected error: %v", res.err)
	}
	return res.r, logs
}

// TestClaudeExitCode1_IsFailed verifies that a non-zero exit from the claude
// binary is always treated as failure, even when the stream output contained a
// success outcome.
func TestClaudeExitCode1_IsFailed(t *testing.T) {
	result, logs := runWithHelper(t, "exit1")

	if result.Status != "failed" {
		t.Errorf("want Status=%q, got %q", "failed", result.Status)
	}
	// Log a warning if outcome was discarded — verify we emitted the discrepancy log.
	var found bool
	for _, e := range logs {
		if e.Type == agent.LogSystem {
			if contains(e.Content, "Run failed:") {
				found = true
			}
		}
	}
	if !found {
		t.Logf("(optional) expected a 'Run failed:' log entry; logs: %v", logContents(logs))
	}
}

// TestClaudeExitCode1_NoOutput_IsFailed verifies exit-code-1 with no output
// is treated as failure.
func TestClaudeExitCode1_NoOutput_IsFailed(t *testing.T) {
	result, _ := runWithHelper(t, "exit1_no_output")
	if result.Status != "failed" {
		t.Errorf("want Status=%q, got %q", "failed", result.Status)
	}
}

// TestClaudeExitCode0_Success verifies normal success path still works.
func TestClaudeExitCode0_Success(t *testing.T) {
	result, _ := runWithHelper(t, "exit0_success")
	if result.Status != "completed" {
		t.Errorf("want Status=%q, got %q", "completed", result.Status)
	}
	if result.Outcome != "success" {
		t.Errorf("want Outcome=%q, got %q", "success", result.Outcome)
	}
}

// TestClaudeExitCode0_NoOutcome verifies exit-0 with no outcome returns
// completed with empty outcome (not failed).
func TestClaudeExitCode0_NoOutcome(t *testing.T) {
	result, _ := runWithHelper(t, "exit0_no_outcome")
	if result.Status != "completed" {
		t.Errorf("want Status=%q, got %q", "completed", result.Status)
	}
}

// TestClaudeRunner_PropagatesUsageFromResultMessage verifies that a full
// Run() invocation propagates the token usage and CLI-authoritative
// total_cost_usd parsed from the stream-json "result" message onto the
// returned Result (the non-MCP code path).
func TestClaudeRunner_PropagatesUsageFromResultMessage(t *testing.T) {
	result, _ := runWithHelper(t, "exit0_success_with_usage")
	if result.Status != "completed" {
		t.Fatalf("want Status=completed, got %q", result.Status)
	}
	if result.InputTokens != 111 {
		t.Errorf("want InputTokens=111, got %d", result.InputTokens)
	}
	if result.OutputTokens != 222 {
		t.Errorf("want OutputTokens=222, got %d", result.OutputTokens)
	}
	if result.CostUSD != 0.05 {
		t.Errorf("want CostUSD=0.05, got %v", result.CostUSD)
	}
}

// TestClaudeRunner_ResumedSessionRecordsOwnCost: on a resumed session the
// CLI's total_cost_usd is the session's running total, so the run records it
// minus the baseline from the session's previous run, and passes the raw
// total back as SessionCostUSD for the next resume.
func TestClaudeRunner_ResumedSessionRecordsOwnCost(t *testing.T) {
	input := makeInput("exit0_resumed_session_cost")
	input.ResumeSessionID = "sess-resume"
	input.ResumeSessionCostUSD = 0.77
	logCh := make(chan agent.LogEntry, 256)
	done := make(chan agent.Result, 1)
	go func() {
		r, _ := helperRunner("").Run(context.Background(), input, logCh)
		close(logCh)
		done <- r
	}()
	drainLogs(logCh)
	res := <-done

	if got, want := res.CostUSD, 0.18; math.Abs(got-want) > 1e-9 {
		t.Errorf("CostUSD = %v, want %v", got, want)
	}
	if res.SessionCostUSD != 0.95 {
		t.Errorf("SessionCostUSD = %v, want 0.95", res.SessionCostUSD)
	}
}

func TestOwnSessionCost(t *testing.T) {
	resumed := agent.RunInput{ResumeSessionID: "s1", ResumeSessionCostUSD: 0.40}
	cases := []struct {
		name      string
		u         *runUsage
		input     agent.RunInput
		session   string
		wantCost  float64
		wantTotal float64
	}{
		{"cold start keeps the total", &runUsage{CostUSD: 0.30}, agent.RunInput{}, "s1", 0.30, 0.30},
		{"resumed subtracts the baseline", &runUsage{CostUSD: 0.65}, resumed, "s1", 0.25, 0.65},
		{"resume fell back to a new session", &runUsage{CostUSD: 0.10}, resumed, "s2", 0.10, 0.10},
		{"total below the baseline clamps to zero", &runUsage{CostUSD: 0.30}, resumed, "s1", 0, 0.30},
		{"no cost reported", &runUsage{InputTokens: 5}, resumed, "s1", 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, total := ownSessionCost(tc.u, tc.input, tc.session)
			if math.Abs(got.CostUSD-tc.wantCost) > 1e-9 || total != tc.wantTotal {
				t.Errorf("got cost %v total %v, want %v %v", got.CostUSD, total, tc.wantCost, tc.wantTotal)
			}
		})
	}
	if u, total := ownSessionCost(nil, resumed, "s1"); u != nil || total != 0 {
		t.Errorf("nil usage: got %v %v", u, total)
	}
}

// TestClaudeRunner_RateLimitResetAtFromResultText verifies that a session-
// limit 429 (the exact stream-json sample from the task) is surfaced as an
// *ErrRateLimit with ResetAt populated from the parsed "resets 6pm
// (America/Chicago)" clue in the result text, roughly 1 minute after 6pm
// Chicago time (today or tomorrow, depending on when the test runs).
func TestClaudeRunner_RateLimitResetAtFromResultText(t *testing.T) {
	runner := helperRunner("session_limit_429")
	logCh := make(chan agent.LogEntry, 256)

	type outcome struct {
		r   agent.Result
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		r, err := runner.Run(context.Background(), makeInput("session_limit_429"), logCh)
		close(logCh)
		ch <- outcome{r, err}
	}()
	drainLogs(logCh)
	res := <-ch

	var rl *agent.ErrRateLimit
	if !asErrRateLimit(res.err, &rl) {
		t.Fatalf("want *ErrRateLimit, got err=%v", res.err)
	}
	if rl.ResetAt.IsZero() {
		t.Fatalf("want non-zero ResetAt, got zero")
	}
	chicago, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	inChicago := rl.ResetAt.In(chicago)
	if inChicago.Hour() != 18 || inChicago.Minute() != 1 {
		t.Errorf("want 18:01 America/Chicago, got %v", inChicago)
	}
	if res.r.Status != "failed" {
		t.Errorf("want Status=failed, got %q", res.r.Status)
	}
}

// TestClaudeRunner_RateLimit_PreservesUsage is a regression test for the bug
// where claude.go's rate-limit return path built a bare
// agent.Result{Status, SessionID} without calling applyUsage — so a run that
// had already spent money before hitting its rate limit was reported with
// zeroed-out usage, and the pool would persist it as free (cost_usd=0),
// defeating max_cost_usd budget accounting and the global daily/monthly
// cost-ceiling aggregates that sum agent_runs.cost_usd across every terminal
// status. Verifies the returned Result carries the terminal "result" event's
// usage/cost alongside the *ErrRateLimit classification.
func TestClaudeRunner_RateLimit_PreservesUsage(t *testing.T) {
	runner := helperRunner("rate_limit_with_usage")
	logCh := make(chan agent.LogEntry, 256)

	type outcome struct {
		r   agent.Result
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		r, err := runner.Run(context.Background(), makeInput("rate_limit_with_usage"), logCh)
		close(logCh)
		ch <- outcome{r, err}
	}()
	drainLogs(logCh)
	res := <-ch

	var rl *agent.ErrRateLimit
	if !asErrRateLimit(res.err, &rl) {
		t.Fatalf("want *ErrRateLimit, got err=%v", res.err)
	}
	if res.r.Status != "failed" {
		t.Errorf("want Status=failed, got %q", res.r.Status)
	}
	if res.r.SessionID != "rate-limit-usage-session" {
		t.Errorf("want SessionID preserved, got %q", res.r.SessionID)
	}
	if res.r.InputTokens != 1000 {
		t.Errorf("want InputTokens=1000, got %d", res.r.InputTokens)
	}
	if res.r.OutputTokens != 500 {
		t.Errorf("want OutputTokens=500, got %d", res.r.OutputTokens)
	}
	if res.r.CostUSD != 4.5 {
		t.Errorf("want CostUSD=4.5, got %v", res.r.CostUSD)
	}
}

// TestClaudeRunner_TransientError_PreservesUsage mirrors
// TestClaudeRunner_RateLimit_PreservesUsage above for the transient-exit
// return path (a non-429 infra error, e.g. ECONNRESET) — same bug, same fix.
func TestClaudeRunner_TransientError_PreservesUsage(t *testing.T) {
	runner := helperRunner("transient_with_usage")
	logCh := make(chan agent.LogEntry, 256)

	type outcome struct {
		r   agent.Result
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		r, err := runner.Run(context.Background(), makeInput("transient_with_usage"), logCh)
		close(logCh)
		ch <- outcome{r, err}
	}()
	drainLogs(logCh)
	res := <-ch

	var te *agent.ErrTransient
	if !errors.As(res.err, &te) {
		t.Fatalf("want *agent.ErrTransient, got err=%v (%T)", res.err, res.err)
	}
	if res.r.Status != "failed" {
		t.Errorf("want Status=failed, got %q", res.r.Status)
	}
	if res.r.SessionID != "transient-usage-session" {
		t.Errorf("want SessionID preserved, got %q", res.r.SessionID)
	}
	if res.r.InputTokens != 800 {
		t.Errorf("want InputTokens=800, got %d", res.r.InputTokens)
	}
	if res.r.OutputTokens != 150 {
		t.Errorf("want OutputTokens=150, got %d", res.r.OutputTokens)
	}
	if res.r.CostUSD != 2.25 {
		t.Errorf("want CostUSD=2.25, got %v", res.r.CostUSD)
	}
}

// TestClaudeRunner_ProseContaining429DoesNotMisclassify is the end-to-end
// regression test for issue #335: a successfully-parsed "assistant"
// stream-json event whose prose contains a diff hunk header ("@@ -429,7
// +429,9 @@") and the word "timeout" must NOT latch rateLimited/transient
// for the run. The run then genuinely fails (terminal "result" with
// subtype:"error" and a plain message, non-zero exit) — Run must return that
// genuine failure, not *agent.ErrRateLimit or *agent.ErrTransient. Before the
// fix, ClassifyLine's raw-line fallback ran unconditionally against every
// stdout line (including already-parsed JSON), so the "429" in the diff hunk
// header latched rate_limit for the whole run regardless of the real,
// unrelated failure reason.
func TestClaudeRunner_ProseContaining429DoesNotMisclassify(t *testing.T) {
	runner := helperRunner("prose_with_429")
	logCh := make(chan agent.LogEntry, 256)

	type outcome struct {
		r   agent.Result
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		r, err := runner.Run(context.Background(), makeInput("prose_with_429"), logCh)
		close(logCh)
		ch <- outcome{r, err}
	}()
	drainLogs(logCh)
	res := <-ch

	var rl *agent.ErrRateLimit
	if errors.As(res.err, &rl) {
		t.Fatalf("want genuine failure, got misclassified as *ErrRateLimit: %v", res.err)
	}
	var te *agent.ErrTransient
	if errors.As(res.err, &te) {
		t.Fatalf("want genuine failure, got misclassified as *ErrTransient: %v", res.err)
	}
	if res.r.Status != "failed" {
		t.Errorf("want Status=failed, got %q", res.r.Status)
	}
}

// TestClaudeRunner_Timeout_PreservesUsage is a regression test for the bug
// where claude.go's timeout return path (runCtx.Err() ==
// context.DeadlineExceeded) built a bare agent.Result{Status, SessionID}
// without calling applyUsage — so a run that had already spent money before
// wedging and hitting its configured TimeoutSecs was reported with
// zeroed-out usage, and the pool would persist it as free (cost_usd=0). The
// fake CLI here prints a terminal "result" event carrying usage/cost and
// then hangs well past the configured timeout, so it's still alive (and
// gets killed via context deadline) when TimeoutSecs elapses.
func TestClaudeRunner_Timeout_PreservesUsage(t *testing.T) {
	runner := helperRunner("timeout_with_usage")
	logCh := make(chan agent.LogEntry, 256)

	input := makeInput("timeout_with_usage")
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
	drainLogs(logCh)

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
	if res.r.SessionID != "timeout-usage-session" {
		t.Errorf("want SessionID preserved, got %q", res.r.SessionID)
	}
	if res.r.InputTokens != 300 {
		t.Errorf("want InputTokens=300, got %d", res.r.InputTokens)
	}
	if res.r.OutputTokens != 90 {
		t.Errorf("want OutputTokens=90, got %d", res.r.OutputTokens)
	}
	if res.r.CostUSD != 1.75 {
		t.Errorf("want CostUSD=1.75, got %v", res.r.CostUSD)
	}
}

// asErrRateLimit is a small errors.As wrapper local to this test file to
// avoid importing "errors" solely for one call site.
func asErrRateLimit(err error, target **agent.ErrRateLimit) bool {
	rl, ok := err.(*agent.ErrRateLimit)
	if !ok {
		return false
	}
	*target = rl
	return true
}

// asErrMaxTurns is a small errors.As wrapper local to this test file,
// mirroring asErrRateLimit above.
func asErrMaxTurns(err error, target **agent.ErrMaxTurns) bool {
	mt, ok := err.(*agent.ErrMaxTurns)
	if !ok {
		return false
	}
	*target = mt
	return true
}

// TestClaudeRunner_ErrorMaxTurns verifies that a subtype:"error_max_turns"
// stream-json result — which the real CLI emits with exit code 0, unlike
// auth errors/crashes which exit non-zero — drives Run to return
// *agent.ErrMaxTurns rather than reporting a normal "completed" result. This
// is the Path B regression from the issue: exiting 0 must not let the
// MCP/outcome fallthrough win.
func TestClaudeRunner_ErrorMaxTurns(t *testing.T) {
	runner := helperRunner("error_max_turns")
	logCh := make(chan agent.LogEntry, 256)

	input := makeInput("error_max_turns")
	input.AgentConfig.MaxTurns = 7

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
	drainLogs(logCh)
	res := <-ch

	var mt *agent.ErrMaxTurns
	if !asErrMaxTurns(res.err, &mt) {
		t.Fatalf("want *agent.ErrMaxTurns, got err=%v (%T)", res.err, res.err)
	}
	if mt.MaxTurns != 7 {
		t.Errorf("want MaxTurns=7, got %d", mt.MaxTurns)
	}
	if res.r.Status != "failed" {
		t.Errorf("want Status=failed, got %q", res.r.Status)
	}
	if res.r.SessionID != "max-turns-session" {
		t.Errorf("want session id preserved, got %q", res.r.SessionID)
	}
	if res.r.InputTokens != 10 || res.r.OutputTokens != 20 {
		t.Errorf("want usage preserved (10/20), got (%d/%d)", res.r.InputTokens, res.r.OutputTokens)
	}
}

// TestClaudeRunner_CostWatchdogKillsRun verifies the mid-run cost watchdog
// (see cost_watchdog.go): a subprocess that emits an assistant-message usage
// block whose projected cost (via the runner's PriceResolver) crosses a tiny
// configured CostBudgetUSD is cancelled before it reaches its own "result"
// line, and Run returns *agent.ErrCostBudgetExceeded rather than treating the
// resulting context-cancellation as a plain failure/transient error. Run()
// must also not attempt any resume/cold-start fallback in this case.
func TestClaudeRunner_CostWatchdogKillsRun(t *testing.T) {
	runner := helperRunner("cost_watchdog_kill")
	runner.PriceResolver = fakePriceResolver{inPer1M: 10, outPer1M: 10, known: true}
	logCh := make(chan agent.LogEntry, 256)

	input := makeInput("cost_watchdog_kill")
	// 1,000,000 input + 1,000,000 output tokens at $10/1M each = $10 + $10 =
	// $20 projected, comfortably over this tiny budget.
	input.CostBudgetUSD = 1.00
	input.CostWarnRatio = 0.8
	input.AgentConfig.TimeoutSecs = 10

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
	logs := drainLogs(logCh)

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
	if res.r.SessionID != "cost-watchdog-session" {
		t.Errorf("want session id preserved from the assistant message, got %q", res.r.SessionID)
	}
	// Regression coverage: a killed run never reaches its terminal "result"
	// event, so the persisted Result must come from the watchdog's own
	// cumulative-usage snapshot (attemptInfo.costExceededUsage), not from
	// applyUsage(nil) silently leaving everything at zero — see
	// pool.handleCostBudgetExceeded / SetAgentRunCompleted, which persist
	// res.CostUSD/InputTokens/OutputTokens onto the run row, and
	// SumTaskCost, which sums cost_usd across every run including killed
	// ones for the pre-dispatch budget guard.
	if res.r.InputTokens != 1_000_000 {
		t.Errorf("want InputTokens=1,000,000 (from the assistant-message usage), got %d", res.r.InputTokens)
	}
	if res.r.OutputTokens != 1_000_000 {
		t.Errorf("want OutputTokens=1,000,000 (from the assistant-message usage), got %d", res.r.OutputTokens)
	}
	// $10/1M input + $10/1M output * 1M each = $20; CostSpentUSD defaults to
	// 0 in this test (makeInput doesn't set it), so this run's own
	// incremental cost equals the full projection.
	if res.r.CostUSD != 20.0 {
		t.Errorf("want CostUSD=20.0 (this run's own incremental cost, not left at 0), got %v", res.r.CostUSD)
	}

	var sawKillLog bool
	for _, e := range logs {
		if e.Type == agent.LogSystem && contains(e.Content, "cost watchdog") {
			sawKillLog = true
		}
	}
	if !sawKillLog {
		t.Error("expected a cost-watchdog system log line")
	}
}

// TestClaudeRunner_CostWatchdogKillsRun_SubtractsPriorSpend mirrors the qwen
// test of the same name: when a task already has prior recorded spend
// (input.CostSpentUSD > 0), the killed run's own persisted CostUSD must be
// only its *own* incremental cost — the watchdog's projected total minus the
// prior-spend baseline — not the full task-wide projection, or SumTaskCost
// would double-count prior runs' cost every time it sums cost_usd across a
// task's runs.
func TestClaudeRunner_CostWatchdogKillsRun_SubtractsPriorSpend(t *testing.T) {
	runner := helperRunner("cost_watchdog_kill")
	runner.PriceResolver = fakePriceResolver{inPer1M: 10, outPer1M: 10, known: true}
	logCh := make(chan agent.LogEntry, 256)

	input := makeInput("cost_watchdog_kill")
	// Budget 25, 6 already spent by prior runs on this task -> only $19 of
	// headroom, well below the $20 this run's own usage will project.
	input.CostBudgetUSD = 25.00
	input.CostSpentUSD = 6.00
	input.CostWarnRatio = 0.8
	input.AgentConfig.TimeoutSecs = 10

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
	drainLogs(logCh)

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

// modelOnlyPriceResolver only knows pricing for one specific model —
// Price reports known=false for anything else, including the empty string.
// Used to prove the watchdog is genuinely inert until it learns the real
// model (vs. e.g. a resolver that happens to answer known=true for "").
type modelOnlyPriceResolver struct {
	model             string
	inPer1M, outPer1M float64
}

func (r modelOnlyPriceResolver) Price(_ context.Context, model string) (float64, float64, bool) {
	if model != r.model {
		return 0, 0, false
	}
	return r.inPer1M, r.outPer1M, true
}

// TestClaudeRunner_CostWatchdog_ModelFallback verifies that with
// AgentConfig.Model left empty, the watchdog picks up the model reported on
// the stream-json "system"/"init" event and prices against it — rather than
// staying permanently inert for the whole run (problem fixed: "watchdog
// inert with no model set").
func TestClaudeRunner_CostWatchdog_ModelFallback(t *testing.T) {
	runner := helperRunner("cost_watchdog_model_fallback")
	runner.PriceResolver = modelOnlyPriceResolver{model: "claude-opus-4-5", inPer1M: 10, outPer1M: 10}
	logCh := make(chan agent.LogEntry, 256)

	input := makeInput("cost_watchdog_model_fallback")
	// AgentConfig.Model is intentionally left empty (see makeInput) — only
	// set via the fixture's "system"/"init" event above.
	input.CostBudgetUSD = 1.00
	input.CostWarnRatio = 0.8
	input.AgentConfig.TimeoutSecs = 10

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
	drainLogs(logCh)

	var res outcome
	select {
	case res = <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Run to return — watchdog likely failed to cancel the subprocess")
	}

	var ce *agent.ErrCostBudgetExceeded
	if !errors.As(res.err, &ce) {
		t.Fatalf("want *agent.ErrCostBudgetExceeded (watchdog should have picked up the model from the init event), got err=%v (%T)", res.err, res.err)
	}
	if res.r.SessionID != "cost-watchdog-fallback-session" {
		t.Errorf("want session id preserved, got %q", res.r.SessionID)
	}
}

// TestClaudeRunner_CostWatchdogCacheHeavy_NoFalseKill verifies the fix for
// the over-projection bug: a run whose usage is mostly prompt-cache reads
// must be priced at the cache-read rate (not the full input rate) and must
// NOT trip the watchdog, even though the exact same token counts priced at
// the full input rate would blow well past the budget. It also exercises
// the "split message" dedup — the fake CLI repeats the same message.id
// across several assistant events, each carrying that message's full usage;
// without dedup the watchdog would triple-count and fire regardless of the
// cache-aware pricing fix.
func TestClaudeRunner_CostWatchdogCacheHeavy_NoFalseKill(t *testing.T) {
	runner := helperRunner("cost_watchdog_cache_heavy")
	// $10/1M input, $10/1M output, cache reads at $0.10/1M (1% of input) —
	// close to Anthropic's real ~10% cache-read discount.
	runner.PriceResolver = fakeClaudeCacheResolver{
		fakePriceResolver: fakePriceResolver{inPer1M: 10, outPer1M: 10, known: true},
		readPer1M:         0.10,
		readKnown:         true,
	}
	logCh := make(chan agent.LogEntry, 256)

	input := makeInput("cost_watchdog_cache_heavy")
	// The run's usage (deduped to a single message): 1,000 input +
	// 2,000,000 cache-read + 500 output tokens.
	//   - Priced correctly (cache reads at $0.10/1M): ~$0.21 — comfortably
	//     under this $5 budget.
	//   - Priced at the full input rate (the pre-fix bug): 2,001,000 *
	//     $10/1M = ~$20 — would have blown past the same budget several
	//     times over.
	input.CostBudgetUSD = 5.00
	input.CostWarnRatio = 0.8
	input.AgentConfig.TimeoutSecs = 10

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
	drainLogs(logCh)

	var res outcome
	select {
	case res = <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Run to return")
	}

	var ce *agent.ErrCostBudgetExceeded
	if errors.As(res.err, &ce) {
		t.Fatalf("watchdog incorrectly killed a cache-heavy run that should have projected well under budget: %+v", ce)
	}
	if res.r.Status != "completed" {
		t.Errorf("want Status=completed, got %q (err=%v)", res.r.Status, res.err)
	}
	if res.r.CostWarned {
		t.Error("want CostWarned=false — the correctly-priced projection never approaches the warn ratio")
	}
	// The final "result" event's cache tokens must be folded into the
	// persisted InputTokens count (see applyUsage): 1000 input + 2,000,000
	// cache-read + 0 cache-write = 2,001,000.
	if res.r.InputTokens != 2_001_000 {
		t.Errorf("want InputTokens=2,001,000 (cache tokens folded in), got %d", res.r.InputTokens)
	}
	// CostUSD is always the CLI's own authoritative total_cost_usd for
	// claude, never re-estimated.
	if res.r.CostUSD != 0.65 {
		t.Errorf("want CostUSD=0.65 (the CLI's own total_cost_usd), got %v", res.r.CostUSD)
	}
}

// TestClaude_OversizedLine_Truncation is a regression test for the bug where
// a single stdout/stderr line exceeding the scanner's buffer cap made the
// scanning goroutine exit silently (bufio.ErrTooLong from Scan()), dropping
// the rest of that stream with no log entry and leaving nothing draining the
// pipe — so a still-writing child could block on a full pipe and the run
// would only end at the outer timeout. Verifies the fix: the run surfaces a
// visible LogSystem warning, ends promptly (well under the test's 10s
// TimeoutSecs), and is NOT reported as "completed" despite the fake CLI
// itself exiting 0 with what looks like a normal success result line.
//
// runWithHelper can't be reused here because it t.Fatalf's on any non-nil
// error, and the truncation path intentionally returns a non-nil
// *agent.ErrTransient so the run counts against the bounded retry budget
// instead of silently reporting completed.
func TestClaude_OversizedLine_Truncation(t *testing.T) {
	runner := helperRunner("oversized_line")
	logCh := make(chan agent.LogEntry, 256)

	type outcome struct {
		r   agent.Result
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		r, err := runner.Run(context.Background(), makeInput("oversized_line"), logCh)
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
		t.Errorf("expected a LogSystem entry warning about the truncated output stream, got logs: %v", logContents(logs))
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 ||
		func() bool {
			for i := 0; i <= len(s)-len(sub); i++ {
				if s[i:i+len(sub)] == sub {
					return true
				}
			}
			return false
		}())
}

func logContents(logs []agent.LogEntry) []string {
	out := make([]string, len(logs))
	for i, l := range logs {
		out[i] = fmt.Sprintf("[%s] %s @ %s", l.Type, l.Content, l.At.Format(time.RFC3339))
	}
	return out
}

// findFlagValue returns the argument immediately following the given flag
// name in args, or "" if not found.
func findFlagValue(args []string, flag string) string {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// TestBuildClaudeArgs_MaxTurnsDefault verifies that when AgentConfig.MaxTurns
// is unset (zero), the constructed args default --max-turns to 50 (today's
// previously-hardcoded behavior).
func TestBuildClaudeArgs_MaxTurnsDefault(t *testing.T) {
	args, err := buildClaudeArgs(agent.RunInput{
		Task:        agent.Task{Title: "t"},
		AgentConfig: agent.AgentConfig{},
	}, false, nil)
	if err != nil {
		t.Fatalf("buildClaudeArgs: %v", err)
	}
	if got := findFlagValue(args, "--max-turns"); got != "50" {
		t.Fatalf("expected default --max-turns 50, got %q (args=%v)", got, args)
	}
}

// TestBuildClaudeArgs_MaxTurnsConfigured verifies that a custom
// AgentConfig.MaxTurns value is passed through to the --max-turns flag
// instead of the hardcoded default.
func TestBuildClaudeArgs_MaxTurnsConfigured(t *testing.T) {
	args, err := buildClaudeArgs(agent.RunInput{
		Task:        agent.Task{Title: "t"},
		AgentConfig: agent.AgentConfig{MaxTurns: 12},
	}, false, nil)
	if err != nil {
		t.Fatalf("buildClaudeArgs: %v", err)
	}
	if got := findFlagValue(args, "--max-turns"); got != "12" {
		t.Fatalf("expected --max-turns 12, got %q (args=%v)", got, args)
	}
}

// TestBuildClaudeArgs_NoImageFlag verifies that buildClaudeArgs never emits
// an --image flag, even when the input carries attachment paths. The claude
// CLI has no --image flag and rejects it at argument parsing, so passing
// attachments this way must never regress (see docs/providers/claude.md §
// Image Attachments). Attachments reach the agent instead as files under
// .task_attachments/ in the worktree, listed in the prompt.
func TestBuildClaudeArgs_NoImageFlag(t *testing.T) {
	args, err := buildClaudeArgs(agent.RunInput{
		Task:               agent.Task{Title: "t"},
		AgentConfig:        agent.AgentConfig{},
		AttachmentAbsPaths: []string{"/tmp/uploads/abc/photo.png"},
	}, false, nil)
	if err != nil {
		t.Fatalf("buildClaudeArgs: %v", err)
	}
	for _, a := range args {
		if a == "--image" {
			t.Fatalf("buildClaudeArgs emitted unsupported --image flag: %v", args)
		}
	}
}

// TestBuildClaudeSettingsJSON_FallbackNoInventory verifies that a selected
// plugin is explicitly enabled even when it isn't present in the discovered
// inventory (or discovery finds nothing at all). HOME is pointed at an empty
// temp dir so this is deterministic regardless of the host's real
// ~/.claude/plugins/installed_plugins.json contents.
func TestBuildClaudeSettingsJSON_FallbackNoInventory(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	got, err := buildClaudeSettingsJSON([]string{"some-plugin@marketplace"}, nil, nil)
	if err != nil {
		t.Fatalf("buildClaudeSettingsJSON: %v", err)
	}
	var parsed struct {
		EnabledPlugins map[string]bool `json:"enabledPlugins"`
	}
	if err := json.Unmarshal([]byte(got), &parsed); err != nil {
		t.Fatalf("unmarshal settings json: %v", err)
	}
	if !parsed.EnabledPlugins["some-plugin@marketplace"] {
		t.Fatalf("want selected plugin enabled, got %+v", parsed.EnabledPlugins)
	}
}

func TestBuildClaudeSettingsJSON_NoSelection_EmptyMap(t *testing.T) {
	// Isolate from the real user's ~/.claude/plugins/installed_plugins.json:
	// point HOME at an empty temp dir so plugin discovery finds nothing and
	// the fallback (empty map) path is exercised deterministically.
	t.Setenv("HOME", t.TempDir())
	got, err := buildClaudeSettingsJSON(nil, nil, nil)
	if err != nil {
		t.Fatalf("buildClaudeSettingsJSON: %v", err)
	}
	var parsed struct {
		EnabledPlugins map[string]bool `json:"enabledPlugins"`
	}
	if err := json.Unmarshal([]byte(got), &parsed); err != nil {
		t.Fatalf("unmarshal settings json: %v", err)
	}
	if len(parsed.EnabledPlugins) != 0 {
		t.Fatalf("want empty enabledPlugins map, got %+v", parsed.EnabledPlugins)
	}
}

// TestBuildClaudeSettingsJSON_CommandPermissions verifies that non-empty
// command allow/deny lists are translated into Bash(pattern) entries under
// the "permissions" key of the settings JSON, and that an empty pair of
// lists produces no "permissions" key at all (backward compatible).
func TestBuildClaudeSettingsJSON_CommandPermissions(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	t.Run("both lists populated", func(t *testing.T) {
		got, err := buildClaudeSettingsJSON(nil, []string{"git *", "npm test"}, []string{"rm -rf *"})
		if err != nil {
			t.Fatalf("buildClaudeSettingsJSON: %v", err)
		}
		var parsed struct {
			Permissions struct {
				Allow []string `json:"allow"`
				Deny  []string `json:"deny"`
			} `json:"permissions"`
		}
		if err := json.Unmarshal([]byte(got), &parsed); err != nil {
			t.Fatalf("unmarshal settings json: %v", err)
		}
		wantAllow := []string{"Bash(git *)", "Bash(npm test)"}
		if len(parsed.Permissions.Allow) != len(wantAllow) {
			t.Fatalf("allow = %+v, want %+v", parsed.Permissions.Allow, wantAllow)
		}
		for i, w := range wantAllow {
			if parsed.Permissions.Allow[i] != w {
				t.Fatalf("allow[%d] = %q, want %q", i, parsed.Permissions.Allow[i], w)
			}
		}
		wantDeny := []string{"Bash(rm -rf *)"}
		if len(parsed.Permissions.Deny) != len(wantDeny) || parsed.Permissions.Deny[0] != wantDeny[0] {
			t.Fatalf("deny = %+v, want %+v", parsed.Permissions.Deny, wantDeny)
		}
	})

	t.Run("denylist only", func(t *testing.T) {
		got, err := buildClaudeSettingsJSON(nil, nil, []string{"sudo *"})
		if err != nil {
			t.Fatalf("buildClaudeSettingsJSON: %v", err)
		}
		var parsed struct {
			Permissions struct {
				Allow []string `json:"allow"`
				Deny  []string `json:"deny"`
			} `json:"permissions"`
		}
		if err := json.Unmarshal([]byte(got), &parsed); err != nil {
			t.Fatalf("unmarshal settings json: %v", err)
		}
		if len(parsed.Permissions.Allow) != 0 {
			t.Fatalf("expected no allow entries, got %+v", parsed.Permissions.Allow)
		}
		if len(parsed.Permissions.Deny) != 1 || parsed.Permissions.Deny[0] != "Bash(sudo *)" {
			t.Fatalf("deny = %+v, want [Bash(sudo *)]", parsed.Permissions.Deny)
		}
	})

	t.Run("empty lists omit permissions key entirely", func(t *testing.T) {
		got, err := buildClaudeSettingsJSON(nil, nil, nil)
		if err != nil {
			t.Fatalf("buildClaudeSettingsJSON: %v", err)
		}
		var parsed map[string]json.RawMessage
		if err := json.Unmarshal([]byte(got), &parsed); err != nil {
			t.Fatalf("unmarshal settings json: %v", err)
		}
		if _, ok := parsed["permissions"]; ok {
			t.Fatalf("expected no permissions key when both lists are empty, got %s", got)
		}
	})
}

// TestBuildClaudeArgs_CommandPermissions verifies buildClaudeArgs threads the
// agent config's command allow/deny lists through into the --settings JSON
// payload passed to the claude CLI.
func TestBuildClaudeArgs_CommandPermissions(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	args, err := buildClaudeArgs(agent.RunInput{
		Task: agent.Task{Title: "t"},
		AgentConfig: agent.AgentConfig{
			CommandAllowlist: []string{"git *"},
			CommandDenylist:  []string{"rm -rf *"},
		},
	}, false, nil)
	if err != nil {
		t.Fatalf("buildClaudeArgs: %v", err)
	}
	settingsJSON := findFlagValue(args, "--settings")
	if settingsJSON == "" {
		t.Fatalf("expected --settings flag in args: %v", args)
	}
	if !strings.Contains(settingsJSON, `"Bash(git *)"`) {
		t.Fatalf("expected allow entry in settings JSON, got %s", settingsJSON)
	}
	if !strings.Contains(settingsJSON, `"Bash(rm -rf *)"`) {
		t.Fatalf("expected deny entry in settings JSON, got %s", settingsJSON)
	}
}

// TestBuildClaudeArgs_ResumeSession verifies that a resumed run passes
// --resume with the session id and sends the condensed resume prompt (the
// resumed conversation already contains the task context) instead of the full
// task prompt.
func TestBuildClaudeArgs_ResumeSession(t *testing.T) {
	reply := "use approach B"
	input := agent.RunInput{
		Task:            agent.Task{Title: "Fix the bug", Description: "long description"},
		AgentConfig:     agent.AgentConfig{},
		ResumeSessionID: "sess-1",
		HumanReply:      &reply,
	}
	args, err := buildClaudeArgs(input, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	resumeIdx := -1
	for i, a := range args {
		if a == "--resume" {
			resumeIdx = i
		}
	}
	if resumeIdx < 0 || resumeIdx+1 >= len(args) || args[resumeIdx+1] != "sess-1" {
		t.Fatalf("expected --resume sess-1 in args, got %v", args)
	}
	prompt := args[1] // "-p" value
	if !strings.Contains(prompt, "RESPONSE FROM HUMAN") || !strings.Contains(prompt, "use approach B") {
		t.Errorf("resume prompt should carry the human reply, got %q", prompt)
	}
	if strings.Contains(prompt, "Task: Fix the bug") {
		t.Errorf("resume prompt should not repeat the full task context, got %q", prompt)
	}
}

// TestBuildClaudeArgs_NoResumeFlagOnColdStart verifies --resume is absent for a
// cold run and the full task prompt is sent (including any human reply).
func TestBuildClaudeArgs_NoResumeFlagOnColdStart(t *testing.T) {
	reply := "use approach B"
	input := agent.RunInput{
		Task:        agent.Task{Title: "Fix the bug", Description: "long description"},
		AgentConfig: agent.AgentConfig{},
		HumanReply:  &reply,
	}
	args, err := buildClaudeArgs(input, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range args {
		if a == "--resume" {
			t.Fatalf("did not expect --resume in cold-start args: %v", args)
		}
	}
	prompt := args[1]
	if !strings.Contains(prompt, "RESPONSE FROM HUMAN") || !strings.Contains(prompt, "Task: Fix the bug") {
		t.Errorf("cold prompt should carry both the reply and the task, got %q", prompt)
	}
}

// TestBuildClaudeArgs_Effort verifies that AgentConfig.Effort is passed
// through as claude's --effort flag when set, and omitted entirely when
// unset — the CLI's own default effort should apply in that case rather
// than an explicit (and potentially wrong) value.
func TestBuildClaudeArgs_Effort(t *testing.T) {
	t.Run("unset omits the flag", func(t *testing.T) {
		args, err := buildClaudeArgs(agent.RunInput{
			Task:        agent.Task{Title: "t"},
			AgentConfig: agent.AgentConfig{},
		}, false, nil)
		if err != nil {
			t.Fatalf("buildClaudeArgs: %v", err)
		}
		for _, a := range args {
			if a == "--effort" {
				t.Fatalf("expected no --effort flag when Effort is unset, got args=%v", args)
			}
		}
	})

	for _, level := range []string{"low", "medium", "high", "xhigh", "max"} {
		t.Run(level, func(t *testing.T) {
			args, err := buildClaudeArgs(agent.RunInput{
				Task:        agent.Task{Title: "t"},
				AgentConfig: agent.AgentConfig{Effort: level},
			}, false, nil)
			if err != nil {
				t.Fatalf("buildClaudeArgs: %v", err)
			}
			if got := findFlagValue(args, "--effort"); got != level {
				t.Fatalf("expected --effort %q, got %q (args=%v)", level, got, args)
			}
		})
	}
}

// TestBuildClaudeArgs_PermissionMode verifies that AgentConfig.PermissionMode
// is passed through as claude's --permission-mode flag when set, and that
// leaving it unset produces byte-identical args to before the field existed
// (no --permission-mode flag at all, letting the CLI's own default apply).
func TestBuildClaudeArgs_PermissionMode(t *testing.T) {
	t.Run("unset is byte-identical to no permission mode support", func(t *testing.T) {
		input := agent.RunInput{
			Task:        agent.Task{Title: "t"},
			AgentConfig: agent.AgentConfig{},
		}
		withEmpty, err := buildClaudeArgs(input, false, nil)
		if err != nil {
			t.Fatalf("buildClaudeArgs: %v", err)
		}
		input.AgentConfig.PermissionMode = ""
		withExplicitEmpty, err := buildClaudeArgs(input, false, nil)
		if err != nil {
			t.Fatalf("buildClaudeArgs: %v", err)
		}
		if len(withEmpty) != len(withExplicitEmpty) {
			t.Fatalf("expected identical args, got %v vs %v", withEmpty, withExplicitEmpty)
		}
		for i := range withEmpty {
			if withEmpty[i] != withExplicitEmpty[i] {
				t.Fatalf("expected identical args, got %v vs %v", withEmpty, withExplicitEmpty)
			}
		}
		for _, a := range withEmpty {
			if a == "--permission-mode" {
				t.Fatalf("expected no --permission-mode flag when unset, got args=%v", withEmpty)
			}
		}
	})

	for _, mode := range []string{"default", "auto", "acceptEdits", "bypassPermissions"} {
		t.Run(mode, func(t *testing.T) {
			args, err := buildClaudeArgs(agent.RunInput{
				Task:        agent.Task{Title: "t"},
				AgentConfig: agent.AgentConfig{PermissionMode: mode},
			}, false, nil)
			if err != nil {
				t.Fatalf("buildClaudeArgs: %v", err)
			}
			if got := findFlagValue(args, "--permission-mode"); got != mode {
				t.Fatalf("expected --permission-mode %q, got %q (args=%v)", mode, got, args)
			}
		})
	}
}

// TestClaudeRunner_PassesBare keeps Claude Code auto-memory off for task runs.
// `--bare` skips auto-memory and CLAUDE.md discovery (claude CLI 2.1.325). Each
// task runs in its own worktree, so memories would be written per worktree and
// never read again; cross-task knowledge comes from repo lessons instead.
func TestClaudeRunner_PassesBare(t *testing.T) {
	result, _ := runWithHelper(t, "require_bare")
	if result.Status != "completed" || result.Outcome != "success" {
		t.Fatalf("claude was not invoked with --bare: status=%q outcome=%q", result.Status, result.Outcome)
	}
}

func claudeArgValue(args []string, flag string) (string, bool) {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1], true
		}
	}
	return "", false
}

func TestBuildClaudeArgs_ToolsRestriction(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	base := agent.RunInput{}
	args, err := buildClaudeArgs(base, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := claudeArgValue(args, "--tools"); v != "Edit,Read,Bash" {
		t.Fatalf("tools=%q", v)
	}
	if v, _ := claudeArgValue(args, "--setting-sources"); v != "user" {
		t.Fatalf("setting-sources=%q", v)
	}
	if v, _ := claudeArgValue(args, "--system-prompt-snapshot"); v != "off" {
		t.Fatalf("snapshot=%q", v)
	}
	if _, ok := claudeArgValue(args, "--settings"); !ok {
		t.Fatal("missing --settings")
	}
	found := false
	for _, a := range args {
		if a == "--strict-mcp-config" {
			found = true
		}
	}
	if !found {
		t.Fatal("missing --strict-mcp-config")
	}

	for name, in := range map[string]agent.RunInput{
		"reviewpass": {ReviewPass: &agent.ReviewPassSpec{}},
		"prreview":   {PRReview: &agent.PRReviewInput{}},
	} {
		args, err := buildClaudeArgs(in, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		tools, _ := claudeArgValue(args, "--tools")
		allowed, _ := claudeArgValue(args, "--allowedTools")
		if tools != "Read,Bash" {
			t.Fatalf("%s tools=%q", name, tools)
		}
		if strings.Contains(allowed, "Edit") || strings.Contains(allowed, "Write") {
			t.Fatalf("%s allowed=%q", name, allowed)
		}
	}

	pl := agent.RunInput{}
	pl.AgentConfig.EnabledPlugins = []string{"p@m"}
	args, _ = buildClaudeArgs(pl, false, &MCPRunConfig{ConfigFile: "/tmp/x.json"})
	if v, _ := claudeArgValue(args, "--tools"); strings.Contains(v, "Skill") {
		t.Fatalf("plugins tools=%q (Skill is not delivered under --bare)", v)
	}
	if v, _ := claudeArgValue(args, "--mcp-config"); v != "/tmp/x.json" {
		t.Fatalf("mcp-config=%q", v)
	}
}

func TestClaudeExit0_SubtypeSuccessWithoutMarker_NoOutcome(t *testing.T) {
	result, _ := runWithHelper(t, "exit0_subtype_success_no_marker")
	if result.Status != "completed" || result.Outcome != "" {
		t.Errorf("want completed with empty outcome, got %q/%q", result.Status, result.Outcome)
	}
	if !strings.Contains(result.FinalText, "could not finish") {
		t.Errorf("FinalText = %q", result.FinalText)
	}
}
