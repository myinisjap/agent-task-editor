package storage_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every statement that updates agent_configs, workflows or repos must bump the
// revision, or a stale editor could overwrite the change unnoticed. The lock
// queries and clone-status writes (not editable config) are the only
// exceptions.
func TestConfigUpdatesBumpRevision(t *testing.T) {
	allow := map[string]bool{
		"LockAgentConfigRow":    true,
		"LockWorkflowRow":       true,
		"LockRepoRow":           true,
		"SetRepoCloneStatus":    true,
		"FailInterruptedClones": true,
	}
	files, _ := filepath.Glob("queries/*.sql")
	if len(files) == 0 {
		t.Fatal("no query files found")
	}
	upd := regexp.MustCompile(`(?is)\bUPDATE\s+(agent_configs|workflows|repos)\b`)
	name := regexp.MustCompile(`(?m)^-- name:\s+(\w+)`)
	for _, f := range files {
		b, _ := os.ReadFile(f)
		parts := strings.Split(string(b), "-- name:")
		for _, p := range parts[1:] {
			p = "-- name:" + p
			m := name.FindStringSubmatch(p)
			if m == nil || !upd.MatchString(p) || allow[m[1]] {
				continue
			}
			if !strings.Contains(p, "revision = revision + 1") {
				t.Errorf("%s: %s updates a config table without `revision = revision + 1`", f, m[1])
			}
		}
	}
}
