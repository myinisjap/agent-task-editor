package health

import (
	"strings"
	"testing"
)

func TestProviderChecks_AllProvidersAlwaysListed(t *testing.T) {
	d := fakeDeps(nil, nil, nil, "/home/u", false)
	checks := Checks(Input{}, d)
	if checks[0].ID != "claude_cli" {
		t.Fatalf("claude must be first, got %q", checks[0].ID)
	}
	last := -1
	for _, id := range []string{"claude_cli", "codex_cli", "opencode_cli", "qwen_cli", "antigravity"} {
		idx := -1
		for i, c := range checks {
			if c.ID == id {
				idx = i
			}
		}
		if idx < 0 || idx < last {
			t.Fatalf("check %q missing or out of order", id)
		}
		last = idx
	}
	if hasID(checks, "removed_provider_llm") {
		t.Fatalf("removed-provider rows only when used")
	}
	if !hasID(Checks(Input{Providers: map[string]bool{"llm": true}}, d), "removed_provider_llm") {
		t.Fatalf("expected removed provider row")
	}
}

func TestProviderChecks_UnusedMissingBinaryIsInfo(t *testing.T) {
	d := fakeDeps(nil, nil, nil, "/home/u", false)
	checks := Checks(Input{Providers: map[string]bool{"codex_cli": true}}, d)
	for _, id := range []string{"claude_cli", "qwen_cli", "opencode_cli", "antigravity"} {
		c := find(t, checks, id)
		if c.Status != StatusInfo || !strings.Contains(c.Detail, "not used by any enabled agent") {
			t.Fatalf("%s = %q %q, want info", id, c.Status, c.Detail)
		}
	}
	if find(t, checks, "codex_cli").Status != StatusError {
		t.Fatalf("used codex missing should be error")
	}
}

func TestProviderChecks_UsedMissingBinaryIsError(t *testing.T) {
	d := fakeDeps(nil, nil, nil, "/home/u", false)
	checks := Checks(Input{Providers: map[string]bool{"qwen_code": true, "opencode": true, "claude": true}}, d)
	for _, id := range []string{"qwen_cli", "opencode_cli", "claude_cli"} {
		if find(t, checks, id).Status != StatusError {
			t.Fatalf("%s should be error", id)
		}
	}
}

func TestProviderChecks_UnusedInstalledNoCredsIsInfo(t *testing.T) {
	d := fakeDeps(map[string]bool{"agy": true}, nil, nil, "/home/u", false)
	got := find(t, Checks(Input{Providers: map[string]bool{"codex_cli": true}}, d), "antigravity")
	if got.Status != StatusInfo {
		t.Fatalf("status = %q, want info", got.Status)
	}
}

func TestProviderChecks_Version(t *testing.T) {
	var calls []string
	d := fakeDeps(map[string]bool{"agy": true}, map[string]bool{"/home/u/.gemini/oauth_creds.json": true}, nil, "/home/u", false)
	d.CLIVersion = func(bin string) (string, bool) {
		calls = append(calls, bin)
		return "1.2.3", true
	}
	got := find(t, Checks(Input{}, d), "antigravity")
	if got.Status != StatusOK || !strings.Contains(got.Detail, "1.2.3") {
		t.Fatalf("got %+v", got)
	}
	if len(calls) != 1 || calls[0] != "agy" {
		t.Fatalf("CLIVersion calls = %v, want only agy", calls)
	}

	d.CLIVersion = func(string) (string, bool) { return "", false }
	got = find(t, Checks(Input{}, d), "antigravity")
	if got.Status != StatusOK || strings.Contains(got.Detail, "version") {
		t.Fatalf("got %+v", got)
	}

	d.CLIVersion = nil
	find(t, Checks(Input{}, d), "antigravity")
}

func TestQwenCheck_Credentials(t *testing.T) {
	path := map[string]bool{"qwen": true}
	in := Input{Providers: map[string]bool{"qwen_code": true}}
	d := fakeDeps(path, nil, map[string]string{"DASHSCOPE_API_KEY": "x"}, "/home/u", false)
	if find(t, Checks(in, d), "qwen_cli").Status != StatusOK {
		t.Fatalf("env should be ok")
	}
	d = fakeDeps(path, map[string]bool{"/home/u/.qwen/oauth_creds.json": true}, nil, "/home/u", false)
	if find(t, Checks(in, d), "qwen_cli").Status != StatusOK {
		t.Fatalf("file should be ok")
	}
	d = fakeDeps(path, nil, nil, "/home/u", false)
	if find(t, Checks(in, d), "qwen_cli").Status != StatusWarn {
		t.Fatalf("none should be warn")
	}
	if !ProviderReady("qwen_code", in, d) {
		t.Fatalf("qwen without creds should still be ready")
	}
	d = fakeDeps(nil, nil, nil, "/home/u", false)
	if ProviderReady("qwen_code", in, d) {
		t.Fatalf("qwen missing binary should not be ready")
	}
}

func TestOpencodeCheck_Credentials(t *testing.T) {
	path := map[string]bool{"opencode": true}
	in := Input{Providers: map[string]bool{"opencode": true}}
	d := fakeDeps(path, map[string]bool{"/xdg/opencode/auth.json": true}, map[string]string{"XDG_DATA_HOME": "/xdg"}, "/home/u", false)
	if find(t, Checks(in, d), "opencode_cli").Status != StatusOK {
		t.Fatalf("xdg file should be ok")
	}
	d = fakeDeps(path, map[string]bool{"/home/u/.local/share/opencode/auth.json": true}, nil, "/home/u", false)
	if find(t, Checks(in, d), "opencode_cli").Status != StatusOK {
		t.Fatalf("home file should be ok")
	}
	d = fakeDeps(path, nil, nil, "/home/u", false)
	if find(t, Checks(in, d), "opencode_cli").Status != StatusWarn {
		t.Fatalf("none should be warn")
	}
	if !ProviderReady("opencode", in, d) {
		t.Fatalf("opencode without creds should be ready")
	}
}

func TestSanitizeVersion(t *testing.T) {
	if got := sanitizeVersion("\n  v1.2.3 \x01\nsecond"); got != "v1.2.3" {
		t.Fatalf("got %q", got)
	}
	if got := sanitizeVersion(strings.Repeat("a", 200)); len(got) != 80 {
		t.Fatalf("len = %d", len(got))
	}
	if sanitizeVersion("  \n ") != "" {
		t.Fatalf("expected empty")
	}
}

func TestRuntimeCIChecks(t *testing.T) {
	d := fakeDeps(nil, nil, nil, "/home/u", false)
	checks := Checks(Input{RuntimeCI: []RepoRuntimeCI{
		{RepoID: "1", RepoName: "a", Status: "ok"},
		{RepoID: "2", RepoName: "b", Status: "mismatch", Messages: []string{"node: pinned 26, CI uses 22 (ci.yml: F job)"}, Fixes: []string{"Change the node pin to 22 or update CI to 26."}},
		{RepoID: "3", RepoName: "c", Status: "unknown", Messages: []string{"node: couldn't determine CI version"}},
		{RepoID: "4", RepoName: "d", Status: "not_applicable"},
	}}, d)
	if c := find(t, checks, "runtime_ci:1"); c.Status != StatusOK {
		t.Fatalf("%+v", c)
	}
	c := find(t, checks, "runtime_ci:2")
	if c.Status != StatusWarn || !strings.Contains(c.Detail, "pinned 26") || !strings.Contains(c.Hint, "Change the node pin to 22") || !strings.Contains(c.Hint, "Repos page") {
		t.Fatalf("%+v", c)
	}
	if c := find(t, checks, "runtime_ci:3"); c.Status != StatusInfo || c.Hint == "" {
		t.Fatalf("%+v", c)
	}
	if hasID(checks, "runtime_ci:4") {
		t.Fatal("not_applicable must not emit a row")
	}
}

func TestAntigravityLoginStatusProbe(t *testing.T) {
	in := Input{Providers: map[string]bool{"antigravity": true}}
	tok := map[string]bool{"/home/u/.gemini/antigravity-cli/antigravity-oauth-token": true}
	status := func(signedIn, known bool) func() (bool, bool) {
		return func() (bool, bool) { return signedIn, known }
	}
	cases := []struct {
		name   string
		files  map[string]bool
		env    map[string]string
		status func() (bool, bool)
		want   Status
	}{
		{"signed in no files", nil, nil, status(true, true), StatusOK},
		{"signed out stale token", tok, nil, status(false, true), StatusWarn},
		{"unknown with token", tok, nil, status(false, false), StatusOK},
		{"unknown without token", nil, nil, status(false, false), StatusWarn},
		{"api key beats signed out", nil, map[string]string{"GEMINI_API_KEY": "k"}, status(false, true), StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := fakeDeps(map[string]bool{"agy": true}, tc.files, tc.env, "/home/u", false)
			d.AgyLoginStatus = tc.status
			got := find(t, Checks(in, d), "antigravity")
			if got.Status != tc.want {
				t.Fatalf("status = %q, want %q (%s)", got.Status, tc.want, got.Detail)
			}
			if tc.want == StatusWarn && !strings.Contains(got.Detail, "no credentials detected") {
				t.Fatalf("detail = %q", got.Detail)
			}
		})
	}
}
