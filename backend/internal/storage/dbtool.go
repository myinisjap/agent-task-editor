package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/golang-migrate/migrate/v4/source/iofs"
)

// This file backs the `server db ...` subcommands used by `run.sh backup` /
// `run.sh restore`. None of it runs migrations: restoring must never touch the
// database being replaced, and the image has no sqlite3 CLI.

const sqliteHeader = "SQLite format 3\x00"

// CheckResult describes a database file that passed CheckFile.
type CheckResult struct {
	SchemaVersion uint
	BinaryVersion uint
	Tasks         int64
}

// SnapshotFile writes a consistent VACUUM INTO snapshot of the live database
// at srcPath to dstPath. It never creates srcPath and never overwrites dstPath,
// and it verifies the result (removing it on failure).
func SnapshotFile(ctx context.Context, srcPath, dstPath string) error {
	if !isFileDBPath(srcPath) {
		return fmt.Errorf("not an on-disk database path: %q", srcPath)
	}
	if st, err := os.Stat(srcPath); err != nil {
		return fmt.Errorf("database %s: %w", srcPath, err)
	} else if !st.Mode().IsRegular() {
		return fmt.Errorf("database %s is not a regular file", srcPath)
	}
	if _, err := os.Stat(dstPath); err == nil {
		return fmt.Errorf("snapshot destination already exists: %s", dstPath)
	}
	// Plain read-write open (the file exists, so it is not created): a reader
	// of a WAL database needs write access to the -shm file.
	db, err := sql.Open(utcDriverName, srcPath+"?_busy_timeout=5000")
	if err != nil {
		return fmt.Errorf("open %s: %w", srcPath, err)
	}
	defer func() { _ = db.Close() }()
	if err := vacuumInto(ctx, db, dstPath); err != nil {
		_ = os.Remove(dstPath)
		return err
	}
	if _, err := CheckFile(dstPath); err != nil {
		_ = os.Remove(dstPath)
		return fmt.Errorf("snapshot failed verification: %w", err)
	}
	return nil
}

// CheckFile verifies that path is an intact SQLite database that looks like an
// agent-task-editor database this binary can run. It opens the file read-only
// and immutable so no -wal/-shm files are created next to it.
func CheckFile(path string) (CheckResult, error) {
	var res CheckResult
	st, err := os.Stat(path)
	if err != nil {
		return res, err
	}
	if !st.Mode().IsRegular() {
		return res, fmt.Errorf("%s is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return res, err
	}
	hdr := make([]byte, len(sqliteHeader))
	_, rerr := io.ReadFull(f, hdr)
	_ = f.Close()
	if rerr != nil || string(hdr) != sqliteHeader {
		return res, fmt.Errorf("%s is not a SQLite database (bad header)", path)
	}
	db, err := sql.Open(utcDriverName, "file:"+filepath.ToSlash(path)+"?mode=ro&immutable=1")
	if err != nil {
		return res, err
	}
	defer func() { _ = db.Close() }()
	var ic string
	rows, err := db.Query("PRAGMA integrity_check")
	if err != nil {
		return res, fmt.Errorf("integrity_check: %w", err)
	}
	var msgs []string
	for rows.Next() {
		if err := rows.Scan(&ic); err != nil {
			_ = rows.Close()
			return res, err
		}
		msgs = append(msgs, ic)
	}
	_ = rows.Close()
	if len(msgs) != 1 || msgs[0] != "ok" {
		if len(msgs) > 3 {
			msgs = msgs[:3]
		}
		return res, fmt.Errorf("integrity_check failed: %s", strings.Join(msgs, "; "))
	}
	for _, t := range []string{"schema_migrations", "tasks", "workflows", "agent_runs"} {
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, t).Scan(&n); err != nil {
			return res, err
		}
		if n == 0 {
			return res, fmt.Errorf("not an agent-task-editor database: table %q is missing", t)
		}
	}
	var ver uint
	var dirty bool
	if err := db.QueryRow(`SELECT version, dirty FROM schema_migrations LIMIT 1`).Scan(&ver, &dirty); err != nil {
		return res, fmt.Errorf("read schema_migrations: %w", err)
	}
	if dirty {
		return res, fmt.Errorf("database is at schema version %d marked dirty (a migration failed part-way)", ver)
	}
	src, err := iofs.New(migrationsFS, "migrations")
	if err != nil {
		return res, err
	}
	latest, err := latestMigrationVersion(src)
	if err != nil {
		return res, err
	}
	if ver > latest {
		return res, fmt.Errorf("database schema version %d is newer than this server (%d); upgrade the image first", ver, latest)
	}
	if err := db.QueryRow(`SELECT count(*) FROM tasks`).Scan(&res.Tasks); err != nil {
		return res, fmt.Errorf("count tasks: %w", err)
	}
	res.SchemaVersion, res.BinaryVersion = ver, latest
	return res, nil
}

func dbSiblings(dbPath string) []string {
	return []string{dbPath, dbPath + "-wal", dbPath + "-shm"}
}

func copyKeep(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, st.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return chownLike(dst, st)
}

// RestoreFile atomically replaces dbPath with stagedPath (which must sit in the
// same directory). The previous db, -wal and -shm are first copied into
// safetyDir (which must not exist), stale -wal/-shm are removed so they cannot
// be replayed over the restored file, and on any failure the previous files are
// put back. uid/gid < 0 leaves ownership alone.
func RestoreFile(dbPath, stagedPath, safetyDir string, uid, gid int) error {
	if !isFileDBPath(dbPath) {
		return fmt.Errorf("not an on-disk database path: %q", dbPath)
	}
	if filepath.Dir(filepath.Clean(stagedPath)) != filepath.Dir(filepath.Clean(dbPath)) {
		return errors.New("staged file must be in the same directory as the database")
	}
	if _, err := CheckFile(stagedPath); err != nil {
		return fmt.Errorf("staged file rejected: %w", err)
	}
	if _, err := os.Stat(safetyDir); err == nil {
		return fmt.Errorf("safety dir already exists: %s", safetyDir)
	}
	if err := os.MkdirAll(safetyDir, 0o700); err != nil {
		return fmt.Errorf("create safety dir: %w", err)
	}
	for _, f := range dbSiblings(dbPath) {
		if _, err := os.Stat(f); err != nil {
			continue
		}
		if err := copyKeep(f, filepath.Join(safetyDir, filepath.Base(f))); err != nil {
			return fmt.Errorf("safety copy of %s failed (nothing was changed): %w", f, err)
		}
	}
	fail := func(step string, err error) error {
		if rerr := RollbackFromSafety(dbPath, safetyDir); rerr != nil {
			return fmt.Errorf("%s: %w; ROLLBACK ALSO FAILED: %v (previous files are in %s)", step, err, rerr, safetyDir)
		}
		return fmt.Errorf("%s: %w (previous database put back)", step, err)
	}
	for _, f := range dbSiblings(dbPath)[1:] {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			return fail("remove "+filepath.Base(f), err)
		}
	}
	if err := os.Rename(stagedPath, dbPath); err != nil {
		return fail("replace database", err)
	}
	if uid >= 0 && gid >= 0 {
		if err := os.Chown(dbPath, uid, gid); err != nil {
			return fail("chown database", err)
		}
	}
	if _, err := CheckFile(dbPath); err != nil {
		return fail("verify restored database", err)
	}
	return nil
}

// RollbackFromSafety puts the files saved in safetyDir back in place of the
// current database and its -wal/-shm. The safety dir is left untouched.
func RollbackFromSafety(dbPath, safetyDir string) error {
	if _, err := os.Stat(filepath.Join(safetyDir, filepath.Base(dbPath))); err != nil {
		return fmt.Errorf("safety dir %s has no copy of the database: %w", safetyDir, err)
	}
	for _, f := range dbSiblings(dbPath) {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	for _, f := range dbSiblings(dbPath) {
		src := filepath.Join(safetyDir, filepath.Base(f))
		if _, err := os.Stat(src); err != nil {
			continue
		}
		if err := copyKeep(src, f); err != nil {
			return fmt.Errorf("restore %s: %w", f, err)
		}
	}
	return nil
}
