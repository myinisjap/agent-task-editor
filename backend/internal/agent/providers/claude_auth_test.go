package providers

import (
	"errors"
	"strings"
	"testing"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
)

var credVars = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_BASE_URL", "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX"}

func lastCreds(env []string) map[string]string {
	out := map[string]string{}
	for _, kv := range env {
		n, v, _ := strings.Cut(kv, "=")
		for _, k := range credVars {
			if strings.EqualFold(n, k) {
				out[k] = v
			}
		}
	}
	return out
}

func TestClaudeCredentialEnv(t *testing.T) {
	src := claudeTokenSources{
		host: func() string { return "HOSTTOK" },
		configDir: func(d string) (string, error) {
			if d == "/cfg/ok" {
				return "DIRTOK", nil
			}
			return "", errors.New("nope")
		},
	}
	srv := []string{"ANTHROPIC_API_KEY=SRVKEY", "ANTHROPIC_AUTH_TOKEN=SRVTOK"}
	srvURL := append([]string{"ANTHROPIC_BASE_URL=http://srv"}, "ANTHROPIC_API_KEY=SRVKEY")
	tests := []struct {
		name    string
		server  []string
		cfg     map[string]string
		want    map[string]string
		wantErr string
	}{
		{"none", nil, nil, map[string]string{"ANTHROPIC_AUTH_TOKEN": "HOSTTOK"}, ""},
		{"none overrides server token", srv, nil, map[string]string{"ANTHROPIC_API_KEY": "SRVKEY", "ANTHROPIC_AUTH_TOKEN": "HOSTTOK"}, ""},
		{"api key", srv, map[string]string{"ANTHROPIC_API_KEY": "CFGKEY"}, map[string]string{"ANTHROPIC_API_KEY": "CFGKEY"}, ""},
		{"auth token", srv, map[string]string{"ANTHROPIC_AUTH_TOKEN": "CFGTOK"}, map[string]string{"ANTHROPIC_AUTH_TOKEN": "CFGTOK"}, ""},
		{"oauth token", srv, map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "CFGOAUTH"}, map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "CFGOAUTH"}, ""},
		{"config dir login", srv, map[string]string{"CLAUDE_CONFIG_DIR": "/cfg/ok"}, map[string]string{"CLAUDE_CONFIG_DIR": "/cfg/ok", "ANTHROPIC_AUTH_TOKEN": "DIRTOK"}, ""},
		{"config dir no login", srv, map[string]string{"CLAUDE_CONFIG_DIR": "/cfg/empty"}, nil, "/cfg/empty"},
		{"config dir + api key", srv, map[string]string{"CLAUDE_CONFIG_DIR": "/cfg/empty", "ANTHROPIC_API_KEY": "CFGKEY"}, map[string]string{"CLAUDE_CONFIG_DIR": "/cfg/empty", "ANTHROPIC_API_KEY": "CFGKEY"}, ""},
		{"base url config", srv, map[string]string{"ANTHROPIC_BASE_URL": "http://cfg"}, map[string]string{"ANTHROPIC_BASE_URL": "http://cfg"}, ""},
		{"base url config + token", srv, map[string]string{"ANTHROPIC_BASE_URL": "http://cfg", "ANTHROPIC_AUTH_TOKEN": "CFGTOK"}, map[string]string{"ANTHROPIC_BASE_URL": "http://cfg", "ANTHROPIC_AUTH_TOKEN": "CFGTOK"}, ""},
		{"base url server", srvURL, nil, map[string]string{"ANTHROPIC_BASE_URL": "http://srv", "ANTHROPIC_API_KEY": "SRVKEY"}, ""},
		{"base url server + config dir", srvURL, map[string]string{"CLAUDE_CONFIG_DIR": "/cfg/ok"}, nil, "custom endpoint"},
		{"bedrock", srv, map[string]string{"CLAUDE_CODE_USE_BEDROCK": "1"}, map[string]string{"CLAUDE_CODE_USE_BEDROCK": "1"}, ""},
		{"lower-case key", srv, map[string]string{"anthropic_api_key": "CFGKEY"}, map[string]string{"ANTHROPIC_API_KEY": "CFGKEY"}, ""},
		{"empty value is unset", nil, map[string]string{"ANTHROPIC_API_KEY": ""}, map[string]string{"ANTHROPIC_API_KEY": "", "ANTHROPIC_AUTH_TOKEN": "HOSTTOK"}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			base := append([]string{"PATH=/bin"}, tc.server...)
			env, err := claudeCredentialEnv(mergeEnv(base, tc.cfg), tc.cfg, src, CLIEnvOptions{})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || strings.Contains(err.Error(), "HOSTTOK") {
					t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := lastCreds(env)
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Fatalf("got %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestClaudeUsagePoolAgreesWithCredentials(t *testing.T) {
	tests := []struct {
		env  map[string]string
		want string
	}{
		{nil, "claude:login"},
		{map[string]string{"ANTHROPIC_API_KEY": "k"}, "pc1"},
		{map[string]string{"anthropic_api_key": "k"}, "pc1"},
		{map[string]string{"ANTHROPIC_BASE_URL": "http://x"}, "pc1"},
		{map[string]string{"CLAUDE_CONFIG_DIR": "/cfg/ok"}, "claude:login:/cfg/ok"},
		{map[string]string{"claude_config_dir": "/cfg/ok", "ANTHROPIC_API_KEY": ""}, "claude:login:/cfg/ok"},
	}
	for _, tc := range tests {
		got := agent.UsagePoolKey("pc1", "claude", tc.env)
		if got != tc.want {
			t.Errorf("%v: pool %q, want %q", tc.env, got, tc.want)
		}
		switch ClassifyClaudeCredentials(tc.env) {
		case ClaudeCredConfigOwn:
			if got != "pc1" {
				t.Errorf("%v: own credential but shared pool", tc.env)
			}
		case ClaudeCredConfigDir:
			if got != "claude:login:/cfg/ok" {
				t.Errorf("%v: dir login pool %q", tc.env, got)
			}
		default:
			if got != "claude:login" {
				t.Errorf("%v: host login pool %q", tc.env, got)
			}
		}
	}
}

func TestClaudeConfigDirAccessToken(t *testing.T) {
	if _, err := ClaudeConfigDirAccessToken(t.TempDir()); err == nil {
		t.Fatal("want error for missing credentials")
	}
}
