package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

type pauseHarness struct {
	t     *testing.T
	r     *ProviderPauseRegistry
	q     *gen.Queries
	sql   *sql.DB
	pub   *recordingPub
	clock time.Time
	files map[string]time.Time
}

func newPauseHarness(t *testing.T) *pauseHarness {
	t.Helper()
	db, err := storage.Open(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	h := &pauseHarness{t: t, q: gen.New(db.SQL()), sql: db.SQL(), pub: &recordingPub{},
		clock: time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC), files: map[string]time.Time{}}
	h.r = NewProviderPauseRegistry(h.pub, h.q)
	h.r.now = func() time.Time { return h.clock }
	h.r.credHome = func() (string, error) { return "/home/fake", nil }
	h.r.stat = func(p string) (time.Time, bool) { m, ok := h.files[p]; return m, ok }
	return h
}

// pc creates a provider config; withKey gives it its own credential.
func (h *pauseHarness) pc(provider string, withKey bool) AgentConfig {
	env := `{}`
	if withKey {
		env = `{"ANTHROPIC_API_KEY":"sk-secret-value"}`
	}
	pc, err := h.q.CreateProviderConfig(context.Background(), gen.CreateProviderConfigParams{
		ID: uuid.NewString(), Name: "cfg-" + uuid.NewString()[:4], Provider: provider, Model: "m", Env: env,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return AgentConfig{ID: "agent-" + pc.ID, Provider: provider, UsagePool: usagePoolOf(pc)}
}

func (h *pauseHarness) advance(d time.Duration) { h.clock = h.clock.Add(d) }

func (h *pauseHarness) tick(probe PauseProbe) []string {
	return h.r.recheckOnce(context.Background(), h.clock, probe)
}

const loginFile = "/home/fake/.claude/.credentials.json"

func TestPause_OwnKeysArePerAccount(t *testing.T) {
	h := newPauseHarness(t)
	a, b := h.pc("claude", true), h.pc("claude", true)
	if !h.r.Pause(context.Background(), a, "Not logged in") {
		t.Fatal("expected newly paused")
	}
	if !h.r.IsPaused(a.UsagePool) || h.r.IsPaused(b.UsagePool) {
		t.Fatalf("only A's account should be paused: a=%v b=%v", h.r.IsPaused(a.UsagePool), h.r.IsPaused(b.UsagePool))
	}
	l := h.r.List()
	if len(l) != 1 || l[0].SharedLogin || l[0].Account != a.UsagePool || len(l[0].ProviderConfigIDs) != 1 {
		t.Fatalf("List = %+v", l)
	}
	raw, _ := json.Marshal(l)
	if strings.Contains(string(raw), "sk-secret-value") {
		t.Fatal("key leaked into the paused payload")
	}
}

func TestPause_SharedLoginSharedPause(t *testing.T) {
	h := newPauseHarness(t)
	a, b := h.pc("claude", false), h.pc("claude", false)
	if a.UsagePool != "claude:login" || a.UsagePool != b.UsagePool {
		t.Fatalf("pools = %q %q", a.UsagePool, b.UsagePool)
	}
	h.r.Pause(context.Background(), a, "Not logged in")
	if !h.r.IsPaused(b.UsagePool) {
		t.Fatal("a config sharing the server login must be paused too")
	}
	if h.r.Pause(context.Background(), b, "again") {
		t.Fatal("second Pause on the same account is a no-op")
	}
	if got := h.pub.count("provider.pause_changed"); got != 1 {
		t.Fatalf("events = %d, want 1", got)
	}
	if !h.r.List()[0].SharedLogin {
		t.Fatal("want shared_login")
	}
}

func TestPause_NoResumeWhileUnchanged(t *testing.T) {
	h := newPauseHarness(t)
	h.files[loginFile] = h.clock
	a := h.pc("claude", false)
	h.r.Pause(context.Background(), a, "x")
	probe := func(context.Context, AgentConfig) (bool, error) { return true, nil } // auth line seen
	for i := 0; i < 20; i++ {
		h.advance(10 * time.Minute)
		if got := h.tick(nil); len(got) != 0 {
			t.Fatalf("resumed without a change: %v", got)
		}
		if got := h.tick(probe); len(got) != 0 {
			t.Fatalf("resumed on an auth-failing probe: %v", got)
		}
	}
	if !h.r.IsPaused(a.UsagePool) {
		t.Fatal("must stay paused")
	}
}

func TestPause_ResumeAfterConfigSave(t *testing.T) {
	h := newPauseHarness(t)
	a := h.pc("claude", true)
	h.r.Pause(context.Background(), a, "x")
	h.advance(time.Second) // inside the hold
	if got := h.tick(nil); len(got) != 0 {
		t.Fatalf("resumed before any change: %v", got)
	}
	if _, err := h.sql.Exec(`UPDATE provider_configs SET updated_at = ? WHERE id = ?`, h.clock.Add(time.Hour).UTC().Format("2006-01-02 15:04:05"), a.UsagePool); err != nil {
		t.Fatal(err)
	}
	if got := h.tick(nil); len(got) != 1 {
		t.Fatalf("a config save should resume at once, got %v", got)
	}
}

func TestPause_ResumeAfterLoginFileChange(t *testing.T) {
	h := newPauseHarness(t)
	h.files[loginFile] = h.clock
	a := h.pc("claude", false)
	h.r.Pause(context.Background(), a, "x")
	h.files[loginFile] = h.clock.Add(time.Second)
	if got := h.tick(nil); len(got) != 0 {
		t.Fatalf("file change inside the hold must wait: %v", got)
	}
	h.advance(pauseBackoff(1))
	if got := h.tick(nil); len(got) != 1 {
		t.Fatalf("file change after the hold should resume, got %v", got)
	}
}

func TestPause_NewLoginFileAppearingCounts(t *testing.T) {
	h := newPauseHarness(t)
	a := h.pc("claude", false) // file missing at failure
	h.r.Pause(context.Background(), a, "x")
	h.files[loginFile] = h.clock
	h.advance(pauseBackoff(1))
	if got := h.tick(nil); len(got) != 1 {
		t.Fatalf("a newly written login file should resume, got %v", got)
	}
}

func TestPause_RepeatedFailureWaitsLonger(t *testing.T) {
	h := newPauseHarness(t)
	h.files[loginFile] = h.clock
	a := h.pc("claude", false)
	ctx := context.Background()
	h.r.Pause(ctx, a, "x")
	first := h.r.paused[a.UsagePool].holdUntil.Sub(h.clock)
	h.files[loginFile] = h.clock.Add(time.Second)
	h.advance(first)
	if len(h.tick(nil)) != 1 {
		t.Fatal("first resume")
	}
	h.r.Pause(ctx, a, "x") // CLI-refreshed token still fails
	second := h.r.paused[a.UsagePool].holdUntil.Sub(h.clock)
	if second != 2*first {
		t.Fatalf("second hold = %v, want %v", second, 2*first)
	}
	h.files[loginFile] = h.clock.Add(2 * time.Second)
	h.advance(first + time.Second) // past the first hold, inside the second
	if got := h.tick(nil); len(got) != 0 {
		t.Fatalf("flapping: resumed inside the longer hold: %v", got)
	}
	h.advance(second)
	if len(h.tick(nil)) != 1 {
		t.Fatal("resume after the second hold")
	}
	// A run that authenticated resets the count.
	h.r.Succeeded(a.UsagePool)
	h.r.Pause(ctx, a, "x")
	if got := h.r.paused[a.UsagePool].holdUntil.Sub(h.clock); got != first {
		t.Fatalf("after Succeeded hold = %v, want %v", got, first)
	}
	if pauseBackoff(100) != time.Hour {
		t.Fatal("backoff must cap at 1h")
	}
}

func TestPause_ManualResume(t *testing.T) {
	h := newPauseHarness(t)
	a, b := h.pc("claude", true), h.pc("claude", true)
	c := h.pc("claude", false)
	ctx := context.Background()
	h.r.Pause(ctx, a, "x")
	h.r.Pause(ctx, b, "x")
	if !h.r.Resume(a.UsagePool) || h.r.IsPaused(a.UsagePool) || !h.r.IsPaused(b.UsagePool) {
		t.Fatal("Resume must clear only that account")
	}
	if h.r.Resume(a.UsagePool) {
		t.Fatal("resume of an unpaused account reports false")
	}
	h.r.Pause(ctx, a, "x")
	h.r.Pause(ctx, c, "x")
	if n := h.r.ResumeKind("claude"); n != 3 || len(h.r.List()) != 0 {
		t.Fatalf("ResumeKind = %d, left %d", n, len(h.r.List()))
	}
	// A manual resume keeps the failure count, so a re-fail backs off.
	h.r.Pause(ctx, a, "x")
	if h.r.List()[0].Failures != 3 {
		t.Fatalf("failures = %d, want 3", h.r.List()[0].Failures)
	}
}

func TestPause_LiveProbe(t *testing.T) {
	h := newPauseHarness(t)
	h.files[loginFile] = h.clock
	a := h.pc("claude", false)
	h.r.Pause(context.Background(), a, "x")
	calls := 0
	authFail := func(context.Context, AgentConfig) (bool, error) { calls++; return true, nil }
	if h.tick(authFail); calls != 0 {
		t.Fatal("no probe before the hold ends")
	}
	h.advance(pauseBackoff(1))
	h.tick(authFail)
	if calls != 1 {
		t.Fatalf("probe calls = %d", calls)
	}
	e := h.r.paused[a.UsagePool]
	d1 := e.nextProbe.Sub(h.clock)
	h.advance(d1)
	h.tick(authFail)
	d2 := h.r.paused[a.UsagePool].nextProbe.Sub(h.clock)
	if d2 != 2*d1 {
		t.Fatalf("probe delay did not double: %v then %v", d1, d2)
	}
	if !h.r.IsPaused(a.UsagePool) {
		t.Fatal("auth-failing probe must not resume")
	}
	h.advance(d2)
	ok := func(context.Context, AgentConfig) (bool, error) { return false, nil }
	if got := h.tick(ok); len(got) != 1 {
		t.Fatalf("successful probe should resume, got %v", got)
	}
}

func TestProviderPauseRegistry_NilSafe(t *testing.T) {
	var r *ProviderPauseRegistry
	if r.Pause(context.Background(), AgentConfig{Provider: "claude"}, "x") || r.Resume("a") || r.IsPaused("a") || len(r.List()) != 0 || r.ResumeKind("claude") != 0 {
		t.Fatal("nil registry must be a no-op")
	}
	r.Succeeded("a")
}
