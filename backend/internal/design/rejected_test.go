package design

import (
	"os"
	"path/filepath"
	"testing"
)

func put(t *testing.T, root, rel, c string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRetainRejected(t *testing.T) {
	src, root := t.TempDir(), filepath.Join(t.TempDir(), "rej")
	put(t, src, "spec.md", "a")
	put(t, src, "mock/x.exe", "bad ext kept")
	ok, err := RetainRejected(src, root, "task-1", DefaultLimits())
	if err != nil || !ok {
		t.Fatalf("%v %v", ok, err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "task-1", "mock", "x.exe")); string(b) != "bad ext kept" {
		t.Errorf("got %q", b)
	}
	st, _ := os.Stat(filepath.Join(root, "task-1", "spec.md"))
	if st.Mode().Perm() != 0o644 {
		t.Errorf("mode %v", st.Mode())
	}
	if !HasRejected(root, "task-1") {
		t.Error("HasRejected false")
	}
	// Second retain replaces the first.
	src2 := t.TempDir()
	put(t, src2, "spec.md", "b")
	if ok, err := RetainRejected(src2, root, "task-1", DefaultLimits()); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, err := os.Stat(filepath.Join(root, "task-1", "mock")); !os.IsNotExist(err) {
		t.Error("stale file kept")
	}
	if ids, _ := ListRejected(root); len(ids) != 1 || ids[0] != "task-1" {
		t.Errorf("ids %v", ids)
	}
	if err := RemoveRejected(root, "task-1"); err != nil || HasRejected(root, "task-1") {
		t.Error("not removed")
	}
}

func TestRetainRejected_Limits(t *testing.T) {
	src := t.TempDir()
	put(t, src, "a.md", "12345")
	put(t, src, "b.md", "12345")
	for name, lim := range map[string]Limits{
		"files": {MaxFiles: 1, MaxFileBytes: 100, MaxTotalBytes: 100},
		"file":  {MaxFiles: 5, MaxFileBytes: 4, MaxTotalBytes: 100},
		"total": {MaxFiles: 5, MaxFileBytes: 100, MaxTotalBytes: 8},
	} {
		root := t.TempDir()
		ok, err := RetainRejected(src, root, "t", lim)
		if ok || err != nil {
			t.Errorf("%s: %v %v", name, ok, err)
		}
		if ents, _ := os.ReadDir(root); len(ents) != 0 {
			t.Errorf("%s: wrote %v", name, ents)
		}
	}
}

func TestRetainRejected_Symlinks(t *testing.T) {
	src, root, outside := t.TempDir(), t.TempDir(), t.TempDir()
	put(t, outside, "secret.md", "s")
	put(t, src, "spec.md", "a")
	if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(src, "link.md")); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(outside, filepath.Join(src, "dir")); err != nil {
		t.Fatal(err)
	}
	if ok, err := RetainRejected(src, root, "t", DefaultLimits()); err != nil || !ok {
		t.Fatal(ok, err)
	}
	ents, _ := os.ReadDir(filepath.Join(root, "t"))
	if len(ents) != 1 || ents[0].Name() != "spec.md" {
		t.Errorf("entries %v", ents)
	}
}

func TestRetainRejected_BadTaskID(t *testing.T) {
	for _, id := range []string{"", "..", "a/b", `a\b`, ".hidden"} {
		if _, err := RetainRejected(t.TempDir(), t.TempDir(), id, DefaultLimits()); err == nil {
			t.Errorf("%q accepted", id)
		}
	}
	if RejectedDir("", "x") != "" {
		t.Error("empty root should disable")
	}
}

func TestRetainRejected_FailedRetainDropsStaleCopy(t *testing.T) {
	root := t.TempDir()
	src := t.TempDir()
	put(t, src, "spec.md", "old")
	if ok, err := RetainRejected(src, root, "t", DefaultLimits()); err != nil || !ok {
		t.Fatal(ok, err)
	}
	big := t.TempDir()
	put(t, big, "spec.md", "too big")
	if ok, err := RetainRejected(big, root, "t", Limits{MaxFiles: 5, MaxFileBytes: 3, MaxTotalBytes: 100}); ok || err != nil {
		t.Fatal(ok, err)
	}
	if HasRejected(root, "t") {
		t.Error("stale copy left behind")
	}
}

func TestRetainRejected_EmptyOutputNotKept(t *testing.T) {
	root := t.TempDir()
	src := t.TempDir()
	put(t, src, "spec.md", "old")
	if ok, err := RetainRejected(src, root, "t", DefaultLimits()); err != nil || !ok {
		t.Fatal(ok, err)
	}
	// Nothing but dotfiles and empty dirs: not worth keeping, and the older
	// copy is stale, so it must go too.
	empty := t.TempDir()
	put(t, empty, ".hidden", "x")
	if err := os.MkdirAll(filepath.Join(empty, "mock"), 0o755); err != nil {
		t.Fatal(err)
	}
	if ok, err := RetainRejected(empty, root, "t", DefaultLimits()); ok || err != nil {
		t.Fatal(ok, err)
	}
	if HasRejected(root, "t") {
		t.Error("empty rejected output retained")
	}
	if ents, _ := os.ReadDir(root); len(ents) != 0 {
		t.Errorf("left behind %v", ents)
	}
}
