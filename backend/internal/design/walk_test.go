package design

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func write(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCollectOK(t *testing.T) {
	d := t.TempDir()
	write(t, d, "spec.md", "# hi")
	write(t, d, "mockups/a.html", "<p>")
	write(t, d, "img.png", "x")
	write(t, d, "UP.MD", "y")
	write(t, d, "tasks.yaml", "tasks: []")
	arts, err := Collect(d, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	kinds := map[string]string{}
	for _, a := range arts {
		paths = append(paths, a.Path)
		kinds[a.Path] = a.Kind
	}
	if got := strings.Join(paths, ","); got != "UP.MD,img.png,mockups/a.html,spec.md,tasks.yaml" {
		t.Fatalf("paths %s", got)
	}
	if kinds["img.png"] != "image" || kinds["mockups/a.html"] != "html" || kinds["tasks.yaml"] != "text" || kinds["spec.md"] != "markdown" {
		t.Fatalf("kinds %v", kinds)
	}
	sum := sha256.Sum256([]byte("# hi"))
	for _, a := range arts {
		if a.Path == "spec.md" && (a.SHA256 != hex.EncodeToString(sum[:]) || a.Size != 4) {
			t.Fatalf("bad sum/size %+v", a)
		}
	}
}

func TestValidatePath(t *testing.T) {
	for _, p := range []string{"/etc/passwd", "../x", "a/../../x", `a\b`, ".hidden/x", "", "a//b"} {
		if ValidatePath(p) == nil {
			t.Errorf("%q accepted", p)
		}
	}
	if err := ValidatePath("a/b.md"); err != nil {
		t.Error(err)
	}
}

func TestCollectRejects(t *testing.T) {
	small := DefaultLimits()
	small.MaxFiles, small.MaxFileBytes, small.MaxTotalBytes = 3, 10, 15
	tests := []struct {
		name  string
		setup func(d string)
		lim   Limits
		want  string
	}{
		{"symlink file", func(d string) {
			write(t, d, "spec.md", "x")
			_ = os.Symlink("/etc/passwd", filepath.Join(d, "l.md"))
		}, DefaultLimits(), "symlink not allowed: l.md"},
		{"symlink dir", func(d string) {
			write(t, d, "spec.md", "x")
			_ = os.Symlink(t.TempDir(), filepath.Join(d, "sub"))
		}, DefaultLimits(), "symlink not allowed: sub"},
		{"bad ext sh", func(d string) { write(t, d, "spec.md", "x"); write(t, d, "a.sh", "x") }, DefaultLimits(), "disallowed extension"},
		{"bad ext yml", func(d string) { write(t, d, "spec.md", "x"); write(t, d, "a.yml", "x") }, DefaultLimits(), "disallowed extension"},
		{"bad ext jpeg", func(d string) { write(t, d, "spec.md", "x"); write(t, d, "a.jpeg", "x") }, DefaultLimits(), "disallowed extension"},
		{"nested tasks.yaml", func(d string) { write(t, d, "spec.md", "x"); write(t, d, "sub/tasks.yaml", "x") }, DefaultLimits(), "disallowed extension"},
		{"hidden", func(d string) { write(t, d, "spec.md", "x"); write(t, d, ".git/a.md", "x") }, DefaultLimits(), "hidden"},
		{"fifo", func(d string) {
			write(t, d, "spec.md", "x")
			if err := syscall.Mkfifo(filepath.Join(d, "f.md"), 0o644); err != nil {
				t.Skip(err)
			}
		}, DefaultLimits(), "not a regular file"},
		{"too many files", func(d string) {
			for _, n := range []string{"spec.md", "a.md", "b.md", "c.md"} {
				write(t, d, n, "x")
			}
		}, small, "too many files"},
		{"file too big", func(d string) { write(t, d, "spec.md", strings.Repeat("x", 11)) }, small, "file too large"},
		{"total too big", func(d string) {
			write(t, d, "spec.md", strings.Repeat("x", 8))
			write(t, d, "a.md", strings.Repeat("x", 8))
		}, small, "too large"},
		{"missing spec", func(d string) { write(t, d, "a.md", "x") }, DefaultLimits(), "must contain spec.md"},
		{"empty", func(d string) {}, DefaultLimits(), "must contain spec.md"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			tc.setup(d)
			_, err := Collect(d, tc.lim)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
