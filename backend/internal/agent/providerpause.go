package agent

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/health"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/wsevent"
)

// PausedProvider describes one account (usage pool) whose dispatch is paused
// because a run was classified ClassAuth (the CLI or API key is not logged in).
// The name is kept from the older per-kind breaker so API consumers keep working.
type PausedProvider struct {
	// Provider is the provider kind (e.g. "claude").
	Provider string `json:"provider"`
	// Account is the usage pool key: a provider config id for own-key configs,
	// or "<kind>:login[:<dir>]" for configs that share the server login.
	Account string `json:"account"`
	// SharedLogin is true when the account is the server's CLI login.
	SharedLogin bool `json:"shared_login"`
	// AccountLabel names the account for people: the provider config name(s),
	// or "server login". Filled in by the dispatcher.
	AccountLabel        string   `json:"account_label"`
	ProviderConfigIDs   []string `json:"provider_config_ids"`
	ProviderConfigNames []string `json:"provider_config_names"`
	// Reason is the human-readable cause shown in the UI banner.
	Reason string `json:"reason"`
	// Hint says what to do about it.
	Hint string `json:"hint"`
	// PausedAt is when the circuit tripped.
	PausedAt time.Time `json:"paused_at"`
	// Failures counts consecutive auth trips of this account without a run
	// that got past authentication in between.
	Failures int `json:"failures"`
	// NextCheckAt is the earliest time the pause may lift on its own.
	NextCheckAt *time.Time `json:"next_check_at"`
}

// pauseFingerprint says what an account's credentials looked like when it
// failed. It holds only config save times and login-file mtime/size tokens:
// never an env value or anything derived from a key.
type pauseFingerprint struct {
	config string // provider config save time (own-key accounts)
	file   string // login file change tokens
}

// PauseProbe makes a real check of an account: a tiny prompt. authFailed is
// true when the run showed a login failure.
type PauseProbe func(ctx context.Context, cfg AgentConfig) (authFailed bool, err error)

type pauseEntry struct {
	PausedProvider
	fp         pauseFingerprint
	probeCfg   AgentConfig
	holdUntil  time.Time // file changes and probes are ignored before this
	nextProbe  time.Time
	probeFails int
}

// Backoff bounds. A re-trip waits pauseBackoffBase * 2^(failures-1), up to
// pauseBackoffMax, before a login-file change may lift the pause, so a CLI
// that keeps rewriting its token cannot flap the pause.
const (
	pauseBackoffBase = time.Minute
	pauseBackoffMax  = time.Hour
	probeDelayBase   = 5 * time.Minute
)

func pauseBackoff(failures int) time.Duration {
	d := pauseBackoffBase
	for i := 1; i < failures && d < pauseBackoffMax; i++ {
		d *= 2
	}
	if d > pauseBackoffMax {
		d = pauseBackoffMax
	}
	return d
}

func probeDelay(fails int) time.Duration {
	d := probeDelayBase
	for i := 0; i < fails && d < pauseBackoffMax; i++ {
		d *= 2
	}
	if d > pauseBackoffMax {
		d = pauseBackoffMax
	}
	return d
}

// ProviderPauseRegistry is the provider circuit breaker. It is keyed by usage
// pool (the account, same identity the rate limits use) so one expired key
// pauses only its own account, while configs sharing the server login share a
// pause. A pause lifts only when that account's credentials changed since the
// failure, a real probe succeeds, or someone resumes it. State is in-memory:
// after a restart the registry is empty, which costs at most one escalated
// task per broken account.
type ProviderPauseRegistry struct {
	mu      sync.Mutex
	paused  map[string]*pauseEntry
	strikes map[string]int
	pub     Publisher
	q       *gen.Queries

	// Injectable for tests.
	now      func() time.Time
	stat     func(string) (time.Time, bool)
	credHome func() (string, error)
}

// NewProviderPauseRegistry creates a registry. pub and q may be nil (without q
// no config-save detection happens).
func NewProviderPauseRegistry(pub Publisher, q *gen.Queries) *ProviderPauseRegistry {
	return &ProviderPauseRegistry{
		paused:   make(map[string]*pauseEntry),
		strikes:  make(map[string]int),
		pub:      pub,
		q:        q,
		now:      time.Now,
		stat:     health.CredStat,
		credHome: health.CredHome,
	}
}

func isSharedLoginPool(pool, provider string) bool {
	return strings.HasPrefix(pool, provider+":login")
}

// loginFiles returns the login files whose change counts as a new sign-in for
// the account.
func (r *ProviderPauseRegistry) loginFiles(pool, provider string) []string {
	own := !isSharedLoginPool(pool, provider)
	if own {
		if _, shares := usagePoolOwnCredentialEnv[provider]; shares {
			return nil // the login file is not this account's credential
		}
	}
	home, err := r.credHome()
	if err != nil {
		return nil
	}
	if isSharedLoginPool(pool, provider) {
		if dir := strings.TrimPrefix(strings.TrimPrefix(pool, provider+":login"), ":"); dir != "" {
			switch provider {
			case "claude":
				return []string{filepath.Join(dir, ".credentials.json")}
			case "codex_cli":
				return []string{filepath.Join(dir, "auth.json")}
			}
		}
	}
	var out []string
	for _, f := range health.ProviderCredFiles(provider) {
		out = append(out, filepath.Join(home, f))
	}
	return out
}

// fingerprint computes the account's current credential fingerprint. ok is
// false when it could not be determined (the caller then changes nothing).
func (r *ProviderPauseRegistry) fingerprint(ctx context.Context, pool, provider string) (pauseFingerprint, bool) {
	var fp pauseFingerprint
	if !isSharedLoginPool(pool, provider) && r.q != nil {
		pc, err := r.q.GetProviderConfig(ctx, pool)
		switch {
		case err == nil:
			fp.config = fmt.Sprintf("%s@%d", pc.ID, pc.UpdatedAt.UnixNano())
		case isNoRows(err):
			fp.config = "gone"
		default:
			return fp, false
		}
	}
	var parts []string
	for _, f := range r.loginFiles(pool, provider) {
		if mt, ok := r.stat(f); ok {
			parts = append(parts, fmt.Sprintf("%s@%d", f, mt.UnixNano()))
		} else {
			parts = append(parts, f+"@missing")
		}
	}
	fp.file = strings.Join(parts, ";")
	return fp, true
}

func poolOf(cfg AgentConfig) string {
	if cfg.UsagePool != "" {
		return cfg.UsagePool
	}
	return cfg.Provider + ":login"
}

// Pause trips the breaker for cfg's account. It reports whether the account
// was newly paused (false when already paused: the original PausedAt is kept
// and no duplicate event is published). Safe on a nil registry.
func (r *ProviderPauseRegistry) Pause(ctx context.Context, cfg AgentConfig, reason string) bool {
	if r == nil || cfg.Provider == "" {
		return false
	}
	pool := poolOf(cfg)
	fp, _ := r.fingerprint(ctx, pool, cfg.Provider)
	r.mu.Lock()
	if _, ok := r.paused[pool]; ok {
		r.mu.Unlock()
		return false
	}
	now := r.now()
	r.strikes[pool]++
	n := r.strikes[pool]
	shared := isSharedLoginPool(pool, cfg.Provider)
	e := &pauseEntry{fp: fp, probeCfg: cfg, holdUntil: now.Add(pauseBackoff(n))}
	e.nextProbe = e.holdUntil
	next := e.holdUntil
	e.PausedProvider = PausedProvider{
		Provider:            cfg.Provider,
		Account:             pool,
		SharedLogin:         shared,
		ProviderConfigIDs:   []string{},
		ProviderConfigNames: []string{},
		Reason:              reason,
		PausedAt:            now,
		Failures:            n,
		NextCheckAt:         &next,
	}
	if shared {
		e.Hint = "Sign in to " + cfg.Provider + " again on the server, then press Resume."
	} else {
		e.Hint = "Update the API key in this provider config and save it, then press Resume."
		e.ProviderConfigIDs = []string{pool}
	}
	r.paused[pool] = e
	r.mu.Unlock()
	r.publish(pool, cfg.Provider, true)
	return true
}

// Succeeded records that a run on the account got past authentication, which
// clears its consecutive-failure count.
func (r *ProviderPauseRegistry) Succeeded(pool string) {
	if r == nil || pool == "" {
		return
	}
	r.mu.Lock()
	delete(r.strikes, pool)
	r.mu.Unlock()
}

// Resume clears the pause for one account and reports whether it was paused.
// The failure count is kept, so a re-fail still backs off. Safe on nil.
func (r *ProviderPauseRegistry) Resume(pool string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	e, ok := r.paused[pool]
	delete(r.paused, pool)
	r.mu.Unlock()
	if ok {
		r.publish(pool, e.Provider, false)
	}
	return ok
}

// ResumeKind resumes every paused account of a provider kind and returns how
// many were paused.
func (r *ProviderPauseRegistry) ResumeKind(provider string) int {
	if r == nil {
		return 0
	}
	n := 0
	for _, p := range r.List() {
		if p.Provider == provider && r.Resume(p.Account) {
			n++
		}
	}
	return n
}

// IsPaused reports whether dispatch for the account (usage pool) is paused.
// Safe on a nil registry.
func (r *ProviderPauseRegistry) IsPaused(pool string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.paused[pool]
	return ok
}

// Get returns the paused entry for the account, if any.
func (r *ProviderPauseRegistry) Get(pool string) (PausedProvider, bool) {
	if r == nil {
		return PausedProvider{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.paused[pool]
	if !ok {
		return PausedProvider{}, false
	}
	return e.copyOut(), true
}

func (e *pauseEntry) copyOut() PausedProvider {
	p := e.PausedProvider
	p.ProviderConfigIDs = append([]string{}, p.ProviderConfigIDs...)
	p.ProviderConfigNames = append([]string{}, p.ProviderConfigNames...)
	if p.NextCheckAt != nil {
		t := *p.NextCheckAt
		p.NextCheckAt = &t
	}
	return p
}

// List returns the paused accounts, ordered by pause time. Never nil.
func (r *ProviderPauseRegistry) List() []PausedProvider {
	out := []PausedProvider{}
	if r == nil {
		return out
	}
	r.mu.Lock()
	for _, e := range r.paused {
		out = append(out, e.copyOut())
	}
	r.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if !out[i].PausedAt.Equal(out[j].PausedAt) {
			return out[i].PausedAt.Before(out[j].PausedAt)
		}
		return out[i].Account < out[j].Account
	})
	return out
}

func (r *ProviderPauseRegistry) publish(pool, provider string, paused bool) {
	if r.pub == nil {
		return
	}
	r.pub.Publish(wsevent.TypeProviderPauseChanged, wsevent.ProviderPauseChanged{
		Provider: provider,
		Account:  pool,
		Paused:   paused,
	})
}

// recheckOnce looks at every paused account once and resumes the ones whose
// credentials changed (or whose live probe succeeds). It returns the resumed
// accounts.
//
//   - provider config saved since the failure: resume at once.
//   - login file changed: resume once the failure backoff has passed; before
//     that the change stays pending.
//   - otherwise, when probe is set and due, run a live check; only a clean run
//     without an auth line resumes. A failed probe doubles the wait.
//
// An account whose credentials did not change never resumes by itself unless
// a real probe succeeds.
func (r *ProviderPauseRegistry) recheckOnce(ctx context.Context, now time.Time, probe PauseProbe) []string {
	if r == nil {
		return nil
	}
	var resumed []string
	for _, p := range r.List() {
		if ctx.Err() != nil {
			return resumed
		}
		r.mu.Lock()
		e, ok := r.paused[p.Account]
		var fp0 pauseFingerprint
		var hold, nextProbe time.Time
		var cfg AgentConfig
		if ok {
			fp0, hold, nextProbe, cfg = e.fp, e.holdUntil, e.nextProbe, e.probeCfg
		}
		r.mu.Unlock()
		if !ok {
			continue
		}
		fp, known := r.fingerprint(ctx, p.Account, p.Provider)
		if known {
			if fp.config != fp0.config {
				slog.Info("provider pause: provider config changed, resuming", "component", "provider_pause", "account", p.Account)
				if r.Resume(p.Account) {
					resumed = append(resumed, p.Account)
				}
				continue
			}
			if fp.file != fp0.file && !now.Before(hold) {
				slog.Info("provider pause: login changed, resuming", "component", "provider_pause", "account", p.Account)
				if r.Resume(p.Account) {
					resumed = append(resumed, p.Account)
				}
				continue
			}
		}
		if probe == nil || now.Before(nextProbe) {
			continue
		}
		authFailed, err := probe(ctx, cfg)
		if err == nil && !authFailed {
			slog.Info("provider pause: probe succeeded, resuming", "component", "provider_pause", "account", p.Account)
			if r.Resume(p.Account) {
				resumed = append(resumed, p.Account)
			}
			continue
		}
		r.mu.Lock()
		if e, ok := r.paused[p.Account]; ok {
			e.nextProbe = now.Add(probeDelay(e.probeFails))
			e.probeFails++
			next := e.nextProbe
			if e.holdUntil.After(next) {
				next = e.holdUntil
			}
			e.NextCheckAt = &next
		}
		r.mu.Unlock()
	}
	return resumed
}

// RunRecheck checks the paused accounts every interval until ctx is
// cancelled. onResume (may be nil) is called after accounts were resumed.
func (r *ProviderPauseRegistry) RunRecheck(ctx context.Context, interval time.Duration, probe PauseProbe, onResume func()) {
	if r == nil || interval <= 0 {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if len(r.recheckOnce(ctx, r.now(), probe)) > 0 && onResume != nil {
				onResume()
			}
		}
	}
}

func isNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }
