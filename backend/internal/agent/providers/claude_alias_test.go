package providers

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

// A run configured with the short alias "sonnet" (no price row) must still be
// stopped by the cost limit, priced by the model the CLI reports on init.
func TestClaudeRunner_CostWatchdog_AliasUsesReportedModel(t *testing.T) {
	runner := &ClaudeRunner{BinaryPath: os.Args[0]} // built-in prices
	input := makeInput("alias_init_hang")
	input.AgentConfig.Model = "sonnet"
	input.CostBudgetUSD = 1
	input.AgentConfig.TimeoutSecs = 20
	logCh := make(chan agent.LogEntry, 256)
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
	select {
	case res := <-ch:
		var ce *agent.ErrCostBudgetExceeded
		if !errors.As(res.err, &ce) {
			t.Fatalf("want ErrCostBudgetExceeded, got %v", res.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run was not stopped by the cost limit")
	}
}

// A cancelled run configured with an alias, and no budget, is priced by the
// reported model (not flagged unknown, not recorded as the alias).
func TestClaudeRunner_CancelledAliasPricedByReportedModel(t *testing.T) {
	input := makeInput("alias_init_hang")
	input.AgentConfig.Model = "sonnet"
	res := runCancelled(t, func(ctx context.Context) agent.Result {
		logCh := make(chan agent.LogEntry, 256)
		go func() {
			for range logCh {
			}
		}()
		r, _ := (&ClaudeRunner{BinaryPath: os.Args[0]}).Run(ctx, input, logCh)
		return r
	})
	if res.PricedModel != "claude-sonnet-4-6" || res.CostUnknown || res.CostUSD <= 0 {
		t.Errorf("PricedModel=%q unknown=%v cost=%v", res.PricedModel, res.CostUnknown, res.CostUSD)
	}
	if res.CacheReadTokens != 0 || res.CacheWriteTokens != 0 {
		t.Errorf("unexpected cache tokens %d/%d", res.CacheReadTokens, res.CacheWriteTokens)
	}
}

// When neither the configured nor the reported model has a price, one line in
// the run log says the limit can't be enforced.
func TestClaudeRunner_CostWatchdog_UnpricedLogsOnce(t *testing.T) {
	runner := &ClaudeRunner{BinaryPath: os.Args[0]}
	input := makeInput("unpriced_init")
	input.AgentConfig.Model = "sonnet"
	input.CostBudgetUSD = 5
	logCh := make(chan agent.LogEntry, 256)
	go func() {
		_, _ = runner.Run(context.Background(), input, logCh)
		close(logCh)
	}()
	n := 0
	for _, e := range drainLogs(logCh) {
		if e.Type == agent.LogSystem && strings.Contains(e.Content, "can't be enforced") {
			n++
			if !strings.Contains(e.Content, "claude-mystery-9") || !strings.Contains(e.Content, `"sonnet"`) {
				t.Errorf("line should name both models: %s", e.Content)
			}
		}
	}
	if n != 1 {
		t.Fatalf("want exactly one can't-be-enforced line, got %d", n)
	}
}

// Same as the claude test for qwen: an unpriced alias plus a priced reported
// model still enforces the limit.
func TestQwenRunner_CostWatchdog_AliasUsesReportedModel(t *testing.T) {
	runner := &QwenRunner{BinaryPath: os.Args[0]}
	input := qwenHelperInput("alias_init_hang")
	input.AgentConfig.Model = "sonnet"
	input.CostBudgetUSD = 1
	input.AgentConfig.TimeoutSecs = 20
	logCh := make(chan agent.LogEntry, 256)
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
	select {
	case res := <-ch:
		var ce *agent.ErrCostBudgetExceeded
		if !errors.As(res.err, &ce) {
			t.Fatalf("want ErrCostBudgetExceeded, got %v", res.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run was not stopped by the cost limit")
	}
}
