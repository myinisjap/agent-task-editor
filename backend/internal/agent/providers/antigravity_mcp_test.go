package providers

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

func agyTaskGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, a := range [][]string{{"init", "-q"}, {"config", "user.email", "a@b.c"}, {"config", "user.name", "t"}} {
		c := exec.Command("git", a...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
	return dir
}

func agyTaskGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func agyMCPRunner(bin string) *AntigravityRunner {
	return &AntigravityRunner{BinaryPath: bin, MCP: &MCPManager{ServerBinary: "/opt/ate-mcp"}}
}

// body copies the workspace config to $OUT, then reports success via the result file.
const agyReadCfgBody = `cp .agents/mcp_config.json "$OUT"
git status --porcelain > "$OUT.status"
rf=$(sed -n 's/.*"RESULT_FILE":"\([^"]*\)".*/\1/p' .agents/mcp_config.json)
echo "$rf" >> "$OUT.rf"
printf '{"status":"completed","outcome":"success"}' > "$rf"
`

func TestAntigravityMCP_WiredAndCleaned(t *testing.T) {
	out := filepath.Join(t.TempDir(), "cfg.json")
	bin, log := writeFakeAgy(t, "OUT='"+out+"'\n"+agyReadCfgBody)
	in := agyInput(t)
	in.RepoPath = agyTaskGitRepo(t)
	res, err := runAgy(t, agyMCPRunner(bin), in)
	if err != nil || res.Outcome != "success" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	cfg, _ := os.ReadFile(out)
	for _, want := range []string{`"task-editor"`, `"/opt/ate-mcp"`, `RESULT_FILE`, `RUN_ID`} {
		if !strings.Contains(string(cfg), want) {
			t.Errorf("config missing %s: %s", want, cfg)
		}
	}
	calls, _ := os.ReadFile(log)
	if !strings.Contains(string(calls), "call_mcp_tool") || strings.Contains(string(calls), "NOT available") {
		t.Errorf("prompt note wrong: %s", calls)
	}
	if st, _ := os.ReadFile(out + ".status"); strings.Contains(string(st), ".agents") {
		t.Errorf("git status shows .agents: %s", st)
	}
	if ex, _ := os.ReadFile(filepath.Join(in.RepoPath, ".git", "info", "exclude")); !strings.Contains(string(ex), agyMCPExcludeLine) {
		t.Errorf("exclude missing line: %s", ex)
	}
	if _, err := os.Stat(filepath.Join(in.RepoPath, ".agents")); !os.IsNotExist(err) {
		t.Errorf(".agents should be removed: %v", err)
	}
}

func TestAntigravityMCP_SequentialRunsDistinctResultFiles(t *testing.T) {
	out := filepath.Join(t.TempDir(), "cfg.json")
	bin, _ := writeFakeAgy(t, "OUT='"+out+"'\n"+agyReadCfgBody)
	in := agyInput(t)
	in.RepoPath = agyTaskGitRepo(t)
	r := agyMCPRunner(bin)
	for i := 0; i < 2; i++ {
		if res, err := runAgy(t, r, in); err != nil || res.Outcome != "success" {
			t.Fatalf("run %d res=%+v err=%v", i, res, err)
		}
		if _, err := os.Stat(filepath.Join(in.RepoPath, ".agents", "mcp_config.json")); !os.IsNotExist(err) {
			t.Fatalf("config left after run %d", i)
		}
	}
	rf, _ := os.ReadFile(out + ".rf")
	lines := strings.Fields(string(rf))
	if len(lines) != 2 || lines[0] == lines[1] {
		t.Errorf("result files = %v", lines)
	}
}

func TestAntigravityMCP_RepoTrackedFileUntouched(t *testing.T) {
	repo := agyTaskGitRepo(t)
	file := filepath.Join(repo, ".agents", "mcp_config.json")
	_ = os.MkdirAll(filepath.Dir(file), 0o755)
	const own = `{"mcpServers":{"mine":{"command":"x"}}}`
	_ = os.WriteFile(file, []byte(own), 0o644)
	agyTaskGit(t, repo, "add", "-A")
	agyTaskGit(t, repo, "commit", "-qm", "init")

	fixture, _ := filepath.Abs("testdata/agy_stream.ndjson")
	bin, log := writeFakeAgy(t, "cat '"+fixture+"'\n")
	in := agyInput(t)
	in.RepoPath = repo
	logCh := make(chan agent.LogEntry, 1024)
	res, err := agyMCPRunner(bin).Run(context.Background(), in, logCh)
	close(logCh)
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != "success" {
		t.Errorf("marker fallback: %+v", res)
	}
	found := false
	for e := range logCh {
		if strings.Contains(e.Content, "repo has its own .agents/mcp_config.json") {
			found = true
		}
	}
	if !found {
		t.Error("no log line about repo-owned config")
	}
	if got, _ := os.ReadFile(file); string(got) != own {
		t.Errorf("repo file modified: %s", got)
	}
	calls, _ := os.ReadFile(log)
	if !strings.Contains(string(calls), "NOT available") || strings.Contains(string(calls), "mcp(task-editor/") {
		t.Errorf("args: %s", calls)
	}
}

func TestAntigravityMCP_CleanupOnFailureAndCancel(t *testing.T) {
	cfg := func(repo string) string { return filepath.Join(repo, ".agents") }
	// failure
	bin, _ := writeFakeAgy(t, "exit 1\n")
	in := agyInput(t)
	in.RepoPath = agyTaskGitRepo(t)
	_, _ = runAgy(t, agyMCPRunner(bin), in)
	if _, err := os.Stat(cfg(in.RepoPath)); !os.IsNotExist(err) {
		t.Errorf("left after failure: %v", err)
	}
	// cancel
	bin, _ = writeFakeAgy(t, "sleep 30\n")
	in = agyInput(t)
	in.RepoPath = agyTaskGitRepo(t)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	logCh := make(chan agent.LogEntry, 1024)
	_, _ = agyMCPRunner(bin).Run(ctx, in, logCh)
	if _, err := os.Stat(cfg(in.RepoPath)); !os.IsNotExist(err) {
		t.Errorf("left after cancel: %v", err)
	}
}

func TestAntigravityMCP_StaleFile(t *testing.T) {
	out := filepath.Join(t.TempDir(), "cfg.json")
	bin, _ := writeFakeAgy(t, "OUT='"+out+"'\n"+agyReadCfgBody)

	// ate-shaped stale file is replaced.
	in := agyInput(t)
	in.RepoPath = agyTaskGitRepo(t)
	file := filepath.Join(in.RepoPath, ".agents", "mcp_config.json")
	_ = os.MkdirAll(filepath.Dir(file), 0o755)
	_ = os.WriteFile(file, []byte(`{"mcpServers":{"task-editor":{"command":"old","env":{"API_TOKEN":"bogus"}}}}`), 0o600)
	if res, err := runAgy(t, agyMCPRunner(bin), in); err != nil || res.Outcome != "success" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if cfg, _ := os.ReadFile(out); strings.Contains(string(cfg), "bogus") || !strings.Contains(string(cfg), "/opt/ate-mcp") {
		t.Errorf("stale not replaced: %s", cfg)
	}

	// untracked non-ate file is left alone.
	in = agyInput(t)
	in.RepoPath = agyTaskGitRepo(t)
	file = filepath.Join(in.RepoPath, ".agents", "mcp_config.json")
	_ = os.MkdirAll(filepath.Dir(file), 0o755)
	const own = `{"mcpServers":{"mine":{"command":"x"}}}`
	_ = os.WriteFile(file, []byte(own), 0o600)
	fixture, _ := filepath.Abs("testdata/agy_stream.ndjson")
	bin2, _ := writeFakeAgy(t, "cat '"+fixture+"'\n")
	if res, err := runAgy(t, agyMCPRunner(bin2), in); err != nil || res.Outcome != "success" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if got, _ := os.ReadFile(file); string(got) != own {
		t.Errorf("foreign file modified: %s", got)
	}
}
