package storage

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func wfNames(t *testing.T, path string) []string {
	t.Helper()
	db, err := sql.Open(utcDriverName, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.Query(`SELECT id FROM workflows WHERE id LIKE 'zz-%' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func addWF(t *testing.T, db *sql.DB, id string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO workflows(id,name) VALUES(?,?)`, id, id); err != nil {
		t.Fatal(err)
	}
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreFile_StaleWALDoesNotAffectRestore(t *testing.T) {
	dir := t.TempDir()
	live := filepath.Join(dir, "live", "ate.db")
	_ = os.MkdirAll(filepath.Dir(live), 0o755)
	db, err := Open(live)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	conn := db.SQL()
	// Keep later writes only in the -wal so a "crash" leaves them there.
	if _, err := conn.Exec(`PRAGMA wal_autocheckpoint=0`); err != nil {
		t.Fatal(err)
	}
	addWF(t, conn, "zz-A")
	snap := filepath.Join(dir, "snap.db")
	if err := SnapshotFile(context.Background(), live, snap); err != nil {
		t.Fatal(err)
	}
	addWF(t, conn, "zz-B")

	// Simulate kill -9: copy db + wal + shm while the server still holds them.
	crashed := filepath.Join(dir, "crashed")
	_ = os.MkdirAll(crashed, 0o755)
	cdb := filepath.Join(crashed, "ate.db")
	for _, sfx := range []string{"", "-wal", "-shm"} {
		if _, err := os.Stat(live + sfx); err == nil {
			copyFile(t, live+sfx, cdb+sfx)
		}
	}
	if _, err := os.Stat(cdb + "-wal"); err != nil {
		t.Fatalf("test setup: expected a -wal file: %v", err)
	}
	staged := filepath.Join(crashed, ".staged")
	copyFile(t, snap, staged)
	safety := filepath.Join(crashed, "safety")

	if err := RestoreFile(cdb, staged, safety, -1, -1); err != nil {
		t.Fatal(err)
	}
	for _, sfx := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(cdb + sfx); err == nil {
			t.Errorf("stale %s left behind", sfx)
		}
	}
	if got := strings.Join(wfNames(t, cdb), ","); got != "zz-A" {
		t.Errorf("restored rows = %q, want zz-A only", got)
	}
	if _, err := CheckFile(cdb); err != nil {
		t.Errorf("restored db failed check: %v", err)
	}
	for _, f := range []string{"ate.db", "ate.db-wal"} {
		if _, err := os.Stat(filepath.Join(safety, f)); err != nil {
			t.Errorf("safety copy missing %s: %v", f, err)
		}
	}
	// Rollback brings B back.
	if err := RollbackFromSafety(cdb, safety); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(wfNames(t, cdb), ","); got != "zz-A,zz-B" {
		t.Errorf("after rollback rows = %q", got)
	}
}

func newDB(t *testing.T, dir string) string {
	t.Helper()
	p := filepath.Join(dir, "ate.db")
	db, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCheckFile_Rejects(t *testing.T) {
	dir := t.TempDir()
	good := newDB(t, dir)
	if res, err := CheckFile(good); err != nil || res.SchemaVersion == 0 || res.SchemaVersion != res.BinaryVersion {
		t.Fatalf("good db: %+v %v", res, err)
	}
	if _, err := os.Stat(good + "-wal"); err == nil {
		// Close checkpoints; CheckFile itself must not create these.
		_ = os.Remove(good + "-wal")
	}

	text := filepath.Join(dir, "t.txt")
	_ = os.WriteFile(text, []byte(strings.Repeat("hello world\n", 500)), 0o600)

	corrupt := filepath.Join(dir, "corrupt.db")
	b, _ := os.ReadFile(good)
	for i := 4096 * 2; i < len(b) && i < 4096*4; i++ {
		b[i] = 0xAB
	}
	_ = os.WriteFile(corrupt, b, 0o600)

	other := filepath.Join(dir, "other.db")
	o, _ := sql.Open("sqlite3", other)
	_, _ = o.Exec(`CREATE TABLE x(a)`)
	_ = o.Close()

	mk := func(name, stmt string) string {
		p := filepath.Join(dir, name)
		copyFile(t, good, p)
		d, _ := sql.Open("sqlite3", p)
		defer func() { _ = d.Close() }()
		if _, err := d.Exec(stmt); err != nil {
			t.Fatal(err)
		}
		return p
	}
	dirty := mk("dirty.db", `UPDATE schema_migrations SET dirty=1`)
	newer := mk("newer.db", `UPDATE schema_migrations SET version=version+1000`)

	for name, p := range map[string]string{
		"missing": filepath.Join(dir, "nope.db"), "text": text, "corrupt": corrupt,
		"foreign": other, "dirty": dirty, "newer": newer, "directory": dir,
	} {
		if _, err := CheckFile(p); err == nil {
			t.Errorf("%s: expected rejection", name)
		}
	}
	for _, sfx := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(corrupt + sfx); err == nil {
			t.Errorf("CheckFile left %s next to the checked file", sfx)
		}
	}
}

func TestSnapshotFile_Refusals(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "none.db")
	if err := SnapshotFile(context.Background(), missing, filepath.Join(dir, "o.db")); err == nil {
		t.Error("missing source accepted")
	}
	if _, err := os.Stat(missing); err == nil {
		t.Error("missing source was created")
	}
	src := newDB(t, dir)
	dst := filepath.Join(dir, "exists.db")
	_ = os.WriteFile(dst, []byte("keep"), 0o600)
	if err := SnapshotFile(context.Background(), src, dst); err == nil {
		t.Error("existing destination accepted")
	}
	if b, _ := os.ReadFile(dst); string(b) != "keep" {
		t.Error("existing destination modified")
	}
}

func TestRestoreFile_RollbackWhenSwapFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission failure cannot be provoked as root")
	}
	dir := t.TempDir()
	db := newDB(t, dir)
	staged := filepath.Join(dir, ".staged")
	copyFile(t, db, staged)
	_ = os.WriteFile(db+"-wal", []byte("walbytes"), 0o600)
	_ = os.WriteFile(db+"-shm", []byte("shmbytes"), 0o600)
	orig, _ := os.ReadFile(db)
	// chown to a uid we can't switch to makes the post-rename step fail.
	err := RestoreFile(db, staged, filepath.Join(dir, "safety"), 0, 0)
	if err == nil {
		t.Fatal("expected chown failure")
	}
	if !strings.Contains(err.Error(), "put back") {
		t.Errorf("error should report rollback: %v", err)
	}
	got, _ := os.ReadFile(db)
	if !bytes.Equal(got, orig) {
		t.Error("original database not restored")
	}
	if b, _ := os.ReadFile(db + "-wal"); string(b) != "walbytes" {
		t.Error("-wal not restored")
	}
	if b, _ := os.ReadFile(db + "-shm"); string(b) != "shmbytes" {
		t.Error("-shm not restored")
	}
}

func TestRestoreFile_RejectsBadStagedWithoutChanges(t *testing.T) {
	dir := t.TempDir()
	db := newDB(t, dir)
	staged := filepath.Join(dir, ".staged")
	_ = os.WriteFile(staged, []byte("not sqlite"), 0o600)
	if err := RestoreFile(db, staged, filepath.Join(dir, "safety"), -1, -1); err == nil {
		t.Fatal("bad staged accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, "safety")); err == nil {
		t.Error("safety dir created before staged file validated")
	}
	if _, err := CheckFile(db); err != nil {
		t.Error(err)
	}
}
