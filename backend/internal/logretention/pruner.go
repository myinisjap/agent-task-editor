// Package logretention implements the optional periodic pruning of
// agent_logs rows for runs in a terminal status, bounding SQLite growth on
// long-lived boards. The active run's logs and the WS replay path are never
// touched because the DELETE predicate only matches runs with a non-null
// completed_at in a terminal status (completed/failed/waiting_human).
//
// Settings (retention days / run interval) are DB-backed
// (log_retention_settings, seeded from config.Defaults()'
// LogRetentionDays/LogRetentionInterval on first migration) and editable at
// runtime via PUT /api/v1/log-retention/settings (or the Health page),
// without a restart — see NewWithSettingsFunc. The env vars
// LOG_RETENTION_DAYS/LOG_RETENTION_INTERVAL now only seed the settings row's
// initial values (and serve as a fallback if the DB read fails); they are no
// longer the live source of truth. Defaults to 30 days; 0 disables.
//
// Optional archiving: when archive_enabled is set, each run's logs are first
// written to <LOG_ARCHIVE_DIR>/<YYYY-MM>/<run_id>.jsonl.gz (temp file, fsync,
// atomic rename, merged with any existing file) and only then deleted from
// the DB; if the dir is unset or unwritable nothing is deleted. Archive files
// themselves expire archive_retention_days after logs_archived_at (0 = keep
// forever), independent of whether archiving is still enabled.
//
// Design revision retention: the same tick also trims old design revisions
// (design.PruneRevisions): the newest DesignRevisionsKeep revisions per design
// task stay in full, older ones keep only markdown artifacts. 0 disables it.
// It does not depend on Days or on archiving.
package logretention

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/design"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// MinInterval is the minimum interval a caller is allowed to configure
// between scheduled prune runs (1 minute). Enforced both here (as a floor
// on whatever interval/settings getter is supplied) and by the
// PUT /api/v1/log-retention/settings handler's request validation, so a
// misconfigured or malicious value can never make the pruner thrash.
const MinInterval = 1 * time.Minute

// Settings is the effective pruner configuration for one run.
type Settings struct {
	// Days is how long raw agent_logs rows stay in the DB (0 disables).
	Days int
	// Interval between scheduled runs (floored at MinInterval).
	Interval time.Duration
	// ArchiveEnabled dumps logs to gzipped JSONL files before deleting rows.
	ArchiveEnabled bool
	// ArchiveRetentionDays is how long archive files are kept, counted from
	// agent_runs.logs_archived_at (0 = forever).
	ArchiveRetentionDays int
	// DesignRevisionsKeep is how many newest revisions per design task keep
	// all artifacts; older ones keep only markdown (0 disables).
	DesignRevisionsKeep int
}

// batchSize bounds how many runs are listed per query while archiving or
// expiring, so a large backlog is never loaded at once.
var batchSize = int64(50)

// Pruner periodically archives (optionally) and deletes agent_logs rows for
// runs in a terminal status whose completed_at is older than `days` days ago,
// and expires old archive files.
type Pruner struct {
	q          *gen.Queries
	archiveDir string
	fixed      Settings
	settingsFn func() Settings
	now        func() time.Time // injectable for tests

	designRejectedDir string
}

// SetDesignRejectedDir enables sweeping of retained rejected design output.
func (p *Pruner) SetDesignRejectedDir(dir string) { p.designRejectedDir = dir }

// New creates a Pruner with fixed days/interval and archiving disabled. A
// days value of 0 (or negative) disables pruning: RunOnce is a no-op.
func New(q *gen.Queries, days int, interval time.Duration) *Pruner {
	return &Pruner{q: q, fixed: Settings{Days: days, Interval: interval}, now: time.Now}
}

// NewWithSettingsFunc creates a Pruner that re-reads its settings from fn
// before every run, so runtime changes (PUT /api/v1/log-retention/settings)
// take effect without a restart. archiveDir is LOG_ARCHIVE_DIR (may be "").
func NewWithSettingsFunc(q *gen.Queries, archiveDir string, fn func() Settings) *Pruner {
	return &Pruner{q: q, archiveDir: archiveDir, settingsFn: fn, now: time.Now}
}

// currentSettings returns the settings for the next run; Interval is always
// floored at MinInterval.
func (p *Pruner) currentSettings() Settings {
	s := p.fixed
	if p.settingsFn != nil {
		s = p.settingsFn()
	}
	if s.Interval < MinInterval {
		s.Interval = MinInterval
	}
	return s
}

// Run ticks on the configured interval until ctx is cancelled, calling
// RunOnce each tick. Errors are logged, never fatal.
//
// Uses a time.Timer (re-armed each iteration with the latest interval from
// currentSettings) rather than a time.Ticker, so a settings change made
// mid-wait via PUT /api/v1/log-retention/settings is picked up on the very
// next tick instead of only after the process restarts.
func (p *Pruner) Run(ctx context.Context) {
	interval := p.currentSettings().Interval
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if err := p.RunOnce(ctx); err != nil {
				slog.Error("logretention: prune failed", "err", err)
			}
			timer.Reset(p.currentSettings().Interval)
		}
	}
}

// RunOnce archives (when enabled) and deletes agent_logs rows for terminal
// runs older than the retention days, then expires old archive files. Exported
// so it is directly testable without waiting on the ticker.
//
// When archiving is enabled but the archive dir is unset or unwritable,
// nothing is deleted (data is never lost) and an error is logged.
func (p *Pruner) RunOnce(ctx context.Context) error {
	s := p.currentSettings()
	var errs []error
	if p.designRejectedDir != "" {
		n, err := design.SweepRejected(ctx, p.q, p.designRejectedDir, design.RejectedMaxAge)
		if n > 0 {
			slog.Info("logretention: swept retained rejected design output", "removed", n)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("sweep rejected design output: %w", err))
		}
	}
	if s.Days <= 0 && s.ArchiveRetentionDays <= 0 && s.DesignRevisionsKeep <= 0 {
		return errors.Join(errs...)
	}
	if err := p.pruneLogs(ctx, s); err != nil {
		errs = append(errs, err)
	}
	if s.DesignRevisionsKeep > 0 {
		revs, arts, err := design.PruneRevisions(ctx, p.q, s.DesignRevisionsKeep, batchSize)
		if revs > 0 {
			slog.Info("logretention: pruned old design revision artifacts", "revisions", revs, "artifacts", arts, "keep", s.DesignRevisionsKeep)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("prune design revisions: %w", err))
		}
	}
	return errors.Join(errs...)
}

// pruneLogs handles agent_logs archiving/deletion and archive expiry.
func (p *Pruner) pruneLogs(ctx context.Context, s Settings) error {
	now := p.now().UTC()

	if s.Days > 0 {
		cutoff := now.AddDate(0, 0, -s.Days)
		if !s.ArchiveEnabled {
			n, err := p.q.DeleteOldAgentLogs(ctx, &cutoff)
			if err != nil {
				return fmt.Errorf("delete old agent logs: %w", err)
			}
			if n > 0 {
				slog.Info("logretention: pruned old agent logs", "deleted", n, "retention_days", s.Days)
			}
		} else if err := ensureDirWritable(p.archiveDir); err != nil {
			slog.Error("logretention: archiving enabled but LOG_ARCHIVE_DIR unset/unwritable; SKIPPING log deletion to avoid data loss",
				"dir", p.archiveDir, "err", err)
		} else if err := p.archiveAndDelete(ctx, cutoff, s.Days); err != nil {
			return err
		}
	}

	if s.ArchiveRetentionDays > 0 && p.archiveDir != "" {
		if err := p.expireArchives(ctx, now.AddDate(0, 0, -s.ArchiveRetentionDays)); err != nil {
			return err
		}
	}
	return nil
}

func (p *Pruner) archiveAndDelete(ctx context.Context, cutoff time.Time, days int) error {
	var runs, rows, failures int64
	cursor := ""
	for {
		batch, err := p.q.ListArchivableRuns(ctx, gen.ListArchivableRunsParams{
			CompletedAt: &cutoff, ID: cursor, Limit: batchSize,
		})
		if err != nil {
			return fmt.Errorf("list archivable runs: %w", err)
		}
		for _, r := range batch {
			if err := ctx.Err(); err != nil {
				return err
			}
			cursor = r.ID
			if r.CompletedAt == nil {
				continue
			}
			rel, err := p.archiveRun(ctx, r.ID, *r.CompletedAt)
			if err != nil {
				failures++
				slog.Error("logretention: archiving run logs failed; keeping rows", "run_id", r.ID, "err", err)
				continue
			}
			n, err := p.q.DeleteAgentLogsForRun(ctx, r.ID)
			if err != nil {
				failures++
				slog.Error("logretention: deleting archived log rows failed", "run_id", r.ID, "err", err)
				continue
			}
			if err := p.q.SetAgentRunLogsArchived(ctx, gen.SetAgentRunLogsArchivedParams{ID: r.ID, LogsArchivePath: &rel}); err != nil {
				failures++
				slog.Error("logretention: recording archive marker failed", "run_id", r.ID, "err", err)
				continue
			}
			runs++
			rows += n
		}
		if int64(len(batch)) < batchSize {
			break
		}
	}
	if runs > 0 || failures > 0 {
		slog.Info("logretention: archived and pruned agent logs", "runs", runs, "rows_deleted", rows, "failures", failures, "retention_days", days)
	}
	return nil
}

// expireArchives deletes archive files whose logs_archived_at is older than
// cutoff, clears the run's archived marker, and removes empty month dirs.
func (p *Pruner) expireArchives(ctx context.Context, cutoff time.Time) error {
	var expired, failures int64
	cursor := ""
	for {
		batch, err := p.q.ListExpiredLogArchives(ctx, gen.ListExpiredLogArchivesParams{
			LogsArchivedAt: &cutoff, ID: cursor, Limit: batchSize,
		})
		if err != nil {
			return fmt.Errorf("list expired log archives: %w", err)
		}
		for _, r := range batch {
			if err := ctx.Err(); err != nil {
				return err
			}
			cursor = r.ID
			rel := ""
			if r.CompletedAt != nil {
				rel, _ = ArchiveRelPath(r.ID, *r.CompletedAt)
			}
			if rel == "" && r.LogsArchivePath != nil {
				if safe, ok := validStoredRel(r.ID, *r.LogsArchivePath); ok {
					rel = safe
				}
			}
			if rel != "" {
				full, err := ArchiveFullPath(p.archiveDir, rel)
				if err == nil {
					if rerr := os.Remove(full); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
						failures++
						slog.Error("logretention: removing expired archive failed", "run_id", r.ID, "err", rerr)
						continue
					}
					_ = os.Remove(filepath.Dir(full)) // only succeeds when empty
				}
			}
			if err := p.q.ClearAgentRunLogsArchived(ctx, r.ID); err != nil {
				failures++
				slog.Error("logretention: clearing archive marker failed", "run_id", r.ID, "err", err)
				continue
			}
			expired++
		}
		if int64(len(batch)) < batchSize {
			break
		}
	}
	if expired > 0 || failures > 0 {
		slog.Info("logretention: expired log archives", "archives", expired, "failures", failures)
	}
	return nil
}

// validStoredRel accepts a stored relative path only if it has the exact
// <YYYY-MM>/<runID>.jsonl.gz shape.
func validStoredRel(runID, rel string) (string, bool) {
	parts := strings.Split(rel, "/")
	if len(parts) != 2 || !monthRe.MatchString(parts[0]) || parts[1] != runID+".jsonl.gz" || !safeRunID.MatchString(runID) {
		return "", false
	}
	return rel, true
}
