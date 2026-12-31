package storage

import "testing"

// TestAgentRunsTaskIndexExists guards against a table rebuild dropping
// idx_agent_runs_task (as migration 008 once did).
func TestAgentRunsTaskIndexExists(t *testing.T) {
	db, err := Open(t.TempDir() + "/m123.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var n int
	if err := db.SQL().QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_agent_runs_task' AND tbl_name='agent_runs'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("idx_agent_runs_task missing; a table rebuild probably dropped it")
	}
}
