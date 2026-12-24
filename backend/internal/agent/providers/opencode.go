package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/agentuser"
)

// OpencodeRunner runs the opencode CLI in headless mode (run --format json).
//
// Unlike claude/qwen (a per-invocation --mcp-config file) or codex (-c
// config overrides), opencode has no CLI flag for MCP servers or a system
// prompt at all; both are delivered via OPENCODE_CONFIG_CONTENT (see
// opencodeConfigContent). There is deliberately no PriceResolver field here
// (unlike QwenRunner/CodexRunner): opencode's step_finish cost is
// authoritative and the mid-run cost watchdog must not be added to this
// provider (see providers/AGENTS.md and ADR 0013) — its per-step cost is
// only a *delta*, not a running total, so it can't be projected mid-run.
type OpencodeRunner struct {
	BinaryPath string
	MCP        *MCPManager
	// UploadDir is the server-side directory where task attachments are
	// stored. Reserved for future use if opencode CLI gains an image flag.
	UploadDir string
	// BackendURL lets the create_subtask MCP tool post children live to the
	// backend REST API (same container). Set from server config. The bearer
	// token is a per-run scoped one minted in MCPManager.Prepare.
	BackendURL string
}

func (r *OpencodeRunner) binary() string {
	if r.BinaryPath != "" {
		return r.BinaryPath
	}
	return "opencode"
}

// opencodeDefaultAgent is the agent `opencode run` uses when the CLI isn't
// told otherwise (verified against opencode-ai v1.19.1).
const opencodeDefaultAgent = "build"

// opencodeMaxStepsMessage is the text of the prompt opencode injects into the
// *model* on its final allowed step (agent.<name>.steps). The CLI never prints
// it, so sniffing stderr/non-JSON stdout for it is best-effort only; it must
// not be sniffed in JSON text events (agent prose, see #335). The real
// detection is the step count: a run that finished with steps >= max_turns
// and no outcome is treated as ErrMaxTurns (see Run), backed by the
// stepCount > maxTurns runner-side kill.
const opencodeMaxStepsMessage = "maximum steps for this agent have been reached"

// opencodeConfigContent builds the JSON value for OPENCODE_CONFIG_CONTENT.
// OPENCODE_CONFIG_CONTENT (supported in opencode-ai v1.19.1) lets the CLI
// read its config from an env var instead of (or in addition to) an
// opencode.json file on disk, and is the only way to deliver several things
// `opencode run` has no flag for:
//
//   - The system prompt, set on the agent.<name>.prompt field (opencode run
//     has no --system-prompt/-p flag like claude/qwen). Without this,
//     buildSystemPrompt(input) — including the instruction to end with
//     "OUTCOME: success"/"OUTCOME: failure", the fallback used when the MCP
//     tool call doesn't land — would never reach the CLI at all.
//   - agent.<name>.steps, the per-agent turn cap ("maxSteps" is deprecated
//     in favor of "steps" as of opencode-ai v1.19.1). maxSteps is also
//     unknown by this implementation; only "steps" is emitted.
//   - mcp, the inline MCP server config (opencode has no --mcp-config flag
//     like claude/qwen). Only emitted when mcpCfg is non-nil. The
//     "task-editor" entry's command/environment are built from the exact
//     same env map used for the file-based MCPManager config (see
//     mcpSidecarEnv in codex.go, reused here), so it carries the sidecar's
//     scoped token / RESULT_FILE handoff per ADR 0004. opencode exposes
//     MCP tools as "<server>_<tool>" (e.g. task-editor_signal_complete);
//     prompt.go's mcpToolName rewrites the prompt's tool names to match, and
//     the text OUTCOME: fallback above remains the safety net.
//   - permission, mapping command_denylist/command_allowlist onto opencode's
//     bash permission policy. opencode run auto-rejects any "ask"
//     permission unless --auto is passed (deliberately never passed here),
//     so a "deny" entry here genuinely blocks the pattern instead of
//     pausing for approval that will never come. Rules are emitted in
//     last-match-wins order ("*" first, allows, then denies last); see
//     opencodeBashPermission.
func opencodeConfigContent(systemPrompt string, maxSteps int64, mcpCfg *MCPRunConfig, serverBinary string, allowlist, denylist []string) (string, error) {
	agentCfg := map[string]any{
		"prompt": systemPrompt,
	}
	if maxSteps > 0 {
		agentCfg["steps"] = maxSteps
	}
	cfg := map[string]any{
		"$schema": "https://opencode.ai/config.json",
		"agent": map[string]any{
			opencodeDefaultAgent: agentCfg,
		},
	}

	if mcpCfg != nil && serverBinary != "" {
		cfg["mcp"] = map[string]any{
			"task-editor": map[string]any{
				"type":        "local",
				"command":     []string{serverBinary},
				"enabled":     true,
				"environment": mcpCfg.Env,
			},
		}
	}

	if perm := opencodeBashPermission(allowlist, denylist); len(perm) > 0 {
		cfg["permission"] = map[string]any{"bash": perm}
	}

	b, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// permRule is one ordered pattern -> action pair in a permission block.
type permRule struct{ Pattern, Action string }

// orderedPermission is a permission block that serialises as a JSON object
// with keys in slice order (a Go map would be sorted alphabetically).
type orderedPermission []permRule

// MarshalJSON writes {"pattern":"action",...} preserving slice order.
func (p orderedPermission) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, r := range p {
		if i > 0 {
			buf.WriteByte(',')
		}
		k, err := json.Marshal(r.Pattern)
		if err != nil {
			return nil, err
		}
		v, err := json.Marshal(r.Action)
		if err != nil {
			return nil, err
		}
		buf.Write(k)
		buf.WriteByte(':')
		buf.Write(v)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// opencodeBashPermission builds the "bash" permission block for opencode's
// `permission` config from a command allowlist/denylist, or nil if both are
// empty.
//
// opencode evaluates permission rules with last-matching-rule-wins
// (https://opencode.ai/docs/permissions/), so order is significant and the
// rules are emitted deliberately: the "*" catch-all first ("deny" when an
// allowlist is set), then allowlist entries ("allow"), then denylist entries
// ("deny") last, so a deny always beats an overlapping allow. A Go map cannot
// carry order (encoding/json sorts keys), hence orderedPermission. A pattern
// in both lists is emitted only as deny; empty patterns are skipped; keys are
// never duplicated.
func opencodeBashPermission(allowlist, denylist []string) orderedPermission {
	denied := map[string]bool{}
	for _, pat := range denylist {
		if pat != "" {
			denied[pat] = true
		}
	}
	var perm orderedPermission
	catchAll := false
	if len(allowlist) > 0 {
		action := "deny"
		// An explicitly allowlisted "*" (not denied) keeps its allow, as before.
		for _, pat := range allowlist {
			if pat == "*" && !denied["*"] {
				action = "allow"
			}
		}
		perm = append(perm, permRule{"*", action})
		catchAll = true
	}
	seen := map[string]bool{"*": catchAll}
	for _, pat := range allowlist {
		if pat == "" || denied[pat] || seen[pat] {
			continue
		}
		seen[pat] = true
		perm = append(perm, permRule{pat, "allow"})
	}
	for _, pat := range denylist {
		if pat == "" || seen[pat] {
			continue
		}
		seen[pat] = true
		perm = append(perm, permRule{pat, "deny"})
	}
	if len(perm) == 0 {
		return nil
	}
	return perm
}

// opencodeFilePaths returns the task's attachments as paths relative to the
// run's working directory (input.RepoPath), for opencode run's -f/--file
// flag. Modelled directly on codexImagePaths (codex.go) so the two
// providers can't drift: the dispatcher copies every attachment into
// <worktree>/.task_attachments/ before the run (see
// copyAttachmentsToWorktree), and those copies are what's passed — unlike
// the server's upload dir (AttachmentAbsPaths/UploadDir), the worktree is
// readable by the isolated agent user opencode runs as. Paths are
// deduplicated by their relative form (so the same attachment named twice
// produces one -f), and an attachment whose worktree copy is missing is
// skipped rather than passed through, so an unreadable path can't fail the
// whole run; the prompt still lists every attachment (see prompt.go).
func opencodeFilePaths(input agent.RunInput) []string {
	var paths []string
	seen := map[string]bool{}
	for _, rel := range input.Task.Attachments {
		p := filepath.Join(".task_attachments", filepath.Base(rel))
		if seen[p] {
			continue
		}
		if fi, err := os.Stat(filepath.Join(input.RepoPath, p)); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		seen[p] = true
		paths = append(paths, p)
	}
	return paths
}

// buildOpencodeArgs constructs the `opencode run` argument list. Extracted
// as a standalone function so arg construction is unit-testable without
// spawning a subprocess — mirrors buildCodexArgs (codex.go) / buildQwenArgs
// (qwen.go). Must stay side-effect free (opencodeFilePaths does stat the
// worktree, but nothing here logs or writes).
func buildOpencodeArgs(input agent.RunInput) []string {
	args := []string{"run", "--format", "json"}
	if input.AgentConfig.Model != "" {
		args = append(args, "-m", input.AgentConfig.Model)
	}
	if input.ResumeSessionID != "" {
		args = append(args, "--session", input.ResumeSessionID)
	}
	if v, ok := opencodeVariant(input.AgentConfig.Effort); ok {
		args = append(args, "--variant", v)
	}
	// One -f per attachment: -f/--file is a variadic (array-type) option in
	// opencode's yargs CLI, so a bare `-f a.png "<prompt>"` would swallow the
	// prompt as a second file (the same failure mode codex.go documents for
	// --image). Repeating the flag per path and keeping -- immediately
	// before the prompt (below) is belt-and-braces against that.
	for _, p := range opencodeFilePaths(input) {
		args = append(args, "-f", p)
	}
	// "--" stops yargs flag parsing; prompt may contain "--" sequences that would be misread as flags
	//
	// A resumed session (--session above) already contains the task context
	// as prior conversation turns, so only the new information (human
	// reply, feedback, open review comments) is sent as the next message —
	// same rationale as claude.go/qwen.go's identical --resume handling.
	// The real prompt goes on stdin (opencode appends it to the message) to
	// avoid the argv size limit; see opencodePrompt.
	args = append(args, "--", opencodeArgvMessage)
	return args
}

const opencodeArgvMessage = "Follow the task instructions below."

// opencodePrompt is the prompt piped on stdin.
func opencodePrompt(input agent.RunInput) string {
	if input.ResumeSessionID != "" {
		return buildResumePrompt(input)
	}
	return buildPrompt(input)
}

// opencodeAttemptInfo carries the signals runAttempt observed that Run needs
// to decide whether a failed --session (resume) attempt should be retried as
// a cold start. Mirrors claude.go's attemptInfo / qwen.go's qwenAttemptInfo.
type opencodeAttemptInfo struct {
	// sawStream is true once at least one well-formed JSON event carrying a
	// sessionID arrived — evidence the CLI actually started a session.
	sawStream bool
	// resumeError is true when the output carried an explicit
	// session-not-found signal for the --session target.
	resumeError bool
	// exitedWithError is true when the subprocess exited non-zero (for any
	// reason).
	exitedWithError bool
}

// opencodeShouldFallBackToColdStart mirrors claude.go's
// shouldFallBackToColdStart / qwen.go's qwenShouldFallBackToColdStart: a
// resumed attempt failed in a way that points at the resume itself (an
// explicit session-not-found signal, or an error exit before any stream
// output).
func opencodeShouldFallBackToColdStart(info opencodeAttemptInfo) bool {
	if info.resumeError {
		return true
	}
	return info.exitedWithError && !info.sawStream
}

func (r *OpencodeRunner) Run(ctx context.Context, input agent.RunInput, logCh chan<- agent.LogEntry) (agent.Result, error) {
	res, info, err := r.runAttempt(ctx, input, logCh)
	if input.ResumeSessionID != "" && opencodeShouldFallBackToColdStart(info) {
		// The --session target most likely no longer exists (session
		// expired, CLI updated, state moved). Non-fatal: retry once from a
		// cold start with the full prompt, mirroring claude.go's identical
		// fallback.
		logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("could not resume session %s — starting a fresh session", input.ResumeSessionID), At: time.Now()}
		input.ResumeSessionID = ""
		res, _, err = r.runAttempt(ctx, input, logCh)
	}
	return res, err
}

func (r *OpencodeRunner) runAttempt(ctx context.Context, input agent.RunInput, logCh chan<- agent.LogEntry) (agent.Result, opencodeAttemptInfo, error) {
	var info opencodeAttemptInfo
	// Unlike claude/qwen (a per-invocation --mcp-config file) or codex (-c
	// config overrides), opencode has no CLI flag for MCP servers; the
	// sidecar is instead wired in through OPENCODE_CONFIG_CONTENT's inline
	// "mcp" block (see opencodeConfigContent) — but the sidecar's
	// result-file protocol (RUN_ID/RESULT_FILE/etc. env vars) is identical,
	// so MCPManager.Prepare is still used to produce them.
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
			return agent.Result{Status: "failed"}, info, fmt.Errorf("prepare mcp: %w", err)
		}
		defer mcpCfg.Cleanup()
	}
	args := buildOpencodeArgs(input)

	timeoutSecs := input.AgentConfig.TimeoutSecs
	if timeoutSecs <= 0 {
		timeoutSecs = 600
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSecs)*time.Second)
	defer cancel()
	// procCtx is cancelled to stop opencode at the max_turns cap; kept
	// separate from runCtx so a cap hit isn't mistaken for the run timeout
	// (mirrors codex.go's procCtx/stopProc).
	procCtx, stopProc := context.WithCancel(runCtx)
	defer stopProc()
	maxTurns := input.AgentConfig.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 50 // same default as the claude/qwen_code/codex runners
	}

	serverBinary := ""
	if r.MCP != nil {
		serverBinary = r.MCP.ServerBinary
	}

	env := mergeEnv(providerBaseEnv(opencodeEnvAllowlist), input.AgentConfig.Env)
	env, _ = CredentialEnv("opencode", env, input.AgentConfig.Env, CLIEnvOptions{})
	env = withGitIdentityEnv(ctx, env, input)
	env = withDesignEnv(env, input)
	// Delivered via the runner, not opencodeEnvAllowlist: OPENCODE_CONFIG_CONTENT
	// isn't inherited from the backend's own environment, it's generated per
	// run from buildSystemPrompt(input), the max_turns cap, the MCP sidecar,
	// and the command allowlist/denylist — see opencodeConfigContent.
	// Appended after mergeEnv so it always wins over any
	// OPENCODE_CONFIG_CONTENT an operator set on the agent config's own env
	// (os/exec.Cmd.Env keeps the last occurrence of a duplicate key): letting
	// that silently win would drop the OUTCOME instruction, the task tools,
	// the turn cap, and the command policy with no indication why.
	configContent, err := opencodeConfigContent(buildSystemPrompt(input), maxTurns, mcpCfg, serverBinary, input.AgentConfig.CommandAllowlist, input.AgentConfig.CommandDenylist)
	if err != nil {
		return agent.Result{Status: "failed"}, info, fmt.Errorf("build opencode config: %w", err)
	}
	env = append(env, "OPENCODE_CONFIG_CONTENT="+configContent)
	// Force-disabled: the CLI self-updating mid-run inside a container we
	// version and rebuild ourselves (OPENCODE_CLI_VERSION in
	// backend/Dockerfile) would silently drift the running binary away from
	// what's pinned. Mirrors claude's DISABLE_AUTOUPDATER.
	// Appended last so it always wins over any
	// operator-set OPENCODE_DISABLE_AUTOUPDATE in the backend's own env.
	env = append(env, "OPENCODE_DISABLE_AUTOUPDATE=1")
	if err := checkArgvLimits("opencode", args, input); err != nil {
		return agent.Result{Status: "failed"}, info, err
	}
	runBinary, runArgs, env, err := applyRuntime(input.Runtime, r.binary(), sanitizeArgs(args), env)
	if err != nil {
		return agent.Result{Status: "failed"}, info, err
	}
	cmd := newCLICommand(procCtx, runBinary, runArgs...)
	cmd.Stdin = stdinPrompt(opencodePrompt(input))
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
		return agent.Result{Status: "failed"}, info, fmt.Errorf("start opencode: %w", err)
	}

	logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("started opencode pid=%d", cmd.Process.Pid), At: time.Now()}
	if v, ok := opencodeVariant(input.AgentConfig.Effort); ok {
		// opencode run --variant forwards the value straight to the model
		// provider with no CLI-side validation of our own — logging what was
		// actually requested lets an operator cross-reference against the
		// run's own behavior (or stderr, if the provider rejects it) if a
		// variant looks like it was silently ignored. See effort.go.
		logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("requested effort=%s (--variant)", v), At: time.Now()}
	}

	var (
		wg          sync.WaitGroup
		outcome     string
		sessionID   string
		rateLimited bool
		transient   bool
		apiErr      *opencodeError // most severe typed JSON error event seen
		// usage accumulates every step_finish's cost/tokens seen this run.
		// step_finish fires once per *step*, not once per run, and its
		// cost/tokens are per-step deltas (verified against opencode-ai
		// v1.19.1's session processor: assistantMessage.cost += D.cost per
		// step) — summed here rather than taking the last one, which would
		// undercount a multi-step run down to its final step alone. See
		// classifyOpencodeJSON's doc comment.
		usage           *runUsage
		stepCount       int64
		maxTurnsHit     bool
		stdoutTruncated bool
		stderrTruncated bool
		mu              sync.Mutex
	)
	wg.Add(2)

	go func() {
		defer wg.Done()
		rawDump := openRawDump(input.RunID) // dev-only; see rawDump in cli.go
		defer rawDump.Close()
		scanErr := scanLines(stdout, func(line string) {
			if line == "" {
				return
			}
			rawDump.WriteLine(line)
			entry, parsed, u, sid, parsedJSON, oe := classifyOpencodeJSON(line)
			logCh <- entry
			if parsed != "" {
				mu.Lock()
				outcome = parsed
				mu.Unlock()
			}
			if sid != "" {
				mu.Lock()
				sessionID = sid
				info.sawStream = true
				mu.Unlock()
			}
			if isResumeErrorLine(line) {
				mu.Lock()
				info.resumeError = true
				mu.Unlock()
			}
			if u != nil {
				mu.Lock()
				usage = sumRunUsage(usage, u)
				mu.Unlock()
			}
			if oe != nil {
				mu.Lock()
				if apiErr == nil || opencodeErrRank(oe.Class) >= opencodeErrRank(apiErr.Class) {
					apiErr = oe
				}
				switch oe.Class {
				case agent.ClassRateLimit:
					rateLimited = true
				case agent.ClassTransient:
					transient = true
				}
				mu.Unlock()
			}
			if parsedJSON && opencodeIsStepFinish(line) {
				mu.Lock()
				stepCount++
				if stepCount > maxTurns && !maxTurnsHit {
					// Runner-side backstop for agent.<name>.steps (see
					// opencodeConfigContent): stop at the cap like claude's
					// --max-turns even if the installed opencode version
					// ignores the config key. The config-side detection
					// below (opencodeMaxStepsMessage) also sets
					// maxTurnsHit when opencode itself stops first.
					maxTurnsHit = true
					stopProc()
				}
				mu.Unlock()
			}
			// Typed JSON error events are classified above (oe). The raw-line
			// sniff below only covers lines that never parsed as JSON: a parsed
			// event's Content is the agent's own prose/tool output, and sniffing
			// it is pure false-positive surface (see issue #335).
			if !parsedJSON {
				if is429Line(line) {
					mu.Lock()
					rateLimited = true
					mu.Unlock()
				} else if isTransientLine(line) {
					mu.Lock()
					transient = true
					mu.Unlock()
				}
				if strings.Contains(line, opencodeMaxStepsMessage) {
					mu.Lock()
					if !maxTurnsHit {
						maxTurnsHit = true
						stopProc()
					}
					mu.Unlock()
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
			if isResumeErrorLine(line) {
				mu.Lock()
				info.resumeError = true
				mu.Unlock()
			}
			if is429Line(line) {
				mu.Lock()
				rateLimited = true
				mu.Unlock()
			} else if isTransientLine(line) {
				mu.Lock()
				transient = true
				mu.Unlock()
			}
			if strings.Contains(line, opencodeMaxStepsMessage) {
				mu.Lock()
				if !maxTurnsHit {
					maxTurnsHit = true
					stopProc()
				}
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
	finalSession := sessionID
	finalUsage := usage
	truncated := stdoutTruncated || stderrTruncated
	hitCap := maxTurnsHit
	steps := stepCount
	mu.Unlock()

	// priceRun records usage on res and reports the step_finish count as
	// turns used (mirrors codex.go's priceRun closure).
	priceRun := func(res *agent.Result) {
		applyUsage(res, finalUsage)
		res.TurnsUsed = steps
	}

	if hitCap {
		// Checked first, like codex.go: a cap hit can arrive either via the
		// config-side "maximum steps" message (process may then exit 0) or
		// via the runner-side stepCount backstop (stopProc kills the
		// process, so err below would otherwise look like an unrelated
		// non-zero exit). Either way this must escalate to ErrMaxTurns
		// rather than fall through to the generic error/outcome handling.
		logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("opencode reached max_turns (%d steps); stopping the run", maxTurns), At: time.Now()}
		res := agent.Result{Status: "failed", SessionID: finalSession}
		priceRun(&res)
		return res, info, &agent.ErrMaxTurns{MaxTurns: int(maxTurns)}
	}

	if truncated {
		// A single line exceeded the scan buffer limit — the rest of that
		// stream was dropped from the point the cap was hit. Surface it as a
		// visible warning rather than letting the run silently report
		// "completed" with missing output (see scan.go for detail).
		logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("opencode output stream truncated: a single line exceeded the %d-byte scan limit (bufio.ErrTooLong) — run output is incomplete", maxScanLineBytes), At: time.Now()}
		res := agent.Result{Status: "failed", SessionID: finalSession}
		priceRun(&res)
		return res, info, &agent.ErrTransient{Cause: fmt.Errorf("opencode output truncated at scan buffer limit")}
	}

	if err != nil && runCtx.Err() == context.DeadlineExceeded {
		logCh <- agent.LogEntry{Type: agent.LogSystem, Content: "agent timed out", At: time.Now()}
		res := agent.Result{Status: "failed", SessionID: finalSession}
		priceRun(&res)
		return res, info, &agent.ErrTransient{Cause: fmt.Errorf("opencode run timed out")}
	}
	// Typed JSON error events apply whatever the exit code: opencode may
	// exit 0 after emitting an error event.
	mu.Lock()
	ae := apiErr
	mu.Unlock()
	if ae != nil {
		switch ae.Class {
		case agent.ClassRateLimit:
			res := agent.Result{Status: "failed", SessionID: finalSession}
			priceRun(&res)
			return res, info, &agent.ErrRateLimit{ResetAt: ae.ResetAt, Message: "opencode: " + ae.logLine()}
		case agent.ClassTransient:
			res := agent.Result{Status: "failed", SessionID: finalSession}
			priceRun(&res)
			return res, info, &agent.ErrTransient{Cause: fmt.Errorf("opencode: %s", ae.logLine())}
		}
	}
	if err != nil {
		logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("opencode exited: %v", err), At: time.Now()}
		mu.Lock()
		rl := rateLimited
		tr := transient
		mu.Unlock()
		if rl {
			res := agent.Result{Status: "failed", SessionID: finalSession}
			priceRun(&res)
			return res, info, &agent.ErrRateLimit{Message: "opencode CLI 429: Request rejected by API rate limit"}
		}
		if tr {
			res := agent.Result{Status: "failed", SessionID: finalSession}
			priceRun(&res)
			return res, info, &agent.ErrTransient{Cause: fmt.Errorf("opencode CLI exited with transient infra error: %w", err)}
		}
	}

	if ae != nil && err == nil {
		// Auth (the logged error line makes the pool's hasLoginError escalate
		// to waiting_human + provider pause) or a genuine error: the run
		// failed even though opencode exited 0, overriding any outcome.
		mcpOutcome := outcome
		if mcpCfg != nil {
			if r := mcpCfg.ReadResult(); r.Outcome != "" {
				mcpOutcome = r.Outcome
			}
		}
		if mcpOutcome != "" {
			logCh <- agent.LogEntry{Type: agent.LogSystem, Content: exitErrorOutcomeMsg("opencode", mcpOutcome), At: time.Now()}
		}
		res := agent.Result{Status: "failed", SessionID: finalSession}
		priceRun(&res)
		return res, info, nil
	}

	// maxTurnsFailure builds the ErrMaxTurns result for a run that used every
	// allowed step without producing an outcome. opencode injects its
	// max-steps prompt on the last step, disables tools and exits 0, so the
	// stepCount > maxTurns backstop never fires for it.
	maxTurnsFailure := func() (agent.Result, opencodeAttemptInfo, error) {
		logCh <- agent.LogEntry{Type: agent.LogSystem, Content: fmt.Sprintf("opencode reached max_turns (%d steps); stopping the run", maxTurns), At: time.Now()}
		res := agent.Result{Status: "failed", SessionID: finalSession}
		priceRun(&res)
		return res, info, &agent.ErrMaxTurns{MaxTurns: int(maxTurns)}
	}

	// MCP result takes priority; fall back to OUTCOME text parsing if the
	// agent completed without calling signal_complete (mirrors qwen.go's
	// equivalent block).
	if mcpCfg != nil {
		res := mcpCfg.ReadResult()
		if res.Outcome == "" && outcome != "" {
			res.Outcome = outcome
		}
		// ReadResult() (the MCP sidecar result file) has no knowledge of
		// token usage/cost — that only comes from step_finish events — so
		// merge it in here.
		priceRun(&res)
		res.SessionID = finalSession
		if err == nil && res.Outcome == "" && steps >= maxTurns {
			return maxTurnsFailure()
		}
		// Any non-zero exit from the opencode binary means something went
		// wrong (e.g. auth error, crash, bad config). Even if a
		// signal_complete outcome was recorded, a non-zero exit overrides it
		// — the agent may have signalled before crashing, or the exit code
		// may reflect an internal CLI error (mirrors qwen.go/claude.go).
		if err != nil {
			if res.Outcome != "" {
				logCh <- agent.LogEntry{Type: agent.LogSystem, Content: exitErrorOutcomeMsg("opencode", res.Outcome), At: time.Now()}
			}
			failed := agent.Result{Status: "failed", SessionID: finalSession}
			priceRun(&failed)
			return failed, info, nil
		}
		return res, info, nil
	}

	if err != nil {
		// Any remaining non-zero exit (not rate-limit/transient) means the
		// agent failed, regardless of whether an OUTCOME marker was parsed.
		// Originally this only overrode a "completed" result when no OUTCOME
		// was found (see TestOpencodeRunner_Run_Exit1NoOutputIsFailed), which
		// left a crash-after-signal window: if the CLI emitted OUTCOME=success
		// and then crashed (e.g. mid-teardown panic, auth expiry after the
		// final turn), the run was persisted as "completed" and the task moved
		// forward on an unverified result. Every other CLI provider now applies
		// this same override (claude's stricter rule, adopted for parity).
		if outcome != "" {
			logCh <- agent.LogEntry{Type: agent.LogSystem, Content: exitErrorOutcomeMsg("opencode", outcome), At: time.Now()}
		}
		// Usage/cost must still be persisted here even though the run
		// failed — money may have been spent before the crash (mirrors
		// qwen.go's equivalent failure path).
		res := agent.Result{Status: "failed", SessionID: finalSession}
		priceRun(&res)
		return res, info, nil
	}

	if outcome == "" && steps >= maxTurns {
		return maxTurnsFailure()
	}

	res := agent.Result{Status: "completed", Outcome: outcome, SessionID: finalSession}
	priceRun(&res)
	return res, info, nil
}

// opencodeErrRank orders error classes so the most actionable typed error
// wins when several error events appear in one run.
func opencodeErrRank(c agent.Classification) int {
	switch c {
	case agent.ClassRateLimit:
		return 4
	case agent.ClassAuth:
		return 3
	case agent.ClassTransient:
		return 2
	}
	return 1
}
