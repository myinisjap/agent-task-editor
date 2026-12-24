package agent

import "fmt"

// ErrTransient marks an error as a transient infrastructure problem (network
// blip, upstream 5xx, timeout) rather than a genuine task failure. The pool
// uses this to decide whether to auto-retry the run against the task's
// configured retry budget, rather than treating it as an outright failure
// that requires human attention.
type ErrTransient struct {
	Cause error
}

func (e *ErrTransient) Error() string {
	return fmt.Sprintf("transient error: %v", e.Cause)
}

func (e *ErrTransient) Unwrap() error {
	return e.Cause
}

// Transient implements the transientErr marker interface.
func (e *ErrTransient) Transient() bool { return true }

// transientErr is implemented by errors that represent a transient
// infrastructure problem (as opposed to a genuine, non-retryable task
// failure). Both ErrRateLimit and ErrTransient satisfy this so pool.go can
// classify either with a single errors.As check.
type transientErr interface {
	Transient() bool
}

// ErrMaxTurns marks a run as having exhausted its configured turn budget
// (AgentConfig.MaxTurns) without finishing. Providers that enforce the cap
// themselves (claude, qwen_code) return this instead of a bare error so
// pool.handleProviderError can detect it via errors.As and escalate to
// waiting_human — re-dispatching would hand the next run a fresh turn budget,
// silently voiding the cap.
//
// It deliberately does NOT implement Transient(): turn exhaustion must not
// consume the task's transient-retry budget, and must not be caught by the
// transientErr check in handleProviderError.
type ErrMaxTurns struct {
	MaxTurns int
}

func (e *ErrMaxTurns) Error() string {
	return fmt.Sprintf("exceeded max turns (%d)", e.MaxTurns)
}

// ErrCostBudgetExceeded marks a run as having been killed mid-flight because
// its projected cost (prior runs' recorded spend plus this run's incremental
// token usage, priced via the provider's pricing table) crossed the task's
// effective cost budget (see RunInput.CostBudgetUSD / dispatcher.
// effectiveBudget). Providers that watch usage mid-run (claude, qwen —
// see providers/cost_watchdog.go) cancel their own subprocess and return this
// instead of letting the run continue unbounded, so pool.handleProviderError
// can detect it via errors.As and escalate to waiting_human — re-dispatching
// would simply start spending against the same already-exhausted budget again.
//
// It deliberately does NOT implement Transient(): a budget stop is a policy
// decision, not a retryable infra blip, and must not consume (or be masked
// by) the task's transient-retry budget.
type ErrCostBudgetExceeded struct {
	SpentUSD  float64
	BudgetUSD float64
}

func (e *ErrCostBudgetExceeded) Error() string {
	return fmt.Sprintf("mid-run cost budget exceeded: $%.2f of $%.2f", e.SpentUSD, e.BudgetUSD)
}

// ErrPromptTooLarge marks a run whose prompt (or another argument) is too big
// to pass on the command line. Providers return it from checkArgvLimits so
// pool.handleProviderError can escalate to waiting_human with a clear reason
// that names the biggest part of the prompt. Re-running the same prompt would
// fail the same way, so it deliberately does NOT implement Transient(): it
// must not be retried or count against the transient-retry budget.
type ErrPromptTooLarge struct {
	CLI          string
	Bytes, Limit int
	BiggestPart  string
	BiggestBytes int
}

func (e *ErrPromptTooLarge) Error() string {
	msg := fmt.Sprintf("%s prompt is %d KiB, over the %d KiB command-line limit", e.CLI, e.Bytes/1024, e.Limit/1024)
	if e.BiggestPart != "" {
		msg += fmt.Sprintf("; the biggest part is %s (%d KiB). Shorten that part and re-run.", e.BiggestPart, e.BiggestBytes/1024)
	} else {
		msg += ". Shorten the task and re-run."
	}
	return msg
}
