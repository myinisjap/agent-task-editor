package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func write(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestResolveDataDirDefaultNextToDB(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	got, err := ResolveDataDir("", filepath.Join(tmp, "db", "x.db"), "uploads", nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(tmp, "db", "uploads"); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if st, err := os.Stat(got); err != nil || !st.IsDir() {
		t.Fatalf("dir not created: %v", err)
	}
}

func TestResolveDataDirExplicitWins(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	write(t, filepath.Join(tmp, "uploads", "a.png"), "old")
	exp := filepath.Join(tmp, "custom")
	got, err := ResolveDataDir(exp, filepath.Join(tmp, "db", "x.db"), "uploads", nil)
	if err != nil || got != exp {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := os.Stat(exp); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(tmp, "db", "uploads")); err == nil {
		t.Fatal("legacy was migrated despite explicit dir")
	}
}

func TestResolveDataDirCopiesLegacy(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	write(t, filepath.Join(tmp, "skills", "foo", "SKILL.md"), "hello")
	mt := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(filepath.Join(tmp, "skills", "foo", "SKILL.md"), mt, mt); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveDataDir("", filepath.Join(tmp, "db", "x.db"), "skills", nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(tmp, "db", "skills"); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	f := filepath.Join(got, "foo", "SKILL.md")
	if read(t, f) != "hello" {
		t.Fatal("content not copied")
	}
	st, _ := os.Stat(f)
	if !st.ModTime().Equal(mt) {
		t.Fatalf("mtime %v want %v", st.ModTime(), mt)
	}
	if _, err := os.Stat(filepath.Join(tmp, "skills", "foo", "SKILL.md")); err != nil {
		t.Fatal("legacy must be kept")
	}
}

func TestResolveDataDirNoOverwriteWhenDefaultHasFiles(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	write(t, filepath.Join(tmp, "uploads", "t", "a.png"), "old")
	write(t, filepath.Join(tmp, "db", "uploads", "t", "a.png"), "new")
	got, err := ResolveDataDir("", filepath.Join(tmp, "db", "x.db"), "uploads", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(tmp, "db", "uploads") {
		t.Fatalf("got %q", got)
	}
	if read(t, filepath.Join(got, "t", "a.png")) != "new" {
		t.Fatal("overwritten")
	}
}

func TestResolveDataDirDefaultEqualsLegacy(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	write(t, filepath.Join(tmp, "uploads", "a.png"), "x")
	got, err := ResolveDataDir("", "x.db", "uploads", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(".", "uploads") {
		t.Fatalf("got %q", got)
	}
	if read(t, filepath.Join(tmp, "uploads", "a.png")) != "x" {
		t.Fatal("changed")
	}
}

func TestResolveDataDirCopyFailureFallsBackToLegacy(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores permissions")
	}
	tmp := t.TempDir()
	t.Chdir(tmp)
	write(t, filepath.Join(tmp, "uploads", "a.png"), "x")
	ro := filepath.Join(tmp, "ro")
	if err := os.Mkdir(ro, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o755) })
	got, err := ResolveDataDir("", filepath.Join(ro, "x.db"), "uploads", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got != "uploads" {
		t.Fatalf("got %q want legacy", got)
	}
}

func TestResolveDataDirEmptyLegacySubdirsIgnored(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	if err := os.MkdirAll(filepath.Join(tmp, "uploads", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveDataDir("", filepath.Join(tmp, "db", "x.db"), "uploads", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(tmp, "db", "uploads") {
		t.Fatalf("got %q", got)
	}
	if _, err := os.Stat(filepath.Join(got, "sub")); err == nil {
		t.Fatal("empty subdir should not be copied")
	}
}
