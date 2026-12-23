package storage

import (
	"context"
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/sqlite3"
	"github.com/golang-migrate/migrate/v4/source/iofs"
)

// TestMigration118_ProviderBackfill: agent_runs.provider is filled only from
// the exact provider config a run recorded. Runs with no provider config, or
// one that no longer exists, stay NULL (never guessed), and spend_runs keeps
// only runs that used tokens or have a cost.
func TestMigration118_ProviderBackfill(t *testing.T) {
	db, err := Open(t.TempDir() + "/m118.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	sqlDB := db.SQL()
	driver, err := sqlite3.WithInstance(sqlDB, &sqlite3.Config{NoTxWrap: true})
	if err != nil {
		t.Fatal(err)
	}
	src, err := iofs.New(migrationsFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	m, err := migrate.NewWithInstance("iofs", src, "sqlite3", driver)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Migrate(117); err != nil {
		t.Fatalf("down to 117: %v", err)
	}

	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := sqlDB.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO workflows (id, name) VALUES ('wf','wf')`)
	exec(`INSERT INTO repos (id, name, path, workflow_id) VALUES ('r','r','/x','wf')`)
	exec(`INSERT INTO tasks (id, title, workflow_id, repo_id, label) VALUES ('t','t','wf','r','work')`)
	exec(`INSERT INTO provider_configs (id, name, provider, model, env) VALUES ('pc','pc','codex_cli','m','{}')`)
	ins := func(id, pc any, in int64, cost float64) {
		exec(`INSERT INTO agent_runs (id, task_id, status, provider_config_id, input_tokens, cost_usd) VALUES (?, 't', 'completed', ?, ?, ?)`, id, pc, in, cost)
	}
	ins("known", "pc", 10, 1)
	ins("null-pc", nil, 10, 1)
	ins("dangling-pc", "gone", 10, 1)
	ins("empty", "pc", 0, 0)

	if err := m.Migrate(118); err != nil {
		t.Fatalf("up to 118: %v", err)
	}
	prov := func(id string) *string {
		var p *string
		if err := sqlDB.QueryRowContext(ctx, `SELECT provider FROM agent_runs WHERE id = ?`, id).Scan(&p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := prov("known"); p == nil || *p != "codex_cli" {
		t.Errorf("known provider = %v, want codex_cli", p)
	}
	for _, id := range []string{"null-pc", "dangling-pc"} {
		if p := prov(id); p != nil {
			t.Errorf("%s provider = %q, want NULL", id, *p)
		}
	}
	var n int
	if err := sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM spend_runs`).Scan(&n); err != nil || n != 3 {
		t.Errorf("spend_runs rows = %d (%v), want 3 (the run with no usage is excluded)", n, err)
	}
}
