// Package backup implements the optional automatic local-snapshot backup
// scheduler: on a configurable interval, it writes a rotated VACUUM INTO
// snapshot of the database to a configurable directory, pruning older
// snapshots beyond a configurable retention count.
//
// This is a local-disk rotation mechanism only — it does not upload
// anywhere. For offsite/durable retention, pair it with the Litestream
// sidecar documented in docs/backup.md, or a cron job that syncs the backup
// directory to remote storage.
package backup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// filePrefix/fileSuffix delimit the scheduler's own snapshot files within
// dir, so pruning never touches files it didn't create — important if a
// user points BackupDir at a non-empty directory.
const (
	filePrefix = "agent-task-editor-"
	fileSuffix = ".db"
	// timeLayout produces lexicographically-sortable, filesystem-safe
	// timestamps (sortable by name == sortable by time).
	timeLayout = "20060102-150405"
)

// MinInterval is the minimum interval a caller is allowed to configure
// between scheduled snapshots (10 minutes). Enforced both here (as a floor
// on whatever interval/settings getter is supplied) and by the
// PUT /api/v1/backup/settings handler's request validation, so a
// misconfigured or malicious value can never make the scheduler thrash.
const MinInterval = 10 * time.Minute

// Status is the scheduler's view of its own recent history, surfaced on the
// Health page. Zero times mean "never".
type Status struct {
	LastSuccess time.Time
	LastFailure time.Time
	// LastError is a sanitised, user-safe message for LastFailure.
	LastError string
	// NextDue is when the next attempt is planned (zero before Run starts).
	NextDue  time.Time
	Interval time.Duration
	// Started is when Run began (zero if it never has).
	Started time.Time
}

// StatusStore persists the last success/failure so they survive a restart.
type StatusStore interface {
	Load(ctx context.Context) (lastSuccess, lastFailure time.Time, lastError string, err error)
	RecordSuccess(ctx context.Context, t time.Time) error
	RecordFailure(ctx context.Context, t time.Time, msg string) error
}

// SQLStatusStore is the sqlite-backed StatusStore (table backup_status).
type SQLStatusStore struct{ q *gen.Queries }

// NewSQLStatusStore wraps sqlc queries as a StatusStore.
func NewSQLStatusStore(q *gen.Queries) *SQLStatusStore { return &SQLStatusStore{q: q} }

func (s *SQLStatusStore) Load(ctx context.Context) (time.Time, time.Time, string, error) {
	row, err := s.q.GetBackupStatus(ctx)
	if err != nil {
		return time.Time{}, time.Time{}, "", err
	}
	var ok, fail time.Time
	if row.LastSuccessAt != nil {
		ok = *row.LastSuccessAt
	}
	if row.LastFailureAt != nil {
		fail = *row.LastFailureAt
	}
	return ok, fail, row.LastError, nil
}

func (s *SQLStatusStore) RecordSuccess(ctx context.Context, t time.Time) error {
	return s.q.RecordBackupSuccess(ctx, &t)
}

func (s *SQLStatusStore) RecordFailure(ctx context.Context, t time.Time, msg string) error {
	return s.q.RecordBackupFailure(ctx, gen.RecordBackupFailureParams{LastFailureAt: &t, LastError: msg})
}

const (
	defaultStartDelay = time.Minute
	defaultRetryBase  = 5 * time.Minute
	partialSuffix     = ".partial"
)

// Scheduler periodically writes a rotated snapshot of db to dir, keeping
// only the newest `keep` snapshots.
//
// interval/keep are re-read from settingsFn on every loop pass (see Run), and
// Notify wakes the loop so a settings change takes effect at once.
type Scheduler struct {
	db         *storage.DB
	dir        string
	interval   time.Duration
	keep       int
	settingsFn func() (time.Duration, int)

	store      StatusStore
	now        func() time.Time
	startDelay time.Duration
	retryBase  time.Duration
	kick       chan struct{}

	mu            sync.Mutex
	status        Status
	failures      int // consecutive failed attempts
	lastLoggedErr string
}

func newScheduler(db *storage.DB, dir string) *Scheduler {
	return &Scheduler{
		db: db, dir: dir,
		now:        time.Now,
		startDelay: defaultStartDelay,
		retryBase:  defaultRetryBase,
		kick:       make(chan struct{}, 1),
	}
}

// New creates a Scheduler that writes snapshots of db to dir every interval,
// retaining the newest keep snapshots. interval/keep are fixed for the
// lifetime of the Scheduler; use NewWithSettingsFunc for a scheduler whose
// interval/keep can change at runtime.
func New(db *storage.DB, dir string, interval time.Duration, keep int) *Scheduler {
	s := newScheduler(db, dir)
	s.interval, s.keep = interval, keep
	return s
}

// NewWithSettingsFunc creates a Scheduler that re-reads its interval/keep
// from settingsFn, so runtime changes (e.g. via PUT /api/v1/backup/settings)
// take effect without a process restart. settingsFn's returned interval is
// floored at MinInterval.
func NewWithSettingsFunc(db *storage.DB, dir string, settingsFn func() (time.Duration, int)) *Scheduler {
	s := newScheduler(db, dir)
	s.settingsFn = settingsFn
	return s
}

// SetStatusStore makes the last success/failure survive restarts. Call
// before Run.
func (s *Scheduler) SetStatusStore(st StatusStore) { s.store = st }

// Status returns a copy of the current status. In-memory only, so cheap
// enough for every Health request.
func (s *Scheduler) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// Notify wakes Run so it re-reads the settings and recomputes when the next
// snapshot is due. Never blocks.
func (s *Scheduler) Notify() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// currentSettings returns the interval/keep to use, consulting settingsFn if
// one was supplied, otherwise the fixed values from New. The interval is
// always floored at MinInterval as a last line of defense.
func (s *Scheduler) currentSettings() (time.Duration, int) {
	interval, keep := s.interval, s.keep
	if s.settingsFn != nil {
		interval, keep = s.settingsFn()
	}
	if interval < MinInterval {
		interval = MinInterval
	}
	return interval, keep
}

// retryDelay is the wait after the n-th consecutive failure (n>=1):
// retryBase doubling each time, capped at the interval.
func (s *Scheduler) retryDelay(n int, interval time.Duration) time.Duration {
	d := s.retryBase
	for i := 1; i < n && d < interval; i++ {
		d *= 2
	}
	if d > interval {
		d = interval
	}
	return d
}

// computeDue returns when the next attempt should run.
func (s *Scheduler) computeDue(interval time.Duration) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.status
	earliest := st.Started.Add(s.startDelay)
	var due time.Time
	switch {
	case !st.LastFailure.IsZero() && st.LastFailure.After(st.LastSuccess):
		due = st.LastFailure.Add(s.retryDelay(s.failures, interval))
	case st.LastSuccess.IsZero():
		due = earliest
	default:
		due = st.LastSuccess.Add(interval)
	}
	if due.Before(earliest) {
		due = earliest
	}
	s.status.NextDue = due
	s.status.Interval = interval
	return due
}

// Run writes snapshots until ctx is cancelled. Errors are recorded and
// logged, never fatal — a bad backup destination (e.g. disk full) must not
// take down the process.
//
// The first attempt is based on the age of the newest snapshot already in
// dir (or the persisted last success): if one is due it runs shortly after
// start instead of waiting a full interval. A failed attempt is retried with
// backoff, and the same error is logged only once.
func (s *Scheduler) Run(ctx context.Context) {
	s.cleanupPartials()
	s.mu.Lock()
	s.status.Started = s.now()
	s.mu.Unlock()
	s.loadHistory(ctx)

	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		interval, _ := s.currentSettings()
		due := s.computeDue(interval)
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		wait := due.Sub(s.now())
		if wait < 0 {
			wait = 0
		}
		timer.Reset(wait)
		select {
		case <-ctx.Done():
			return
		case <-s.kick:
		case <-timer.C:
			s.attempt(ctx)
		}
	}
}

// loadHistory seeds the status from the store and the snapshots on disk.
func (s *Scheduler) loadHistory(ctx context.Context) {
	var ok, fail time.Time
	var msg string
	if s.store != nil {
		var err error
		ok, fail, msg, err = s.store.Load(ctx)
		if err != nil {
			slog.Warn("backup: could not load saved status", "err", err)
		}
	}
	if newest := s.newestSnapshotTime(); newest.After(ok) {
		ok = newest
	}
	s.mu.Lock()
	s.status.LastSuccess, s.status.LastFailure, s.status.LastError = ok, fail, msg
	if fail.After(ok) {
		s.failures = 1
	}
	s.mu.Unlock()
}

// attempt runs one snapshot and records the outcome.
func (s *Scheduler) attempt(ctx context.Context) {
	s.cleanupPartials()
	err := s.RunOnce(ctx)
	if ctx.Err() != nil {
		return // shutting down; not a backup failure
	}
	now := s.now()
	if err == nil {
		s.mu.Lock()
		recovered := s.failures > 0
		s.status.LastSuccess = now
		s.failures = 0
		s.lastLoggedErr = ""
		s.mu.Unlock()
		if s.store != nil {
			if serr := s.store.RecordSuccess(ctx, now); serr != nil {
				slog.Warn("backup: could not save status", "err", serr)
			}
		}
		if recovered {
			slog.Info("backup recovered")
		}
		return
	}
	msg := sanitizeErr(err)
	s.mu.Lock()
	s.status.LastFailure = now
	s.status.LastError = msg
	s.failures++
	first := msg != s.lastLoggedErr
	s.lastLoggedErr = msg
	s.mu.Unlock()
	if s.store != nil {
		if serr := s.store.RecordFailure(ctx, now, msg); serr != nil {
			slog.Warn("backup: could not save status", "err", serr)
		}
	}
	if first {
		slog.Error("backup: scheduled snapshot failed", "err", err)
	} else {
		slog.Debug("backup: scheduled snapshot failed again", "err", err)
	}
}

// sanitizeErr maps an error to a message that is safe to store and show:
// known causes get a plain description, anything else a generic one (the
// full error goes only to the server log).
func sanitizeErr(err error) string {
	low := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, syscall.ENOSPC), strings.Contains(low, "disk is full"), strings.Contains(low, "no space left"):
		return "disk is full"
	case errors.Is(err, syscall.EROFS), strings.Contains(low, "read-only file system"):
		return "backup directory is read-only"
	case errors.Is(err, os.ErrPermission), errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM), strings.Contains(low, "permission denied"):
		return "permission denied writing to the backup directory"
	case errors.Is(err, syscall.ENOENT), errors.Is(err, syscall.ENOTDIR), strings.Contains(low, "not a directory"), strings.Contains(low, "unable to open database file"):
		return "backup directory path is invalid or cannot be created"
	}
	return "snapshot failed (see server log)"
}

// RunOnce writes one timestamped snapshot to dir and prunes old snapshots
// beyond the retention count. The snapshot is written under a ".partial"
// name and renamed into place, so a failed write never leaves a file that
// looks like a good snapshot.
func (s *Scheduler) RunOnce(ctx context.Context) error {
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return fmt.Errorf("create backup dir: %w", err)
	}

	// VACUUM INTO refuses to overwrite an existing file. A same-second
	// collision is only realistically possible if RunOnce is invoked twice
	// in rapid succession (e.g. manual triggers/tests) — disambiguate by
	// appending an incrementing suffix rather than failing outright.
	base := s.now().UTC().Format(timeLayout)
	name := filePrefix + base + fileSuffix
	dst := filepath.Join(s.dir, name)
	for i := 2; fileExists(dst); i++ {
		name = fmt.Sprintf("%s%s-%d%s", filePrefix, base, i, fileSuffix)
		dst = filepath.Join(s.dir, name)
	}

	tmp := dst + partialSuffix
	_ = os.Remove(tmp)
	if err := s.db.Backup(ctx, tmp); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("backup: %w", err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("finalize backup: %w", err)
	}
	slog.Info("backup written", "path", dst)

	_, keep := s.currentSettings()
	if err := s.prune(keep); err != nil {
		slog.Error("backup: prune old snapshots failed", "err", err)
	}
	return nil
}

// cleanupPartials removes leftover temp files from an interrupted or failed
// snapshot.
func (s *Scheduler) cleanupPartials() {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		n := e.Name()
		if !e.IsDir() && strings.HasPrefix(n, filePrefix) && strings.HasSuffix(n, fileSuffix+partialSuffix) {
			_ = os.Remove(filepath.Join(s.dir, n))
		}
	}
}

// newestSnapshotTime returns the time of the newest snapshot of our own in
// dir, parsed from its name (falling back to the file's mtime), or zero.
func (s *Scheduler) newestSnapshotTime() time.Time {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return time.Time{}
	}
	var newest time.Time
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasPrefix(n, filePrefix) || !strings.HasSuffix(n, fileSuffix) {
			continue
		}
		stamp := strings.TrimSuffix(strings.TrimPrefix(n, filePrefix), fileSuffix)
		if len(stamp) > len(timeLayout) {
			stamp = stamp[:len(timeLayout)] // drop a "-N" collision suffix
		}
		t, perr := time.ParseInLocation(timeLayout, stamp, time.UTC)
		if perr != nil {
			info, ierr := e.Info()
			if ierr != nil {
				continue
			}
			t = info.ModTime()
		}
		if t.After(newest) {
			newest = t
		}
	}
	return newest
}

// prune keeps only the newest `keep` snapshots matching this scheduler's own
// naming pattern in dir, deleting the rest. Files that don't match the
// pattern (e.g. a user's own files in a shared directory) are never touched.
func (s *Scheduler) prune(keep int) error {
	if keep <= 0 {
		return nil
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return fmt.Errorf("read backup dir: %w", err)
	}

	var names []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		n := e.Name()
		if strings.HasPrefix(n, filePrefix) && strings.HasSuffix(n, fileSuffix) {
			names = append(names, n)
		}
	}
	if len(names) <= keep {
		return nil
	}

	// Names embed a sortable timestamp, so lexicographic sort == chronological.
	sort.Strings(names)
	toDelete := names[:len(names)-keep]
	for _, n := range toDelete {
		path := filepath.Join(s.dir, n)
		if err := os.Remove(path); err != nil {
			slog.Warn("backup: failed to prune old snapshot", "path", path, "err", err)
		}
	}
	return nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
