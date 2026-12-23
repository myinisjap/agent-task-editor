package agent

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestPreapproveClaudeAPIKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".claude.json")
	if err := os.WriteFile(path, []byte(`{"theme":"dark","customApiKeyResponses":{"approved":["old"],"rejected":["x"],"other":1}}`), 0o640); err != nil {
		t.Fatal(err)
	}
	key := "sk-ant-0123456789abcdefghijklmnop"
	env := []string{"CLAUDE_CONFIG_DIR=" + dir}
	for i := 0; i < 2; i++ { // idempotent
		if err := preapproveClaudeAPIKey(env, key); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(path)
	s := string(b)
	if !strings.Contains(s, `"theme": "dark"`) || !strings.Contains(s, `"old"`) || !strings.Contains(s, `"other": 1`) {
		t.Fatalf("existing fields lost: %s", s)
	}
	if strings.Count(s, key[len(key)-20:]) != 1 || strings.Contains(s, key) {
		t.Fatalf("want exactly the last 20 chars once, got: %s", s)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %v", fi.Mode().Perm())
	}
}

func TestPreapproveClaudeAPIKeyBadJSONLeftAlone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".claude.json")
	_ = os.WriteFile(path, []byte("{not json"), 0o600)
	if err := preapproveClaudeAPIKey([]string{"CLAUDE_CONFIG_DIR=" + dir}, "sk-secret-key-value-123456"); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("err = %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "{not json" {
		t.Fatal("file modified")
	}
}

// A single-file bind mount cannot be replaced by rename (EBUSY): fall back to
// writing in place.
func TestPreapproveClaudeAPIKeyRenameFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".claude.json")
	_ = os.WriteFile(path, []byte(`{"theme":"dark"}`), 0o600)
	orig := renameFile
	renameFile = func(string, string) error { return syscall.EBUSY }
	t.Cleanup(func() { renameFile = orig })
	key := "sk-ant-0123456789abcdefghijklmnop"
	if err := preapproveClaudeAPIKey([]string{"CLAUDE_CONFIG_DIR=" + dir}, key); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), key[len(key)-20:]) || !strings.Contains(string(b), `"theme"`) {
		t.Fatalf("not written in place: %s", b)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, ".claude.json.ate-*")); len(m) != 0 {
		t.Fatalf("temp file left: %v", m)
	}
}
