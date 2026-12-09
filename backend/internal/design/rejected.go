package design

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// Rejected design output is kept per task under <root>/<task_id>/ so the
// retry run can fix it in place instead of rebuilding it. An empty root
// disables the feature everywhere.

// RejectedMaxAge is the backstop after which a retained copy is swept.
const RejectedMaxAge = 30 * 24 * time.Hour

const rejectedTmpPrefix = ".tmp-"

func validTaskSegment(id string) bool {
	return id != "" && id != "." && id != ".." && filepath.Base(id) == id && !strings.Contains(id, "..") && !strings.ContainsAny(id, "/\\\x00") && !strings.HasPrefix(id, ".")
}

// RejectedDir returns the retained dir for a task, or "" if disabled/invalid.
func RejectedDir(root, taskID string) string {
	if root == "" || !validTaskSegment(taskID) {
		return ""
	}
	return filepath.Join(root, filepath.Base(taskID))
}

// existingRejectedDir resolves the retained dir by matching taskID against the
// directory's real entries, so the returned path is built from filesystem
// names rather than the caller-supplied id (which may come from a request).
func existingRejectedDir(root, taskID string) string {
	if root == "" || !validTaskSegment(taskID) {
		return ""
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	for _, e := range ents {
		if e.IsDir() && e.Name() == taskID {
			return filepath.Join(root, e.Name())
		}
	}
	return ""
}

// HasRejected reports whether a retained copy exists for the task.
func HasRejected(root, taskID string) bool {
	dir := existingRejectedDir(root, taskID)
	if dir == "" {
		return false
	}
	st, err := os.Lstat(dir)
	return err == nil && st.IsDir()
}

// RemoveRejected deletes the retained copy (no-op when disabled).
func RemoveRejected(root, taskID string) error {
	dir := existingRejectedDir(root, taskID)
	if dir == "" {
		return nil
	}
	return os.RemoveAll(dir)
}

// ListRejected returns the task ids that have a retained copy.
func ListRejected(root string) ([]string, error) {
	if root == "" {
		return nil, nil
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var ids []string
	for _, e := range ents {
		if e.IsDir() && validTaskSegment(e.Name()) {
			ids = append(ids, e.Name())
		}
	}
	return ids, nil
}

// RetainRejected copies src (a rejected DESIGN_OUT) to root/<taskID>,
// replacing any earlier copy. Symlinks and other non-regular entries are
// skipped, never followed. Output over lim, or with no regular files to
// keep, is not retained: (false, nil), and any earlier copy is removed.
// Extension/path rules are deliberately not applied: the output was rejected
// and the agent has to be able to fix it.
func RetainRejected(src, root, taskID string, lim Limits) (kept bool, err error) {
	final := RejectedDir(root, taskID)
	if final == "" {
		return false, fmt.Errorf("retain rejected design: invalid root or task id")
	}
	// An older copy is stale once a newer attempt was rejected, so it must not
	// survive when the new one can't be kept.
	defer func() {
		if !kept {
			_ = os.RemoveAll(final)
		}
	}()
	type entry struct {
		rel string
		dir bool
	}
	var entries []entry
	var files int
	var total int64
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == src {
			return nil
		}
		rel, rerr := filepath.Rel(src, p)
		if rerr != nil {
			return rerr
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		switch {
		case d.IsDir():
			entries = append(entries, entry{rel, true})
		case d.Type().IsRegular():
			info, ierr := d.Info()
			if ierr != nil {
				return ierr
			}
			files++
			total += info.Size()
			if files > lim.MaxFiles || info.Size() > lim.MaxFileBytes || total > lim.MaxTotalBytes {
				return errOverLimit
			}
			entries = append(entries, entry{rel, false})
		}
		return nil
	})
	if errors.Is(err, errOverLimit) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Nothing worth fixing in place: an empty copy would override the
	// revision prefill on the retry with an empty DESIGN_OUT.
	if files == 0 {
		return false, nil
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return false, err
	}
	tmp, err := os.MkdirTemp(root, rejectedTmpPrefix)
	if err != nil {
		return false, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(tmp)
		}
	}()
	if err := os.Chmod(tmp, 0o755); err != nil {
		return false, err
	}
	var copied int64
	for _, e := range entries {
		dst := filepath.Join(tmp, e.rel)
		if e.dir {
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return false, err
			}
			continue
		}
		n, err := copyRegular(filepath.Join(src, e.rel), dst, lim.MaxFileBytes)
		if err != nil {
			return false, err
		}
		if copied += n; copied > lim.MaxTotalBytes {
			return false, nil
		}
	}
	if err := os.RemoveAll(final); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, final); err != nil {
		return false, err
	}
	ok = true
	return true, nil
}

var errOverLimit = errors.New("over limit")

// copyRegular copies one regular file (never a symlink) to dst with mode 0644.
func copyRegular(src, dst string, maxBytes int64) (int64, error) {
	f, err := os.OpenFile(src, os.O_RDONLY|noFollowFlag, 0)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if !st.Mode().IsRegular() {
		return 0, nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return 0, err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(f, maxBytes+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return n, err
	}
	if n > maxBytes {
		return n, errors.New("file grew beyond limit during copy")
	}
	return n, os.Chmod(dst, 0o644)
}

// SweepRejected removes retained copies that can no longer be used: the task
// is gone, archived, approved, or in a terminal label; or the copy is older
// than maxAge. Stale temp dirs are removed too. Returns the number removed.
func SweepRejected(ctx context.Context, q *gen.Queries, root string, maxAge time.Duration) (int, error) {
	if root == "" {
		return 0, nil
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	now := time.Now()
	terminal := map[string]map[string]bool{}
	removed := 0
	var errs []error
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		name := e.Name()
		p := filepath.Join(root, name)
		info, ierr := e.Info()
		old := ierr == nil && maxAge > 0 && now.Sub(info.ModTime()) > maxAge
		if strings.HasPrefix(name, rejectedTmpPrefix) {
			if ierr == nil && now.Sub(info.ModTime()) > time.Hour {
				if os.RemoveAll(p) == nil {
					removed++
				}
			}
			continue
		}
		if !validTaskSegment(name) {
			continue
		}
		drop := old
		if !drop {
			t, terr := q.GetTask(ctx, name)
			switch {
			case errors.Is(terr, sql.ErrNoRows):
				drop = true
			case terr != nil:
				errs = append(errs, terr)
				continue
			case t.Archived != 0:
				drop = true
			default:
				if aps, aerr := q.ListDesignApprovals(ctx, name); aerr == nil && len(aps) > 0 {
					drop = true
				} else if aerr != nil {
					errs = append(errs, aerr)
				}
				if !drop {
					set, ok := terminal[t.WorkflowID]
					if !ok {
						set = map[string]bool{}
						if labels, lerr := q.ListWorkflowLabels(ctx, t.WorkflowID); lerr == nil {
							for _, l := range labels {
								if l.IsTerminal != 0 {
									set[l.Name] = true
								}
							}
						}
						terminal[t.WorkflowID] = set
					}
					drop = set[t.Label]
				}
			}
		}
		if drop {
			if rerr := os.RemoveAll(p); rerr != nil {
				errs = append(errs, rerr)
			} else {
				removed++
			}
		}
	}
	return removed, errors.Join(errs...)
}
