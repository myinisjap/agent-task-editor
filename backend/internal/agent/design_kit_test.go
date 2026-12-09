package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestMatchDesignKit(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{
		"frontend/src/index.css", "frontend/tailwind.config.ts", "frontend/src/other.css",
		".git/index.css", "node_modules/x/index.css", "docs/a/b/tokens.css",
	} {
		p := filepath.Join(dir, f)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte("x"), 0o644)
	}
	got := MatchDesignKit(dir, "frontend/src/index.css\n frontend/tailwind.config.* \n")
	want := []string{filepath.Join(dir, "frontend/src/index.css"), filepath.Join(dir, "frontend/tailwind.config.ts")}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v want %v", got, want)
	}
	if g := MatchDesignKit(dir, "docs/**/*.css"); len(g) != 1 {
		t.Errorf("** glob: %v", g)
	}
	if g := MatchDesignKit(dir, "**/index.css"); len(g) != 1 {
		t.Errorf(".git/node_modules not skipped: %v", g)
	}
	if g := MatchDesignKit(dir, "  \n"); g != nil {
		t.Errorf("empty globs: %v", g)
	}
	for i := 0; i < DesignKitMaxFiles+5; i++ {
		_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("many%03d.css", i)), []byte("x"), 0o644)
	}
	if g := MatchDesignKit(dir, "many*.css"); len(g) != DesignKitMaxFiles {
		t.Errorf("cap: %d", len(g))
	}
}
