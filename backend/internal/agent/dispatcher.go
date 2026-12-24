package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/myinisjap/agent-task-editor/backend/internal/forge"
	"github.com/myinisjap/agent-task-editor/backend/internal/gitcmd"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/wsevent"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/agent/runtime"
	"github.com/myinisjap/agent-task-editor/backend/internal/metrics"
	"github.com/myinisjap/agent-task-editor/backend/internal/skills"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/workflow"
)

// Dispatcher sweeps the database on an interval, picks up tasks that are
// in agent-triggerable labels, and submits them to the Pool.
type Dispatcher struct {
	pool      *Pool
	db        *sql.DB
	q         *gen.Queries
	engine    *workflow.Engine
	interval  time.Duration
	uploadDir string
	// designRejectedDir holds rejected design output per task ("" = disabled).
	designRejectedDir string
	// skillsDir is the skills library root (see internal/skills).
	skillsDir string
	// RepriceUnknownRuns, when set, prices a task's cost-unknown runs whose
	// model has a price by now; checkCostBudget calls it before totalling spend
	// so adding a price unblocks the task. Wired in cmd/server (agent cannot
	// import providers).
	RepriceUnknownRuns func(ctx context.Context, taskID string) (int, error)
	// ProviderFactory builds a Provider for a given AgentConfig.
	ProviderFactory func(cfg AgentConfig) Provider
	// RateLimits is the shared rate-limit registry (optional — no-op when nil).
	RateLimits *RateLimitRegistry
	// ProviderPauses is the provider circuit breaker (optional — no-op when
	// nil). Sweep dispatch skips agent configs whose provider kind is paused.
	ProviderPauses *ProviderPauseRegistry
	// Subtasks coordinates child→parent merge-back (optional — nil disables the
	// subtask branching model). Used here to branch a child off its parent's
	// branch and to inject merge-conflict context into a parent's run.
	Subtasks *SubtaskCoordinator
	// RepoMap supplies the generated REPO MAP prompt section (optional - nil
	// disables it). See repomap.Service.PromptSection and docs/repo-map.md.
	RepoMap RepoMapSource
	// BoardBaseURL is cfg.NotifyBaseURL, used for the design link in the DESIGN
	// CONTEXT prompt section ("" = no link).
	BoardBaseURL string
	// Publisher broadcasts WS events (optional — no-op when nil). Used by the
	// cost-budget guard (see checkCostBudget) to publish task.needs_human
	// when a sweep-dispatch is skipped for budget-exhaustion, mirroring how
	// Pool.handleTransientFailure publishes the same event on escalation.
	Publisher Publisher
	// MaxDailyCostUSD/MaxMonthlyCostUSD mirror config.Config's global spend
	// ceiling settings (see checkGlobalCostBudget). 0 means unlimited for
	// that period; set once at startup from config, never mutated after.
	MaxDailyCostUSD   float64
	MaxMonthlyCostUSD float64
	// lastSweep records (as UnixNano) the time the dispatch loop last began
	// a sweep tick. Read via LastSweep by the /readyz readiness probe to
	// detect a wedged dispatch loop (e.g. a hung git op inside a sweep).
	// Stored atomically since Run's ticker goroutine writes it while an
	// HTTP handler goroutine reads it concurrently.
	lastSweep atomic.Int64
	// sweeps counts the number of sweep ticks that have fully completed.
	// Test-only support for deterministic synchronization (see SweepCount):
	// tests can wait for N additional sweeps instead of sleeping a fixed
	// wall-clock duration and hoping the dispatcher got enough ticks in.
	sweeps atomic.Int64
	// globalCostTripped records the current global-spend-ceiling state (see
	// checkGlobalCostBudget), read by GlobalCostStatus for the health
	// endpoints and written under globalCostMu each sweep. A separate mutex
	// (rather than atomics) because the struct carries multiple fields that
	// must be read/written together as one consistent snapshot.
	globalCostMu     sync.Mutex
	globalCostState  GlobalCostStatus
	globalCostAlerts bool // whether the one-shot trip alert has already fired for the current trip
	// wake requests an immediate sweep (buffered 1, see Wake).
	// creditState is the latest per-sweep monthly-credit snapshot (see
	// refreshPoolCredits); creditExhausted is the previous exhausted pool set,
	// used to publish provider.credits_changed only on transitions.
	creditMu        sync.Mutex
	creditState     map[string]*PoolCredit
	creditExhausted map[string]bool
	wake            chan struct{}
}

// NewDispatcher creates a Dispatcher with a 5-second sweep interval.
func NewDispatcher(db *sql.DB, pool *Pool, engine *workflow.Engine, factory func(AgentConfig) Provider) *Dispatcher {
	d := &Dispatcher{
		pool:            pool,
		db:              db,
		q:               gen.New(db),
		engine:          engine,
		interval:        5 * time.Second,
		wake:            make(chan struct{}, 1),
		ProviderFactory: factory,
	}
	if pool != nil {
		pool.OnSteer = d.steerFollowUp
		pool.OnDispatchable = d.Wake
	}
	return d
}

// SetDesignRejectedDir configures where rejected design output is retained.
func (d *Dispatcher) SetDesignRejectedDir(dir string) { d.designRejectedDir = dir }

// SetUploadDir configures the directory where task attachment images are stored.
func (d *Dispatcher) SetUploadDir(dir string) {
	d.uploadDir = dir
}

// SetSkillsDir configures the directory holding the skills library.
func (d *Dispatcher) SetSkillsDir(dir string) { d.skillsDir = dir }

// materializeSkills copies the union of the agent config's and repo's enabled
// skills into the worktree directory the provider scans, excluding them from
// git. Best-effort: failures are logged, never fail the run.
func (d *Dispatcher) materializeSkills(ctx context.Context, workDir, provider, agentID, repoID string, log *slog.Logger) {
	if d.skillsDir == "" || workDir == "" {
		return
	}
	if _, ok := skills.ProviderDir(provider); !ok {
		return
	}
	list, err := d.q.ListEnabledSkillsForRun(ctx, gen.ListEnabledSkillsForRunParams{AgentConfigID: agentID, RepoID: repoID})
	if err != nil {
		log.Warn("dispatcher: list skills", "err", err)
		return
	}
	names := make([]string, 0, len(list))
	for _, s := range list {
		names = append(names, s.Name)
	}
	if _, err := skills.Materialize(ctx, skills.Store{Dir: d.skillsDir}, workDir, provider, names, log); err != nil {
		log.Warn("dispatcher: materialize skills", "err", err)
	}
}

// Wake requests an immediate sweep instead of waiting for the next tick. It
// never blocks, coalesces repeated calls into one pending sweep, and is safe
// to call before Run starts or on a zero-value Dispatcher. Sweeps stay serial
// in the Run goroutine.
func (d *Dispatcher) Wake() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// Run sweeps on interval (and immediately on Wake) until ctx is cancelled.
func (d *Dispatcher) Run(ctx context.Context) {
	// Record an initial heartbeat before the loop starts so /readyz doesn't
	// report "never swept" during the up-to-interval window before the first
	// tick (e.g. right after the backend starts).
	d.lastSweep.Store(time.Now().UnixNano())

	ticker := time.NewTicker(d.interval)
	defer ticker.Stop()
	// Record the heartbeat at the start of the tick, before sweep runs, so a
	// sweep that hangs mid-execution makes the heartbeat go stale - that is the
	// "wedged loop" /readyz detects.
	tick := func() {
		d.lastSweep.Store(time.Now().UnixNano())
		d.sweep(ctx)
		d.sweeps.Add(1)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tick()
		case <-d.wake:
			tick()
		}
	}
}

// LastSweep returns the time the dispatch loop last began a sweep tick.
// Used by the /readyz readiness probe to detect a wedged dispatch loop.
// Returns the zero Time if Run has never been started.
func (d *Dispatcher) LastSweep() time.Time {
	ns := d.lastSweep.Load()
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

// SweepCount returns the number of sweep ticks that have fully completed.
// Test-only support for deterministic synchronization; see the sweeps field.
func (d *Dispatcher) SweepCount() int64 {
	return d.sweeps.Load()
}

func (d *Dispatcher) sweep(ctx context.Context) {
	// Refresh the global spend-ceiling status every sweep, even if there are
	// no pending tasks — /health and /healthz surface this live, so it must
	// stay current whether or not there's anything to dispatch right now.
	// If the cap is tripped, dispatch is halted globally for the rest of
	// this sweep: running work is left to finish, only *starting* new work
	// stops (see checkGlobalCostBudget's doc comment for the reasoning).
	if d.refreshGlobalCostStatus(ctx) {
		return
	}

	// A burst of memory-guard cancels pauses *starting* new work for a short
	// while. Like the cost ceiling, this gates only the sweep; human-reply
	// dispatch (DispatchReply) is never gated.
	if until, active := d.pool.MemoryPressurePause(); active {
		metrics.DispatchMemoryPauseActive.Set(1)
		slog.Debug("dispatcher: new dispatch paused after a burst of low-memory cancels", "component", "dispatcher", "paused_until", until)
		return
	}
	metrics.DispatchMemoryPauseActive.Set(0)

	tasks, err := d.q.ListAgentPickupTasks(ctx)
	if err != nil {
		slog.Error("dispatcher sweep failed", "component", "dispatcher", "err", err)
		return
	}
	slog.Debug("dispatcher sweep", "component", "dispatcher", "pending_tasks", len(tasks))
	metrics.DispatchEligibleTasks.Set(float64(len(tasks)))
	if len(tasks) == 0 {
		return
	}

	// Fetch active configs once per sweep, not once per task.
	configs, err := d.q.ListAgentConfigs(ctx)
	if err != nil {
		slog.Error("dispatcher: list active agent configs", "component", "dispatcher", "err", err)
		return
	}
	slog.Debug("dispatcher sweep: active configs", "component", "dispatcher", "config_count", len(configs))

	// Usage pools (provider accounts) per provider config, for rate-limit
	// checks. A load failure degrades to each config being its own pool.
	pools := usagePools{}
	credits := map[string]*PoolCredit{}
	if pcs, err := d.q.ListProviderConfigs(ctx); err != nil {
		slog.Warn("dispatcher: list provider configs for usage pools", "component", "dispatcher", "err", err)
	} else {
		pools = usagePoolsFrom(pcs)
		// Monthly credit limits per pool; a read error fails open (see refreshPoolCredits).
		credits = d.refreshPoolCredits(ctx, pcs)
	}

	// Per-repo in-flight run counts, refreshed once per sweep and decremented
	// in-process as this sweep dispatches tasks (see repoInUse below) so a
	// repo at its configured limit is skipped for the rest of this sweep too,
	// not just re-evaluated on the next tick.
	inUse, err := d.repoInUseCounts(ctx)
	if err != nil {
		slog.Error("dispatcher: count active runs by repo", "component", "dispatcher", "err", err)
		return
	}

	exps := d.loadRunningExperiments(ctx)
	for _, t := range tasks {
		// Claim only as many tasks as can start now: tasks are listed in
		// priority order, so with no free slot the sweep stops here without
		// creating any run row (the rest are re-evaluated next sweep).
		if !d.pool.HasCapacity() {
			slog.Debug("dispatcher: pool full, sweep stops", "component", "dispatcher")
			break
		}
		d.dispatch(ctx, t, configs, pools, credits, inUse, exps)
	}
}

// repoInUseCounts returns the current number of pending/running agent runs
// per repo (see CountActiveRunsByRepo), keyed by repo_id. Tasks locked on a
// waiting_human run are deliberately excluded: they hold no worker.
func (d *Dispatcher) repoInUseCounts(ctx context.Context) (map[string]int64, error) {
	rows, err := d.q.CountActiveRunsByRepo(ctx)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int64, len(rows))
	for _, r := range rows {
		counts[r.RepoID] = r.InUse
	}
	return counts, nil
}

// repoAtLimit reports whether repoID has no free slot under its effective
// concurrency limit: repos.max_concurrent_runs when set (non-nil), otherwise
// the pool's global MAX_WORKERS — this is the "unset limit preserves today's
// behavior exactly" fallback from the acceptance criteria. inUse is the
// sweep-scoped in-flight count map from repoInUseCounts, mutated by dispatch
// as tasks are dispatched so limits are enforced within a single sweep too.
func (d *Dispatcher) repoAtLimit(repo gen.Repo, inUse map[string]int64) bool {
	limit := d.pool.MaxWorkers()
	if repo.MaxConcurrentRuns != nil && *repo.MaxConcurrentRuns > 0 {
		limit = int(*repo.MaxConcurrentRuns)
	}
	return inUse[repo.ID] >= int64(limit)
}

func (d *Dispatcher) dispatch(ctx context.Context, t gen.Task, configs []gen.AgentConfig, pools usagePools, credits map[string]*PoolCredit, inUse map[string]int64, exps map[string]*gen.AgentExperiment) {
	log := slog.With("component", "dispatcher", "task_id", t.ID)

	if t.Paused != 0 { // defense-in-depth; ListAgentPickupTasks already filters paused tasks
		log.Debug("dispatcher: skipping paused task")
		return
	}

	repo, err := d.q.GetRepo(ctx, t.RepoID)
	if err != nil {
		log.Error("dispatcher: get repo", "err", err)
		return
	}
	// Mirrored by BlockReasonResolver.checkRepoNotReady. The clone finishing
	// wakes the dispatcher, so the task starts without waiting for a tick.
	if repo.CloneStatus != "ready" {
		log.Debug("dispatcher: skipping, repo is not ready", "repo_id", repo.ID, "clone_status", repo.CloneStatus)
		return
	}
	if d.repoAtLimit(repo, inUse) {
		log.Debug("dispatcher: skipping, repo at its concurrency limit", "repo_id", repo.ID)
		return
	}

	matches := matchConfigs(configs, t.Label)
	if len(matches) == 0 {
		log.Debug("dispatcher: no active config for label", "label", t.Label)
		return
	}

	// Walk matches in priority order (matches is already sorted by the SQL
	// query); the first config whose usage pool (provider account) isn't
	// rate-limit-blocked wins. This turns "primary account ran out of usage
	// credits" into automatic failover to a backup config sharing the same
	// label, and skips every config on that account, not just the one whose
	// run hit the limit.
	//
	// Within one agent config, its providers are tried in order (primary,
	// then fallback_provider_config_ids), so a tapped-out primary moves the
	// task to the next provider on the same agent before any lower-priority
	// agent config is considered.
	var matched *gen.AgentConfig
	var providerConfigID string
	var ladderRung *int
	var chosenArm experimentArm
	failedAttempts := -1 // computed lazily, once per task per sweep
candidates:
	for _, base := range matches {
		// Overlay the experiment candidate (if this task is in that arm) on a
		// copy; never mutate the shared configs slice.
		eff, arm := d.resolveExperiment(ctx, t, *base, exps[base.ID])
		cand := &eff
		pcIDs := agentProviderIDs(cand)
		ladder := ParseLadder(cand.EscalationLadder)
		rung := 0
		if len(ladder) > 0 {
			if failedAttempts < 0 {
				failedAttempts = d.failedAttempts(ctx, t)
			}
			rung = selectRung(failedAttempts, len(ladder))
			pcIDs = rungProviderIDs(cand, ladder, rung)
		}
		for _, pcID := range pcIDs {
			if d.RateLimits != nil {
				if blocked, until := d.RateLimits.IsBlocked(pools.ofProvider(pcID)); blocked {
					log.Info("dispatcher: skipping rate-limited provider, trying next", "agent_config_id", cand.ID, "provider_config_id", pcID, "usage_pool", pools.ofProvider(pcID), "unblocked_at", until)
					continue
				}
			}
			// A pool that used up its monthly credit allowance is skipped like a
			// rate-limited one so the fallback list takes over. The task is not
			// touched, so no retry is spent. (DispatchReply is deliberately not
			// gated: a human actively replying is never budget-blocked.)
			if c := credits[pools.ofProvider(pcID)]; c != nil && c.Exhausted {
				log.Info("dispatcher: skipping provider whose monthly credits are used up, trying next", "agent_config_id", cand.ID, "provider_config_id", pcID, "usage_pool", c.Pool, "spent_usd", c.SpentUSD, "limit_usd", c.LimitUSD, "resets_at", c.ResetsAt)
				continue
			}
			if d.providerPaused(pools.ofProvider(pcID)) {
				log.Info("dispatcher: skipping provider that is paused, trying next", "agent_config_id", cand.ID, "provider_config_id", pcID)
				continue
			}
			matched, providerConfigID, chosenArm = cand, pcID, arm
			if len(ladder) > 0 {
				r := rung
				ladderRung = &r
				if r > 0 {
					log.Info("dispatcher: escalating to ladder rung", "agent_config_id", cand.ID, "rung", r, "provider_config_id", pcID)
				}
			}
			break candidates
		}
	}
	if matched == nil {
		log.Info("dispatcher: all matching configs rate-limited, out of monthly credits or provider-paused, skipping dispatch", "label", t.Label)
		return
	}

	// Cost-budget guard: only gates the sweep path. DispatchReply (a human
	// actively replying/intervening) is intentionally never budget-gated.
	//
	// Fails closed (#336): escalateCostBudget returns (true, err) when the
	// phantom-run write fails, and a read failure while computing spend
	// returns (false, err). Either way an unverifiable budget must not let a
	// run start, so any error skips dispatch this sweep (retried next sweep).
	if blocked, err := d.checkCostBudget(ctx, t, *matched, chosenArm); err != nil {
		log.Error("dispatcher: cost budget check failed, skipping dispatch this sweep", "err", err, "blocked", blocked)
		return
	} else if blocked {
		return
	}

	// WIP backpressure: only gates the sweep path, same as the cost-budget
	// guard above. A hard-limited label that is already full simply isn't
	// dispatched into this sweep — the task stays on its current label and is
	// re-evaluated next sweep. This never blocks a run that is already in
	// flight from completing into a full column (that stays soft/visual).
	// A read failure stays fail-open (WIP is only backpressure, not a spend
	// cap), but a blocked result is honored regardless of err.
	blocked, err := d.checkWIPLimit(ctx, t)
	if err != nil {
		log.Error("dispatcher: wip limit check", "err", err)
	}
	if blocked {
		return
	}

	// Take a worker slot before any run row exists; startRun consumes or
	// releases it on every path.
	if !d.pool.Reserve() {
		log.Debug("dispatcher: pool full, not claiming task")
		return
	}
	if _, err := d.startRun(ctx, t, *matched, runOptions{providerConfigID: providerConfigID, ladderRung: ladderRung, experiment: chosenArm, reserved: true}); err != nil {
		if errors.Is(err, ErrDispatchConflict) {
			log.Debug("dispatcher: skipping, task changed since it was listed (lost dispatch claim)")
			return
		}
		var transientErr transientErr
		log.Error("dispatcher: start run", "err", err, "transient", errors.As(err, &transientErr))
		return
	}
	// Reflect this dispatch in the sweep-scoped in-use map immediately so a
	// repo hitting its limit mid-sweep is skipped for the remaining tasks in
	// this same sweep, not just re-evaluated on the next tick.
	inUse[repo.ID]++
}

// providerPaused reports whether the account (usage pool) is paused by the
// provider circuit breaker. The task is simply left queued (not escalated)
// and the next fallback is tried, which may live on another account.
func (d *Dispatcher) providerPaused(pool string) bool {
	return d.ProviderPauses.IsPaused(pool)
}

// PausedProviders returns the accounts currently paused by the circuit
// breaker (for GET /health/providers), labelled with their provider configs.
func (d *Dispatcher) PausedProviders(ctx context.Context) []PausedProvider {
	list := d.ProviderPauses.List()
	if len(list) == 0 {
		return list
	}
	pcs, err := d.q.ListProviderConfigs(ctx)
	if err != nil {
		return list
	}
	byPool := map[string][]gen.ProviderConfig{}
	for _, pc := range pcs {
		byPool[usagePoolOf(pc)] = append(byPool[usagePoolOf(pc)], pc)
	}
	for i := range list {
		p := &list[i]
		p.ProviderConfigIDs, p.ProviderConfigNames = []string{}, []string{}
		for _, pc := range byPool[p.Account] {
			p.ProviderConfigIDs = append(p.ProviderConfigIDs, pc.ID)
			p.ProviderConfigNames = append(p.ProviderConfigNames, pc.Name)
		}
		if p.SharedLogin {
			p.AccountLabel = "server login"
		} else if len(p.ProviderConfigNames) > 0 {
			p.AccountLabel = strings.Join(p.ProviderConfigNames, ", ")
		} else {
			p.AccountLabel = p.Account
		}
	}
	return list
}

// ResumeProvider manually clears every paused account of a provider kind and
// reports whether any was paused.
func (d *Dispatcher) ResumeProvider(provider string) bool {
	was := d.ProviderPauses.ResumeKind(provider) > 0
	if was {
		d.Wake()
	}
	return was
}

// ResumeAccount manually clears one account's pause.
func (d *Dispatcher) ResumeAccount(account string) bool {
	was := d.ProviderPauses.Resume(account)
	if was {
		d.Wake()
	}
	return was
}

// effectiveBudget resolves the effective cost budget for a task from its
// own max_cost_usd and its matched agent config's max_cost_usd. A value of
// 0 means "no cap from that source" (consistent with max_retries=0 meaning
// "disabled" elsewhere). When both are set, the lower (stricter) of the two
// wins; when only one is set, that one wins; when neither is set, the
// result is 0 (unlimited).
func effectiveBudget(taskBudget, configBudget float64) float64 {
	switch {
	case taskBudget <= 0:
		return configBudget
	case configBudget <= 0:
		return taskBudget
	case taskBudget < configBudget:
		return taskBudget
	default:
		return configBudget
	}
}

// defaultCostWarnRatio is the fallback early-warning threshold (see
// resolveCostWarnRatio) used if the cost_warning_settings row can't be read
// (e.g. a DB error) — matches the migration's seeded default.
const defaultCostWarnRatio = 0.8

// resolveCostWarnRatio reads the global cost-warning threshold (see
// 050_cost_warning / GetCostWarningSettings), falling back to
// defaultCostWarnRatio on any error so a transient DB hiccup never disables
// the watchdog's warning path entirely (it only ever affects when the
// early-warning event fires, not the hard budget kill switch/exhaustion
// gate, which are unaffected by this setting).
func (d *Dispatcher) resolveCostWarnRatio(ctx context.Context) float64 {
	row, err := d.q.GetCostWarningSettings(ctx)
	if err != nil {
		return defaultCostWarnRatio
	}
	if row.WarnRatio <= 0 || row.WarnRatio > 1 {
		return defaultCostWarnRatio
	}
	return row.WarnRatio
}

// checkCostBudget compares a task's cumulative recorded run cost (across
// every run regardless of status — see SumTaskCost) against its effective
// cost budget (the min of the task's and its matched agent config's
// max_cost_usd, whichever nonzero value is lower). If the budget is
// exhausted, it escalates the task to waiting_human WITHOUT starting a new
// provider run: waiting_human is a run-status, not a task label (the task
// itself stays on its current label — see Pool.handleTransientFailure for
// the analogous pattern), so this creates a "phantom" agent_runs row
// directly in that status, locks it as the task's active run so the
// dispatcher skips it on future sweeps, and publishes task.needs_human so
// the dashboard/task-detail UI picks it up live, exactly like a real
// waiting_human escalation. Returns true if dispatch should be skipped.
//
// Before the hard-exhaustion check, it also surfaces the early-warning
// threshold (see resolveCostWarnRatio) for tasks whose provider doesn't
// support the mid-run watchdog: if spend has already crossed warnRatio*budget
// but hasn't exhausted it, this publishes a one-shot task.cost_warning (gated
// on the task's cost_warned flag so it doesn't refire every sweep) and lets
// dispatch proceed normally.
//
// If the task is otherwise under budget but has at least one run flagged
// cost_unknown (see CountTaskCostUnknownRuns) -- i.e. tokens were consumed
// on a model with no resolvable price (see providers.PriceResolver) -- the
// accumulated spend can't be trusted as complete, since that run's real
// cost was recorded as $0 rather than estimated. Rather than silently
// letting the task run unbounded against a budget that no longer means
// anything, this escalates the same way an exhausted budget does, with a
// distinct message pointing at Configuration -> Pricing. This only fires
// while spent < budget: once the budget is independently exhausted on its
// own (possibly incomplete) recorded spend, the ordinary "budget exhausted"
// escalation below already covers it, so unknown-cost runs are never used
// to mask an otherwise-exhausted budget.
func (d *Dispatcher) checkCostBudget(ctx context.Context, t gen.Task, matched gen.AgentConfig, arm experimentArm) (bool, error) {
	budget := effectiveBudget(t.MaxCostUsd, matched.MaxCostUsd)
	if budget <= 0 {
		return false, nil
	}

	// Price runs that were flagged cost-unknown but whose model has a price
	// by now (an operator added one, or a release shipped one) before totalling.
	if d.RepriceUnknownRuns != nil {
		if n, rerr := d.RepriceUnknownRuns(ctx, t.ID); rerr != nil {
			slog.Warn("dispatcher: reprice cost-unknown runs", "task_id", t.ID, "err", rerr)
		} else if n > 0 {
			slog.Info("dispatcher: repriced cost-unknown runs", "task_id", t.ID, "runs", n)
		}
	}

	spent, err := d.q.SumTaskCost(ctx, t.ID)
	if err != nil {
		return false, fmt.Errorf("sum task cost: %w", err)
	}

	log := slog.With("component", "dispatcher", "task_id", t.ID)

	if spent < budget {
		unknownRuns, err := d.q.CountTaskCostUnknownRuns(ctx, t.ID)
		if err != nil {
			return false, fmt.Errorf("count task cost-unknown runs: %w", err)
		}
		if unknownRuns > 0 {
			withModel, noModel, models, derr := costUnknownDetail(ctx, d.q, t.ID, unknownRuns)
			if derr != nil {
				return false, fmt.Errorf("count task cost-unknown runs without model: %w", derr)
			}
			msg := costUnknownMessage(withModel, noModel, models)
			log.Warn("dispatcher: skipping dispatch, task has cost-unknown runs under an active budget", "spent", spent, "budget", budget, "unknown_runs", unknownRuns)
			return d.escalateCostBudget(ctx, t, matched, arm, ReasonCostUnknown, msg, "cost-unknown")
		}

		warnRatio := d.resolveCostWarnRatio(ctx)
		if t.CostWarned == 0 && warnRatio > 0 && spent >= warnRatio*budget {
			log.Warn("dispatcher: cost budget warning threshold crossed", "spent", spent, "budget", budget, "warn_ratio", warnRatio)
			if err := d.q.SetTaskCostWarned(ctx, t.ID); err != nil {
				log.Warn("dispatcher: set task cost_warned", "err", err)
			}
			if d.Publisher != nil {
				d.Publisher.Publish(wsevent.TypeTaskCostWarning, wsevent.TaskCostWarning{
					TaskID:    t.ID,
					SpentUSD:  spent,
					BudgetUSD: budget,
				})
			}
		}
		return false, nil
	}
	msg := fmt.Sprintf("budget exhausted: $%.2f of $%.2f", spent, budget)
	log.Warn("dispatcher: skipping dispatch, cost budget exhausted", "spent", spent, "budget", budget)
	return d.escalateCostBudget(ctx, t, matched, arm, ReasonCostBudget, msg, "budget-exhausted")
}

// escalateCostBudget creates a "phantom" agent_runs row directly in
// waiting_human status (no provider invocation happens), locks it as the
// task's active run, and publishes task.needs_human -- the shared mechanism
// behind both of checkCostBudget's escalation paths (budget exhausted, and
// budget unenforceable due to cost-unknown runs). reason labels the wrapped
// error messages for each step (e.g. "budget-exhausted", "cost-unknown").
// Returns true (skip dispatch) alongside any error, matching
// checkCostBudget's contract that a failure here should still prevent
// dispatch this sweep.
func (d *Dispatcher) escalateCostBudget(ctx context.Context, t gen.Task, matched gen.AgentConfig, arm experimentArm, code EscalationReason, msg, reason string) (bool, error) {
	runID := uuid.NewString()
	if _, err := d.q.CreateAgentRun(ctx, gen.CreateAgentRunParams{
		ID:            runID,
		TaskID:        t.ID,
		AgentConfigID: &matched.ID,
	}); err != nil {
		return true, fmt.Errorf("create %s run: %w", reason, err)
	}
	if arm.Arm != ArmCandidate {
		if err := d.q.SetAgentRunConfigVersion(ctx, gen.SetAgentRunConfigVersionParams{AgentConfigID: matched.ID, ID: runID}); err != nil {
			slog.Warn("tag cost-budget run with config version", "run", runID, "err", err)
		}
	}
	if arm.ExperimentID != "" {
		if err := d.q.SetAgentRunExperiment(ctx, gen.SetAgentRunExperimentParams{ExperimentID: &arm.ExperimentID, ExperimentArm: &arm.Arm, ID: runID}); err != nil {
			slog.Warn("tag cost-budget run with experiment", "run", runID, "err", err)
		}
	}
	// Lock the task on this run, same as a real waiting_human escalation —
	// stays locked until a human acts (raises the budget, or replies via
	// DispatchReply, which is not budget-gated). Deliberately set ONLY
	// active_agent_run_id, not current_agent_run_id: this phantom run has no
	// logs and no feedback, so it must never become the run WS replay shows
	// (ws/client.go keys off current_agent_run_id) or the run the next
	// dispatch reads rework feedback from (startRun's prior-feedback lookup
	// also keys off current_agent_run_id). Leaving current_agent_run_id
	// pointing at the last real run fixes both. See issue #344.
	if err := d.lifecycle().escalate(ctx, escalation{
		TaskID: t.ID, RunID: runID, Reason: code, Message: msg, Lock: lockPhantomOnly, FailFast: true,
	}); err != nil {
		return true, fmt.Errorf("escalate %s run: %w", reason, err)
	}

	return true, nil
}

// GlobalCostStatus is the current state of the global daily/monthly spend
// ceiling (see checkGlobalCostBudget), read by GET /health and GET /healthz
// so an operator sees a tripped cap immediately rather than only in logs —
// this is the one condition where the whole system has stopped dispatching
// new work while otherwise appearing healthy. Computed at read time from the
// last sweep's refreshGlobalCostStatus, not per-request, so polling /health
// doesn't add extra SumCostForDay/SumCostForMonth queries on top of the
// dispatcher's own once-per-sweep check.
type GlobalCostStatus struct {
	// DailyLimitUSD/MonthlyLimitUSD are the configured caps (0 = unlimited).
	DailyLimitUSD   float64 `json:"daily_limit_usd"`
	MonthlyLimitUSD float64 `json:"monthly_limit_usd"`
	// DailySpentUSD/MonthlySpentUSD are cumulative recorded cost (across ALL
	// runs regardless of status — see SumCostForDay/SumCostForMonth) for the
	// current UTC calendar day/month.
	DailySpentUSD   float64 `json:"daily_spent_usd"`
	MonthlySpentUSD float64 `json:"monthly_spent_usd"`
	// DailyUnknownCount/MonthlyUnknownCount count the runs in the same period
	// whose cost could not be priced; their cost is NOT in the spent figures.
	DailyUnknownCount   int64 `json:"daily_unknown_count"`
	MonthlyUnknownCount int64 `json:"monthly_unknown_count"`
	// Tripped is true once either configured (nonzero) limit has been
	// reached or exceeded. While true, the dispatcher does not start any new
	// runs (existing in-flight runs are left to finish).
	Tripped bool `json:"tripped"`
	// TrippedReason is "daily", "monthly", or "" (not tripped) — whichever
	// cap tripped first, checked daily-then-monthly in refreshGlobalCostStatus.
	TrippedReason string `json:"tripped_reason,omitempty"`
}

// GlobalCostStatus returns the dispatcher's last-computed global
// spend-ceiling snapshot (see refreshGlobalCostStatus, which runs once per
// sweep). Safe for concurrent use.
func (d *Dispatcher) GlobalCostStatus() GlobalCostStatus {
	d.globalCostMu.Lock()
	defer d.globalCostMu.Unlock()
	return d.globalCostState
}

// refreshGlobalCostStatus recomputes the global daily/monthly spend-ceiling
// status (see GlobalCostStatus) and returns whether dispatch should be
// halted globally this sweep. Calendar-aligned to UTC (both "day" and
// "month" boundaries), not a rolling window — deliberately: the operator's
// mental model is a monthly bill, CostByDay already buckets by calendar day
// so this reuses the same alignment, and rolling windows are harder to
// reason about ("why did it un-trip at 3:47am?"). A configured limit of 0
// means unlimited for that period and is never itself a trip condition.
//
// Unlike checkCostBudget (per-task, escalates every exhausted task
// individually to waiting_human), tripping the global cap does NOT touch
// any task: it only stops the sweep from starting new runs. Escalating every
// pickup-eligible task to waiting_human at global scale would create
// hundreds of phantom runs (see escalateCostBudget) and, per #344, clobber
// current_agent_run_id on each — instead this halts dispatch here, fires a
// one-shot alert publish on the transition into the tripped state (never
// re-fired every sweep while it stays tripped), and lets GET /tasks report
// the new cost_budget_global block reason (see blockreason.go) so tasks
// still explain why they're not moving.
func (d *Dispatcher) refreshGlobalCostStatus(ctx context.Context) bool {
	if d.MaxDailyCostUSD <= 0 && d.MaxMonthlyCostUSD <= 0 {
		// No global cap configured — skip the queries entirely and clear any
		// stale tripped state (e.g. the cap was just turned off).
		d.globalCostMu.Lock()
		d.globalCostState = GlobalCostStatus{}
		d.globalCostAlerts = false
		d.globalCostMu.Unlock()
		return false
	}

	now := time.Now().UTC()
	dayStart, dayEnd, monthStart, monthEnd := costPeriodBounds(now)

	var dailySpent, monthlySpent float64
	var dailyUnknown, monthlyUnknown int64
	if d.MaxDailyCostUSD > 0 {
		row, err := d.q.SumCostForDay(ctx, gen.SumCostForDayParams{RangeStart: dayStart, RangeEnd: dayEnd})
		dailySpent, dailyUnknown = row.CostUsd, row.UnknownCount
		if err != nil {
			slog.Error("dispatcher: sum cost for day", "component", "dispatcher", "err", err)
		}
	}
	if d.MaxMonthlyCostUSD > 0 {
		row, err := d.q.SumCostForMonth(ctx, gen.SumCostForMonthParams{RangeStart: monthStart, RangeEnd: monthEnd})
		monthlySpent, monthlyUnknown = row.CostUsd, row.UnknownCount
		if err != nil {
			slog.Error("dispatcher: sum cost for month", "component", "dispatcher", "err", err)
		}
	}

	status := GlobalCostStatus{
		DailyLimitUSD:   d.MaxDailyCostUSD,
		MonthlyLimitUSD: d.MaxMonthlyCostUSD,
		DailySpentUSD:   dailySpent,
		MonthlySpentUSD: monthlySpent,

		DailyUnknownCount:   dailyUnknown,
		MonthlyUnknownCount: monthlyUnknown,
	}
	switch {
	case d.MaxDailyCostUSD > 0 && dailySpent >= d.MaxDailyCostUSD:
		status.Tripped = true
		status.TrippedReason = "daily"
	case d.MaxMonthlyCostUSD > 0 && monthlySpent >= d.MaxMonthlyCostUSD:
		status.Tripped = true
		status.TrippedReason = "monthly"
	}

	d.globalCostMu.Lock()
	wasTripped := d.globalCostAlerts
	d.globalCostState = status
	if status.Tripped {
		d.globalCostAlerts = true
	} else {
		d.globalCostAlerts = false
	}
	d.globalCostMu.Unlock()

	if status.Tripped && !wasTripped {
		msg := fmt.Sprintf("global cost budget tripped (%s): $%.2f of $%.2f", status.TrippedReason, dailySpentOrMonthly(status), limitFor(status))
		slog.Warn("dispatcher: global cost budget tripped, halting all new dispatch", "component", "dispatcher", "reason", status.TrippedReason, "daily_spent", dailySpent, "daily_limit", d.MaxDailyCostUSD, "monthly_spent", monthlySpent, "monthly_limit", d.MaxMonthlyCostUSD)
		if d.Publisher != nil {
			d.Publisher.Publish(wsevent.TypeSystemCostBudgetTripped, wsevent.SystemCostBudgetTripped{
				Reason:          status.TrippedReason,
				Message:         msg,
				DailySpentUSD:   status.DailySpentUSD,
				DailyLimitUSD:   status.DailyLimitUSD,
				MonthlySpentUSD: status.MonthlySpentUSD,
				MonthlyLimitUSD: status.MonthlyLimitUSD,
			})
		}
	}

	return status.Tripped
}

// dailySpentOrMonthly and limitFor pick the spent/limit figure matching
// whichever cap tripped, for the one-shot alert log/publish message.
func dailySpentOrMonthly(s GlobalCostStatus) float64 {
	if s.TrippedReason == "monthly" {
		return s.MonthlySpentUSD
	}
	return s.DailySpentUSD
}

func limitFor(s GlobalCostStatus) float64 {
	if s.TrippedReason == "monthly" {
		return s.MonthlyLimitUSD
	}
	return s.DailyLimitUSD
}

// checkWIPLimit resolves the task's agent-triggerable "success" transition
// target and, if that target label opted into hard WIP enforcement
// (wip_limit_hard) and is already at or over its wip_limit, returns true so
// the dispatcher skips this sweep's dispatch — pure backpressure, no error,
// no run created. The task simply stays put and is re-evaluated next sweep.
//
// An ambiguous or missing success target (e.g. no unambiguous agent
// transition out of the current label) is treated as "unknown" and never
// blocks dispatch — we never guess our way into starving a task.
func (d *Dispatcher) checkWIPLimit(ctx context.Context, t gen.Task) (bool, error) {
	transitions, err := d.q.ListWorkflowTransitions(ctx, t.WorkflowID)
	if err != nil {
		return false, fmt.Errorf("list workflow transitions: %w", err)
	}
	target, ok := workflow.SuccessTarget(transitions, t.Label)
	if !ok || target == "" {
		return false, nil
	}

	labels, err := d.q.ListWorkflowLabels(ctx, t.WorkflowID)
	if err != nil {
		return false, fmt.Errorf("list workflow labels: %w", err)
	}
	var targetLabel *gen.WorkflowLabel
	for i := range labels {
		if labels[i].Name == target {
			targetLabel = &labels[i]
			break
		}
	}
	if targetLabel == nil || targetLabel.WipLimitHard == 0 || targetLabel.WipLimit == nil {
		return false, nil
	}
	limit := *targetLabel.WipLimit
	if limit <= 0 {
		return false, nil // treat non-positive limits as unlimited
	}

	if target == t.Label {
		return false, nil // not entering a new column: nothing to limit
	}
	inColumn, inFlight, err := wipOccupancy(ctx, d.q, transitions, t.WorkflowID, target, t.ID)
	if err != nil {
		return false, fmt.Errorf("count wip occupancy: %w", err)
	}
	count := inColumn + inFlight

	if count < limit {
		return false, nil
	}

	slog.With("component", "dispatcher", "task_id", t.ID).Info(
		"dispatcher: WIP limit reached, applying backpressure",
		"target_label", target, "count", count, "in_column", inColumn, "in_flight", inFlight, "limit", limit,
	)
	return true, nil
}

// Sentinel errors for DispatchReply, mapped to HTTP statuses by the handler.
var (
	// ErrRunNotWaiting means the task has no active run in waiting_human state.
	ErrRunNotWaiting = errors.New("task has no agent run waiting for human input")
	// ErrNoMatchingConfig means no enabled agent config could serve the reply run.
	ErrNoMatchingConfig = errors.New("no enabled agent config available for this task")
	// ErrPoolSaturated means the worker pool queue was full and the run was dropped.
	ErrPoolSaturated = errors.New("agent worker pool is full")
	// ErrProviderUnavailable means the agent config's provider is disabled or
	// unrecognized, so ProviderFactory returned nil and the run could not be
	// dispatched.
	ErrProviderUnavailable = errors.New("agent config's provider is disabled or unknown")
	// ErrRuntimePrepFailed means the repo's pinned toolchains (repos.
	// runtime_languages) failed to install/prepare (mise install or, for a
	// python pin, uv venv) before the provider could be invoked. See
	// prepareRuntime.
	ErrRuntimePrepFailed = errors.New("runtime toolchain prep failed")
	// ErrDispatchConflict means the task's dispatch lock or label changed
	// between the dispatcher reading the task and claiming it (a concurrent
	// reply/dispatch won, or a human moved the task), so no run was started.
	ErrDispatchConflict = errors.New("task changed concurrently; dispatch lock was not acquired")
)

// DispatchReply starts a new run for a task whose active run is waiting_human,
// carrying the human's textual answer to the agent's request_human question.
// The new run resumes the prior provider session where supported (claude,
// unless the config opts out via resume_sessions), so the reply lands as the
// next message of the same conversation; otherwise it starts cold with the
// reply injected into the prompt. The replied-to run keeps its waiting_human
// status (matching the approve/reject flows); the task's active-run lock moves
// to the new run. Returns the new run's ID.
func (d *Dispatcher) DispatchReply(ctx context.Context, taskID, message string) (string, error) {
	t, err := d.q.GetTask(ctx, taskID)
	if err != nil {
		return "", err // sql.ErrNoRows → 404 in the handler
	}
	if t.ActiveAgentRunID == nil {
		return "", ErrRunNotWaiting
	}
	run, err := d.q.GetAgentRun(ctx, *t.ActiveAgentRunID)
	if err != nil || run.Status != "waiting_human" {
		return "", ErrRunNotWaiting
	}

	matched, opts, err := d.followUpOptions(ctx, t, run)
	if err != nil {
		return "", err
	}
	// A human reply is a human acting: give the task a fresh failure budget.
	if err := d.q.ResetTaskFailureCount(ctx, taskID); err != nil {
		slog.Warn("dispatcher: reset failure count on reply", "component", "dispatcher", "task_id", taskID, "err", err)
	}
	opts.humanReply = &message
	newRunID, err := d.startRun(ctx, t, *matched, opts)
	if err != nil {
		return newRunID, err
	}
	// Record after startRun so the reply run's own prompt does not list the
	// current reply twice (it carries RESPONSE FROM HUMAN) and a failed
	// dispatch records nothing. Every later run sees it.
	question := run.Notes
	if run.Feedback != nil && *run.Feedback != "" {
		question = run.Feedback
	}
	reason := ""
	if run.EscalationReason != nil {
		reason = *run.EscalationReason
	}
	q := ""
	if question != nil {
		q = *question
	}
	if rerr := d.q.RecordHumanReply(ctx, gen.RecordHumanReplyParams{
		RunID: run.ID, TaskID: t.ID, Label: t.Label, EscalationReason: reason,
		Question: q, Reply: &message, ReplyRunID: &newRunID,
	}); rerr != nil {
		slog.Warn("dispatcher: record human reply", "component", "dispatcher", "task_id", taskID, "err", rerr)
	}
	return newRunID, nil
}

// runOptions carries the extras a non-sweep dispatch (currently only the
// human-reply flow) layers on top of a standard run.
type runOptions struct {
	humanReply *string
	// steerNote is a human note delivered to a live run (STEERING NOTE FROM HUMAN).
	steerNote *string
	// providerConfigID is the provider (from the agent config's list) the run
	// uses; empty means the agent config's primary.
	providerConfigID string
	// ladderRung is the escalation-ladder rung in effect (nil = agent config has
	// no ladder).
	ladderRung *int
	// experiment is the A/B experiment arm the run belongs to (zero = none).
	experiment experimentArm
	// reserved means the caller holds a pool slot from Pool.Reserve; startRun
	// consumes it by submitting, or releases it if it fails first.
	reserved bool
}

// startRun creates the run row,
// marks it as the task's active run, and submits the job to the pool. Shared
// by the sweep dispatch path and DispatchReply. It reads as a sequence of
// phases, each delegated to a helper below.
func (d *Dispatcher) startRun(ctx context.Context, t gen.Task, matched gen.AgentConfig, opts runOptions) (string, error) {
	submitted := false
	defer func() {
		if opts.reserved && !submitted {
			d.pool.Unreserve()
		}
	}()
	log := slog.With("component", "dispatcher", "task_id", t.ID)

	repo, err := d.q.GetRepo(ctx, t.RepoID)
	if err != nil {
		return "", fmt.Errorf("get repo: %w", err)
	}
	isDesign := d.isDesignWorkflow(ctx, t.WorkflowID)

	// Only a local stat happens here. A missing worktree is provisioned later,
	// from the pool worker (see worktreeSetup / Pool.setupWorktree), because
	// provisioning runs `git fetch --prune`, which can block on the network and
	// must never stall the single-threaded sweep or a DispatchReply request.
	var workDir string
	var haveWorktree bool
	if !isDesign {
		workDir, haveWorktree = existingWorktree(t)
	}

	runID := uuid.NewString()
	log = log.With("run_id", runID)

	pcID := opts.providerConfigID
	if pcID == "" {
		pcID = matched.ProviderConfigID
	}
	agentCfg, resumeSessionID, err := d.resolveAgentConfig(ctx, t, matched, pcID, opts.ladderRung)
	if err != nil {
		var badList *InvalidCommandListError
		if errors.As(err, &badList) {
			// Fail closed: a stored allow/denylist we can't read must not
			// silently become "no restrictions". Park the task on a phantom
			// run exactly like the missing-provider path below (lock held so
			// the sweep doesn't hot-loop) until a human fixes the list.
			if perr := d.persistRunRow(ctx, t, matched, pcID, runID, nil, opts.ladderRung, opts.experiment); perr != nil {
				return "", perr
			}
			log.Error("dispatcher: agent command list unreadable", "agent", badList.AgentName, "field", badList.Field, "err", badList.Err)
			if eerr := d.lifecycle().escalate(ctx, escalation{
				TaskID: t.ID, RunID: runID, Reason: ReasonConfigInvalid, Message: badList.Error(),
				Lock: lockRestoreCurrent, CurrentRunID: t.CurrentAgentRunID,
			}); eerr != nil {
				log.Warn("dispatcher: config-invalid escalation", "err", eerr)
			}
			return "", fmt.Errorf("%w: %s", ErrAgentConfigInvalid, badList.Error())
		}
		return "", err
	}
	resumeSessionCostUSD := d.sessionCostBaseline(ctx, t.ID, resumeSessionID)

	var feedback *string
	if t.CurrentAgentRunID != nil {
		prior, _ := d.q.GetAgentRun(ctx, *t.CurrentAgentRunID)
		feedback = prior.Feedback
	}

	if err := d.persistRunRow(ctx, t, matched, pcID, runID, feedback, opts.ladderRung, opts.experiment); err != nil {
		return "", err
	}

	// Resolving pins is pure JSON parsing (no I/O), so it's cheap enough to do
	// synchronously here — unlike the actual toolchain prep (mise install /
	// uv venv), which the pool now runs from the run's own goroutine (see
	// Pool.prepareRuntime) so a slow/cold install can never block the
	// single-threaded sweep loop or a DispatchReply request. A malformed
	// stored config is still caught here, before the job is ever submitted.
	var runtimeSpec *RuntimeSpec
	if !isDesign { // design checkouts are read-only: no toolchain prep
		runtimeSpec, err = d.resolveRuntimeSpec(repo, workDir)
		if err != nil {
			return "", d.escalateRuntimePrepFailure(ctx, t, runID, err, log)
		}
	}

	// Record the human's reply at the top of the new run's log so the
	// conversation reads coherently in the UI (and in WS replay).
	if opts.humanReply != nil && *opts.humanReply != "" {
		if err := d.q.CreateAgentLog(ctx, gen.CreateAgentLogParams{
			ID:         uuid.NewString(),
			AgentRunID: runID,
			Timestamp:  time.Now(),
			Type:       "system",
			Content:    "Human reply: " + *opts.humanReply,
			Seq:        NextLogSeq(),
		}); err != nil {
			log.Warn("dispatcher: record human reply log", "err", err)
		}
	}
	// Same for a steering note delivered to a live run, so the follow-up
	// run's timeline shows what redirected it.
	if opts.steerNote != nil && *opts.steerNote != "" {
		if err := d.q.CreateAgentLog(ctx, gen.CreateAgentLogParams{
			ID:         uuid.NewString(),
			AgentRunID: runID,
			Timestamp:  time.Now(),
			Type:       "system",
			Content:    "Steering note from human: " + *opts.steerNote,
			Seq:        NextLogSeq(),
		}); err != nil {
			log.Warn("dispatcher: record steering note log", "err", err)
		}
	}

	attachmentRels, attachmentAbsPaths := d.resolveAttachments(t, workDir, log)
	var prReview *PRReviewInput
	if forge.IsReviewSource(t.Source) {
		in, perr := loadPRReviewInput(ctx, d.q, t.ID)
		if perr != nil {
			log.Warn("dispatcher: load PR review input", "err", perr)
		} else {
			prReview = in
		}
	}
	var setup func(context.Context) (WorktreeResult, error)
	var setupDesign func(context.Context) (*DesignRun, error)
	var currentDesign *DesignIndex
	var designRefs []DesignReference
	var prevRejection string
	if isDesign {
		var revID string
		revID, currentDesign = d.loadDesignIndex(ctx, t.ID)
		prevRejection = d.loadDesignPrevRejection(ctx, t.ID, runID)
		designRefs = d.loadDesignReferences(ctx, t.ID)
		setupDesign = d.designSetup(t, repo, attachmentAbsPaths, agentCfg.Provider, matched.ID, revID, designRefs, d.relatedRepoIDs(ctx, t.ID), log)
	} else if prReview != nil {
		// Always (re)provision: a re-review must reset to the new PR head.
		setup = d.prWorktreeSetup(t, repo, prReview, agentCfg.Provider, matched.ID, log)
	} else if !haveWorktree {
		setup = d.worktreeSetup(t, repo, attachmentAbsPaths, agentCfg.Provider, matched.ID, log)
	} else {
		d.materializeSkills(ctx, workDir, agentCfg.Provider, matched.ID, repo.ID, log)
	}
	reviewComments := d.loadReviewComments(ctx, t.ID, log)
	sourceComments := d.loadSourceComments(ctx, t.ID, log)
	humanDecisions := d.loadHumanDecisions(ctx, t.ID, log)

	var agentNotes *string
	if t.AgentNotes != "" {
		agentNotes = &t.AgentNotes
	}

	transitions := d.buildTransitionHints(ctx, t.ID, t.WorkflowID, t.Label)
	provider := d.ProviderFactory(agentCfg)
	if provider == nil {
		// The provider is disabled (deprecated write-path rejection doesn't
		// apply retroactively to rows already in the DB, but the factory
		// still has no runner for it) or the provider string is otherwise
		// unrecognized. This is a permanent, config-level problem, not a
		// transient one, so it must NOT clear the task's active-run lock:
		// ListAgentPickupTasks only re-selects a task once active_agent_run_id
		// is NULL, and this failure happens before any real provider work runs
		// (unlike a normal "failed" terminal run, which is naturally
		// rate-limited by however long the real attempt took). Clearing the
		// lock here let the 15ms-interval sweep immediately re-dispatch the
		// same task, hot-looping runs every tick until a human intervened —
		// caught by TestE2E_NilProviderFailsRunCleanly flaking under -race as
		// multiple same-second-resolution created_at rows raced for "first".
		// Instead, escalate straight to waiting_human (same shape as
		// checkCostBudget's exhausted-budget escalation) so the task stays
		// locked on this run until a human fixes the config and replies.
		msg := ProviderUnavailableMessage(agentCfg.Provider)
		log.Error("dispatcher: no runner for provider", "provider", agentCfg.Provider)
		// persistRunRow (above) already set BOTH current_agent_run_id and
		// active_agent_run_id to this phantom run before the provider was
		// resolved. This run has no logs and no feedback, so — same reasoning
		// as escalateCostBudget — restore current_agent_run_id to the prior
		// real run (t.CurrentAgentRunID, captured before persistRunRow ran) so
		// WS replay and the next dispatch's feedback lookup don't hit this
		// phantom row. active_agent_run_id is deliberately left pointing at
		// runID: it still needs to hold the re-dispatch lock until a human
		// fixes the config. See issue #344.
		if err := d.lifecycle().escalate(ctx, escalation{
			TaskID: t.ID, RunID: runID, Reason: ReasonProviderMissing, Message: msg,
			Lock: lockRestoreCurrent, CurrentRunID: t.CurrentAgentRunID, // may be nil if this was the task's first run - that's correct
		}); err != nil {
			log.Warn("dispatcher: nil-provider escalation", "err", err)
		}
		if IsRemovedProvider(agentCfg.Provider) {
			return "", fmt.Errorf("%w: %s", ErrProviderUnavailable, msg)
		}
		return "", fmt.Errorf("%w: %q", ErrProviderUnavailable, agentCfg.Provider)
	}

	var fileScope []string
	if fo, ferr := d.q.GetTaskFanout(ctx, t.ID); ferr == nil {
		fileScope = splitFileScope(fo.FileScope)
	}

	// If this is a parent with subtasks that conflicted on merge-back, hand the
	// work agent the conflict context so it resolves the merges on this branch.
	var subtaskIntegration *string
	var subtaskConflicts *string
	if d.Subtasks != nil && !isDesign {
		subtaskIntegration = d.Subtasks.BuildIntegrationContext(ctx, t.ID, repo.VerifyCommand)
		if subtaskIntegration == nil {
			subtaskConflicts = d.Subtasks.BuildConflictContext(ctx, t.ID)
		}
	}

	// Cost-budget plumbing for the provider's mid-run kill switch (see
	// providers/cost_watchdog.go). checkCostBudget already vetoed dispatch
	// entirely if the budget was already exhausted, so this run always starts
	// with spent < budget (or budget == 0, meaning no cap — costBudgetUSD
	// stays 0 either way, since effectiveBudget already returns 0 for that
	// case). Best-effort: a SumTaskCost error here degrades to "no budget
	// info for the watchdog" rather than blocking the run entirely, since the
	// hard pre-dispatch gate above is the authoritative enforcement point.
	costBudgetUSD := effectiveBudget(t.MaxCostUsd, matched.MaxCostUsd)
	var costSpentUSD float64
	if costBudgetUSD > 0 {
		if spent, serr := d.q.SumTaskCost(ctx, t.ID); serr == nil {
			costSpentUSD = spent
		} else {
			log.Warn("dispatcher: sum task cost for watchdog", "err", serr)
		}
	}

	foreignChild := d.isForeignChild(ctx, t)
	job := Job{
		RunID:         runID,
		Priority:      t.Priority,
		Human:         opts.humanReply != nil || opts.steerNote != nil,
		Provider:      provider,
		SetupWorktree: setup,
		SetupDesign:   setupDesign,
		SelectLessons: d.lessonSelector(t, log),
		SelectSkills:  d.skillSelector(agentCfg.Provider, matched.ID, repo.ID, log),
		Input: RunInput{
			RunID:                runID,
			Task:                 Task{ID: t.ID, Title: t.Title, Description: t.Description, Type: t.Type, Label: t.Label, WorkflowID: t.WorkflowID, AgentNotes: t.AgentNotes, Branch: t.Branch, ParentID: derefStr(t.ParentTaskID), ForeignChild: foreignChild, FileScope: fileScope, RepoPath: repo.Path, Attachments: attachmentRels, Source: t.Source, RelatedRepoIDs: d.relatedRepoIDs(ctx, t.ID)},
			AgentConfig:          agentCfg,
			RepoPath:             workDir,
			RepoRemoteURL:        derefStr(repo.RemoteUrl),
			Transitions:          transitions,
			Feedback:             feedback,
			PriorPlan:            agentNotes,
			OpenReviewComments:   reviewComments,
			SourceComments:       sourceComments,
			HumanDecisions:       humanDecisions,
			AttachmentAbsPaths:   attachmentAbsPaths,
			ResumeSessionID:      resumeSessionID,
			ResumeSessionCostUSD: resumeSessionCostUSD,
			HumanReply:           opts.humanReply,
			SteeringNote:         opts.steerNote,
			SubtaskConflicts:     subtaskConflicts,
			SubtaskIntegration:   subtaskIntegration,
			CostBudgetUSD:        costBudgetUSD,
			CostSpentUSD:         costSpentUSD,
			CostWarnRatio:        d.resolveCostWarnRatio(ctx),
			Runtime:              runtimeSpec,
			RepoMap:              d.repoMapSection(ctx, t, matched.ID),
			ChangeSet:            d.changeSetSection(ctx, t, matched.ID),
			DesignContext:        d.designContextSection(ctx, t),
			CrossRepoSubtasks:    d.crossRepoSubtasksSection(ctx, t, agentCfg, matched.ID),
			PRReview:             prReview,
			CurrentDesign:        currentDesign,
			DesignReferences:     designRefs,
			DesignPrevRejection:  prevRejection,
		},
	}
	var enqueued bool
	if opts.reserved {
		enqueued = d.pool.SubmitReserved(job)
	} else {
		enqueued = d.pool.Submit(job)
	}
	submitted = true
	if !enqueued {
		// Refused because the server is shutting down: not a failure.
		dropStatus := "failed"
		if d.pool.Draining() {
			dropStatus = "interrupted"
		}
		_, _ = d.q.SetAgentRunCompleted(ctx, gen.SetAgentRunCompletedParams{
			Status: dropStatus,
			ID:     runID,
		})
		// Owner-scoped: this run just claimed the lock (SetTaskActiveRun above),
		// so it should still own it here, but scope the clear defensively and
		// consistently with every other run-owned release (see issue #244).
		if n, cerr := d.q.ClearActiveAgentRunIfOwner(ctx, gen.ClearActiveAgentRunIfOwnerParams{ID: t.ID, ActiveAgentRunID: &runID}); cerr != nil {
			log.Warn("dispatcher: release lock after pool-saturated enqueue failure", "err", cerr)
		} else if n == 0 {
			log.Warn("dispatcher: skipped clearing dispatch lock owned by another run", "run_id", runID)
		}
		return "", ErrPoolSaturated
	}

	metrics.DispatchedRunsTotal.Inc()
	log.Info("dispatcher: agent dispatched", "label", t.Label, "agent", matched.Name, "provider", agentCfg.Provider, "agent_id", matched.ID, "agent_enabled", matched.Enabled, "resume_session", resumeSessionID != "", "human_reply", opts.humanReply != nil)
	return runID, nil
}

// resolveRuntimeSpec parses and validates the repo's pinned toolchains
// (repos.runtime_languages) into a RuntimeSpec, ahead of the job being
// submitted to the pool. A repo with no runtime configured (the column
// empty) returns (nil, nil) — this is the §4.1 byte-identical guarantee: no
// I/O happens in that case, so every downstream caller (providers.
// applyRuntime) sees the same nil RuntimeSpec it always has and spawns
// exactly as before this feature existed.
//
// This is deliberately pure (JSON parse + regex validation only, via
// runtime.ParsePins) — it does NOT install anything. The actual toolchain
// prep (`mise install`, and for a python pin `uv venv`) is comparatively
// slow (a cold install can take minutes) and runs later, from the pool's
// per-run goroutine (see Pool.prepareRuntime), so it can never block the
// dispatcher's single-threaded sweep loop or a DispatchReply request running
// under an HTTP request context. Any failure here (e.g. corrupt stored
// config — persisted config should already be valid since the API validates
// on write, but this defends against a bad direct DB edit) is returned as-is;
// the caller (startRun) escalates to waiting_human the same way a later prep
// failure does (see escalateRuntimePrepFailure).
func (d *Dispatcher) resolveRuntimeSpec(repo gen.Repo, worktreeDir string) (*RuntimeSpec, error) {
	return RuntimeSpecForRepo(repo, worktreeDir)
}

// RuntimeSpecForRepo is the dispatcher-independent form of resolveRuntimeSpec.
func RuntimeSpecForRepo(repo gen.Repo, worktreeDir string) (*RuntimeSpec, error) {
	pins, err := runtime.ParsePins(repo.RuntimeLanguages)
	if err != nil {
		return nil, fmt.Errorf("parse repo runtime_languages: %w", err)
	}
	if len(pins) == 0 {
		return nil, nil
	}
	return &RuntimeSpec{Pins: pins, WorktreeDir: worktreeDir}, nil
}

// escalateRuntimePrepFailure marks the given run waiting_human after
// prepareRuntime failed, with prepErr's message recorded as the run's notes
// (mise's own combined-output tail, capped by runtime.Prep, is embedded in
// prepErr so a human sees the real toolchain failure, not just "prep
// failed"). Mirrors startRun's nil-provider escalation immediately below:
// persistRunRow already pointed both current_agent_run_id and
// active_agent_run_id at this phantom run, so current_agent_run_id is
// restored to the task's prior real run (this run has no logs/feedback of
// its own) while active_agent_run_id is deliberately left locked on runID
// until a human intervenes — re-dispatch must never fall back to a plain,
// unprepared spawn. Returns ErrRuntimePrepFailed (wrapping prepErr) for
// startRun to propagate.
func (d *Dispatcher) escalateRuntimePrepFailure(ctx context.Context, t gen.Task, runID string, prepErr error, log *slog.Logger) error {
	msg := fmt.Sprintf("agent runtime prep failed: %v", prepErr)
	log.Error("dispatcher: runtime prep failed", "err", prepErr)
	if err := d.lifecycle().escalate(ctx, escalation{
		TaskID: t.ID, RunID: runID, Reason: ReasonRuntimePrep, Message: msg,
		Lock: lockRestoreCurrent, CurrentRunID: t.CurrentAgentRunID, // may be nil if this was the task's first run - that's correct
	}); err != nil {
		log.Warn("dispatcher: runtime-prep escalation", "err", err)
	}
	return fmt.Errorf("%w: %v", ErrRuntimePrepFailed, prepErr)
}

// existingWorktree returns the task's recorded worktree directory when it is
// still present on disk. It only stats the filesystem (no git, no network), so
// it is safe to call from the sweep.
//
// t.WorktreePath can be stale -- pointing at a directory that no longer exists
// -- for a task that was archived (worktree reclaimed; see
// api/handlers.reclaimWorktreeOnArchive) and later unarchived, or one whose
// worktree the periodic sweeper reclaimed out from under it (see
// internal/worktreesweep, which never touches the DB row). A missing directory
// is treated the same as an empty WorktreePath: the worker reprovisions it
// rather than handing the agent a nonexistent cwd.
func existingWorktree(t gen.Task) (string, bool) {
	workDir := t.WorktreePath
	if workDir == "" {
		return "", false
	}
	if fi, statErr := os.Stat(workDir); statErr == nil && fi.IsDir() {
		return workDir, true
	}
	slog.Warn("dispatcher: task's recorded worktree is missing; reprovisioning", "task_id", t.ID, "worktree_path", workDir)
	return "", false
}

// worktreeSetup returns the closure the pool worker runs (see
// Pool.setupWorktree) to provision the task's git worktree. Each task works in
// its own worktree on its own branch so concurrent agents on the same repo
// don't conflict. A subtask's branch is cut from its parent's branch (not the
// repo base) so its work merges back cleanly.
//
// The closure runs `git fetch --prune` and `git worktree add -b`, both of
// which mutate the repo's shared ref store, so it serializes against sibling
// worktrees' commits/merges/branch-deletes/worktree-adds -- and the worktree
// sweeper -- via the per-repo lock (see worktree.go's repoGitLocks doc comment
// / issue #344). The lock is a plain, non-reentrant mutex, never taken inside
// provisionWorktree itself, since subtasks.go already holds it around calls to
// provisionWorktree/RemoveWorktree. The task row is updated while the lock is
// still held so the sweeper never sees a directory without its recorded owner.
func (d *Dispatcher) worktreeSetup(t gen.Task, repo gen.Repo, attachmentAbsPaths []string, provider, agentID string, log *slog.Logger) func(context.Context) (WorktreeResult, error) {
	return func(ctx context.Context) (WorktreeResult, error) {
		// parentBranchBase does a DB read; resolve it before taking the repo git
		// lock so a slow DB doesn't hold the lock.
		base := d.parentBranchBase(ctx, t)
		seed := d.prepareDesignSeed(ctx, t, repo, log)

		var wtPath, branch, baseRef string
		var perr error
		lock := RepoGitLock(repo.Path)
		lock.Lock()
		defer lock.Unlock()
		if base != "" {
			wtPath, branch, baseRef, perr = provisionWorktreeFrom(ctx, repo.Path, t.ID, t.Title, base)
		} else {
			wtPath, branch, baseRef, perr = provisionWorktree(ctx, repo.Path, t.ID, t.Title)
		}
		if perr != nil {
			return WorktreeResult{}, fmt.Errorf("provision worktree: %w", perr)
		}
		if err := d.q.SetTaskWorktree(ctx, gen.SetTaskWorktreeParams{
			Branch:       branch,
			WorktreePath: wtPath,
			BaseRef:      baseRef,
			ID:           t.ID,
		}); err != nil {
			return WorktreeResult{}, fmt.Errorf("persist worktree: %w", err)
		}
		d.applyDesignSeed(ctx, seed, repo, wtPath, log)
		if len(attachmentAbsPaths) > 0 {
			if err := copyAttachmentsToWorktree(ctx, wtPath, attachmentAbsPaths); err != nil {
				log.Warn("dispatcher: copy attachments to worktree", "err", err)
			}
		}
		d.materializeSkills(ctx, wtPath, provider, agentID, repo.ID, log)
		return WorktreeResult{Path: wtPath, Branch: branch}, nil
	}
}

// providerSupportsResume reports whether the given provider's session-resume
// path is verified end-to-end: it records a session id, and the runner's
// resume invocation is correct. claude, qwen_code, codex_cli, opencode, and antigravity (`--conversation`; UNVERIFIED id source) all
// qualify (see issue #281).
func providerSupportsResume(provider string) bool {
	switch provider {
	case "claude", "qwen_code", "codex_cli", "opencode", "antigravity":
		return true
	default:
		return false
	}
}

// resolveAgentConfig builds the effective agent config for the run and resolves
// the provider session to resume, if any. Resume is honored for claude,
// qwen_code, codex_cli, opencode, and antigravity (and only when the config hasn't opted
// out); the runner falls back to a cold start if the session no longer exists.
func (d *Dispatcher) resolveAgentConfig(ctx context.Context, t gen.Task, matched gen.AgentConfig, providerConfigID string, ladderRung *int) (AgentConfig, string, error) {
	pc, err := d.q.GetProviderConfig(ctx, providerConfigID)
	if err != nil {
		return AgentConfig{}, "", fmt.Errorf("get provider config: %w", err)
	}
	agentCfg, err := toAgentConfig(matched, pc)
	if err != nil {
		return AgentConfig{}, "", err
	}
	if ladderRung != nil {
		agentCfg.Effort = rungEffort(matched, ParseLadder(matched.EscalationLadder), *ladderRung)
	}

	var resumeSessionID string
	if agentCfg.ResumeSessions && providerSupportsResume(agentCfg.Provider) {
		if sid, serr := d.q.GetLatestTaskSession(ctx, gen.GetLatestTaskSessionParams{
			TaskID:           t.ID,
			AgentConfigID:    &matched.ID,
			ProviderConfigID: &providerConfigID,
		}); serr == nil && sid != "" {
			resumeSessionID = sid
		}
	}
	return agentCfg, resumeSessionID, nil
}

// sessionCostBaseline returns the cumulative session cost recorded by the
// latest earlier run of sessionID on this task, or 0 when there is no session
// to resume or none was recorded. Best-effort: a lookup error degrades to 0,
// which records the provider's full session total as before.
func (d *Dispatcher) sessionCostBaseline(ctx context.Context, taskID, sessionID string) float64 {
	if sessionID == "" {
		return 0
	}
	v, err := d.q.GetSessionCostBaseline(ctx, gen.GetSessionCostBaselineParams{TaskID: taskID, SessionID: sessionID})
	if err != nil || v == nil {
		return 0
	}
	return *v
}

// persistRunRow creates the run row and claims the task's dispatch lock in a
// single transaction. These two writes must be atomic: if the run were created
// but the task never pointed at it (a crash or error between the statements), an
// orphaned 'pending' run would linger with nothing gating re-dispatch.
//
// The claim is a compare-and-swap against the task state the caller read (t):
// the task must still be on t.Label and its lock must still be exactly what t
// saw (free for a sweep dispatch, held by the waiting run for a human reply).
// If another dispatch/reply took the lock, or a human moved the task, in the
// meantime, zero rows are affected, the transaction (including the just-created
// run row) is rolled back, and ErrDispatchConflict is returned so the caller
// does not start the run.
func (d *Dispatcher) persistRunRow(ctx context.Context, t gen.Task, matched gen.AgentConfig, providerConfigID, runID string, feedback *string, ladderRung *int, arm experimentArm) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	tq := d.q.WithTx(tx)
	if _, err := tq.CreateAgentRun(ctx, gen.CreateAgentRunParams{
		ID:            runID,
		TaskID:        t.ID,
		AgentConfigID: &matched.ID,
		Feedback:      feedback,
	}); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("create agent run: %w", err)
	}
	if err := tq.SetAgentRunProviderConfig(ctx, gen.SetAgentRunProviderConfigParams{
		ProviderConfigID: &providerConfigID,
		ID:               runID,
	}); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("set agent run provider config: %w", err)
	}
	// Tag with the config's latest version at dispatch time (a concurrent edit
	// racing this is negligible). Stays NULL when the config has no versions.
	// Candidate-arm runs stay NULL until the experiment is promoted (which
	// backfills the new version).
	if arm.Arm != ArmCandidate {
		if err := tq.SetAgentRunConfigVersion(ctx, gen.SetAgentRunConfigVersionParams{
			AgentConfigID: matched.ID,
			ID:            runID,
		}); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("set agent run config version: %w", err)
		}
	}
	if arm.ExperimentID != "" {
		if err := tq.SetAgentRunExperiment(ctx, gen.SetAgentRunExperimentParams{ExperimentID: &arm.ExperimentID, ExperimentArm: &arm.Arm, ID: runID}); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("set agent run experiment: %w", err)
		}
	}
	if ladderRung != nil {
		r := int64(*ladderRung)
		if err := tq.SetAgentRunLadderRung(ctx, gen.SetAgentRunLadderRungParams{LadderRung: &r, ID: runID}); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("set agent run ladder rung: %w", err)
		}
	}
	// Claim the task's active run so the next sweep skips it.
	var claimed int64
	if t.ActiveAgentRunID == nil {
		claimed, err = tq.ClaimTaskActiveRunIfFree(ctx, gen.ClaimTaskActiveRunIfFreeParams{
			CurrentAgentRunID: &runID,
			ActiveAgentRunID:  &runID,
			ID:                t.ID,
			Label:             t.Label,
		})
	} else {
		claimed, err = tq.ClaimTaskActiveRunIfHeldBy(ctx, gen.ClaimTaskActiveRunIfHeldByParams{
			CurrentAgentRunID:  &runID,
			ActiveAgentRunID:   &runID,
			ID:                 t.ID,
			Label:              t.Label,
			ActiveAgentRunID_2: t.ActiveAgentRunID,
		})
	}
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("set task active run: %w", err)
	}
	if claimed == 0 {
		_ = tx.Rollback()
		return ErrDispatchConflict
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit run creation: %w", err)
	}
	return nil
}

// resolveAttachments parses the task's attachment list, builds absolute paths
// under the upload dir, and copies the images into the worktree so the agent can
// read them via file tools. Returns the relative paths (for the run input) and
// the absolute paths.
func (d *Dispatcher) resolveAttachments(t gen.Task, workDir string, log *slog.Logger) ([]string, []string) {
	var attachmentRels []string
	if t.Attachments != "" && t.Attachments != "[]" {
		_ = json.Unmarshal([]byte(t.Attachments), &attachmentRels)
	}

	var attachmentAbsPaths []string
	for _, rel := range attachmentRels {
		if d.uploadDir != "" {
			attachmentAbsPaths = append(attachmentAbsPaths, filepath.Join(d.uploadDir, rel))
		}
	}

	if len(attachmentAbsPaths) > 0 && workDir != "" {
		if err := copyAttachmentsToWorktree(context.Background(), workDir, attachmentAbsPaths); err != nil {
			log.Warn("dispatcher: copy attachments to worktree", "err", err)
		}
	}
	return attachmentRels, attachmentAbsPaths
}

// loadReviewComments loads the task's open inline diff review comments. They are
// injected into the prompt on every run until an agent (or a human) resolves them.
func (d *Dispatcher) loadReviewComments(ctx context.Context, taskID string, log *slog.Logger) []ReviewComment {
	var reviewComments []ReviewComment
	if rows, err := d.q.ListOpenTaskReviewComments(ctx, taskID); err != nil {
		log.Warn("dispatcher: list open review comments", "err", err)
	} else {
		revNums := map[string]int64{}
		for _, c := range rows {
			rc := ReviewComment{
				ID:         c.ID,
				FilePath:   c.FilePath,
				Side:       c.Side,
				StartLine:  c.StartLine,
				EndLine:    c.EndLine,
				QuotedText: c.QuotedText,
				Body:       c.Body,
			}
			if c.ArtifactPath != nil {
				rc.ArtifactPath = *c.ArtifactPath
			}
			if c.DesignRevisionID != nil {
				n, ok := revNums[*c.DesignRevisionID]
				if !ok {
					if rev, err := d.q.GetDesignRevision(ctx, *c.DesignRevisionID); err != nil {
						log.Warn("dispatcher: load design revision for review comment", "err", err)
					} else {
						n = rev.Number
					}
					revNums[*c.DesignRevisionID] = n
				}
				rc.DesignRevisionNumber = n
			}
			reviewComments = append(reviewComments, rc)
		}
	}
	return reviewComments
}

// loadHumanDecisions loads the human replies given on this task so far.
// Best-effort: a query failure is logged and yields none.
func (d *Dispatcher) loadHumanDecisions(ctx context.Context, taskID string, log *slog.Logger) []HumanDecision {
	rows, err := d.q.ListTaskHumanDecisions(ctx, taskID)
	if err != nil {
		log.Warn("dispatcher: list task human decisions", "err", err)
		return nil
	}
	var out []HumanDecision
	for _, r := range rows {
		if r.Reply == nil || *r.Reply == "" {
			continue
		}
		at := r.AskedAt
		if r.RepliedAt != nil {
			at = *r.RepliedAt
		}
		out = append(out, HumanDecision{
			Question:  r.Question,
			Reply:     *r.Reply,
			RepliedAt: at.UTC().Format("2006-01-02 15:04 UTC"),
			Label:     r.Label,
			AgentName: r.AgentName,
		})
	}
	return out
}

// loadSourceComments loads the task's ingested source-issue comment thread
// (see tasksource's importer). Best-effort, mirroring loadReviewComments: a
// query failure is logged and yields no comments rather than failing the run.
func (d *Dispatcher) loadSourceComments(ctx context.Context, taskID string, log *slog.Logger) []SourceComment {
	var sourceComments []SourceComment
	if rows, err := d.q.ListTaskSourceComments(ctx, taskID); err != nil {
		log.Warn("dispatcher: list task source comments", "err", err)
	} else {
		for _, c := range rows {
			sourceComments = append(sourceComments, SourceComment{
				Author:      c.Author,
				Body:        c.Body,
				CreatedAt:   c.ExternalCreatedAt,
				RepeatCount: c.RepeatCount,
				LastSeenAt:  derefStr(c.LastSeenAt),
			})
		}
	}
	return sourceComments
}

// isForeignChild reports whether t is a subtask living in a different repo from
// its parent (ADR 0041). Does a DB read; call outside the repo git lock.
func (d *Dispatcher) isForeignChild(ctx context.Context, t gen.Task) bool {
	if t.ParentTaskID == nil || *t.ParentTaskID == "" {
		return false
	}
	parent, err := d.q.GetTask(ctx, *t.ParentTaskID)
	return err == nil && IsForeignChild(parent, t)
}

// parentBranchBase returns the branch a subtask should fork from: its parent's
// branch. Returns "" for a top-level task, or when the parent has no branch yet
// (falls back to the repo base). A parent that planned its children has a branch
// by then; a change set made in New Task has none while its children run, so its
// home children fork from the repo base and the parent branch is created when the
// first of them merges back (SubtaskCoordinator.mergeChild).
func (d *Dispatcher) parentBranchBase(ctx context.Context, t gen.Task) string {
	if t.ParentTaskID == nil || *t.ParentTaskID == "" {
		return ""
	}
	parent, err := d.q.GetTask(ctx, *t.ParentTaskID)
	if err != nil || parent.Branch == "" || IsForeignChild(parent, t) {
		// A foreign child (ADR 0041) lives in another repo, where the parent's
		// branch does not exist: it forks from its own repo's base.
		return ""
	}
	return parent.Branch
}

func (d *Dispatcher) buildTransitionHints(ctx context.Context, taskID, workflowID, fromLabel string) []TransitionHint {
	all, err := d.q.ListWorkflowTransitions(ctx, workflowID)
	if err != nil {
		slog.Warn("dispatcher: build transition hints", "component", "dispatcher", "task_id", taskID, "workflow_id", workflowID, "err", err)
		return nil
	}
	var hints []TransitionHint
	for _, t := range all {
		if t.FromLabel != fromLabel || t.Path == nil {
			continue
		}
		hints = append(hints, TransitionHint{ToLabel: t.ToLabel, Path: *t.Path})
	}
	return hints
}

// matchConfigs returns every enabled config whose labels include the task's
// label, in the order configs is given (ListAgentConfigs already sorts by
// priority ASC, created_at DESC, so the returned slice is priority order,
// newest-first tiebreak). A parse failure is logged and the config skipped.
// Multiple matches are a supported feature (dispatch failover), not a warning.
func matchConfigs(configs []gen.AgentConfig, label string) []*gen.AgentConfig {
	var matched []*gen.AgentConfig
	for i := range configs {
		cfg := &configs[i]
		if cfg.Enabled != 1 {
			continue // ponytail: defense-in-depth; ListAgentConfigs already filters enabled=1
		}
		var labels []string
		if err := json.Unmarshal([]byte(cfg.Labels), &labels); err != nil {
			slog.Error("dispatcher: skipping config with unparseable labels", "component", "dispatcher", "config_id", cfg.ID, "config_name", cfg.Name, "err", err)
			continue
		}
		for _, l := range labels {
			if l != label {
				continue
			}
			matched = append(matched, cfg)
			break
		}
	}
	if len(matched) > 1 {
		slog.Debug("dispatcher: multiple configs match label", "component", "dispatcher", "label", label, "count", len(matched))
	}
	return matched
}

// copyAttachmentsToWorktree copies attachment files into <worktreePath>/.task_attachments/
// so the agent can read them using its file-access tools.
func copyAttachmentsToWorktree(ctx context.Context, worktreePath string, absPaths []string) error {
	if err := gitcmd.EnsureExcluded(ctx, worktreePath, "/"+attachmentsDir+"/"); err != nil {
		slog.Warn("copyAttachmentsToWorktree: could not exclude attachments", "component", "dispatcher", "err", err)
	}
	dst := filepath.Join(worktreePath, attachmentsDir)
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	for _, src := range absPaths {
		filename := filepath.Base(src)
		dstFile := filepath.Join(dst, filename)
		if err := copyFile(src, dstFile); err != nil {
			slog.Warn("copyAttachmentsToWorktree: skip file", "component", "dispatcher", "src", src, "err", err)
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close() //nolint:errcheck
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close() //nolint:errcheck
	_, err = io.Copy(out, in)
	return err
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// toAgentConfig builds the runner config. Command allow/denylists fail closed:
// an unreadable stored list returns *InvalidCommandListError rather than
// running with no restrictions. Provider env, plugins and MCP servers stay
// lenient (a broken value only means fewer plugins/servers or missing env, not
// a weakened safeguard) but are logged.
func toAgentConfig(cfg gen.AgentConfig, pc gen.ProviderConfig) (AgentConfig, error) {
	var env map[string]string
	if strings.TrimSpace(pc.Env) != "" {
		if err := json.Unmarshal([]byte(pc.Env), &env); err != nil {
			slog.Warn("dispatcher: provider env unreadable, ignoring", "provider_config_id", pc.ID, "provider_config", pc.Name, "err", err)
		}
	}
	if env == nil {
		env = map[string]string{}
	}
	warnList := func(field, raw string, dst *[]string) {
		if strings.TrimSpace(raw) == "" {
			return
		}
		if err := json.Unmarshal([]byte(raw), dst); err != nil {
			slog.Warn("dispatcher: agent config field unreadable, ignoring", "agent", cfg.Name, "agent_id", cfg.ID, "field", field, "err", err)
		}
	}
	var enabledPlugins []string
	warnList("enabled_plugins", cfg.EnabledPlugins, &enabledPlugins)
	var enabledMCPServers []string
	warnList("enabled_mcp_servers", cfg.EnabledMcpServers, &enabledMCPServers)
	commandAllowlist, err := ParseCommandList(cfg.CommandAllowlist)
	if err != nil {
		return AgentConfig{}, &InvalidCommandListError{AgentName: cfg.Name, AgentID: cfg.ID, Field: "command_allowlist", Raw: cfg.CommandAllowlist, Err: err}
	}
	commandDenylist, err := ParseCommandList(cfg.CommandDenylist)
	if err != nil {
		return AgentConfig{}, &InvalidCommandListError{AgentName: cfg.Name, AgentID: cfg.ID, Field: "command_denylist", Raw: cfg.CommandDenylist, Err: err}
	}
	return AgentConfig{
		ID:                       cfg.ID,
		Name:                     cfg.Name,
		Provider:                 pc.Provider,
		Model:                    pc.Model,
		UsagePool:                UsagePoolKey(pc.ID, pc.Provider, env),
		SystemPrompt:             cfg.SystemPrompt,
		MaxTokens:                cfg.MaxTokens,
		TimeoutSecs:              cfg.TimeoutSecs,
		MaxTurns:                 cfg.MaxTurns,
		MaxRetries:               cfg.MaxRetries,
		RetryBackoffSecs:         cfg.RetryBackoffSecs,
		ResumeSessions:           cfg.ResumeSessions != 0,
		SubtasksEnabled:          cfg.SubtasksEnabled != 0,
		CrossRepoSubtasksEnabled: cfg.CrossRepoSubtasksEnabled != 0,
		ReviewFanoutEnabled:      cfg.ReviewFanoutEnabled != 0,
		ReviewFanoutMinLines:     cfg.ReviewFanoutMinLines,
		ReviewFanoutMinFiles:     cfg.ReviewFanoutMinFiles,
		MaxSubtasks:              cfg.MaxSubtasks,
		MaxCostUSD:               cfg.MaxCostUsd,
		Effort:                   cfg.Effort,
		PermissionMode:           cfg.PermissionMode,
		Env:                      env,
		EnabledPlugins:           enabledPlugins,
		EnabledMCPServers:        enabledMCPServers,
		CommandAllowlist:         commandAllowlist,
		CommandDenylist:          commandDenylist,
	}, nil
}

// lifecycle returns the run-lifecycle helper that owns escalation (see
// escalate.go).
func (d *Dispatcher) lifecycle() runLifecycle {
	return runLifecycle{q: d.q, pub: d.Publisher}
}

// costPeriodBounds returns the half-open UTC [start, end) bounds of the
// calendar day and month containing now, formatted as the canonical
// 'YYYY-MM-DD HH:MM:SS' used by agent_runs.created_at.
// Thin wrapper over storage.SpendPeriodBounds, the one shared boundary.
func costPeriodBounds(now time.Time) (dayStart, dayEnd, monthStart, monthEnd string) {
	return storage.SpendPeriodBounds(now)
}

// followUpOptions resolves the agent config and run options for a follow-up run
// that continues run (the task's active run): the same agent config and
// provider (so the session can be resumed) when they are still available,
// otherwise label matching. Shared by DispatchReply and the steering hand-over.
func (d *Dispatcher) followUpOptions(ctx context.Context, t gen.Task, run gen.AgentRun) (*gen.AgentConfig, runOptions, error) {
	var opts runOptions
	// Prefer the config that ran last; fall back to label matching if it has
	// since been deleted or disabled.
	var matched *gen.AgentConfig
	if run.AgentConfigID != nil {
		if cfg, cerr := d.q.GetAgentConfig(ctx, *run.AgentConfigID); cerr == nil && cfg.Enabled == 1 {
			matched = &cfg
		}
	}
	if matched == nil {
		configs, cerr := d.q.ListAgentConfigs(ctx)
		if cerr != nil {
			return nil, opts, cerr
		}
		if matches := matchConfigs(configs, t.Label); len(matches) > 0 {
			matched = matches[0]
		}
	}
	if matched == nil {
		return nil, opts, ErrNoMatchingConfig
	}
	// Continue on the provider that ran, so its session can be resumed, as
	// long as it is still in the agent config's list.
	if exp, eerr := d.q.GetRunningAgentExperiment(ctx, matched.ID); eerr == nil {
		eff, arm := d.resolveExperiment(ctx, t, *matched, &exp)
		matched = &eff
		opts.experiment = arm
	}
	if run.ProviderConfigID != nil && run.AgentConfigID != nil && *run.AgentConfigID == matched.ID {
		ladder := ParseLadder(matched.EscalationLadder)
		pcIDs := agentProviderIDs(matched)
		if len(ladder) > 0 {
			rung := 0
			if run.LadderRung != nil {
				rung = selectRung(int(*run.LadderRung), len(ladder))
			}
			opts.ladderRung = &rung
			pcIDs = rungProviderIDs(matched, ladder, rung)
		}
		for _, id := range pcIDs {
			if id == *run.ProviderConfigID {
				opts.providerConfigID = id
				break
			}
		}
	}
	return matched, opts, nil
}

// steerFollowUp is the Pool.OnSteer hook: the steered run job has just been
// recorded "interrupted" but still owns the task's dispatch lock, so startRun's
// compare-and-swap (ClaimTaskActiveRunIfHeldBy) moves the lock straight to the
// follow-up run — the lock is never free in between, so the sweep cannot start
// an unrelated run. The note is recorded for later runs regardless of whether
// the follow-up starts.
func (d *Dispatcher) steerFollowUp(ctx context.Context, job Job, req SteerRequest) error {
	taskID := job.Input.Task.ID
	t, err := d.q.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if t.ActiveAgentRunID == nil || *t.ActiveAgentRunID != job.RunID {
		return ErrDispatchConflict
	}
	run, err := d.q.GetAgentRun(ctx, job.RunID)
	if err != nil {
		return err
	}
	matched, opts, err := d.followUpOptions(ctx, t, run)
	if err != nil {
		return err
	}
	opts.steerNote = &req.Message
	newRunID, err := d.startRun(ctx, t, *matched, opts)
	// Record after startRun so the follow-up's own prompt carries the note once
	// (as STEERING NOTE FROM HUMAN) rather than also in HUMAN DECISIONS.
	rerr := d.q.RecordHumanSteer(ctx, gen.RecordHumanSteerParams{
		RunID: job.RunID, TaskID: taskID, Label: t.Label,
		Question: "(steering note sent while the run was in progress)",
		Reply:    &req.Message, ReplyRunID: &newRunID, Actor: req.Actor,
	})
	if rerr != nil {
		slog.Warn("dispatcher: record steering note", "component", "dispatcher", "task_id", taskID, "err", rerr)
	}
	return err
}

// prWorktreeSetup is worktreeSetup for review-only PR tasks: it checks out the
// PR head (fetched via refs/pull/N/head) on a local, never-pushed branch and
// records it as the task's branch so the diff views work unchanged.
func (d *Dispatcher) prWorktreeSetup(t gen.Task, repo gen.Repo, in *PRReviewInput, provider, agentID string, log *slog.Logger) func(context.Context) (WorktreeResult, error) {
	return func(ctx context.Context) (WorktreeResult, error) {
		src, err := d.q.GetTaskPRSource(ctx, t.ID)
		if err != nil {
			return WorktreeResult{}, fmt.Errorf("get pr source: %w", err)
		}
		lock := RepoGitLock(repo.Path)
		lock.Lock()
		defer lock.Unlock()
		wtPath, branch, base, head, perr := provisionPRWorktree(ctx, repo.Path, t.ID, int(src.PrNumber), src.BaseRef)
		if perr != nil {
			return WorktreeResult{}, fmt.Errorf("provision PR worktree: %w", perr)
		}
		if err := d.q.SetTaskWorktree(ctx, gen.SetTaskWorktreeParams{
			Branch: branch, WorktreePath: wtPath, BaseRef: base, ID: t.ID,
		}); err != nil {
			return WorktreeResult{}, fmt.Errorf("persist worktree: %w", err)
		}
		d.materializeSkills(ctx, wtPath, provider, agentID, repo.ID, log)
		return WorktreeResult{Path: wtPath, Branch: branch, BaseRef: base, HeadSHA: head}, nil
	}
}

// skillSelector returns the Job.SelectSkills hook: for claude only (whose
// --bare run hides native skill discovery) it lists the enabled skills for
// this agent/repo whose SKILL.md really exists in the worktree, and reports
// the ones that do not as run-log notes.
func (d *Dispatcher) skillSelector(provider, agentID, repoID string, log *slog.Logger) func(ctx context.Context, workDir string) ([]SkillRef, []string) {
	if provider != "claude" {
		return nil
	}
	return func(ctx context.Context, workDir string) ([]SkillRef, []string) {
		base, ok := skills.ProviderDir(provider)
		if d.skillsDir == "" || workDir == "" || !ok {
			return nil, nil
		}
		list, err := d.q.ListEnabledSkillsForRun(ctx, gen.ListEnabledSkillsForRunParams{AgentConfigID: agentID, RepoID: repoID})
		if err != nil {
			log.Warn("dispatcher: list skills for prompt", "err", err)
			return nil, nil
		}
		var refs []SkillRef
		var notes []string
		for _, s := range list {
			if !skills.ValidName(s.Name) {
				continue
			}
			p := filepath.Join(workDir, filepath.FromSlash(base), s.Name, "SKILL.md")
			fi, err := os.Stat(p)
			if err != nil || !fi.Mode().IsRegular() {
				notes = append(notes, "skill "+s.Name+" is enabled but was not found at "+p+"; not listed to the agent")
				continue
			}
			desc := s.Description
			if md, rerr := os.ReadFile(p); rerr == nil {
				if m, perr := skills.ParseFrontmatter(md); perr == nil && m.Description != "" {
					desc = m.Description
				}
			}
			refs = append(refs, SkillRef{Name: s.Name, Description: desc, Path: p})
		}
		return refs, notes
	}
}
