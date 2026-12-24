package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeStub(t *testing.T, name, body string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

// launchArgs starts a chat via ensure() with the real terminalCommand and
// returns the "ARGS:..." line printed by the stub CLI.
func launchArgs(t *testing.T, m *TerminalManager, id, dir, provider string, resume bool) string {
	t.Helper()
	s, err := m.ensure(id, dir, provider, "", resume, "", nil, nil)
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	t.Cleanup(func() { m.Stop(id) })
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		out := string(s.scrollback)
		s.mu.Unlock()
		if i := strings.Index(out, "ARGS:"); i >= 0 {
			if j := strings.IndexAny(out[i:], "\r\n"); j > 0 {
				return strings.TrimSpace(out[i : i+j])
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("no ARGS output")
	return ""
}

func opencodeFixture(t *testing.T, mode string) (m *TerminalManager, chatA, chatB, task, other, calls string) {
	root := t.TempDir()
	chatA, chatB, task, other = filepath.Join(root, "chatA"), filepath.Join(root, "chatB"), filepath.Join(root, "task1"), filepath.Join(root, "empty")
	for _, d := range []string{chatA, chatB, task, other} {
		_ = os.MkdirAll(d, 0o755)
	}
	link := filepath.Join(root, "linkB")
	if err := os.Symlink(chatB, link); err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(root, "sessions.json")
	data := fmt.Sprintf(`[
{"id":"ses_A","directory":%q,"updated":100},
{"id":"ses_B","directory":%q,"updated":200},
{"id":"ses_T","directory":%q,"updated":900},
{"id":"ses_A2","directory":%q,"updated":300}]`, chatA, link+"/.", task, chatA+"/")
	_ = os.WriteFile(fixture, []byte(data), 0o644)
	calls = filepath.Join(root, "calls")
	var body string
	switch mode {
	case "ok":
		body = `if [ "$1" = session ]; then echo x >> "$CALLS"; cat "$FIXTURE"; exit 0; fi
`
	case "fail":
		body = `if [ "$1" = session ]; then echo x >> "$CALLS"; echo garbage; exit 1; fi
`
	case "garbage":
		body = `if [ "$1" = session ]; then echo not-json; exit 0; fi
`
	case "sleep":
		body = `if [ "$1" = session ]; then exec sleep 30; fi
`
	}
	writeStub(t, "opencode", body+"echo \"ARGS:$*\"\nexec cat\n")
	m = NewTerminalManager()
	m.ChatEnv = func(string, map[string]string) ([]string, error) {
		return append(os.Environ(), "FIXTURE="+fixture, "CALLS="+calls), nil
	}
	return
}

func TestOpencodeResumeOwnSession(t *testing.T) {
	m, a, b, task, other, _ := opencodeFixture(t, "ok")
	if got := launchArgs(t, m, "ca", a, "opencode", true); !strings.HasSuffix(got, "--session ses_A2") {
		t.Errorf("chat A: %q", got)
	}
	if got := launchArgs(t, m, "cb", b, "opencode", true); !strings.HasSuffix(got, "--session ses_B") {
		t.Errorf("chat B: %q", got)
	}
	if got := launchArgs(t, m, "ct", task, "opencode", true); !strings.HasSuffix(got, "--session ses_T") {
		t.Errorf("task: %q", got)
	}
	got := launchArgs(t, m, "co", other, "opencode", true)
	if strings.Contains(got, "--session") || strings.Contains(got, "--continue") {
		t.Errorf("no match should start fresh: %q", got)
	}
}

func TestOpencodeResumeLookupFailureStartsFresh(t *testing.T) {
	for _, mode := range []string{"fail", "garbage"} {
		m, a, _, _, _, _ := opencodeFixture(t, mode)
		got := launchArgs(t, m, "ca", a, "opencode", true)
		if strings.Contains(got, "--session") || strings.Contains(got, "--continue") {
			t.Errorf("%s: %q", mode, got)
		}
	}
}

func TestOpencodeResumeLookupTimeout(t *testing.T) {
	old := opencodeLookupTimeout
	opencodeLookupTimeout = 200 * time.Millisecond
	t.Cleanup(func() { opencodeLookupTimeout = old })
	m, a, _, _, _, _ := opencodeFixture(t, "sleep")
	start := time.Now()
	got := launchArgs(t, m, "ca", a, "opencode", true)
	if strings.Contains(got, "--session") {
		t.Errorf("%q", got)
	}
	if time.Since(start) > 10*time.Second {
		t.Errorf("timeout not enforced: %v", time.Since(start))
	}
}

func TestOpencodeNoResumeSkipsLookup(t *testing.T) {
	m, a, _, _, _, calls := opencodeFixture(t, "ok")
	got := launchArgs(t, m, "ca", a, "opencode", false)
	if strings.Contains(got, "--session") {
		t.Errorf("%q", got)
	}
	if _, err := os.Stat(calls); err == nil {
		t.Error("lookup ran with resume=false")
	}
}

func claudeFixture(t *testing.T) (m *TerminalManager, home, work string) {
	home, work = t.TempDir(), t.TempDir()
	writeStub(t, "claude", "echo \"ARGS:$*\"\nexec cat\n")
	m = NewTerminalManager()
	m.ChatEnv = func(string, map[string]string) ([]string, error) {
		var env []string
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") && !strings.HasPrefix(kv, "HOME=") {
				env = append(env, kv)
			}
		}
		return append(env, "HOME="+home), nil
	}
	return
}

func writeTranscript(t *testing.T, path, content string) {
	t.Helper()
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const userLine = `{"type":"user","message":{"content":"hi"}}` + "\n"

func TestClaudeUnusedChatStartsWithOwnID(t *testing.T) {
	m, _, work := claudeFixture(t)
	want := "--session-id " + chatClaudeSessionID("chat1")
	got := launchArgs(t, m, "chat1", work, "claude", true)
	if !strings.HasSuffix(got, want) || strings.Contains(got, "--continue") {
		t.Errorf("got %q want suffix %q", got, want)
	}
}

func TestClaudeUsedChatResumes(t *testing.T) {
	m, home, work := claudeFixture(t)
	id := chatClaudeSessionID("chat2")
	writeTranscript(t, filepath.Join(home, ".claude", "projects", "whatever", id+".jsonl"), userLine)
	got := launchArgs(t, m, "chat2", work, "claude", true)
	if !strings.HasSuffix(got, "--resume "+id) {
		t.Errorf("got %q", got)
	}
}

func TestClaudeEmptyTranscriptNotAConversation(t *testing.T) {
	m, home, work := claudeFixture(t)
	id := chatClaudeSessionID("chat3")
	writeTranscript(t, filepath.Join(home, ".claude", "projects", "p", id+".jsonl"), `{"type":"summary"}`+"\n")
	got := launchArgs(t, m, "chat3", work, "claude", true)
	if !strings.HasSuffix(got, "--session-id "+id) {
		t.Errorf("got %q", got)
	}
}

func TestClaudeLegacyChatResumesWorktreeSession(t *testing.T) {
	m, home, work := claudeFixture(t)
	legacy := "11111111-2222-3333-4444-555555555555"
	writeTranscript(t, filepath.Join(home, ".claude", "projects", encodeClaudeProject(canonPath(work)), legacy+".jsonl"), userLine)
	got := launchArgs(t, m, "chat4", work, "claude", true)
	if !strings.HasSuffix(got, "--resume "+legacy) {
		t.Errorf("got %q", got)
	}
}

func TestClaudeConfigDirPrecedence(t *testing.T) {
	m, home, work := claudeFixture(t)
	cfg := t.TempDir()
	base := m.ChatEnv
	m.ChatEnv = func(p string, c map[string]string) ([]string, error) {
		e, _ := base(p, c)
		return append(e, "CLAUDE_CONFIG_DIR="+cfg), nil
	}
	id := chatClaudeSessionID("chat5")
	writeTranscript(t, filepath.Join(home, ".claude", "projects", "p", id+".jsonl"), userLine) // ignored
	got := launchArgs(t, m, "chat5", work, "claude", true)
	if !strings.HasSuffix(got, "--session-id "+id) {
		t.Errorf("HOME dir should be ignored: %q", got)
	}
}

func TestChatClaudeSessionID(t *testing.T) {
	a, b := chatClaudeSessionID("x"), chatClaudeSessionID("y")
	if a != chatClaudeSessionID("x") || a == b || len(a) != 36 {
		t.Errorf("bad ids %q %q", a, b)
	}
}

func TestClaudeUnreadableTranscriptKeptAndResumed(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read 0000 files")
	}
	m, home, work := claudeFixture(t)
	id := chatClaudeSessionID("chat6")
	p := filepath.Join(home, ".claude", "projects", "p", id+".jsonl")
	writeTranscript(t, p, userLine)
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	got := launchArgs(t, m, "chat6", work, "claude", true)
	if !strings.HasSuffix(got, "--resume "+id) {
		t.Errorf("got %q", got)
	}
	if _, err := os.Stat(p); err != nil {
		t.Errorf("transcript removed: %v", err)
	}
}

func agyWorktree(t *testing.T, dirStyle bool) string {
	t.Helper()
	wt := t.TempDir()
	admin := filepath.Join(t.TempDir(), "admin")
	if err := os.MkdirAll(admin, 0o755); err != nil {
		t.Fatal(err)
	}
	if dirStyle {
		admin = filepath.Join(wt, ".git")
		if err := os.MkdirAll(admin, 0o755); err != nil {
			t.Fatal(err)
		}
		return wt
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+admin+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return wt
}

func TestResolveChatResumeAntigravity(t *testing.T) {
	for _, dirStyle := range []bool{false, true} {
		wt := agyWorktree(t, dirStyle)
		if got := resolveChatResume("antigravity", "a", wt, true, nil); got != (resumeSpec{}) {
			t.Fatalf("unused reopen: %+v", got)
		}
		markAgyChatUsed(wt, "a")
		if got := resolveChatResume("antigravity", "a", wt, false, nil); got != (resumeSpec{}) {
			t.Fatalf("first launch: %+v", got)
		}
		if got := resolveChatResume("antigravity", "a", wt, true, nil); !got.Resume {
			t.Fatalf("used reopen: %+v", got)
		}
		if got := resolveChatResume("antigravity", "b", wt, true, nil); got.Resume {
			t.Fatalf("other chat must not resume: %+v", got)
		}
	}
	bad := t.TempDir()
	markAgyChatUsed(bad, "a")
	if got := resolveChatResume("antigravity", "a", bad, true, nil); got.Resume {
		t.Fatalf("unresolvable .git: %+v", got)
	}
}
