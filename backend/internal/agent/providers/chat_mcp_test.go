package providers

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/gitcmd"
	"github.com/myinisjap/agent-task-editor/backend/internal/scopedtoken"
)

func TestNewChatMCPProvisioner_EmptyBinaryDisabled(t *testing.T) {
	if p := NewChatMCPProvisioner("", "http://localhost:8080"); p != nil {
		t.Fatal("expected nil provisioner when binary is empty")
	}
}

func TestChatMCPProvisioner_Claude_WritesMCPConfig(t *testing.T) {
	p := NewChatMCPProvisioner("/app/mcp-board", "http://localhost:8080")
	args, env, cleanup, err := p("claude", "sess-1", "")
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	defer cleanup()

	if len(env) != 0 {
		t.Errorf("claude should use args, not env; got env %v", env)
	}
	if len(args) != 2 || args[0] != "--mcp-config" {
		t.Fatalf("expected [--mcp-config <file>], got %v", args)
	}
	file := args[1]
	data, rerr := os.ReadFile(file)
	if rerr != nil {
		t.Fatalf("read config file: %v", rerr)
	}
	var cfg mcpConfig
	if uerr := json.Unmarshal(data, &cfg); uerr != nil {
		t.Fatalf("unmarshal config: %v", uerr)
	}
	entry, ok := cfg.MCPServers[boardMCPServerName]
	if !ok {
		t.Fatalf("config missing %q server; got %v", boardMCPServerName, cfg.MCPServers)
	}
	if entry.Command != "/app/mcp-board" {
		t.Errorf("command: want /app/mcp-board, got %q", entry.Command)
	}
	if entry.Env["BACKEND_URL"] != "http://localhost:8080" {
		t.Errorf("BACKEND_URL: got %q", entry.Env["BACKEND_URL"])
	}
	tok := entry.Env["API_TOKEN"]
	if !strings.HasPrefix(tok, "ate_") || len(tok) < 64 {
		t.Errorf("API_TOKEN should be a scoped token, got %q", tok)
	}
	g, live := scopedtoken.Default.Lookup(tok)
	if !live || g.Kind != scopedtoken.KindChat || g.Chat != "sess-1" {
		t.Errorf("token not a live chat grant for sess-1: %+v live=%v", g, live)
	}
	// The config lives in a private 0700 per-session dir.
	st, serr := os.Stat(filepath.Dir(file))
	if serr != nil || st.Mode().Perm() != 0700 {
		t.Errorf("config dir perms: %v %v", st, serr)
	}

	// cleanup removes the temp files and revokes the token.
	cleanup()
	if _, statErr := os.Stat(file); !os.IsNotExist(statErr) {
		t.Errorf("cleanup did not remove config file %s", file)
	}
	if _, live := scopedtoken.Default.Lookup(tok); live {
		t.Error("chat token still valid after cleanup")
	}
}

func TestChatMCPProvisioner_NeverEmbedsAdminToken(t *testing.T) {
	t.Setenv("API_TOKEN", "admin-secret")
	p := NewChatMCPProvisioner("/app/mcp-board", "http://localhost:8080")
	for _, prov := range []string{"claude", "codex_cli"} {
		args, env, cleanup, err := p(prov, "sess-x-"+prov, "")
		if err != nil {
			t.Fatal(err)
		}
		var blob string
		if prov == "codex_cli" {
			// codex carries the config inline as -c overrides.
			blob = strings.Join(args, " ") + strings.Join(env, " ")
		} else if len(args) == 2 {
			b, _ := os.ReadFile(args[1])
			blob = string(b)
		}
		if blob == "" || strings.Contains(blob, "admin-secret") {
			t.Errorf("%s: config missing or contains admin token: %q", prov, blob)
		}
		cleanup()
	}
}

func TestChatMCPProvisioner_Codex_UsesConfigOverrides(t *testing.T) {
	p := NewChatMCPProvisioner("/app/mcp-board", "http://localhost:8080")
	args, env, cleanup, err := p("codex_cli", "sess-4", "")
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	defer cleanup()

	if len(env) != 0 {
		t.Errorf("codex must not override env (CODEX_HOME holds the user's login), got %v", env)
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "-c mcp_servers."+boardMCPServerName+`.command="/app/mcp-board"`) {
		t.Errorf("missing board server command override, args %v", args)
	}
	if !strings.Contains(joined, "mcp_servers."+boardMCPServerName+".env.API_TOKEN=") {
		t.Errorf("missing scoped API token override, args %v", args)
	}
}
func TestChatMCPProvisioner_UnsupportedProvider_NoInjection(t *testing.T) {
	p := NewChatMCPProvisioner("/app/mcp-board", "http://localhost:8080")
	args, env, cleanup, err := p("opencode", "sess-5", "")
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	defer cleanup()
	if len(args) != 0 || len(env) != 0 {
		t.Errorf("opencode should get no injection; args=%v env=%v", args, env)
	}
}

func TestChatMCPProvisioner_ToolProfile(t *testing.T) {
	for _, c := range []struct{ in, want string }{{"", "full"}, {"create", "create"}, {"admin", "admin"}} {
		p := NewChatMCPProvisioner("/app/mcp-board", "http://localhost:8080", c.in)
		args, _, cleanup, err := p("claude", "s", "")
		if err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(args[1])
		cleanup()
		var cfg mcpConfig
		if err := json.Unmarshal(data, &cfg); err != nil {
			t.Fatal(err)
		}
		if got := cfg.MCPServers[boardMCPServerName].Env["TOOL_PROFILE"]; got != c.want {
			t.Errorf("profile %q: TOOL_PROFILE = %q, want %q", c.in, got, c.want)
		}
	}
}

func agyGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := gitcmd.Run(context.Background(), dir, "init", "-q"); err != nil {
		t.Skipf("git unavailable: %v", err)
	}
	return dir
}

func TestChatMCPProvisioner_Antigravity_WritesWorkspaceConfig(t *testing.T) {
	t.Setenv("API_TOKEN", "admin-secret")
	p := NewChatMCPProvisioner("/app/mcp-board", "http://localhost:8080")
	dir := agyGitRepo(t)
	args, env, cleanup, err := p("antigravity", "sess-agy", dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(args) != 0 || len(env) != 0 {
		t.Errorf("want no args/env, got %v %v", args, env)
	}
	file := filepath.Join(dir, ".agents", "mcp_config.json")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "admin-secret") {
		t.Error("admin token embedded")
	}
	var cfg map[string]map[string]map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	e := cfg["mcpServers"]["task-editor-board"]
	if e == nil {
		t.Fatalf("missing entry: %s", raw)
	}
	if e["command"] != "/app/mcp-board" {
		t.Errorf("command = %v", e["command"])
	}
	if _, has := e["type"]; has {
		t.Error("type key should be omitted")
	}
	envm := e["env"].(map[string]any)
	tok, _ := envm["API_TOKEN"].(string)
	if !strings.HasPrefix(tok, "ate_") || envm["TOOL_PROFILE"] != "full" || envm["BACKEND_URL"] == "" {
		t.Errorf("bad env: %v", envm)
	}
	if g, ok := scopedtoken.Default.Lookup(tok); !ok || g.Kind != scopedtoken.KindChat || g.Chat != "sess-agy" {
		t.Errorf("grant = %+v ok=%v", g, ok)
	}
	if out, _ := gitcmd.Output(context.Background(), dir, "status", "--porcelain"); strings.TrimSpace(string(out)) != "" {
		t.Errorf("git status not clean: %q", out)
	}
	countExclude := func() int {
		out, _ := gitcmd.Output(context.Background(), dir, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude")
		b, _ := os.ReadFile(strings.TrimSpace(string(out)))
		return strings.Count(string(b), "/.agents/mcp_config.json")
	}
	if n := countExclude(); n != 1 {
		t.Errorf("exclude count = %d", n)
	}
	cleanup()
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Error("file not removed")
	}
	if _, err := os.Stat(filepath.Join(dir, ".agents")); !os.IsNotExist(err) {
		t.Error(".agents not removed")
	}
	if _, ok := scopedtoken.Default.Lookup(tok); ok {
		t.Error("token still live")
	}
	_, _, cleanup2, err := p("antigravity", "sess-agy2", dir)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup2()
	if n := countExclude(); n != 1 {
		t.Errorf("exclude count after 2nd = %d", n)
	}
}

func TestChatMCPProvisioner_Antigravity_TrackedConfigUntouched(t *testing.T) {
	p := NewChatMCPProvisioner("/app/mcp-board", "http://localhost:8080")
	dir := agyGitRepo(t)
	file := filepath.Join(dir, ".agents", "mcp_config.json")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	orig := []byte(`{"sentinel":true}`)
	if err := os.WriteFile(file, orig, 0644); err != nil {
		t.Fatal(err)
	}
	if err := gitcmd.Run(context.Background(), dir, "add", ".agents/mcp_config.json"); err != nil {
		t.Fatal(err)
	}
	_, _, cleanup, err := p("antigravity", "sess-agy3", dir)
	if err == nil {
		t.Fatal("expected error")
	}
	cleanup()
	got, _ := os.ReadFile(file)
	if string(got) != string(orig) {
		t.Errorf("file modified: %s", got)
	}
}

func TestChatMCPProvisioner_Antigravity_EmptyWorkDir(t *testing.T) {
	p := NewChatMCPProvisioner("/app/mcp-board", "http://localhost:8080")
	if _, _, _, err := p("antigravity", "s", ""); err == nil {
		t.Error("expected error")
	}
}

func TestChatMCPProvisioner_Antigravity_TrackedButDeletedConfigNotWritten(t *testing.T) {
	p := NewChatMCPProvisioner("/app/mcp-board", "http://localhost:8080")
	dir := agyGitRepo(t)
	file := filepath.Join(dir, ".agents", "mcp_config.json")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(`{"sentinel":true}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := gitcmd.Run(context.Background(), dir, "add", ".agents/mcp_config.json"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	_, _, cleanup, err := p("antigravity", "sess-agy4", dir)
	if err == nil {
		t.Fatal("expected error")
	}
	cleanup()
	if _, serr := os.Stat(file); !os.IsNotExist(serr) {
		t.Error("file must not be written when path is tracked")
	}
}
