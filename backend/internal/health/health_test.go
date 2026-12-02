package health

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agentuser"
)

// fakeDeps builds a Deps whose behaviour is fully driven by the maps/values
// passed in, so checks can be exercised without touching the real environment.
func fakeDeps(onPath map[string]bool, files map[string]bool, env map[string]string, home string, ghAuthed bool) *Deps {
	return &Deps{
		LookPath: func(bin string) (string, error) {
			if onPath[bin] {
				return "/usr/bin/" + bin, nil
			}
			return "", errors.New("not found")
		},
		FileExists: func(p string) bool { return files[p] },
		Getenv:     func(k string) string { return env[k] },
		HomeDir:    func() (string, error) { return home, nil },
		CredHome:   func() (string, error) { return home, nil },
		CredExists: func(p string) bool { return files[p] },
		GHAuthStatus: func() (bool, string) {
			if ghAuthed {
				return true, "gh auth"
			}
			return false, "no creds"
		},
	}
}

// find returns the check with the given id, or fails the test.
func find(t *testing.T, checks []Check, id string) Check {
	t.Helper()
	for _, c := range checks {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("check %q not found in %+v", id, checks)
	return Check{}
}

func hasID(checks []Check, id string) bool {
	for _, c := range checks {
		if c.ID == id {
			return true
		}
	}
	return false
}

func TestClaudeCheck_MissingBinary(t *testing.T) {
	d := fakeDeps(nil, nil, nil, "/home/u", false)
	got := find(t, Checks(Input{}, d), "claude_cli")
	if got.Status != StatusError {
		t.Fatalf("status = %q, want error", got.Status)
	}
	if got.Hint == "" {
		t.Fatalf("expected a fix hint")
	}
}

func TestClaudeCheck_InstalledButNoCreds(t *testing.T) {
	d := fakeDeps(map[string]bool{"claude": true}, nil, nil, "/home/u", false)
	got := find(t, Checks(Input{}, d), "claude_cli")
	if got.Status != StatusWarn {
		t.Fatalf("status = %q, want warn", got.Status)
	}
}

func TestClaudeCheck_AuthViaCredentialsFile(t *testing.T) {
	files := map[string]bool{"/home/u/.claude/.credentials.json": true}
	d := fakeDeps(map[string]bool{"claude": true}, files, nil, "/home/u", false)
	got := find(t, Checks(Input{}, d), "claude_cli")
	if got.Status != StatusOK {
		t.Fatalf("status = %q, want ok", got.Status)
	}
}

func TestClaudeCheck_AuthViaEnv(t *testing.T) {
	env := map[string]string{"ANTHROPIC_API_KEY": "sk-test"}
	d := fakeDeps(map[string]bool{"claude": true}, nil, env, "/home/u", false)
	got := find(t, Checks(Input{}, d), "claude_cli")
	if got.Status != StatusOK {
		t.Fatalf("status = %q, want ok", got.Status)
	}
}

func TestCodexCheck_MissingBinary(t *testing.T) {
	d := fakeDeps(nil, nil, nil, "/home/u", false)
	got := find(t, Checks(Input{Providers: map[string]bool{"codex_cli": true}}, d), "codex_cli")
	if got.Status != StatusError {
		t.Fatalf("status = %q, want error", got.Status)
	}
	if got.Hint == "" {
		t.Fatalf("expected a fix hint")
	}
}

func TestCodexCheck_InstalledButNoCreds(t *testing.T) {
	d := fakeDeps(map[string]bool{"codex": true}, nil, nil, "/home/u", false)
	got := find(t, Checks(Input{Providers: map[string]bool{"codex_cli": true}}, d), "codex_cli")
	if got.Status != StatusWarn {
		t.Fatalf("status = %q, want warn", got.Status)
	}
}

func TestCodexCheck_AuthViaEnv(t *testing.T) {
	env := map[string]string{"OPENAI_API_KEY": "k"}
	d := fakeDeps(map[string]bool{"codex": true}, nil, env, "/home/u", false)
	got := find(t, Checks(Input{Providers: map[string]bool{"codex_cli": true}}, d), "codex_cli")
	if got.Status != StatusOK {
		t.Fatalf("status = %q, want ok", got.Status)
	}
}

func TestCodexCheck_AuthViaCredentialsFile(t *testing.T) {
	files := map[string]bool{"/home/u/.codex/auth.json": true}
	d := fakeDeps(map[string]bool{"codex": true}, files, nil, "/home/u", false)
	got := find(t, Checks(Input{Providers: map[string]bool{"codex_cli": true}}, d), "codex_cli")
	if got.Status != StatusOK {
		t.Fatalf("status = %q, want ok", got.Status)
	}
}

func TestBinaryCheck_Present(t *testing.T) {
	d := fakeDeps(map[string]bool{"qwen": true}, nil, map[string]string{"OPENAI_API_KEY": "x"}, "/home/u", false)
	got := find(t, Checks(Input{Providers: map[string]bool{"qwen_code": true}}, d), "qwen_cli")
	if got.Status != StatusOK {
		t.Fatalf("status = %q, want ok", got.Status)
	}
}

func TestRemovedProviderCheck(t *testing.T) {
	d := fakeDeps(nil, nil, nil, "/home/u", false)
	for _, p := range []string{"anthropic", "llm", "openai"} {
		got := find(t, Checks(Input{Providers: map[string]bool{p: true}}, d), "removed_provider_"+p)
		if got.Status != StatusError || got.Hint == "" {
			t.Errorf("%s: want error with hint, got %+v", p, got)
		}
	}
}

func TestMCPCheck(t *testing.T) {
	d := fakeDeps(nil, nil, nil, "/home/u", false)
	got := find(t, Checks(Input{}, d), "mcp_sidecar")
	if got.Status != StatusWarn {
		t.Fatalf("unset MCP should warn, got %q", got.Status)
	}

	got = find(t, Checks(Input{MCPBinary: "/opt/mcp"}, d), "mcp_sidecar")
	if got.Status != StatusError {
		t.Fatalf("configured-but-missing MCP should error, got %q", got.Status)
	}

	d = fakeDeps(nil, map[string]bool{"/opt/mcp": true}, nil, "/home/u", false)
	got = find(t, Checks(Input{MCPBinary: "/opt/mcp"}, d), "mcp_sidecar")
	if got.Status != StatusOK {
		t.Fatalf("present MCP should be ok, got %q", got.Status)
	}
}

func TestGHCheck(t *testing.T) {
	d := fakeDeps(nil, nil, nil, "/home/u", true)
	if find(t, Checks(Input{}, d), "gh_auth").Status != StatusOK {
		t.Fatalf("authed gh should be ok")
	}
	d = fakeDeps(nil, nil, nil, "/home/u", false)
	if find(t, Checks(Input{}, d), "gh_auth").Status != StatusWarn {
		t.Fatalf("unauthed gh should warn")
	}
}

func TestDBSizeCheck(t *testing.T) {
	d := fakeDeps(nil, nil, nil, "/home/u", false)

	// Unreadable/zero size: warn, but never error (a large DB isn't itself a
	// failure state).
	got := find(t, Checks(Input{}, d), "db_size")
	if got.Status != StatusWarn {
		t.Fatalf("status = %q, want warn when size is 0/unreadable", got.Status)
	}

	got = find(t, Checks(Input{DBSizeBytes: 44_356_812, AgentLogsCount: 118204}, d), "db_size")
	if got.Status != StatusOK {
		t.Fatalf("status = %q, want ok", got.Status)
	}
	if !strings.Contains(got.Detail, "MB") {
		t.Errorf("expected human-readable MB size in detail, got %q", got.Detail)
	}
	if !strings.Contains(got.Detail, "118,204") {
		t.Errorf("expected thousands-separated row count in detail, got %q", got.Detail)
	}
}

func TestFormatBytes(t *testing.T) {
	cases := []struct {
		in   int64
		want string
	}{
		{0, "0 B"},
		{512, "512 B"},
		{1024, "1.0 KB"},
		{1536, "1.5 KB"},
		{1024 * 1024, "1.0 MB"},
		{1024 * 1024 * 1024, "1.0 GB"},
	}
	for _, c := range cases {
		if got := formatBytes(c.in); got != c.want {
			t.Errorf("formatBytes(%d) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestFormatCount(t *testing.T) {
	cases := []struct {
		in   int64
		want string
	}{
		{0, "0"},
		{7, "7"},
		{999, "999"},
		{1000, "1,000"},
		{118204, "118,204"},
		{1234567, "1,234,567"},
	}
	for _, c := range cases {
		if got := formatCount(c.in); got != c.want {
			t.Errorf("formatCount(%d) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestVersionCheck(t *testing.T) {
	d := fakeDeps(nil, nil, nil, "/home/u", false)

	got := find(t, Checks(Input{}, d), "version")
	if got.Status != StatusOK {
		t.Fatalf("status = %q, want ok", got.Status)
	}
	if got.Detail != "running dev (unreleased build)" {
		t.Errorf("expected dev detail, got %q", got.Detail)
	}

	got = find(t, Checks(Input{Version: "v1.4.0"}, d), "version")
	if got.Status != StatusOK {
		t.Fatalf("status = %q, want ok", got.Status)
	}
	if got.Detail != "running v1.4.0" {
		t.Errorf("expected 'running v1.4.0', got %q", got.Detail)
	}
}

func TestUpdateCheck_DisabledByDefault(t *testing.T) {
	d := fakeDeps(nil, nil, nil, "/home/u", false)
	checks := Checks(Input{Version: "v1.0.0"}, d)
	if hasID(checks, "update_check") {
		t.Fatalf("did not expect update_check row when CheckForUpdates is false")
	}
}

func TestUpdateCheck_UpToDate(t *testing.T) {
	d := fakeDeps(nil, nil, nil, "/home/u", false)
	d.LatestGitHubRelease = func() (string, bool) { return "v1.4.0", true }
	got := find(t, Checks(Input{Version: "v1.4.0", CheckForUpdates: true}, d), "update_check")
	if got.Status != StatusOK {
		t.Fatalf("status = %q, want ok", got.Status)
	}
	if !strings.Contains(got.Detail, "up to date") {
		t.Errorf("expected 'up to date' in detail, got %q", got.Detail)
	}
}

func TestUpdateCheck_UpdateAvailable(t *testing.T) {
	d := fakeDeps(nil, nil, nil, "/home/u", false)
	d.LatestGitHubRelease = func() (string, bool) { return "v1.5.0", true }
	got := find(t, Checks(Input{Version: "v1.4.0", CheckForUpdates: true}, d), "update_check")
	if got.Status != StatusWarn {
		t.Fatalf("status = %q, want warn", got.Status)
	}
	if !strings.Contains(got.Detail, "update available: v1.5.0") {
		t.Errorf("expected 'update available: v1.5.0' in detail, got %q", got.Detail)
	}
	if got.Hint == "" {
		t.Errorf("expected a hint linking to releases")
	}
}

func TestUpdateCheck_FailsSoft(t *testing.T) {
	d := fakeDeps(nil, nil, nil, "/home/u", false)
	d.LatestGitHubRelease = func() (string, bool) { return "", false }
	got := find(t, Checks(Input{Version: "v1.4.0", CheckForUpdates: true}, d), "update_check")
	if got.Status != StatusWarn {
		t.Fatalf("status = %q, want warn (never error)", got.Status)
	}
	if !strings.Contains(got.Detail, "could not check for updates") {
		t.Errorf("expected 'could not check for updates' in detail, got %q", got.Detail)
	}
}

func TestUpdateCheck_DevBuildIsInformationalOnly(t *testing.T) {
	d := fakeDeps(nil, nil, nil, "/home/u", false)
	d.LatestGitHubRelease = func() (string, bool) { return "v1.5.0", true }
	got := find(t, Checks(Input{Version: "dev", CheckForUpdates: true}, d), "update_check")
	if got.Status != StatusWarn {
		t.Fatalf("status = %q, want warn for a dev build", got.Status)
	}
	if !strings.Contains(got.Detail, "v1.5.0") {
		t.Errorf("expected latest tag mentioned in detail, got %q", got.Detail)
	}
}

func TestSemverCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v1.0.0", "v1.0.0", 0},
		{"1.0.0", "v1.0.0", 0},
		{"v1.0.0", "v1.0.1", -1},
		{"v1.0.1", "v1.0.0", 1},
		{"v1.4.0", "v1.5.0", -1},
		{"v2.0.0", "v1.9.9", 1},
		{"v1.4.0-rc1", "v1.4.0", 0},
	}
	for _, c := range cases {
		if got := semverCompare(c.a, c.b); got != c.want {
			t.Errorf("semverCompare(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestRepoBaseDirCheck(t *testing.T) {
	d := fakeDeps(nil, nil, nil, "/home/u", false)
	if find(t, Checks(Input{}, d), "repo_base_dir").Status != StatusWarn {
		t.Fatalf("unset repo base dir should warn")
	}
	d = fakeDeps(nil, nil, nil, "/home/u", false)
	if find(t, Checks(Input{RepoBaseDir: "/nope"}, d), "repo_base_dir").Status != StatusError {
		t.Fatalf("missing repo base dir should error")
	}
	d = fakeDeps(nil, map[string]bool{"/repos": true}, nil, "/home/u", false)
	if find(t, Checks(Input{RepoBaseDir: "/repos"}, d), "repo_base_dir").Status != StatusOK {
		t.Fatalf("existing repo base dir should be ok")
	}
}

func TestProviderReady(t *testing.T) {
	noCreds := fakeDeps(map[string]bool{"claude": true}, nil, nil, "/home/u", false)
	if ProviderReady("claude", Input{}, noCreds) {
		t.Fatal("claude without credentials must not be ready")
	}
	withCreds := fakeDeps(map[string]bool{"claude": true}, map[string]bool{"/home/u/.claude/.credentials.json": true}, nil, "/home/u", false)
	if !ProviderReady("claude", Input{}, withCreds) {
		t.Fatal("claude with credentials should be ready")
	}
	if !ProviderReady("no-such-provider", Input{}, noCreds) {
		t.Fatal("a provider kind with no check has nothing to re-test and counts as ready")
	}
}

func TestIsLoopbackListen(t *testing.T) {
	for addr, want := range map[string]bool{
		":8080": false, "0.0.0.0:8080": false, "": false, "192.168.1.5:80": false,
		"127.0.0.1:8080": true, "[::1]:8080": true, "localhost:8080": true,
	} {
		if got := IsLoopbackListen(addr); got != want {
			t.Errorf("IsLoopbackListen(%q) = %v, want %v", addr, got, want)
		}
	}
}

func TestAPIAuthCheck(t *testing.T) {
	cases := []struct {
		name string
		in   Input
		want Status
	}{
		{"open on all interfaces", Input{ListenAddr: ":8080"}, StatusWarn},
		{"token set", Input{ListenAddr: ":8080", AuthConfigured: true}, StatusOK},
		{"loopback only", Input{ListenAddr: "127.0.0.1:8080"}, StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := apiAuthCheck(tc.in); got.Status != tc.want {
				t.Fatalf("status = %s, want %s (%+v)", got.Status, tc.want, got)
			}
		})
	}
	if c := find(t, Checks(Input{ListenAddr: ":8080"}, fakeDeps(nil, nil, nil, "", false)), "api_auth"); c.Status != StatusWarn || c.Hint == "" {
		t.Fatalf("Checks should include a warning api_auth row: %+v", c)
	}
}

func TestAntigravityCheck(t *testing.T) {
	in := Input{Providers: map[string]bool{"antigravity": true}}
	d := fakeDeps(map[string]bool{}, nil, nil, "/home/u", false)
	if got := find(t, Checks(in, d), "antigravity"); got.Status != StatusError {
		t.Fatalf("missing binary: status = %q, want error", got.Status)
	}
	d = fakeDeps(map[string]bool{"agy": true}, nil, nil, "/home/u", false)
	if got := find(t, Checks(in, d), "antigravity"); got.Status != StatusWarn {
		t.Fatalf("no creds: status = %q, want warn", got.Status)
	}
	d = fakeDeps(map[string]bool{"agy": true}, nil, map[string]string{"GEMINI_API_KEY": "k"}, "/home/u", false)
	if got := find(t, Checks(in, d), "antigravity"); got.Status != StatusOK {
		t.Fatalf("api key: status = %q, want ok", got.Status)
	}
	files := map[string]bool{"/home/u/.gemini/oauth_creds.json": true}
	d = fakeDeps(map[string]bool{"agy": true}, files, nil, "/home/u", false)
	if got := find(t, Checks(in, d), "antigravity"); got.Status != StatusOK {
		t.Fatalf("creds file: status = %q, want ok", got.Status)
	}
}

func TestCredHomeFor(t *testing.T) {
	uh := func() (string, error) { return "/home/node", nil }
	if h, _ := credHomeFor(agentuser.Config{Enabled: true, Home: "/home/agent"}, uh); h != "/home/agent" {
		t.Fatalf("got %s", h)
	}
	if h, _ := credHomeFor(agentuser.Config{Home: "/home/agent"}, uh); h != "/home/node" {
		t.Fatalf("got %s", h)
	}
}

func TestCredExists(t *testing.T) {
	ok := func(string) (os.FileInfo, error) { return nil, nil }
	perm := func(string) (os.FileInfo, error) { return nil, fs.ErrPermission }
	nf := func(string) (os.FileInfo, error) { return nil, fs.ErrNotExist }
	yes := func(string) (bool, error) { return true, nil }
	no := func(string) (bool, error) { return false, nil }
	bad := func(string) (bool, error) { return false, errors.New("x") }
	p := "/home/agent/.codex/auth.json"
	cases := []struct {
		name    string
		stat    func(string) (os.FileInfo, error)
		agent   func(string) (bool, error)
		enabled bool
		path    string
		want    bool
	}{
		{"stat ok", ok, no, true, p, true},
		{"eacces agent yes", perm, yes, true, p, true},
		{"eacces agent no", perm, no, true, p, false},
		{"eacces isolation off", perm, yes, false, p, false},
		{"not exist", nf, yes, true, p, false},
		{"eacces probe fails under agent home", perm, bad, true, p, true},
		{"eacces probe fails elsewhere", perm, bad, true, "/etc/x", false},
	}
	for _, c := range cases {
		if got := credExists(c.path, c.stat, c.agent, c.enabled, "/home/agent"); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

func TestCredsUnderAgentHomeOnly(t *testing.T) {
	files := map[string]bool{
		"/home/agent/.codex/auth.json":                true,
		"/home/agent/.qwen/oauth_creds.json":          true,
		"/home/agent/.local/share/opencode/auth.json": true,
		"/home/agent/.gemini/google_accounts.json":    true,
	}
	d := fakeDeps(nil, files, nil, "/home/node", false)
	d.CredHome = func() (string, error) { return "/home/agent", nil }
	if !codexAuthenticated(*d) || !antigravityAuthenticated(*d) {
		t.Fatal("expected creds in agent home")
	}
	d.CredHome = func() (string, error) { return "/home/node", nil }
	if codexAuthenticated(*d) || antigravityAuthenticated(*d) {
		t.Fatal("server home must not match")
	}
}

func TestAntigravitySettingsOnlyNotAuthed(t *testing.T) {
	d := fakeDeps(nil, map[string]bool{"/home/u/.gemini/settings.json": true}, nil, "/home/u", false)
	if antigravityAuthenticated(*d) {
		t.Fatal("settings.json alone must not count")
	}
	for _, f := range []string{"oauth_creds.json", "google_accounts.json"} {
		d := fakeDeps(nil, map[string]bool{"/home/u/.gemini/" + f: true}, nil, "/home/u", false)
		if !antigravityAuthenticated(*d) {
			t.Fatal(f)
		}
	}
}

func TestAntigravityNewTokenPath(t *testing.T) {
	in := Input{Providers: map[string]bool{"antigravity": true}}
	files := map[string]bool{"/home/u/.gemini/antigravity-cli/antigravity-oauth-token": true}
	d := fakeDeps(map[string]bool{"agy": true}, files, nil, "/home/u", false)
	if got := find(t, Checks(in, d), "antigravity"); got.Status != StatusOK {
		t.Fatalf("status = %q, want ok", got.Status)
	}
	if got := ProviderCredFiles("antigravity")[0]; got != ".gemini/antigravity-cli/antigravity-oauth-token" {
		t.Fatalf("primary = %q", got)
	}
}

func TestCredStat(t *testing.T) {
	dir := t.TempDir()
	f := dir + "/x"
	if _, ok := credStat(f, os.Stat, nil, false, ""); ok {
		t.Fatal("missing file should not exist")
	}
	if err := os.WriteFile(f, []byte("ab"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := credStat(f, os.Stat, nil, false, ""); !ok {
		t.Fatal("file should exist")
	}
	denied := func(string) (os.FileInfo, error) { return nil, fs.ErrPermission }
	want := time.Unix(100, 5)
	probe := func(string) (time.Time, bool, error) { return want, true, nil }
	if got, ok := credStat("/home/agent/a", denied, probe, true, "/home/agent"); !ok || !got.Equal(want) {
		t.Fatalf("probe: %v %v", got, ok)
	}
	fail := func(string) (time.Time, bool, error) { return time.Time{}, false, errors.New("x") }
	if _, ok := credStat("/home/agent/a", denied, fail, true, "/home/agent"); !ok {
		t.Fatal("probe failure under agent home should fall back to exists")
	}
	if _, ok := credStat("/elsewhere/a", denied, fail, true, "/home/agent"); ok {
		t.Fatal("outside agent home should not exist")
	}
}
