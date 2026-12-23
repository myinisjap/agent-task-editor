package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
)

// runDBTool implements `server db <snapshot|check|restore|rollback>`, used by
// run.sh/dev.sh backup and restore. Results go to stdout as key=value lines.
// It must never open the database through storage.Open (that migrates).
func runDBTool(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "usage: server db snapshot <dst> | check <file> | restore --staged <file> | rollback --safety-dir <dir>")
		return 2
	}
	fs := flag.NewFlagSet("db "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbFlag := fs.String("db", "", "database path (default $DB_PATH or /data/agent-task-editor.db)")
	staged := fs.String("staged", "", "restore: staged snapshot file (same directory as the db)")
	safety := fs.String("safety-dir", "", "restore/rollback: safety copy directory")
	chown := fs.String("chown", "", "restore: uid:gid for the restored file (default: owner of the db directory, or PUID:PGID)")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	dbPath := *dbFlag
	if dbPath == "" {
		dbPath = os.Getenv("DB_PATH")
	}
	if dbPath == "" {
		dbPath = "/data/agent-task-editor.db"
	}
	fail := func(err error) int { _, _ = fmt.Fprintln(stderr, "error:", err); return 1 }
	ctx := context.Background()

	switch args[0] {
	case "snapshot":
		if fs.NArg() != 1 {
			return fail(fmt.Errorf("usage: db snapshot <dst>"))
		}
		if err := storage.SnapshotFile(ctx, dbPath, fs.Arg(0)); err != nil {
			return fail(err)
		}
		_, _ = fmt.Fprintln(stdout, "ok")
	case "check":
		if fs.NArg() != 1 {
			return fail(fmt.Errorf("usage: db check <file>"))
		}
		res, err := storage.CheckFile(fs.Arg(0))
		if err != nil {
			return fail(err)
		}
		_, _ = fmt.Fprintf(stdout, "schema_version=%d\nbinary_version=%d\ntasks=%d\nok\n", res.SchemaVersion, res.BinaryVersion, res.Tasks)
	case "restore":
		if *staged == "" {
			return fail(fmt.Errorf("--staged is required"))
		}
		dir := *safety
		if dir == "" {
			dir = filepath.Join(filepath.Dir(dbPath), "restore-safety-"+time.Now().UTC().Format("20060102T150405Z"))
		}
		uid, gid, err := restoreOwner(*chown, dbPath)
		if err != nil {
			return fail(err)
		}
		_, _ = fmt.Fprintf(stdout, "safety_dir=%s\n", dir)
		if err := storage.RestoreFile(dbPath, *staged, dir, uid, gid); err != nil {
			return fail(err)
		}
		_, _ = fmt.Fprintln(stdout, "ok")
	case "rollback":
		if *safety == "" {
			return fail(fmt.Errorf("--safety-dir is required"))
		}
		if err := storage.RollbackFromSafety(dbPath, *safety); err != nil {
			return fail(err)
		}
		_, _ = fmt.Fprintln(stdout, "ok")
	default:
		return fail(fmt.Errorf("unknown db subcommand %q", args[0]))
	}
	return 0
}

// restoreOwner resolves the uid/gid for the restored file: --chown, else the
// db directory's owner, else (when that is root) PUID:PGID, else -1 (leave).
func restoreOwner(flagVal, dbPath string) (int, int, error) {
	if flagVal != "" {
		u, g, ok := strings.Cut(flagVal, ":")
		uid, e1 := strconv.Atoi(u)
		gid, e2 := strconv.Atoi(g)
		if !ok || e1 != nil || e2 != nil {
			return 0, 0, fmt.Errorf("--chown must be uid:gid")
		}
		return uid, gid, nil
	}
	st, err := os.Stat(filepath.Dir(dbPath))
	if err != nil {
		return -1, -1, nil
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return -1, -1, nil
	}
	uid, gid := int(s.Uid), int(s.Gid)
	if uid == 0 {
		pu, e1 := strconv.Atoi(os.Getenv("PUID"))
		pg, e2 := strconv.Atoi(os.Getenv("PGID"))
		if e1 == nil && e2 == nil {
			return pu, pg, nil
		}
		return -1, -1, nil
	}
	return uid, gid, nil
}
