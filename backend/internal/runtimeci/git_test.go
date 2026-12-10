package runtimeci

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func mkRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	files["README.md"] = "x"
	for p, c := range files {
		fp := filepath.Join(dir, p)
		_ = os.MkdirAll(filepath.Dir(fp), 0o755)
		if err := os.WriteFile(fp, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "init")
	return dir
}

func TestCheckRepo(t *testing.T) {
	ci := "jobs:\n  Frontend:\n    steps:\n      - uses: actions/setup-node@v4\n        with:\n          node-version-file: .nvmrc\n  be:\n    steps:\n      - uses: actions/setup-go@v5\n        with:\n          go-version-file: go.mod\n"
	dir := mkRepo(t, map[string]string{
		".github/workflows/ci.yml": ci,
		".nvmrc":                   "22\n",
		"go.mod":                   "module x\n\ngo 1.27.4\n",
	})
	ctx := context.Background()
	r := CheckRepo(ctx, dir, `[{"id":"node","version":"26"},{"id":"go","version":"1.27"}]`)
	if r.Status != StatusMismatch || len(r.Langs) != 2 || r.Langs[0].Message != "node: pinned 26, CI uses 22 (ci.yml: Frontend job)" || r.Langs[1].Status != StatusOK {
		t.Fatalf("%+v", r)
	}
	if r := CheckRepo(ctx, dir, `[{"id":"node","version":"22"}]`); r.Status != StatusOK {
		t.Fatalf("%+v", r)
	}
	if r := CheckRepo(ctx, dir, ""); r.Status != StatusNotApplicable {
		t.Fatalf("%+v", r)
	}
	if r := CheckRepo(ctx, "/nonexistent/x", `[{"id":"node","version":"22"}]`); r.Status != StatusNotApplicable {
		t.Fatalf("%+v", r)
	}
	bare := mkRepo(t, map[string]string{})
	if r := CheckRepo(ctx, bare, `[{"id":"node","version":"22"}]`); r.Status != StatusNotApplicable {
		t.Fatalf("%+v", r)
	}
}
