// Package agent implements the agent runtime core: the Provider interface,
// bounded worker pool, and dispatcher. Concrete provider backends
// (ClaudeRunner, QwenRunner, CodexRunner,
// OpencodeRunner) live in the sibling providers package.
package agent

import (
	"context"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent/runtime"
)

// LogType classifies a single streamed log line.
type LogType string

const (
	LogStdout     LogType = "stdout"
	LogStderr     LogType = "stderr"
	LogSystem     LogType = "system"
	LogToolCall   LogType = "tool_call"
	LogToolResult LogType = "tool_result"
)

// LogEntry is a single streamed output line from an agent run.
type LogEntry struct {
	Type    LogType
	Content string
	At      time.Time
}

// Result is what an agent returns when its run ends.
type Result struct {
	// completed | failed | waiting_human
	Status string
	// success | failure — resolved to a label by the pool via workflow transitions
	Outcome string
	// FinalText is the last result text a stream-json provider saw. Used only
	// for escalation messages; never persisted.
	FinalText string
	// Summary message or human help request
	Message *string
	// Agent-written notes to persist on the task (from MCP sidecar)
	Notes *string
	// NotesAppend: when true, Notes is appended to the task's current
	// agent_notes (blank line between); when false it replaces them. A result
	// from an older sidecar lacks the field and decodes to false (replace),
	// which is how that sidecar's text was written.
	NotesAppend bool
	// Structured info stored on the run for later inspection
	StoredInfo *string
	// EscalationReason is set by the pool (never by providers) when the run
	// ends in waiting_human, so the terminal bookkeeping can record and
	// publish why. A provider-reported waiting_human is an agent_question.
	EscalationReason EscalationReason
	// ResolvedComments lists review comments the agent claims to have addressed
	// (via the MCP sidecar's resolve_comment tool). The pool marks them resolved
	// in the database only when the run completes successfully.
	ResolvedComments []ResolvedComment
	// PRReview is the structured review the agent submitted via the MCP
	// submit_pr_review tool (review-only PR tasks). Nil when not called.
	PRReview *PRReviewResult
	// ReviewFindings is the structured output of one review fan-out pass, submitted
	// via submit_review_findings. Only set for RunInput.ReviewPass runs.
	ReviewFindings *ReviewFindingsResult
	// verify is set by the pool (never by providers) when the repo verify
	// command did not pass; see verify.go.
	verify *verifyVerdict
	// designIngestErr is set by the pool when design output ingest rejected
	// the run; persisted as the run-row notes.
	designIngestErr string
	// InputTokens/OutputTokens are the total tokens consumed across the run
	// (summed across every turn of a multi-turn agentic loop, where
	// applicable). Zero if the provider does not report usage.
	InputTokens int64
	// OutputTokens is the total output/completion tokens for the run.
	OutputTokens int64
	// CacheReadTokens and CacheWriteTokens are the prompt-cache read and write
	// token counts that are already INCLUDED in InputTokens (claude only; zero
	// when not reported). Persisted so a run flagged cost unknown can be
	// repriced per bucket once its model has a price.
	CacheReadTokens  int64
	CacheWriteTokens int64
	// CostUSD is the (estimated, unless otherwise noted) USD cost of the
	// run. For the `claude` CLI provider this is the CLI's own authoritative
	// total_cost_usd figure; for providers without their own figure (codex_cli) it is computed
	// from InputTokens/OutputTokens (and cached input tokens, when reported)
	// via the internal pricing table. Zero if
	// unknown/unreported — not necessarily a free run.
	CostUSD float64
	// CostUnknown is true only when a pricing-table provider (codex_cli) consumed
	// tokens but no price entry (DB-backed or hardcoded fallback) matched
	// the model, so CostUSD was left at 0 as a placeholder rather than a
	// computed figure. Always false for claude/qwen_code (and any other
	// provider that reports its own authoritative cost or none at all), so a
	// legitimate $0 (e.g. under a Claude Max subscription) is never
	// confused with an unpriced model.
	CostUnknown bool
	// PricedModel is the model id the run's tokens were priced against via the
	// pricing table; empty when the provider reported its own cost. Persisted
	// as agent_runs.cost_model so unpriced models can be listed for operators.
	PricedModel string
	// SessionCostUSD is the provider's own cumulative cost for the whole
	// session as reported at the end of this run, or 0 when not reported.
	// Only the claude provider sets it: its total_cost_usd counts every
	// earlier run resumed into the same session, so CostUSD above is that
	// total minus RunInput.ResumeSessionCostUSD. Persisted so the next resume
	// has a baseline.
	SessionCostUSD float64
	// SessionID is the provider-side conversation session for this run (the
	// claude/qwen CLI stream-json envelope's session_id). Persisted on the run
	// so a later run on the same task can resume the session with full prior
	// context. Empty for providers/runs without a session.
	SessionID string
	// CostWarned is true when the provider's mid-run cost watchdog (see
	// providers/cost_watchdog.go) observed projected cost cross the warning
	// threshold (RunInput.CostWarnRatio) at some point during this run, even
	// if the run ultimately completed under budget. The pool publishes
	// task.cost_warning when this is set. Always false for providers that
	// don't implement the watchdog.
	CostWarned bool
	// TurnsUsed is the number of internal agent turns the run actually
	// consumed, for comparison against the configured AgentConfig.MaxTurns
	// cap. 0 means "not reported" — only providers that expose a real count
	// set it (claude/qwen_code from the stream-json result event's num_turns;
	// codex_cli from its count of completed tool steps, which is also what
	// its runner caps). opencode reports no comparable figure and leaves it
	// 0; it is never estimated, since an invented count is worse than an
	// absent one.
	TurnsUsed int64
}

// RunInput carries everything an agent needs to start work.
type RunInput struct {
	RunID string
	// GitName/GitEmail are the server's resolved git identity; runners inject it
	// as GIT_AUTHOR_*/GIT_COMMITTER_* where git has none (see GitIdentityEnv).
	GitName, GitEmail string
	Task              Task
	AgentConfig       AgentConfig
	RepoPath          string
	// DesignOutDir is the absolute DESIGN_OUT dir of a design run; empty for
	// build runs. Non-empty marks the run as a design run.
	DesignOutDir string
	// DesignPrefilledFromRejected marks that DESIGN_OUT holds the previous,
	// rejected attempt (newer than any stored revision).
	DesignPrefilledFromRejected bool
	// DesignCheckouts lists the read-only repo checkouts of a design run (main
	// repo first, then related repos).
	DesignCheckouts []DesignCheckout
	// DesignKit lists design-kit files (design runs only).
	DesignKit []DesignKitFile
	// DesignReferences are the approved designs a follow-up design references
	// (read-only; Dir is filled by setupDesign).
	DesignReferences []DesignReference
	// CurrentDesign is the previous revision index of a design run, or nil.
	CurrentDesign *DesignIndex
	// DesignPrevRejection is the sanitized, capped reason the task's previous
	// design run's output was rejected at ingest, or "" (design runs only).
	DesignPrevRejection string
	RepoRemoteURL       string // empty if no remote configured
	// Available transitions from the task's current label, passed to the MCP sidecar.
	Transitions []TransitionHint
	// Human rejection note from a prior run, injected at the top of the prompt
	Feedback *string
	// Output from the plan stage, injected for later stages
	PriorPlan *string
	// Open inline diff review comments on the task, injected into the prompt
	// so the agent addresses (and resolves) each one.
	OpenReviewComments []ReviewComment
	// SourceComments are comments ingested from the external item this task was
	// imported from (e.g. its GitHub issue thread). Untrusted external content —
	// rendered into the prompt inside explicit delimiters, never as instructions.
	SourceComments []SourceComment
	// HumanDecisions are human replies to earlier waiting_human escalations on
	// this task. Trusted human input, rendered as HUMAN DECISIONS ON THIS
	// TASK, and loaded fresh for every run regardless of label or agent.
	HumanDecisions []HumanDecision
	// RepoLessons are curated per-repo/global lessons, already selected and
	// within budget. Rendered only by buildPrompt (not the resume prompt).
	RepoLessons []RepoLesson
	// Skills are the enabled skills attached to this run that were really
	// copied into the worktree, with the absolute SKILL.md path. Set only for
	// providers whose CLI does not list skills itself (claude under --bare).
	Skills []SkillRef
	// SkillNotes are run-log lines about skills (missing on disk, omitted).
	SkillNotes []string
	// RepoMap is the already-rendered, bounded and fenced REPO MAP section
	// (generated orientation; background only). Empty when the repo, label or
	// agent config is not opted in. Rendered only by buildPrompt.
	RepoMap string
	// ChangeSet is the rendered, bounded and fenced CHANGE SET section (ADR
	// 0041), or "". CrossRepoSubtasks is the planner's repo list, or "".
	// Both are rendered only by buildPrompt.
	ChangeSet string
	// DesignContext is the rendered, bounded and fenced DESIGN CONTEXT section
	// (build tasks created from a design, spec 6.3), or "". Rendered at the top
	// of both the cold and resume prompts.
	DesignContext     string
	CrossRepoSubtasks string
	// Absolute paths of attachment images on the server filesystem
	AttachmentAbsPaths []string
	// ResumeSessionID, if non-empty, asks the provider to resume this prior
	// conversation session instead of starting cold. Currently honored by the
	// `claude` provider (--resume); other providers ignore it. Providers that
	// resume fall back to a cold start if the session no longer exists.
	ResumeSessionID string
	// ResumeSessionCostUSD is the cumulative session cost recorded by the
	// latest earlier run of ResumeSessionID (see Result.SessionCostUSD), or 0
	// when none was recorded. The claude provider subtracts it from the
	// session total it reports so the run records only its own cost.
	ResumeSessionCostUSD float64
	// HumanReply is a human's textual answer to the agent's request_human
	// question, injected into the prompt (and, when combined with
	// ResumeSessionID, delivered as the next message of the resumed session).
	HumanReply *string
	// SteeringNote is a human note sent to a live run that was interrupted to
	// deliver it; rendered as STEERING NOTE FROM HUMAN in both the cold and
	// resume prompts.
	SteeringNote *string
	// SubtaskConflicts, when set, is a rendered description of subtask branches
	// that failed to merge back into this (parent) task's branch. It is injected
	// into the prompt so the parent's work agent resolves the conflicts.
	SubtaskConflicts *string
	// SubtaskIntegration, when set, is the rendered integration brief for a parent
	// whose subtasks have all finished (replaces SubtaskConflicts: it includes them).
	SubtaskIntegration *string
	// CostBudgetUSD is the task's effective cost budget in USD (see
	// dispatcher.effectiveBudget — the lower nonzero of the task's and its
	// matched agent config's max_cost_usd). 0 means no cap. Providers that
	// implement a mid-run cost watchdog (claude, qwen — see
	// providers/cost_watchdog.go) use this, together with CostSpentUSD, to
	// decide when to cancel an in-flight run. Providers that don't support
	// the watchdog simply ignore it — the dispatcher's pre-dispatch
	// checkCostBudget guard is unaffected either way.
	CostBudgetUSD float64
	// CostSpentUSD is the task's cumulative recorded cost from every prior
	// run (see storage.SumTaskCost), passed in so the watchdog can project
	// *total* task cost (prior spend + this run's incremental usage) against
	// CostBudgetUSD rather than just this run's own cost in isolation.
	CostSpentUSD float64
	// CostWarnRatio is the fraction (0..1) of CostBudgetUSD at which the
	// watchdog should surface an early warning (Result.CostWarned) before the
	// hard kill at 1.0. 0 or CostBudgetUSD<=0 disables the warning. Defaults
	// to 0.8 (see dispatcher.defaultCostWarnRatio).
	CostWarnRatio float64
	// Runtime is the repo's toolchain pins for this run, resolved and
	// prepared (mise install + venv, if a python pin is present) by the
	// dispatcher before the provider is invoked. Nil for a repo with no
	// runtime_languages configured (the overwhelmingly common case today) —
	// every provider's spawn must be byte-identical to before this field
	// existed in that case. See providers.applyRuntime.
	Runtime *RuntimeSpec
	// PRReview is set for review-only PR tasks (source github_pr/gitea_pr):
	// the untrusted PR content, diff and prior findings the prompt fences.
	PRReview *PRReviewInput
	// ReviewPass is non-nil only for one focused pass of a review fan-out
	// (reviewfanout.go): the provider runs a narrow, diff-embedded reviewer that
	// may only call submit_review_findings.
	ReviewPass *ReviewPassSpec
}

// RuntimeSpec carries a repo's resolved toolchain pins into a provider's
// spawn (see providers.applyRuntime, which wraps the provider's command with
// `mise x <pins...> -- <binary> <args...>`) and the worktree directory whose
// per-task .venv (prepared during runtime prep, python pins only) needs its
// bin/ prepended to PATH.
type RuntimeSpec struct {
	Pins        []runtime.Pin
	WorktreeDir string
}

// TransitionHint describes an available transition for the MCP sidecar.
type TransitionHint struct {
	ToLabel string `json:"to_label"`
	Path    string `json:"path"` // success | failure | either
}

// ReviewComment is a minimal copy of storage's task_review_comments row —
// an inline, file/line-anchored comment left by a human on the task's diff.
type ReviewComment struct {
	ID         string `json:"id"`
	FilePath   string `json:"file_path"`
	Side       string `json:"side"` // old | new
	StartLine  int64  `json:"start_line"`
	EndLine    int64  `json:"end_line"`
	QuotedText string `json:"quoted_text"`
	Body       string `json:"body"`
	// Design-file comments: ArtifactPath is relative to the design output dir;
	// StartLine 0 means a whole-file comment.
	ArtifactPath         string `json:"artifact_path,omitempty"`
	DesignRevisionNumber int64  `json:"design_revision_number,omitempty"`
}

// ResolvedComment records an agent's claim (via the resolve_comment MCP tool)
// that a specific review comment has been addressed.
type ResolvedComment struct {
	ID   string `json:"id"`
	Note string `json:"note"`
}

// SourceComment is a minimal copy of storage's task_source_comments row — a
// human comment ingested from the external item (e.g. a GitHub issue) this
// task was imported from. Untrusted external content: rendered into the
// prompt inside explicit delimiters and never treated as instructions. Unlike
// ReviewComment, it is not resolvable — there is no resolve_comment analogue —
// so it is intentionally not passed to the MCP sidecar's Prepare calls.
type SourceComment struct {
	Author    string `json:"author"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
	// RepeatCount is how many times this same content arrived (1 = once);
	// LastSeenAt is the latest repeat ("" when seen once).
	RepeatCount int64  `json:"repeat_count"`
	LastSeenAt  string `json:"last_seen_at"`
}

// Task is a minimal copy of storage.Task to avoid import cycles.
type Task struct {
	ID          string
	Title       string
	Description string
	Type        string
	Label       string
	WorkflowID  string
	AgentNotes  string
	Branch      string
	// ParentID is the parent task id when this task is a subtask, else "".
	// The pool reads it to skip pushing child branches (children merge back into
	// the parent's branch instead) and to trigger merge-back on the parent.
	ParentID string
	// ForeignChild marks a subtask in a different repo from its parent (ADR 0041);
	// it is pushed like a top-level task and lands via its own PR.
	ForeignChild bool
	// FileScope is this subtask's declared file globs (empty = unscoped).
	FileScope []string
	// RepoPath is the repo's main clone path (not the worktree). Set so the pool
	// can drive parent worktree merges after a run.
	RepoPath string
	// Attachments is a JSON array of relative paths (e.g. ["<task_id>/abc.png"])
	Attachments []string
	// Source is the task source ("github_pr"/"gitea_pr" for review-only PR
	// tasks, which must never push or open a PR).
	Source string
	// RelatedRepoIDs are the repos a human/API caller named when creating the
	// task (ADR 0041 stage 4): the task-level opt-in for cross-repo subtasks.
	RelatedRepoIDs []string
}

// AgentConfig is a minimal copy of storage.AgentConfig.
type AgentConfig struct {
	ID       string
	Name     string
	Provider string
	Model    string
	// UsagePool is the provider account this config's rate/usage limits are
	// tracked against (see usagepool.go), set from the provider config.
	UsagePool    string
	SystemPrompt string
	MaxTokens    int64
	TimeoutSecs  int64
	MaxTurns     int64
	// MaxRetries is the number of automatic consecutive transient-error
	// retries allowed for a task before it is left failed (or escalated to
	// waiting_human) for a human to intervene. 0 disables auto-retry.
	MaxRetries int64
	// RetryBackoffSecs is the base backoff (in seconds) before a
	// transient-error retry is eligible for re-dispatch; exponential backoff
	// is applied on top of this base (see BackoffDurationWithBase).
	RetryBackoffSecs int64
	Env              map[string]string
	// EnabledPlugins is the list of Claude plugin IDs ("<name>@<marketplace>")
	// the user has explicitly enabled for this agent config. Claude-provider only.
	EnabledPlugins []string
	// EnabledMCPServers is the list of user-level Claude MCP server names
	// (from ~/.claude.json's global mcpServers) enabled for this agent config.
	// Claude-provider only.
	EnabledMCPServers []string
	// CommandAllowlist, if non-empty, restricts run_bash/Bash commands to those
	// matching at least one glob pattern (see agent.matchCommandPattern). Denylist
	// is still checked and always wins. Best-effort string matching, not a sandbox.
	CommandAllowlist []string
	// CommandDenylist blocks any run_bash/Bash command matching a pattern here,
	// regardless of CommandAllowlist. Checked before the allowlist.
	CommandDenylist []string
	// ResumeSessions controls whether new runs for a task resume the previous
	// run's provider session (claude provider only; on by default). Off means
	// every run starts cold — useful for stages that want fresh eyes.
	ResumeSessions bool
	// SubtasksEnabled exposes the create_subtask MCP tool to this config's runs
	// (claude/qwen_code only). Off by default — decomposition is a deliberate
	// capability granted to a specific agent (typically the planning agent).
	SubtasksEnabled bool
	// CrossRepoSubtasksEnabled additionally lets create_subtask target another
	// repo (repo_id; ADR 0041). Requires SubtasksEnabled. Off by default.
	CrossRepoSubtasksEnabled bool
	// ReviewFanoutEnabled lets the pool split a large-diff review run into
	// focused passes (reviewfanout.go); the min fields are the thresholds
	// (0 = ignore that criterion).
	ReviewFanoutEnabled  bool
	ReviewFanoutMinLines int64
	ReviewFanoutMinFiles int64
	// MaxSubtasks caps how many children a single parent may have; enforced at
	// the create endpoint. Defaults to 10.
	MaxSubtasks int64
	// MaxCostUSD is an advisory per-task cost budget cap in USD, checked by
	// the dispatcher before each sweep-dispatch against the task's
	// cumulative recorded run cost so far (see Dispatcher.dispatch). 0
	// disables the cap (unlimited).
	//
	// Providers with mid-run priced usage (claude, qwen — see
	// providers/cost_watchdog.go) additionally enforce this as a mid-run kill
	// switch: they project cost from incremental token usage as the run
	// progresses and cancel the in-flight subprocess once the projection
	// crosses the budget, escalating to waiting_human instead of letting a
	// single runaway run blow arbitrarily far past the cap. Providers without
	// mid-run priced usage (codex, gemini, opencode) do not support this —
	// the guard only prevents the *next* dispatch for them, same as before.
	// See docs/agents.md's "Cost Budgets" section for the full picture,
	// including why the mid-run figure is an *estimate* (derived from the
	// pricing table), not the provider's own authoritative billed cost.
	MaxCostUSD float64
	// Effort is the optional reasoning effort level for providers that
	// support tuning it. Empty means unset (provider default). Valid values
	// are "", "low", "medium", "high", "xhigh", "max" — enforced at the API
	// layer (see handlers/agents.go). Currently honored by the claude
	// provider (--effort) and codex_cli (model_reasoning_effort config
	// override, with xhigh/max clamped down to high). Other providers
	// ignore it. See providers/effort.go.
	Effort string
	// PermissionMode is the optional Claude CLI permission mode for headless
	// task runs. Empty means unset: no --permission-mode flag is passed, so
	// the claude CLI falls back to its own default ("auto" — a cloud safety
	// classifier). Valid values are "", "default", "auto", "acceptEdits",
	// "bypassPermissions" — enforced at the API layer (see handlers/agents.go).
	// Claude-provider only; other providers ignore it (codex_cli and
	// qwen_code always run in their own always-bypass modes regardless).
	PermissionMode string
}

// Provider is the interface all agent backends must satisfy.
type Provider interface {
	Run(ctx context.Context, input RunInput, logCh chan<- LogEntry) (Result, error)
}

// HumanDecision is a human's answer to an earlier waiting_human escalation on this task.
type HumanDecision struct {
	Question  string // what the agent asked (may be empty for pre-migration rows)
	Reply     string
	RepliedAt string // UTC, e.g. "2006-01-02 15:04 UTC"
	Label     string // label the task was on when asked
	AgentName string // agent config that asked ("" if deleted)
}

// RepoLesson is a short curated lesson injected into the agent prompt.
type RepoLesson struct {
	ID   string
	Kind string
	Body string
}

// PRReviewInput is the pull request content for a review-only run. Title,
// Body and Author are untrusted third-party text; PriorFindings are ATE's own
// earlier review comments on this PR.
type PRReviewInput struct {
	Title         string
	Body          string
	Author        string
	URL           string
	BaseRef       string
	HeadSHA       string
	Diff          string
	PriorFindings []PriorFinding
}

// PriorFinding is a finding from an earlier posted review on the same PR.
type PriorFinding struct {
	ID   string `json:"id"`
	Path string `json:"path"`
	Line int    `json:"line"`
	Body string `json:"body"`
}

// PRReviewResult is the review submitted via the submit_pr_review MCP tool.
type PRReviewResult struct {
	Summary       string            `json:"summary"`
	Comments      []PRReviewComment `json:"comments"`
	ResolvedPrior []string          `json:"resolved_prior"`
}

// PRReviewComment is one inline finding (head-side line numbers).
type PRReviewComment struct {
	Path      string `json:"path"`
	Line      int    `json:"line"`
	StartLine int    `json:"start_line,omitempty"`
	Body      string `json:"body"`
}

// ReviewPassSpec describes one focused reviewer pass of a review fan-out.
type ReviewPassSpec struct {
	Name      string // correctness | security | tests | conventions
	Title     string
	Checklist string
	Diff      string // merge-base diff, possibly truncated
	DiffStat  string
}

// ReviewFinding is one finding reported by a review pass.
type ReviewFinding struct {
	Severity   string `json:"severity"`   // blocker|major|minor|nit
	Confidence string `json:"confidence"` // high|medium|low
	Path       string `json:"path,omitempty"`
	Line       int    `json:"line,omitempty"`
	Title      string `json:"title"`
	Body       string `json:"body"`
}

// ReviewFindingsResult is what a pass submits via submit_review_findings.
type ReviewFindingsResult struct {
	Summary  string          `json:"summary"`
	Findings []ReviewFinding `json:"findings"`
}

// SkillRef names one skill the agent should be told about.
type SkillRef struct {
	Name        string
	Description string
	// Path is the absolute path of the skill's SKILL.md in the worktree.
	Path string
}
