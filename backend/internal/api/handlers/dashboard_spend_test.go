package handlers_test

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/api/handlers"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

type spendRow struct {
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	CostUSD      float64 `json:"cost_usd"`
	RunCount     int64   `json:"run_count"`
	UnknownCount int64   `json:"unknown_count"`
}

func (a *spendRow) add(b spendRow) {
	a.InputTokens += b.InputTokens
	a.OutputTokens += b.OutputTokens
	a.CostUSD += b.CostUSD
	a.RunCount += b.RunCount
	a.UnknownCount += b.UnknownCount
}

func sumRows[T any](rows []T, f func(T) spendRow) spendRow {
	var s spendRow
	for _, r := range rows {
		s.add(f(r))
	}
	return s
}

func sameSpend(t *testing.T, what string, got, want spendRow) {
	t.Helper()
	if got.InputTokens != want.InputTokens || got.OutputTokens != want.OutputTokens ||
		math.Abs(got.CostUSD-want.CostUSD) > 1e-9 || got.RunCount != want.RunCount || got.UnknownCount != want.UnknownCount {
		t.Errorf("%s = %+v, want %+v", what, got, want)
	}
}

// TestDashboard_SpendAgreesEverywhere seeds every ending, a fallback run, a
// deleted agent, an unattributed run and an unpriced run, and checks that the
// total equals the sum of every breakdown and of what the spend caps and
// credits count.
func TestDashboard_SpendAgreesEverywhere(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	ctx := context.Background()

	wfs, _ := q.ListWorkflows(ctx)
	wfID := wfs[0].ID
	mkRepo := func(name string) string {
		id := uuid.NewString()
		if _, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: id, Name: name, Path: t.TempDir(), WorkflowID: &wfID}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	repoA, repoB := mkRepo("a"), mkRepo("b")
	mkTask := func(repo string) string {
		id := uuid.NewString()
		if _, err := q.CreateTask(ctx, gen.CreateTaskParams{ID: id, Title: "t-" + id[:4], WorkflowID: wfID, RepoID: repo, Label: "work"}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	taskA, taskB, taskC := mkTask(repoA), mkTask(repoA), mkTask(repoB)
	mkPC := func(name, provider string) string {
		pc, err := q.CreateProviderConfig(ctx, gen.CreateProviderConfigParams{ID: uuid.NewString(), Name: name, Provider: provider, Model: "m", Env: "{}"})
		if err != nil {
			t.Fatal(err)
		}
		return pc.ID
	}
	pcClaude, pcCodex := mkPC("c", "claude"), mkPC("x", "codex_cli")
	cfg, err := q.CreateAgentConfig(ctx, gen.CreateAgentConfigParams{
		ID: uuid.NewString(), Name: "worker", ProviderConfigID: pcClaude, Labels: `["work"]`,
		EnabledPlugins: "[]", EnabledMcpServers: "[]", CommandAllowlist: "[]", CommandDenylist: "[]",
	})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	today := now.Format("2006-01-02") + " 12:00:00"
	yesterday := now.AddDate(0, 0, -1).Format("2006-01-02") + " 12:00:00"
	type seed struct {
		task, status, created string
		cfgID, pcID, provider *string
		in, out               int64
		cost                  float64
		unknown               int64
	}
	p := func(s string) *string { return &s }
	cfgID := cfg.ID
	seeds := []seed{
		{taskA, "completed", today, &cfgID, &pcClaude, p("claude"), 100, 50, 1.5, 0},
		{taskA, "failed", today, &cfgID, &pcClaude, p("claude"), 10, 5, 0.25, 0},
		{taskB, "waiting_human", today, &cfgID, &pcClaude, p("claude"), 20, 10, 0.5, 0},
		{taskB, "cancelled", today, &cfgID, &pcClaude, p("claude"), 30, 15, 0.75, 0},
		{taskC, "interrupted", yesterday, &cfgID, &pcClaude, p("claude"), 40, 20, 1.0, 0},
		{taskC, "running", yesterday, &cfgID, &pcClaude, p("claude"), 5, 5, 0.1, 0},
		// fallback run: the agent's primary is claude, the run used codex
		{taskA, "completed", yesterday, &cfgID, &pcCodex, p("codex_cli"), 60, 30, 2.0, 0},
		// deleted agent
		{taskC, "completed", yesterday, nil, &pcClaude, p("claude"), 70, 35, 3.0, 0},
		// provider unknown (older run / provider config deleted)
		{taskB, "failed", today, &cfgID, nil, nil, 80, 40, 4.0, 0},
		{taskB, "completed", today, &cfgID, p("deleted-pc"), nil, 15, 5, 0.5, 0},
		// unpriced run: tokens, no cost
		{taskA, "cancelled", today, &cfgID, &pcClaude, p("claude"), 90, 45, 0, 1},
		// used nothing: excluded everywhere
		{taskA, "failed", today, &cfgID, &pcClaude, p("claude"), 0, 0, 0, 0},
	}
	for _, s := range seeds {
		if _, err := db.SQL().ExecContext(ctx,
			`INSERT INTO agent_runs (id, task_id, agent_config_id, status, input_tokens, output_tokens, cost_usd, cost_unknown, provider_config_id, provider, created_at, completed_at)
			 VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
			uuid.NewString(), s.task, s.cfgID, s.status, s.in, s.out, s.cost, s.unknown, s.pcID, s.provider, s.created, s.created); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	var want spendRow
	for _, s := range seeds {
		if s.in == 0 && s.out == 0 && s.cost == 0 && s.unknown == 0 {
			continue
		}
		want.add(spendRow{s.in, s.out, s.cost, 1, s.unknown})
	}

	h := handlers.NewDashboardHandler(q, 5, nil)
	w := httptest.NewRecorder()
	h.Get(w, httptest.NewRequest(http.MethodGet, "/dashboard", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("dashboard: %d %s", w.Code, w.Body.String())
	}
	var body struct {
		CostTotal      spendRow             `json:"cost_total"`
		CostByDay      []struct{ spendRow } `json:"cost_by_day"`
		CostByRepo     []struct{ spendRow } `json:"cost_by_repo"`
		CostByTask     []struct{ spendRow } `json:"cost_by_task"`
		CostByProvider []struct {
			spendRow
			Provider     string `json:"provider"`
			Unattributed bool   `json:"unattributed"`
		} `json:"cost_by_provider"`
		AgentConfigStats []struct {
			spendRow
			AgentConfigID string `json:"agent_config_id"`
			Deleted       bool   `json:"deleted"`
		} `json:"agent_config_stats"`
		Today struct {
			Day string `json:"day"`
			spendRow
		} `json:"today"`
		Boundary string `json:"cost_day_boundary"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	sameSpend(t, "cost_total", body.CostTotal, want)
	sameSpend(t, "by day", sumRows(body.CostByDay, func(r struct{ spendRow }) spendRow { return r.spendRow }), want)
	sameSpend(t, "by repo", sumRows(body.CostByRepo, func(r struct{ spendRow }) spendRow { return r.spendRow }), want)
	sameSpend(t, "by task", sumRows(body.CostByTask, func(r struct{ spendRow }) spendRow { return r.spendRow }), want)
	sameSpend(t, "by provider", sumRows(body.CostByProvider, func(r struct {
		spendRow
		Provider     string `json:"provider"`
		Unattributed bool   `json:"unattributed"`
	}) spendRow {
		return r.spendRow
	}), want)
	sameSpend(t, "agent stats", sumRows(body.AgentConfigStats, func(r struct {
		spendRow
		AgentConfigID string `json:"agent_config_id"`
		Deleted       bool   `json:"deleted"`
	}) spendRow {
		return r.spendRow
	}), want)
	if body.Boundary != "UTC" {
		t.Errorf("cost_day_boundary = %q", body.Boundary)
	}

	// The fallback run is credited to codex_cli; unknown-provider runs form
	// the unattributed row; the deleted agent has its own stats row.
	byProv := map[string]float64{}
	var sawUnattributed, sawDeleted bool
	for _, r := range body.CostByProvider {
		byProv[r.Provider] = r.CostUSD
		if r.Unattributed && r.Provider == "" {
			sawUnattributed = true
		}
	}
	if byProv["codex_cli"] != 2.0 || byProv[""] != 4.5 || !sawUnattributed {
		t.Errorf("provider split = %v unattributed=%v", byProv, sawUnattributed)
	}
	for _, r := range body.AgentConfigStats {
		if r.Deleted && r.AgentConfigID == "" {
			sawDeleted = true
		}
	}
	if !sawDeleted {
		t.Error("no deleted-agent row in agent_config_stats")
	}

	// Caps and credits count the same runs.
	ds, de, ms, me := storage.SpendPeriodBounds(now)
	day, _ := q.SumCostForDay(ctx, gen.SumCostForDayParams{RangeStart: ds, RangeEnd: de})
	month, _ := q.SumCostForMonth(ctx, gen.SumCostForMonthParams{RangeStart: ms, RangeEnd: me})
	if body.Today.Day != ds[:10] || math.Abs(body.Today.CostUSD-day.CostUsd) > 1e-9 || body.Today.UnknownCount != day.UnknownCount || body.Today.RunCount != day.RunCount {
		t.Errorf("today = %+v, SumCostForDay = %+v", body.Today, day)
	}
	yds := now.AddDate(0, 0, -1).Format("2006-01-02") + " 00:00:00"
	yde := now.Format("2006-01-02") + " 00:00:00"
	yday, _ := q.SumCostForDay(ctx, gen.SumCostForDayParams{RangeStart: yds, RangeEnd: yde})
	if math.Abs(day.CostUsd+yday.CostUsd-want.CostUSD) > 1e-9 || day.UnknownCount+yday.UnknownCount != want.UnknownCount {
		t.Errorf("day sums %v+%v != total %v", day.CostUsd, yday.CostUsd, want.CostUSD)
	}
	if now.Day() > 1 { // yesterday is in the same month
		if math.Abs(month.CostUsd-want.CostUSD) > 1e-9 {
			t.Errorf("SumCostForMonth = %v, want %v", month.CostUsd, want.CostUSD)
		}
	}
	var taskSum float64
	for _, id := range []string{taskA, taskB, taskC} {
		c, _ := q.SumTaskCost(ctx, id)
		taskSum += c
	}
	if math.Abs(taskSum-want.CostUSD) > 1e-9 {
		t.Errorf("sum of SumTaskCost = %v, want %v", taskSum, want.CostUSD)
	}
	credits, _ := q.SumRunCostByProviderConfigByDay(ctx, now.AddDate(0, 0, -2).Format("2006-01-02 15:04:05"))
	var creditSum, deletedPCCost float64
	for _, c := range credits {
		creditSum += c.CostUsd
	}
	// Only runs with a recorded provider config are credited: everything
	// except the one run with no provider config at all.
	deletedPCCost = 4.0
	if math.Abs(creditSum-(want.CostUSD-deletedPCCost)) > 1e-9 {
		t.Errorf("credit sum = %v, want %v", creditSum, want.CostUSD-deletedPCCost)
	}

	// The full cost-by-task endpoint agrees too.
	w = httptest.NewRecorder()
	h.CostByTask(w, httptest.NewRequest(http.MethodGet, "/dashboard/cost-by-task", nil))
	var full []spendRow
	if err := json.Unmarshal(w.Body.Bytes(), &full); err != nil {
		t.Fatal(err)
	}
	sameSpend(t, "cost-by-task endpoint", sumRows(full, func(r spendRow) spendRow { return r }), want)
}
