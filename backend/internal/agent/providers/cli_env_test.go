package providers

import (
	"errors"
	"os"
	"strings"
	"testing"
)

var chatCredKeys = []string{
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "CLAUDE_CODE_OAUTH_TOKEN",
	"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CONFIG_DIR",
	"OPENAI_API_KEY", "OPENAI_BASE_URL", "CODEX_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY",
	"GOOGLE_APPLICATION_CREDENTIALS", "AGY_ADC_AUTH",
}

// credOf returns the effective (last wins) value of every credential key.
func credOf(env []string) map[string]string {
	out := map[string]string{}
	for _, kv := range env {
		n, v, _ := strings.Cut(kv, "=")
		for _, k := range chatCredKeys {
			if n == k {
				out[k] = v
			}
		}
	}
	return out
}

// taskEnv mirrors what a headless runner does.
func taskEnv(t *testing.T, p string, cfg map[string]string, src claudeTokenSources) ([]string, error) {
	t.Helper()
	allow, ok := providerEnvAllowlists[p]
	if !ok {
		t.Fatalf("no allowlist for %s", p)
	}
	env := mergeEnv(providerBaseEnv(allow), cfg)
	return credentialEnv(p, env, cfg, CLIEnvOptions{}, src)
}

func TestChatEnvMatchesTaskEnv(t *testing.T) {
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
	_ = os.Unsetenv("ANTHROPIC_AUTH_TOKEN")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	_ = os.Unsetenv("CLAUDE_CODE_OAUTH_TOKEN")
	t.Setenv("ANTHROPIC_API_KEY", "server-key")
	t.Setenv("OPENAI_API_KEY", "server-key")
	t.Setenv("GEMINI_API_KEY", "server-key")
	src := claudeTokenSources{
		host: func() string { return "HOSTTOK" },
		configDir: func(d string) (string, error) {
			if d == "/cfg/ok" {
				return "DIRTOK", nil
			}
			return "", errors.New("no login")
		},
	}
	cases := map[string]map[string]map[string]string{
		"claude": {
			"no config env":     nil,
			"own key":           {"ANTHROPIC_API_KEY": "cfg-key"},
			"base url only":     {"ANTHROPIC_BASE_URL": "http://cfg"},
			"base url with key": {"ANTHROPIC_BASE_URL": "http://cfg", "ANTHROPIC_API_KEY": "cfg-key"},
			"config dir login":  {"CLAUDE_CONFIG_DIR": "/cfg/ok"},
		},
		"codex_cli": {
			"no config env":     nil,
			"own key":           {"OPENAI_API_KEY": "cfg-key"},
			"base url only":     {"OPENAI_BASE_URL": "http://cfg"},
			"base url with key": {"OPENAI_BASE_URL": "http://cfg", "OPENAI_API_KEY": "cfg-key"},
		},
		"qwen_code": {
			"no config env":     nil,
			"own key":           {"OPENAI_API_KEY": "cfg-key"},
			"base url only":     {"OPENAI_BASE_URL": "http://cfg"},
			"base url with key": {"OPENAI_BASE_URL": "http://cfg", "OPENAI_API_KEY": "cfg-key"},
		},
		"opencode": {
			"no config env":     nil,
			"own key":           {"OPENAI_API_KEY": "cfg-key", "ANTHROPIC_API_KEY": "cfg-key"},
			"base url only":     {"OPENAI_BASE_URL": "http://cfg"},
			"base url with key": {"OPENAI_BASE_URL": "http://cfg", "OPENAI_API_KEY": "cfg-key"},
		},
		"antigravity": {
			"no config env":     nil,
			"own key":           {"GEMINI_API_KEY": "cfg-key"},
			"base url only":     {"GEMINI_BASE_URL": "http://cfg"},
			"base url with key": {"GEMINI_BASE_URL": "http://cfg", "GEMINI_API_KEY": "cfg-key"},
		},
	}
	for p, byName := range cases {
		for name, cfg := range byName {
			t.Run(p+"/"+name, func(t *testing.T) {
				task, terr := taskEnv(t, p, cfg, src)
				chat, cerr := providerEnv(p, cfg, CLIEnvOptions{Interactive: true}, src)
				if terr != nil || cerr != nil {
					t.Fatalf("unexpected errors task=%v chat=%v", terr, cerr)
				}
				tc, cc := credOf(task), credOf(chat)
				if p == "claude" {
					// Documented interactive differences: the CLI reads its own
					// login, so no host/config-dir token is injected.
					switch name {
					case "no config env":
						if tc["ANTHROPIC_AUTH_TOKEN"] != "HOSTTOK" {
							t.Fatalf("task should inject host token: %v", tc)
						}
						delete(tc, "ANTHROPIC_AUTH_TOKEN")
					case "config dir login":
						if tc["ANTHROPIC_AUTH_TOKEN"] != "DIRTOK" {
							t.Fatalf("task should inject dir token: %v", tc)
						}
						delete(tc, "ANTHROPIC_AUTH_TOKEN")
						if cc["CLAUDE_CONFIG_DIR"] != "/cfg/ok" {
							t.Fatalf("chat must keep CLAUDE_CONFIG_DIR: %v", cc)
						}
					}
					if cc["ANTHROPIC_AUTH_TOKEN"] == "HOSTTOK" || cc["ANTHROPIC_AUTH_TOKEN"] == "DIRTOK" {
						t.Fatalf("chat must not inject login tokens: %v", cc)
					}
				}
				if len(tc) != len(cc) {
					t.Fatalf("credential env differs\ntask=%v\nchat=%v", tc, cc)
				}
				for k, v := range tc {
					if cc[k] != v {
						t.Fatalf("%s differs: task=%q chat=%q", k, v, cc[k])
					}
				}
				// The config's own key always reaches the chat.
				for k, v := range cfg {
					if strings.HasSuffix(k, "_API_KEY") && cc[k] != v {
						t.Fatalf("chat lost config %s", k)
					}
				}
			})
		}
	}
}

func TestChatEnvDoesNotSendServerKeyToCustomBaseURL(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "server-key")
	t.Setenv("OPENAI_API_KEY", "server-key")
	src := claudeTokenSources{host: func() string { return "server-key" }, configDir: func(string) (string, error) { return "", errors.New("x") }}
	for p, url := range map[string]string{"claude": "ANTHROPIC_BASE_URL", "codex_cli": "OPENAI_BASE_URL", "qwen_code": "OPENAI_BASE_URL"} {
		cfg := map[string]string{url: "http://cfg"}
		task, _ := taskEnv(t, p, cfg, src)
		chat, _ := providerEnv(p, cfg, CLIEnvOptions{Interactive: true}, src)
		for name, env := range map[string][]string{"task": task, "chat": chat} {
			for _, kv := range env {
				if strings.Contains(kv, "server-key") {
					t.Errorf("%s/%s env carries the server key: %s", p, name, strings.SplitN(kv, "=", 2)[0])
				}
			}
		}
	}
}

func TestChatEnvClaudeConfigDirWithoutLoginFails(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "server-key")
	src := claudeTokenSources{host: func() string { return "HOSTTOK" }, configDir: func(string) (string, error) { return "", errors.New("secret-detail") }}
	_, err := providerEnv("claude", map[string]string{"CLAUDE_CONFIG_DIR": "/cfg/none"}, CLIEnvOptions{Interactive: true}, src)
	if err == nil || !strings.Contains(err.Error(), "/cfg/none") {
		t.Fatalf("err = %v", err)
	}
	for _, s := range []string{"server-key", "HOSTTOK", "secret-detail"} {
		if strings.Contains(err.Error(), s) {
			t.Fatalf("error leaks %q", s)
		}
	}
}

func TestChatEnvModelFromEnv(t *testing.T) {
	env, err := ProviderEnv("claude", map[string]string{"ANTHROPIC_MODEL": "m-1", "ANTHROPIC_API_KEY": "k"}, CLIEnvOptions{Interactive: true})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, kv := range env {
		found = found || kv == "ANTHROPIC_MODEL=m-1"
	}
	if !found {
		t.Fatal("ANTHROPIC_MODEL from config env missing from chat env")
	}
}
