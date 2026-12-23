package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
)

type fakeStore struct {
	mu          sync.Mutex
	ok, fail    time.Time
	msg         string
	successes   int
	failures    int
	failMsgSeen []string
}

func (f *fakeStore) Load(context.Context) (time.Time, time.Time, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ok, f.fail, f.msg, nil
}
func (f *fakeStore) RecordSuccess(_ context.Context, t time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ok = t
	f.successes++
	return nil
}
func (f *fakeStore) RecordFailure(_ context.Context, t time.Time, m string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail, f.msg = t, m
	f.failures++
	f.failMsgSeen = append(f.failMsgSeen, m)
	return nil
}

func testDB(t *testing.T) *storage.DB {
	t.Helper()
	db, err := storage.Open(filepath.Join(t.TempDir(), "src.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func snapshotName(at time.Time) string {
	return filePrefix + at.UTC().Format(timeLayout) + fileSuffix
}

func dbFiles(t *testing.T, dir string) (good, partial []string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		switch {
		case strings.HasSuffix(e.Name(), partialSuffix):
			partial = append(partial, e.Name())
		case strings.HasSuffix(e.Name(), fileSuffix):
			good = append(good, e.Name())
		}
	}
	return
}

func TestFailureThenSuccess(t *testing.T) {
	db := testDB(t)
	root := t.TempDir()
	// A regular file where the directory should be makes every attempt fail.
	blocker := filepath.Join(root, "blocked")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(blocker, "sub")

	s := New(db, dir, time.Hour, 3)
	s.startDelay = 10 * time.Millisecond
	s.retryBase = 20 * time.Millisecond
	st := &fakeStore{}
	s.SetStatusStore(st)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)

	waitFor(t, "failure recorded", func() bool { return s.Status().LastError != "" })
	got := s.Status()
	if got.LastFailure.IsZero() || !got.LastSuccess.IsZero() {
		t.Fatalf("unexpected status %+v", got)
	}
	if strings.Contains(got.LastError, blocker) {
		t.Errorf("error leaks path: %q", got.LastError)
	}
	// Repeated failures retry well before the full interval.
	waitFor(t, "second failure", func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.failures >= 2
	})

	// Fix the problem: remove the blocking file so the dir can be created.
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "success", func() bool { return s.Status().LastSuccess.After(s.Status().LastFailure) })
	if st.successes != 1 {
		t.Errorf("successes = %d", st.successes)
	}
	good, partial := dbFiles(t, dir)
	if len(good) != 1 || len(partial) != 0 {
		t.Errorf("good=%v partial=%v", good, partial)
	}
}

func TestSanitizeErr(t *testing.T) {
	cases := map[string]error{
		"disk is full":                                          fmt.Errorf("x: %w", syscall.ENOSPC),
		"backup directory is read-only":                         syscall.EROFS,
		"permission denied writing to the backup directory":     os.ErrPermission,
		"backup directory path is invalid or cannot be created": syscall.ENOENT,
	}
	for want, err := range cases {
		if got := sanitizeErr(err); got != want {
			t.Errorf("sanitizeErr(%v) = %q, want %q", err, got, want)
		}
	}
	got := sanitizeErr(errors.New("dial token=abc123 secret"))
	if strings.Contains(got, "abc123") || strings.Contains(got, "token") {
		t.Errorf("leaks: %q", got)
	}
	if got := sanitizeErr(errors.New("database or disk is full")); got != "disk is full" {
		t.Errorf("sqlite full: %q", got)
	}
}

func TestPartialFiles(t *testing.T) {
	db := testDB(t)
	dir := t.TempDir()
	s := New(db, dir, time.Hour, 1)

	// A stale partial from a crashed run is never counted as a snapshot.
	stale := filepath.Join(dir, snapshotName(time.Now().Add(-time.Minute))+partialSuffix)
	if err := os.WriteFile(stale, []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !s.newestSnapshotTime().IsZero() {
		t.Error("partial counted as a snapshot")
	}
	s.cleanupPartials()
	if _, partial := dbFiles(t, dir); len(partial) != 0 {
		t.Errorf("partials remain: %v", partial)
	}

	if err := s.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	good, partial := dbFiles(t, dir)
	if len(good) != 1 || len(partial) != 0 {
		t.Errorf("good=%v partial=%v", good, partial)
	}

	// A failed snapshot (source DB closed) leaves nothing behind.
	bad := testDB(t)
	_ = bad.Close()
	dir2 := t.TempDir()
	s2 := New(bad, dir2, time.Hour, 1)
	if err := s2.RunOnce(context.Background()); err == nil {
		t.Fatal("expected failure")
	}
	good, partial = dbFiles(t, dir2)
	if len(good) != 0 || len(partial) != 0 {
		t.Errorf("leftovers after failure: %v %v", good, partial)
	}
}

func TestRestart_OldSnapshotRunsSoon(t *testing.T) {
	db := testDB(t)
	dir := t.TempDir()
	interval := time.Hour
	old := time.Now().Add(-2 * interval)
	if err := os.WriteFile(filepath.Join(dir, snapshotName(old)), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(db, dir, interval, 5)
	s.startDelay = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	waitFor(t, "catch-up backup", func() bool { return s.Status().LastSuccess.After(old.Add(interval)) })
}

func TestRestart_RecentSnapshotWaits(t *testing.T) {
	db := testDB(t)
	dir := t.TempDir()
	interval := time.Hour
	recent := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	if err := os.WriteFile(filepath.Join(dir, snapshotName(recent)), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(db, dir, interval, 5)
	s.startDelay = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	waitFor(t, "next due computed", func() bool { return !s.Status().NextDue.IsZero() })
	time.Sleep(100 * time.Millisecond)
	st := s.Status()
	if !st.LastSuccess.Equal(recent) {
		t.Errorf("LastSuccess = %v, want %v (no new run)", st.LastSuccess, recent)
	}
	if !st.NextDue.Equal(recent.Add(interval)) {
		t.Errorf("NextDue = %v, want %v", st.NextDue, recent.Add(interval))
	}
	if good, _ := dbFiles(t, dir); len(good) != 1 {
		t.Errorf("unexpected new snapshot: %v", good)
	}
}

func TestRestart_PersistedSuccessUsed(t *testing.T) {
	db := testDB(t)
	dir := t.TempDir()
	s := New(db, dir, time.Hour, 5)
	s.startDelay = 10 * time.Millisecond
	recent := time.Now().Add(-5 * time.Minute)
	s.SetStatusStore(&fakeStore{ok: recent, fail: recent.Add(-time.Hour), msg: "old"})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	waitFor(t, "due", func() bool { return !s.Status().NextDue.IsZero() })
	if !s.Status().NextDue.Equal(recent.Add(time.Hour)) {
		t.Errorf("NextDue = %v", s.Status().NextDue)
	}
}

func TestSettingChangedWhileWaiting(t *testing.T) {
	db := testDB(t)
	dir := t.TempDir()
	var mu sync.Mutex
	interval := 24 * time.Hour
	s := NewWithSettingsFunc(db, dir, func() (time.Duration, int) {
		mu.Lock()
		defer mu.Unlock()
		return interval, 5
	})
	s.startDelay = 10 * time.Millisecond
	// Pretend the last backup was 2h ago: not due on a 24h interval.
	last := time.Now().Add(-2 * time.Hour)
	s.SetStatusStore(&fakeStore{ok: last})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	waitFor(t, "due computed", func() bool { return !s.Status().NextDue.IsZero() })
	if s.Status().Interval != 24*time.Hour {
		t.Fatalf("interval = %v", s.Status().Interval)
	}

	mu.Lock()
	interval = time.Hour
	mu.Unlock()
	s.Notify()
	waitFor(t, "backup after shortening interval", func() bool { return s.Status().LastSuccess.After(last) })
	if s.Status().Interval != time.Hour {
		t.Errorf("interval = %v", s.Status().Interval)
	}
}

func TestRetryDelayBackoff(t *testing.T) {
	s := New(nil, "", time.Hour, 1)
	s.retryBase = 5 * time.Minute
	want := []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 40 * time.Minute, time.Hour, time.Hour}
	for i, w := range want {
		if got := s.retryDelay(i+1, time.Hour); got != w {
			t.Errorf("retryDelay(%d) = %v, want %v", i+1, got, w)
		}
	}
}

func TestSameErrorLoggedOnce(t *testing.T) {
	db := testDB(t)
	root := t.TempDir()
	blocker := filepath.Join(root, "f")
	_ = os.WriteFile(blocker, []byte("x"), 0o600)
	s := New(db, filepath.Join(blocker, "d"), time.Hour, 1)
	s.attempt(context.Background())
	first := s.lastLoggedErr
	if first == "" {
		t.Fatal("expected a logged error")
	}
	s.attempt(context.Background())
	if s.lastLoggedErr != first || s.failures != 2 {
		t.Errorf("lastLoggedErr=%q failures=%d", s.lastLoggedErr, s.failures)
	}
}
