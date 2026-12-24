package storage

import (
	"testing"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/sqlite3"
	"github.com/golang-migrate/migrate/v4/source/iofs"
)

func migrate119(t *testing.T, edit func(exec func(q string, args ...any))) (price func(model string) (in, out float64, found bool)) {
	t.Helper()
	db, err := Open(t.TempDir() + "/m119.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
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
	if err := m.Migrate(118); err != nil {
		t.Fatalf("down to 118: %v", err)
	}
	edit(func(q string, args ...any) {
		t.Helper()
		if _, err := sqlDB.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	})
	if err := m.Migrate(119); err != nil {
		t.Fatalf("up to 119: %v", err)
	}
	return func(model string) (float64, float64, bool) {
		var in, out float64
		err := sqlDB.QueryRow(`SELECT input_per_1m, output_per_1m FROM model_pricing WHERE model = ?`, model).Scan(&in, &out)
		return in, out, err == nil
	}
}

// An unedited sonnet-5 row is corrected and the new rows are added.
func TestMigration119_UpdatesShippedRowsAndAddsNew(t *testing.T) {
	price := migrate119(t, func(func(string, ...any)) {})
	if in, out, ok := price("claude-sonnet-5"); !ok || in != 2 || out != 10 {
		t.Errorf("sonnet-5 = %v/%v (%v), want 2/10", in, out, ok)
	}
	for model, in := range map[string]float64{"claude-opus-4-6": 5, "claude-sonnet-4-6": 3, "claude-fable-5-2": 8, "claude-haiku-5-5": 0.5} {
		if got, _, ok := price(model); !ok || got != in {
			t.Errorf("%s = %v (%v), want %v", model, got, ok, in)
		}
	}
}

// A price an operator changed, or a row they added themselves, is kept.
func TestMigration119_KeepsEditedAndExistingRows(t *testing.T) {
	price := migrate119(t, func(exec func(string, ...any)) {
		exec(`UPDATE model_pricing SET input_per_1m = 7, output_per_1m = 8 WHERE model = 'claude-sonnet-5'`)
		exec(`INSERT INTO model_pricing (model, input_per_1m, output_per_1m) VALUES ('claude-opus-4-6', 99, 98)`)
	})
	if in, out, _ := price("claude-sonnet-5"); in != 7 || out != 8 {
		t.Errorf("edited sonnet-5 = %v/%v, want 7/8", in, out)
	}
	if in, out, _ := price("claude-opus-4-6"); in != 99 || out != 98 {
		t.Errorf("existing opus-4-6 = %v/%v, want 99/98", in, out)
	}
}

// A sonnet-5 row an operator deleted is not added back by the UPDATE.
func TestMigration119_DeletedSonnet5StaysDeleted(t *testing.T) {
	price := migrate119(t, func(exec func(string, ...any)) {
		exec(`DELETE FROM model_pricing WHERE model = 'claude-sonnet-5'`)
	})
	if _, _, ok := price("claude-sonnet-5"); ok {
		t.Error("deleted sonnet-5 row was re-added")
	}
}
