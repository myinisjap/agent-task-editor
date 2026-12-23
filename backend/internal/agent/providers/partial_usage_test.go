package providers

import (
	"context"
	"math"
	"os"
	"testing"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

// ctxCheckResolver prices like fakePriceResolver but reports unknown when the
// pricing context was already cancelled, as a DB-backed resolver would fail.
type ctxCheckResolver struct{ fakePriceResolver }

func (c ctxCheckResolver) Price(ctx context.Context, m string) (float64, float64, bool) {
	if ctx.Err() != nil {
		return 0, 0, false
	}
	return c.fakePriceResolver.Price(ctx, m)
}

// runCancelled starts run, cancels the context once the helper has streamed
// its usage, and returns the result.
func runCancelled(t *testing.T, run func(ctx context.Context) agent.Result) agent.Result {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan agent.Result, 1)
	go func() { done <- run(ctx) }()
	time.Sleep(700 * time.Millisecond)
	cancel()
	select {
	case r := <-done:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancel")
		return agent.Result{}
	}
}

func claudeCancelled(t *testing.T, resolver PriceResolver, resume string, base float64) agent.Result {
	t.Helper()
	input := makeInput("partial_usage_hang")
	input.AgentConfig.Model = "some-model"
	input.ResumeSessionID = resume
	input.ResumeSessionCostUSD = base
	return runCancelled(t, func(ctx context.Context) agent.Result {
		logCh := make(chan agent.LogEntry, 256)
		go func() {
			for range logCh {
			}
		}()
		r, _ := (&ClaudeRunner{BinaryPath: os.Args[0], PriceResolver: resolver}).Run(ctx, input, logCh)
		return r
	})
}

func TestClaudeRunner_CancelledRecordsPricedPartialUsage(t *testing.T) {
	// 1M in + 1M out at $10/1M = $20, priced despite the cancelled ctx.
	res := claudeCancelled(t, ctxCheckResolver{fakePriceResolver{inPer1M: 10, outPer1M: 10, known: true}}, "", 0)
	if res.InputTokens != 1_000_000 || res.OutputTokens != 1_000_000 {
		t.Fatalf("tokens = %d/%d, want 1M/1M", res.InputTokens, res.OutputTokens)
	}
	if math.Abs(res.CostUSD-20) > 1e-9 || res.CostUnknown {
		t.Errorf("cost = %v unknown=%v, want 20 priced", res.CostUSD, res.CostUnknown)
	}
	if res.PricedModel != "some-model" {
		t.Errorf("PricedModel = %q", res.PricedModel)
	}
	if res.SessionCostUSD != 20 {
		t.Errorf("SessionCostUSD = %v, want 20 (new session: own estimate)", res.SessionCostUSD)
	}
}

func TestClaudeRunner_CancelledResumedAddsEstimateToBaseline(t *testing.T) {
	res := claudeCancelled(t, fakePriceResolver{inPer1M: 10, outPer1M: 10, known: true}, "partial-session", 5)
	if math.Abs(res.CostUSD-20) > 1e-9 {
		t.Errorf("cost = %v, want 20", res.CostUSD)
	}
	if res.SessionCostUSD != 25 {
		t.Errorf("SessionCostUSD = %v, want 25 (baseline 5 + own 20)", res.SessionCostUSD)
	}
}

func TestClaudeRunner_CancelledUnpricedKeepsBaseline(t *testing.T) {
	res := claudeCancelled(t, fakePriceResolver{known: false}, "partial-session", 5)
	if res.InputTokens != 1_000_000 || res.OutputTokens != 1_000_000 {
		t.Fatalf("tokens = %d/%d", res.InputTokens, res.OutputTokens)
	}
	if res.CostUSD != 0 || !res.CostUnknown {
		t.Errorf("cost = %v unknown=%v, want 0 unknown", res.CostUSD, res.CostUnknown)
	}
	if res.SessionCostUSD != 5 {
		t.Errorf("SessionCostUSD = %v, want 5 (baseline carried forward)", res.SessionCostUSD)
	}
}

func TestQwenRunner_CancelledRecordsPartialUsage(t *testing.T) {
	run := func(resolver PriceResolver) agent.Result {
		input := qwenHelperInput("partial_usage_hang")
		input.AgentConfig.Model = "some-model"
		return runCancelled(t, func(ctx context.Context) agent.Result {
			logCh := make(chan agent.LogEntry, 256)
			go func() {
				for range logCh {
				}
			}()
			r, _ := (&QwenRunner{BinaryPath: os.Args[0], PriceResolver: resolver}).Run(ctx, input, logCh)
			return r
		})
	}
	priced := run(ctxCheckResolver{fakePriceResolver{inPer1M: 10, outPer1M: 10, known: true}})
	if priced.InputTokens != 1_000_000 || math.Abs(priced.CostUSD-20) > 1e-9 || priced.CostUnknown {
		t.Errorf("priced: %+v", priced)
	}
	unpriced := run(fakePriceResolver{known: false})
	if unpriced.InputTokens != 1_000_000 || unpriced.CostUSD != 0 || !unpriced.CostUnknown {
		t.Errorf("unpriced: %+v", unpriced)
	}
}
