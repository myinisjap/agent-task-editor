package logretention_test

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/myinisjap/agent-task-editor/backend/internal/logretention"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage"
	"github.com/myinisjap/agent-task-editor/backend/internal/storage/gen"
)

func archPruner(q *gen.Queries, dir string, s logretention.Settings) *logretention.Pruner {
	if s.Interval == 0 {
		s.Interval = time.Hour
	}
	return logretention.NewWithSettingsFunc(q, dir, func() logretention.Settings { return s })
}

func wfIDOf(t *testing.T, q *gen.Queries) string {
	t.Helper()
	wfs, err := q.ListWorkflows(context.Background())
	if err != nil || len(wfs) == 0 {
		t.Fatalf("seeded workflow: %v", err)
	}
	return wfs[0].ID
}

func addLogs(t *testing.T, q *gen.Queries, runID string, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if err := q.CreateAgentLog(context.Background(), gen.CreateAgentLogParams{
			ID: uuid.NewString(), AgentRunID: runID, Timestamp: time.Now().UTC(), Type: "stdout", Content: "extra",
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func readArchive(t *testing.T, path string) []map[string]any {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open archive: %v", err)
	}
	defer func() { _ = f.Close() }()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	var out []map[string]any
	sc := bufio.NewScanner(zr)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

func getRun(t *testing.T, q *gen.Queries, id string) gen.AgentRun {
	t.Helper()
	r, err := q.GetAgentRun(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func relFor(t *testing.T, id string, at time.Time) string {
	t.Helper()
	rel, err := logretention.ArchiveRelPath(id, at)
	if err != nil {
		t.Fatal(err)
	}
	return rel
}

func TestArchiveRelPath_RejectsUnsafe(t *testing.T) {
	for _, id := range []string{"../x", "a/b", `a\b`, "..", "", "a b"} {
		if _, err := logretention.ArchiveRelPath(id, time.Now()); err == nil {
			t.Errorf("expected error for %q", id)
		}
	}
	rel, err := logretention.ArchiveRelPath("abc-123", time.Date(2024, 3, 5, 0, 0, 0, 0, time.UTC))
	if err != nil || rel != "2024-03/abc-123.jsonl.gz" {
		t.Errorf("got %q %v", rel, err)
	}
	if _, err := logretention.ArchiveFullPath("/tmp/x", "../../etc/passwd"); err == nil {
		t.Error("expected escape error")
	}
}

func TestArchive_ArchiveThenDelete(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	wf := wfIDOf(t, q)
	dir := t.TempDir()
	old := time.Now().UTC().AddDate(0, 0, -60)
	recent := time.Now().UTC().AddDate(0, 0, -1)
	oldRun := seedRun(t, db, q, wf, "completed", &old)
	addLogs(t, q, oldRun, 4)
	recentRun := seedRun(t, db, q, wf, "completed", &recent)
	running := seedRun(t, db, q, wf, "running", nil)

	if err := archPruner(q, dir, logretention.Settings{Days: 30, ArchiveEnabled: true}).RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	rel := relFor(t, oldRun, old)
	recs := readArchive(t, filepath.Join(dir, rel))
	if len(recs) != 5 {
		t.Fatalf("expected 5 records, got %d", len(recs))
	}
	for _, k := range []string{"id", "agent_run_id", "timestamp", "type", "content"} {
		if _, ok := recs[0][k]; !ok {
			t.Errorf("missing field %s", k)
		}
	}
	if recs[0]["agent_run_id"] != oldRun {
		t.Errorf("wrong run id")
	}
	if n := logCount(t, q, oldRun); n != 0 {
		t.Errorf("rows remain: %d", n)
	}
	r := getRun(t, q, oldRun)
	if r.LogsArchivedAt == nil || r.LogsArchivePath == nil || *r.LogsArchivePath != rel {
		t.Errorf("marker not set: %+v %+v", r.LogsArchivedAt, r.LogsArchivePath)
	}
	if logCount(t, q, recentRun) != 1 || logCount(t, q, running) != 1 {
		t.Error("recent/running logs must survive")
	}
	if getRun(t, q, recentRun).LogsArchivedAt != nil {
		t.Error("recent run must not be marked")
	}
}

func TestArchive_DisabledUnchanged(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	dir := t.TempDir()
	old := time.Now().UTC().AddDate(0, 0, -60)
	run := seedRun(t, db, q, wfIDOf(t, q), "completed", &old)
	if err := archPruner(q, dir, logretention.Settings{Days: 30}).RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if logCount(t, q, run) != 0 {
		t.Error("expected delete")
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Errorf("no files expected, got %d", len(ents))
	}
	if getRun(t, q, run).LogsArchivedAt != nil {
		t.Error("marker must stay nil")
	}
}

func TestArchive_WriteFailureKeepsRowsOthersContinue(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	wf := wfIDOf(t, q)
	dir := t.TempDir()
	badAt := time.Date(2020, 1, 10, 0, 0, 0, 0, time.UTC)
	goodAt := time.Date(2020, 2, 10, 0, 0, 0, 0, time.UTC)
	bad := seedRun(t, db, q, wf, "completed", &badAt)
	good := seedRun(t, db, q, wf, "failed", &goodAt)
	// A regular file where the month dir should be makes archiving that run fail.
	if err := os.WriteFile(filepath.Join(dir, "2020-01"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := archPruner(q, dir, logretention.Settings{Days: 30, ArchiveEnabled: true}).RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if logCount(t, q, bad) != 1 || getRun(t, q, bad).LogsArchivedAt != nil {
		t.Error("failed run must keep rows and have no marker")
	}
	if logCount(t, q, good) != 0 || getRun(t, q, good).LogsArchivedAt == nil {
		t.Error("healthy run must be archived and deleted")
	}
}

func TestArchive_DirUnsetSkipsDeletion(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	old := time.Now().UTC().AddDate(0, 0, -60)
	run := seedRun(t, db, q, wfIDOf(t, q), "completed", &old)
	if err := archPruner(q, "", logretention.Settings{Days: 30, ArchiveEnabled: true}).RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if logCount(t, q, run) != 1 {
		t.Error("nothing may be deleted when dir unset")
	}
}

func TestArchive_MergeOnReArchive(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	dir := t.TempDir()
	old := time.Now().UTC().AddDate(0, 0, -60)
	run := seedRun(t, db, q, wfIDOf(t, q), "waiting_human", &old)
	p := archPruner(q, dir, logretention.Settings{Days: 30, ArchiveEnabled: true})
	if err := p.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	addLogs(t, q, run, 2)
	if err := p.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	recs := readArchive(t, filepath.Join(dir, relFor(t, run, old)))
	if len(recs) != 3 {
		t.Fatalf("expected union of 3, got %d", len(recs))
	}
	ids := map[any]bool{}
	for _, r := range recs {
		ids[r["id"]] = true
	}
	if len(ids) != 3 {
		t.Error("duplicates in archive")
	}
	if logCount(t, q, run) != 0 {
		t.Error("rows should be deleted")
	}
}

func TestArchive_CorruptExistingFileKeepsRows(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	dir := t.TempDir()
	old := time.Now().UTC().AddDate(0, 0, -60)
	run := seedRun(t, db, q, wfIDOf(t, q), "completed", &old)
	full := filepath.Join(dir, relFor(t, run, old))
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("not gzip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := archPruner(q, dir, logretention.Settings{Days: 30, ArchiveEnabled: true}).RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if logCount(t, q, run) != 1 {
		t.Error("rows must be kept")
	}
	if b, _ := os.ReadFile(full); string(b) != "not gzip" {
		t.Error("corrupt file must be untouched")
	}
	if ents, _ := os.ReadDir(filepath.Dir(full)); len(ents) != 1 {
		t.Errorf("temp file leaked: %d entries", len(ents))
	}
}

func TestArchive_Batching(t *testing.T) {
	defer logretention.SetBatchSize(2)()
	defer logretention.SetArchivePageSize(2)()
	db := openTestDB(t)
	q := gen.New(db.SQL())
	wf := wfIDOf(t, q)
	dir := t.TempDir()
	old := time.Now().UTC().AddDate(0, 0, -60)
	var runs []string
	for i := 0; i < 7; i++ {
		r := seedRun(t, db, q, wf, "completed", &old)
		addLogs(t, q, r, 4)
		runs = append(runs, r)
	}
	if err := archPruner(q, dir, logretention.Settings{Days: 30, ArchiveEnabled: true}).RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, r := range runs {
		if logCount(t, q, r) != 0 {
			t.Errorf("run %s not pruned", r)
		}
		if n := len(readArchive(t, filepath.Join(dir, relFor(t, r, old)))); n != 5 {
			t.Errorf("run %s archive has %d records", r, n)
		}
	}
}

func setArchivedAt(t *testing.T, db *storage.DB, id string, at time.Time) {
	t.Helper()
	if _, err := db.SQL().Exec(`UPDATE agent_runs SET logs_archived_at = ? WHERE id = ?`, at, id); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveExpiry(t *testing.T) {
	db := openTestDB(t)
	q := gen.New(db.SQL())
	wf := wfIDOf(t, q)
	dir := t.TempDir()
	// Very old completed_at for all; archived-at ages differ.
	completed := time.Now().UTC().AddDate(-1, 0, 0)
	expiredRun := seedRun(t, db, q, wf, "completed", &completed)
	siblingRun := seedRun(t, db, q, wf, "completed", &completed) // same month dir
	freshRun := seedRun(t, db, q, wf, "completed", &completed)

	// Archive all three with days=30 (archiving on, no archive retention).
	if err := archPruner(q, dir, logretention.Settings{Days: 30, ArchiveEnabled: true}).RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	setArchivedAt(t, db, expiredRun, time.Now().UTC().AddDate(0, 0, -20))
	setArchivedAt(t, db, siblingRun, time.Now().UTC().AddDate(0, 0, -1))

	// retention 0: nothing removed.
	if err := archPruner(q, dir, logretention.Settings{ArchiveRetentionDays: 0}).RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, relFor(t, expiredRun, completed))); err != nil {
		t.Fatal("0 must keep forever")
	}

	// retention 7 (< days=30 allowed; archiving off): only expiredRun goes.
	p := archPruner(q, dir, logretention.Settings{Days: 30, ArchiveRetentionDays: 7})
	if err := p.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, relFor(t, expiredRun, completed))); !os.IsNotExist(err) {
		t.Error("expired archive should be removed")
	}
	if r := getRun(t, q, expiredRun); r.LogsArchivedAt != nil || r.LogsArchivePath != nil {
		t.Error("marker should be cleared")
	}
	for _, id := range []string{siblingRun, freshRun} {
		if _, err := os.Stat(filepath.Join(dir, relFor(t, id, completed))); err != nil {
			t.Errorf("recently archived %s must stay despite old completed_at", id)
		}
		if getRun(t, q, id).LogsArchivedAt == nil {
			t.Error("marker must stay")
		}
	}

	// Age the rest: month dir removed once empty.
	setArchivedAt(t, db, siblingRun, time.Now().UTC().AddDate(0, 0, -20))
	setArchivedAt(t, db, freshRun, time.Now().UTC().AddDate(0, 0, -20))
	if err := p.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Errorf("empty month dir should be removed, got %d entries", len(ents))
	}
}
