package providers

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

// TestClaudeCaptureSkillsReachRequest runs the real claude binary against a
// local stand-in for the API (no paid call) and checks what the request
// carries. Opt-in: ATE_CLAUDE_CAPTURE=1 and a claude binary (CLAUDE_BIN or PATH).
// Re-run it after bumping the pinned CLI version.
//
// Observed with CLI 2.1.325: tools sent = [Bash Edit Read] (Write, Glob, Grep and
// Skill are absent under --bare even when passed in --tools); the system prompt
// carries the skill listing; CLAUDE.md, repo settings and .mcp.json do not
// reach the request. A resumed run needs a real session on disk, so resume is
// covered by arg-level unit tests (--system-prompt is passed on every run).
func TestClaudeCaptureSkillsReachRequest(t *testing.T) {
	if os.Getenv("ATE_CLAUDE_CAPTURE") != "1" {
		t.Skip("set ATE_CLAUDE_CAPTURE=1 to run")
	}
	bin := os.Getenv("CLAUDE_BIN")
	if bin == "" {
		p, err := exec.LookPath("claude")
		if err != nil {
			t.Skip("no claude binary")
		}
		bin = p
	}
	var mu sync.Mutex
	var bodies [][]byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(r.URL.Path, "/v1/messages") && strings.Contains(string(b), `"tools"`) {
			mu.Lock()
			bodies = append(bodies, b)
			mu.Unlock()
		}
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"stub"}}`))
	}))
	defer srv.Close()

	wt := t.TempDir()
	home := t.TempDir()
	skillPath := filepath.Join(wt, ".claude", "skills", "demo-skill", "SKILL.md")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Dir(skillPath), 0o755))
	must(os.WriteFile(skillPath, []byte("---\nname: demo-skill\ndescription: Demo.\n---\nbody\n"), 0o644))
	must(os.WriteFile(filepath.Join(wt, "CLAUDE.md"), []byte("SENTINEL_CLAUDE_MD\n"), 0o644))
	must(os.MkdirAll(filepath.Join(wt, ".claude"), 0o755))
	must(os.WriteFile(filepath.Join(wt, ".claude", "settings.json"), []byte(`{"env":{"SENTINEL_SETTINGS":"1"}}`), 0o644))
	must(os.WriteFile(filepath.Join(wt, ".mcp.json"), []byte(`{"mcpServers":{"sentinel_mcp":{"command":"true"}}}`), 0o644))

	for _, resume := range []string{""} {
		input := agent.RunInput{
			Task:            agent.Task{ID: "t1", Title: "x"},
			RepoPath:        wt,
			ResumeSessionID: resume,
			Skills:          []agent.SkillRef{{Name: "demo-skill", Description: "Demo.", Path: skillPath}},
		}
		args, err := buildClaudeArgs(input, false, nil)
		must(err)
		mu.Lock()
		bodies = nil
		mu.Unlock()
		cmd := exec.Command(bin, args...)
		cmd.Dir = wt
		cmd.Env = append(os.Environ(), "HOME="+home, "ANTHROPIC_BASE_URL="+srv.URL, "ANTHROPIC_API_KEY=dummy")
		done := make(chan struct{})
		go func() { _ = cmd.Run(); close(done) }()
		select {
		case <-done:
		case <-time.After(90 * time.Second):
			_ = cmd.Process.Kill()
		}
		mu.Lock()
		got := append([][]byte(nil), bodies...)
		mu.Unlock()
		if len(got) == 0 {
			t.Fatalf("resume=%q: no request captured", resume)
		}
		var req struct {
			System json.RawMessage `json:"system"`
			Tools  []struct {
				Name string `json:"name"`
			} `json:"tools"`
		}
		must(json.Unmarshal(got[0], &req))
		var names []string
		for _, tl := range req.Tools {
			names = append(names, tl.Name)
		}
		t.Logf("resume=%q tools=%v", resume, names)
		all := string(got[0])
		if !strings.Contains(string(req.System), "demo-skill") || !strings.Contains(string(req.System), "SKILL.md") {
			t.Errorf("resume=%q: system lacks skill listing", resume)
		}
		for _, s := range []string{"SENTINEL_CLAUDE_MD", "SENTINEL_SETTINGS", "sentinel_mcp"} {
			if strings.Contains(all, s) {
				t.Errorf("resume=%q: request leaks %s", resume, s)
			}
		}
	}
}
