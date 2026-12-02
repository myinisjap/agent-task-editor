package logretention

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

// archivePageSize is how many log rows are read per page while streaming a
// run into its archive file.
var archivePageSize = int64(1000)

var safeRunID = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
var monthRe = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}$`)

// ArchiveRelPath returns the archive file path relative to the archive dir:
// <YYYY-MM>/<run_id>.jsonl.gz, the month taken from the run's completed_at
// (UTC). The run id must be a safe token (UUID charset) so a path can never
// escape the archive dir.
func ArchiveRelPath(runID string, completedAt time.Time) (string, error) {
	if !safeRunID.MatchString(runID) {
		return "", fmt.Errorf("unsafe run id %q", runID)
	}
	return completedAt.UTC().Format("2006-01") + "/" + runID + ".jsonl.gz", nil
}

// ArchiveFullPath joins dir and rel and verifies the result stays under dir.
func ArchiveFullPath(dir, rel string) (string, error) {
	if dir == "" {
		return "", errors.New("archive dir not configured")
	}
	full := filepath.Join(dir, filepath.FromSlash(rel))
	r, err := filepath.Rel(dir, full)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) || filepath.IsAbs(r) {
		return "", fmt.Errorf("path %q escapes archive dir", rel)
	}
	return full, nil
}

// ensureDirWritable creates dir if needed and proves it is writable.
func ensureDirWritable(dir string) error {
	if dir == "" {
		return errors.New("LOG_ARCHIVE_DIR is not set")
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".writecheck-*")
	if err != nil {
		return err
	}
	name := f.Name()
	_ = f.Close()
	return os.Remove(name)
}

// archiveRecord is one JSONL line of an archive file.
type archiveRecord struct {
	ID         string `json:"id"`
	AgentRunID string `json:"agent_run_id"`
	Timestamp  string `json:"timestamp"`
	Type       string `json:"type"`
	Content    string `json:"content"`
}

// archiveRun writes all of a run's agent_logs rows to its archive file
// (temp file, fsync, atomic rename) and returns the relative path. If a file
// already exists its records are merged in (deduplicated by id); an
// unreadable existing file is an error and is never overwritten. Rows are
// NOT deleted here.
func (p *Pruner) archiveRun(ctx context.Context, runID string, completedAt time.Time) (rel string, err error) {
	rel, err = ArchiveRelPath(runID, completedAt)
	if err != nil {
		return "", err
	}
	full, err := ArchiveFullPath(p.archiveDir, rel)
	if err != nil {
		return "", err
	}
	monthDir := filepath.Dir(full)
	if err := os.MkdirAll(monthDir, 0o750); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(monthDir, runID+".*.tmp")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()

	gw := gzip.NewWriter(tmp)
	enc := json.NewEncoder(gw)
	seen := map[string]struct{}{}

	if f, oerr := os.Open(full); oerr == nil {
		merr := mergeExisting(f, enc, seen)
		_ = f.Close()
		if merr != nil {
			return "", fmt.Errorf("existing archive %s unreadable: %w", rel, merr)
		}
	} else if !errors.Is(oerr, os.ErrNotExist) {
		return "", oerr
	}

	cursor := ""
	for {
		if err = ctx.Err(); err != nil {
			return "", err
		}
		rows, qerr := p.q.ListAgentLogsForArchive(ctx, gen.ListAgentLogsForArchiveParams{
			AgentRunID: runID, ID: cursor, Limit: archivePageSize,
		})
		if qerr != nil {
			return "", qerr
		}
		for _, r := range rows {
			cursor = r.ID
			if _, dup := seen[r.ID]; dup {
				continue
			}
			seen[r.ID] = struct{}{}
			if err = enc.Encode(archiveRecord{
				ID: r.ID, AgentRunID: r.AgentRunID,
				Timestamp: r.Timestamp.UTC().Format(time.RFC3339Nano),
				Type:      r.Type, Content: r.Content,
			}); err != nil {
				return "", err
			}
		}
		if int64(len(rows)) < archivePageSize {
			break
		}
	}

	if err = gw.Close(); err != nil {
		return "", err
	}
	if err = tmp.Sync(); err != nil {
		return "", err
	}
	if err = tmp.Close(); err != nil {
		return "", err
	}
	if err = os.Rename(tmpName, full); err != nil {
		return "", err
	}
	if d, derr := os.Open(monthDir); derr == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return rel, nil
}

func mergeExisting(f *os.File, enc *json.Encoder, seen map[string]struct{}) error {
	zr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer func() { _ = zr.Close() }()
	dec := json.NewDecoder(zr)
	for {
		var rec archiveRecord
		if err := dec.Decode(&rec); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if _, dup := seen[rec.ID]; dup {
			continue
		}
		seen[rec.ID] = struct{}{}
		if err := enc.Encode(rec); err != nil {
			return err
		}
	}
}
