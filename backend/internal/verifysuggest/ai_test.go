package verifysuggest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/myinisjap/agent-task-editor/backend/internal/repomap"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func TestParseAnswer(t *testing.T) {
	text := "noise <<<VERIFY\n[]\nVERIFY>>>\nfinal:\n<<<VERIFY\n" +
		`[{"command":"go test ./...","reason":"unit tests"},{"command":"go test ./...","reason":"dup"},` +
		`{"command":"","reason":"empty"},{"command":"a\nb","reason":"multi"},{"command":"` + strings.Repeat("x", 50) + `","reason":"long"},` +
		`{"command":"make lint"},{"command":"npm test","reason":"r"},{"command":"pytest","reason":"over cap"}]` + "\nVERIFY>>>"
	got := ParseAnswer(text, 20)
	want := []string{"go test ./...", "make lint", "npm test"}
	if len(got) != 3 {
		t.Fatalf("got %+v", got)
	}
	for i, w := range want {
		if got[i].Command != w || got[i].Source != "ai" || got[i].Reason == "" {
			t.Errorf("%d: %+v", i, got[i])
		}
	}
	for _, bad := range []string{"", "no block", "<<<VERIFY\nnot json\nVERIFY>>>", "VERIFY>>> <<<VERIFY"} {
		if r := ParseAnswer(bad, 100); r == nil || len(r) != 0 {
			t.Errorf("%q -> %v", bad, r)
		}
	}
}

type fakeModel struct {
	mu   sync.Mutex
	text string
	cost float64
	dir  string
	err  error
	hold chan struct{}
}

func (f *fakeModel) Complete(_ context.Context, dir, _ string) (repomap.Completion, error) {
	if f.hold != nil {
		<-f.hold
	}
	f.mu.Lock()
	f.dir = dir
	f.mu.Unlock()
	return repomap.Completion{Text: f.text, CostUSD: f.cost, InputTokens: 10, OutputTokens: 5}, f.err
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func setup(t *testing.T, m Model) (*Service, gen.Repo, *gen.Queries) {
	t.Helper()
	db, err := storage.Open(t.TempDir() + "/vs.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	q := gen.New(db.SQL())
	ctx := context.Background()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "init")
	repo, err := q.CreateRepo(ctx, gen.CreateRepoParams{ID: uuid.NewString(), Name: "r", Path: dir})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateProviderConfig(ctx, gen.CreateProviderConfigParams{ID: "pc1", Name: "pc", Provider: "claude", Model: "m", Env: "{}"}); err != nil {
		t.Fatal(err)
	}
	return New(db.SQL(), q, func(gen.ProviderConfig) Model { return m }), repo, q
}

const goodAnswer = `<<<VERIFY
[{"command":"make check","reason":"has a check target"}]
VERIFY>>>`

func TestAskRecordsCostAndLeavesRepoAlone(t *testing.T) {
	fm := &fakeModel{text: goodAnswer, cost: 0.12}
	s, repo, _ := setup(t, fm)
	got, err := s.Ask(context.Background(), repo.ID, "pc1", "tester")
	if err != nil || len(got) != 1 || got[0].Command != "make check" || got[0].Source != "ai" {
		t.Fatalf("got %+v err %v", got, err)
	}
	if fm.dir == "" || fm.dir == repo.Path {
		t.Fatalf("model must run in a scratch checkout, ran in %q", fm.dir)
	}
	var status string
	var cost float64
	var n int64
	if err := s.DB.QueryRow(`SELECT status, cost_usd, suggestion_count FROM verify_suggest_runs WHERE repo_id = ?`, repo.ID).Scan(&status, &cost, &n); err != nil {
		t.Fatal(err)
	}
	if status != "succeeded" || cost != 0.12 || n != 1 {
		t.Errorf("row = %s %v %d", status, cost, n)
	}
}

func TestAskProviderResolutionAndGuards(t *testing.T) {
	fm := &fakeModel{text: goodAnswer}
	s, repo, q := setup(t, fm)
	ctx := context.Background()
	if _, err := s.Ask(ctx, repo.ID, "", ""); err != ErrNoProvider {
		t.Fatalf("no provider: %v", err)
	}
	if _, err := s.Ask(ctx, "missing", "pc1", ""); err != ErrNotFound {
		t.Fatalf("missing repo: %v", err)
	}
	pc := "pc1"
	if _, err := q.UpsertRepoMapConfig(ctx, gen.UpsertRepoMapConfigParams{RepoID: repo.ID, Enabled: 0, ProviderConfigID: &pc, RefreshIntervalHours: 168, MinCommitsBehind: 2}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Ask(ctx, repo.ID, "", ""); err != nil || len(got) != 1 {
		t.Fatalf("repo-map provider fallback: %v %v", got, err)
	}
	s.CostTripped = func() bool { return true }
	if _, err := s.Ask(ctx, repo.ID, "pc1", ""); err != ErrCostCeiling {
		t.Fatalf("ceiling: %v", err)
	}
	s.CostTripped = nil
	s.ModelFor = func(gen.ProviderConfig) Model { return nil }
	if _, err := s.Ask(ctx, repo.ID, "pc1", ""); err != ErrNoModel {
		t.Fatalf("no model: %v", err)
	}
}

func TestAskModelFailureRecorded(t *testing.T) {
	fm := &fakeModel{text: "", cost: 0.3, err: os.ErrDeadlineExceeded}
	s, repo, _ := setup(t, fm)
	if _, err := s.Ask(context.Background(), repo.ID, "pc1", ""); err == nil {
		t.Fatal("expected error")
	}
	var status string
	var cost float64
	if err := s.DB.QueryRow(`SELECT status, cost_usd FROM verify_suggest_runs`).Scan(&status, &cost); err != nil || status != "failed" || cost != 0.3 {
		t.Fatalf("row %s %v %v", status, cost, err)
	}
}

func TestAskConcurrentRejected(t *testing.T) {
	fm := &fakeModel{text: goodAnswer, hold: make(chan struct{})}
	s, repo, _ := setup(t, fm)
	done := make(chan error, 1)
	go func() { _, err := s.Ask(context.Background(), repo.ID, "pc1", ""); done <- err }()
	for i := 0; i < 200; i++ {
		s.mu.Lock()
		r := s.running[repo.ID]
		s.mu.Unlock()
		if r {
			break
		}
		// brief wait for the first call to claim the repo
		_ = exec.Command("sleep", "0.01").Run()
	}
	if _, err := s.Ask(context.Background(), repo.ID, "pc1", ""); err != ErrRunning {
		t.Fatalf("second call: %v", err)
	}
	close(fm.hold)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
