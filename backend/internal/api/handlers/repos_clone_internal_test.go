package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
	"github.com/myinisjap/agent-task-editor/backend/internal/wsevent"
)

type clonePub struct {
	mu     sync.Mutex
	types  []string
	events []wsevent.RepoClone
}

func (p *clonePub) Publish(t string, payload any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.types = append(p.types, t)
	if rc, ok := payload.(wsevent.RepoClone); ok {
		p.events = append(p.events, rc)
	}
}

func (p *clonePub) has(t string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, x := range p.types {
		if x == t {
			return true
		}
	}
	return false
}

type cloneWaker struct{ n atomic.Int32 }

func (w *cloneWaker) Wake() { w.n.Add(1) }

type cloneFx struct {
	r     http.Handler
	q     *gen.Queries
	base  string
	pub   *clonePub
	waker *cloneWaker
}

// newCloneFx wires the repo routes with a stubbed git runner. Tests using it
// must not run in parallel (they replace package vars).
func newCloneFx(t *testing.T, runner func(ctx context.Context, url, dest string) ([]byte, error)) *cloneFx {
	t.Helper()
	f, err := os.CreateTemp("", "clone-test-*.db")
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	t.Cleanup(func() { _ = os.Remove(f.Name()) })
	db, err := storage.Open(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	t.Setenv("HOME", t.TempDir()) // setClaudeTrust writes $HOME/.claude.json
	oldRunner, oldTimeout := cloneRunner, cloneTimeout
	cloneRunner = runner
	t.Cleanup(func() { cloneRunner, cloneTimeout = oldRunner, oldTimeout })

	fx := &cloneFx{q: gen.New(db.SQL()), base: t.TempDir(), pub: &clonePub{}, waker: &cloneWaker{}}
	h := NewReposHandler(fx.q, fx.base, fx.pub)
	h.SetDispatchWaker(fx.waker)
	r := chi.NewRouter()
	r.Post("/repos", h.Create)
	r.Get("/repos/{id}", h.Get)
	r.Patch("/repos/{id}", h.Update)
	r.Delete("/repos/{id}", h.Delete)
	r.Post("/repos/{id}/clone/retry", h.RetryClone)
	r.Post("/repos/{id}/runtime/detect", h.Detect)
	fx.r = r
	return fx
}

func (fx *cloneFx) do(t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	fx.r.ServeHTTP(w, req)
	return w
}

func (fx *cloneFx) create(t *testing.T, url string) gen.Repo {
	t.Helper()
	w := fx.do(t, http.MethodPost, "/repos", map[string]any{"name": "acme/app", "remote_url": url})
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var out struct{ ID string }
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	repo, err := fx.q.GetRepo(context.Background(), out.ID)
	if err != nil {
		t.Fatal(err)
	}
	return repo
}

func (fx *cloneFx) waitStatus(t *testing.T, id, want string) gen.Repo {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		repo, _ := fx.q.GetRepo(context.Background(), id)
		if repo.CloneStatus == want {
			return repo
		}
		if time.Now().After(deadline) {
			t.Fatalf("status stuck at %q, want %q (error %q)", repo.CloneStatus, want, repo.CloneError)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func okClone(_ context.Context, _, dest string) ([]byte, error) {
	return nil, os.MkdirAll(filepath.Join(dest, ".git"), 0o755)
}

func TestClone_FailedThenEditable(t *testing.T) {
	fx := newCloneFx(t, func(context.Context, string, string) ([]byte, error) {
		return []byte("fatal: repository not found"), errors.New("exit 128")
	})
	repo := fx.create(t, "https://example.com/acme/app.git")
	repo = fx.waitStatus(t, repo.ID, "error")
	if !strings.Contains(repo.CloneError, "repository not found") {
		t.Errorf("clone_error = %q", repo.CloneError)
	}
	if !fx.pub.has(wsevent.TypeRepoCloneFailed) {
		t.Error("clone_failed not published")
	}
	// Settings of a failed repo are editable; the path is unchanged.
	w := fx.do(t, http.MethodPatch, "/repos/"+repo.ID, map[string]any{"name": "acme/renamed", "issue_sync_enabled": false})
	if w.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", w.Code, w.Body.String())
	}
	got, _ := fx.q.GetRepo(context.Background(), repo.ID)
	if got.Path != repo.Path || got.Name != "acme/renamed" {
		t.Errorf("path/name = %q %q", got.Path, got.Name)
	}
	// Changing the path to a non-git folder is still rejected.
	plain := filepath.Join(fx.base, "plain")
	_ = os.MkdirAll(plain, 0o755)
	if w := fx.do(t, http.MethodPatch, "/repos/"+repo.ID, map[string]any{"path": plain}); w.Code != http.StatusBadRequest {
		t.Errorf("path change to non-git: %d", w.Code)
	}
	// Detect is refused while not ready.
	if w := fx.do(t, http.MethodPost, "/repos/"+repo.ID+"/runtime/detect", nil); w.Code != http.StatusConflict {
		t.Errorf("detect: %d", w.Code)
	}
}

func TestClone_RetryWithNewURL(t *testing.T) {
	var calls atomic.Int32
	var lastURL atomic.Value
	fx := newCloneFx(t, func(ctx context.Context, url, dest string) ([]byte, error) {
		lastURL.Store(url)
		if calls.Add(1) == 1 {
			return []byte("fatal: nope"), errors.New("exit 128")
		}
		return okClone(ctx, url, dest)
	})
	repo := fx.create(t, "https://example.com/acme/wrong.git")
	fx.waitStatus(t, repo.ID, "error")

	w := fx.do(t, http.MethodPost, "/repos/"+repo.ID+"/clone/retry", map[string]any{"remote_url": "https://example.com/acme/app.git"})
	if w.Code != http.StatusAccepted {
		t.Fatalf("retry: %d %s", w.Code, w.Body.String())
	}
	got := fx.waitStatus(t, repo.ID, "ready")
	if got.RemoteUrl == nil || *got.RemoteUrl != "https://example.com/acme/app.git" || lastURL.Load() != *got.RemoteUrl {
		t.Errorf("remote url not updated: %v / %v", got.RemoteUrl, lastURL.Load())
	}
	if _, err := os.Stat(filepath.Join(got.Path, ".git")); err != nil {
		t.Errorf("clone not moved into place: %v", err)
	}
	// Status is written before the event and wake; wait for both.
	deadline := time.Now().Add(2 * time.Second)
	for (fx.waker.n.Load() == 0 || !fx.pub.has(wsevent.TypeRepoCloneDone)) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !fx.pub.has(wsevent.TypeRepoCloneDone) {
		t.Error("clone_done not published")
	}
	if fx.waker.n.Load() == 0 {
		t.Error("dispatcher not woken after the clone succeeded")
	}
	// A ready repo cannot be retried; a bad scheme is a 400 on a failed one.
	if w := fx.do(t, http.MethodPost, "/repos/"+repo.ID+"/clone/retry", nil); w.Code != http.StatusConflict {
		t.Errorf("retry ready: %d", w.Code)
	}
}

func TestClone_RetryBadURLRejected(t *testing.T) {
	fx := newCloneFx(t, func(context.Context, string, string) ([]byte, error) { return nil, errors.New("x") })
	repo := fx.create(t, "https://example.com/acme/app.git")
	fx.waitStatus(t, repo.ID, "error")
	w := fx.do(t, http.MethodPost, "/repos/"+repo.ID+"/clone/retry", map[string]any{"remote_url": "ftp://x/y"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("got %d", w.Code)
	}
}

func TestClone_ConcurrentRetryRunsOneClone(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	fx := newCloneFx(t, func(ctx context.Context, url, dest string) ([]byte, error) {
		if calls.Add(1) == 1 {
			return nil, errors.New("first fails")
		}
		<-release
		return okClone(ctx, url, dest)
	})
	repo := fx.create(t, "https://example.com/acme/app.git")
	fx.waitStatus(t, repo.ID, "error")

	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() {
			codes <- fx.do(t, http.MethodPost, "/repos/"+repo.ID+"/clone/retry", nil).Code
		}()
	}
	a, b := <-codes, <-codes
	if (a != 202 || b != 409) && (a != 409 || b != 202) {
		t.Fatalf("codes = %d, %d; want one 202 and one 409", a, b)
	}
	close(release)
	fx.waitStatus(t, repo.ID, "ready")
	if n := calls.Load(); n != 2 {
		t.Errorf("runner called %d times, want 2 (initial + one retry)", n)
	}
}

func TestClone_TimeoutIsSaved(t *testing.T) {
	fx := newCloneFx(t, func(ctx context.Context, _, _ string) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	cloneTimeout = 50 * time.Millisecond
	repo := fx.create(t, "https://example.com/acme/app.git")
	got := fx.waitStatus(t, repo.ID, "error")
	if !strings.Contains(got.CloneError, "timed out") {
		t.Errorf("clone_error = %q", got.CloneError)
	}
}

func TestClone_DeleteCancelsClone(t *testing.T) {
	started := make(chan string, 1)
	var cancelled atomic.Bool
	fx := newCloneFx(t, func(ctx context.Context, _, dest string) ([]byte, error) {
		_ = os.MkdirAll(dest, 0o755) // partial clone in the scratch dir
		started <- dest
		<-ctx.Done()
		cancelled.Store(true)
		return nil, ctx.Err()
	})
	repo := fx.create(t, "https://example.com/acme/app.git")
	tmp := <-started
	if w := fx.do(t, http.MethodDelete, "/repos/"+repo.ID, nil); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	if !cancelled.Load() {
		t.Error("runner context not cancelled")
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Error("scratch dir not removed")
	}
	if fx.pub.has(wsevent.TypeRepoCloneFailed) {
		t.Error("clone_failed published for a removed repo")
	}
}

func TestClone_ExistingFolderUntouched(t *testing.T) {
	fx := newCloneFx(t, func(context.Context, string, string) ([]byte, error) { return nil, errors.New("fail") })
	dest := filepath.Join(fx.base, "acme", "app")
	_ = os.MkdirAll(dest, 0o755)
	sentinel := filepath.Join(dest, "keep.txt")
	_ = os.WriteFile(sentinel, []byte("x"), 0o644)

	w := fx.do(t, http.MethodPost, "/repos", map[string]any{"name": "acme/app", "remote_url": "https://example.com/acme/app.git"})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), dest) {
		t.Fatalf("create over existing: %d %s", w.Code, w.Body.String())
	}

	// Retry: a repo row whose destination exists is refused and left alone.
	_ = os.RemoveAll(dest)
	repo := fx.create(t, "https://example.com/acme/app.git")
	fx.waitStatus(t, repo.ID, "error")
	_ = os.MkdirAll(dest, 0o755)
	_ = os.WriteFile(sentinel, []byte("x"), 0o644)
	if w := fx.do(t, http.MethodPost, "/repos/"+repo.ID+"/clone/retry", nil); w.Code != http.StatusBadRequest {
		t.Fatalf("retry over existing: %d", w.Code)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Error("sentinel removed")
	}
}

func TestClone_DestAppearingDuringCloneUntouched(t *testing.T) {
	var dest string
	fx := newCloneFx(t, func(_ context.Context, _, tmp string) ([]byte, error) {
		_ = os.MkdirAll(tmp, 0o755)
		_ = os.MkdirAll(dest, 0o755)
		_ = os.WriteFile(filepath.Join(dest, "keep.txt"), []byte("x"), 0o644)
		return nil, nil
	})
	dest = filepath.Join(fx.base, "acme", "app")
	repo := fx.create(t, "https://example.com/acme/app.git")
	fx.waitStatus(t, repo.ID, "error")
	if _, err := os.Stat(filepath.Join(dest, "keep.txt")); err != nil {
		t.Error("existing folder was touched")
	}
	if _, err := os.Stat(filepath.Join(fx.base, "acme", ".app.ate-clone-"+repo.ID)); !os.IsNotExist(err) {
		t.Error("scratch dir left behind")
	}
}

func TestClone_CredentialsRedacted(t *testing.T) {
	fx := newCloneFx(t, func(context.Context, string, string) ([]byte, error) {
		return []byte("fatal: unable to access 'https://user:tok123@host.example/x/y.git/': 403"), errors.New("exit 128")
	})
	repo := fx.create(t, "https://example.com/acme/app.git")
	got := fx.waitStatus(t, repo.ID, "error")
	if strings.Contains(got.CloneError, "tok123") || !strings.Contains(got.CloneError, "***@") {
		t.Errorf("stored error not redacted: %q", got.CloneError)
	}
	fx.pub.mu.Lock()
	defer fx.pub.mu.Unlock()
	for _, e := range fx.pub.events {
		if strings.Contains(e.CloneError, "tok123") {
			t.Errorf("event leaks credentials: %q", e.CloneError)
		}
	}
}
