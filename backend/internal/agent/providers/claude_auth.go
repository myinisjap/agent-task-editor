package providers

import (
	"fmt"
	"strings"
)

// claudeOwnCredKeys are the env vars by which a provider config can supply a
// Claude credential of its own.
var claudeOwnCredKeys = []string{
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN",
	"CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX",
}

// ClaudeCredentialSource says which credential a Claude run ends up using.
type ClaudeCredentialSource int

const (
	// ClaudeCredHostLogin: the server's own login (or server env credentials).
	ClaudeCredHostLogin ClaudeCredentialSource = iota
	// ClaudeCredConfigOwn: the config supplies a credential or custom base URL.
	ClaudeCredConfigOwn
	// ClaudeCredConfigDir: the login under the config's CLAUDE_CONFIG_DIR.
	ClaudeCredConfigDir
)

// ClassifyClaudeCredentials reports which credential cfgEnv selects. The usage
// pool key (agent.UsagePoolKey) must agree with it.
func ClassifyClaudeCredentials(cfgEnv map[string]string) ClaudeCredentialSource {
	for _, k := range claudeOwnCredKeys {
		if envOverridesKey(cfgEnv, k) {
			return ClaudeCredConfigOwn
		}
	}
	if envOverridesKey(cfgEnv, "ANTHROPIC_BASE_URL") {
		return ClaudeCredConfigOwn
	}
	if envOverridesKey(cfgEnv, "CLAUDE_CONFIG_DIR") {
		return ClaudeCredConfigDir
	}
	return ClaudeCredHostLogin
}

type claudeTokenSources struct {
	host      func() string
	configDir func(dir string) (string, error)
}

var defaultClaudeTokenSources = claudeTokenSources{
	host:      ClaudeOAuthAccessToken,
	configDir: ClaudeConfigDirAccessToken,
}

// ClaudeCredentialEnv applies the credential rule to env (the result of
// mergeEnv(providerBaseEnv(claudeEnvAllowlist), cfgEnv)) and returns the env to
// launch claude with:
//
//  1. config supplies a credential: inherited credentials are dropped, no host token.
//  2. config sets CLAUDE_CONFIG_DIR: that dir's login token is injected; a
//     missing login is an error (never falls back to the server login).
//  3. config sets a custom ANTHROPIC_BASE_URL: inherited credentials dropped, no host token.
//  4. server env sets ANTHROPIC_BASE_URL: inherited env kept, no host token.
//  5. otherwise the server login token is injected.
//
// Login tokens are never sent to a custom base URL. Values are never logged.
//
// With opts.Interactive (the chat terminal) two things differ, because the
// interactive CLI reads and refreshes its own login file mid-session and an
// injected access token would expire and shadow the refreshed one: rule 2
// validates the dir login but passes CLAUDE_CONFIG_DIR through instead of
// injecting a token, and rule 5 injects nothing.
func ClaudeCredentialEnv(env []string, cfgEnv map[string]string) ([]string, error) {
	return claudeCredentialEnv(env, cfgEnv, defaultClaudeTokenSources, CLIEnvOptions{})
}

func claudeCredentialEnv(env []string, cfgEnv map[string]string, src claudeTokenSources, opts CLIEnvOptions) ([]string, error) {
	for _, k := range claudeOwnCredKeys {
		if envOverridesKey(cfgEnv, k) {
			return dropInheritedEnv(env, cfgEnv, claudeOwnCredKeys...), nil
		}
	}
	cfgBaseURL := envOverridesKey(cfgEnv, "ANTHROPIC_BASE_URL")
	serverBaseURL := !cfgBaseURL && inheritedEnvValue(env, "ANTHROPIC_BASE_URL") != ""

	if envOverridesKey(cfgEnv, "CLAUDE_CONFIG_DIR") {
		dir := ""
		for k, v := range cfgEnv {
			if strings.EqualFold(k, "CLAUDE_CONFIG_DIR") && strings.TrimSpace(v) != "" {
				dir = strings.TrimSpace(v)
			}
		}
		if cfgBaseURL || serverBaseURL {
			return nil, fmt.Errorf("claude: provider config sets CLAUDE_CONFIG_DIR but ANTHROPIC_BASE_URL points at a custom endpoint; login tokens are not sent there; set ANTHROPIC_API_KEY or ANTHROPIC_AUTH_TOKEN in the config")
		}
		tok, err := src.configDir(dir)
		if err != nil || tok == "" {
			return nil, fmt.Errorf("claude: provider config sets CLAUDE_CONFIG_DIR=%s but no usable Claude login was found in %s/.credentials.json (sign in with that CLAUDE_CONFIG_DIR, or set ANTHROPIC_API_KEY / CLAUDE_CODE_OAUTH_TOKEN in the config); not falling back to the server login", dir, dir)
		}
		env = dropInheritedEnv(env, cfgEnv, claudeOwnCredKeys...)
		if opts.Interactive {
			return env, nil // CLAUDE_CONFIG_DIR is already in env
		}
		return append(env, "ANTHROPIC_AUTH_TOKEN="+tok), nil
	}
	if cfgBaseURL {
		return dropInheritedEnv(env, cfgEnv, "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"), nil
	}
	if serverBaseURL {
		return env, nil
	}
	if opts.Interactive {
		return env, nil // the CLI reads ~/.claude/.credentials.json itself
	}
	if tok := src.host(); tok != "" {
		env = append(env, "ANTHROPIC_AUTH_TOKEN="+tok)
	}
	return env, nil
}

func inheritedEnvValue(env []string, key string) string {
	val := ""
	for _, kv := range env {
		name, v, _ := strings.Cut(kv, "=")
		if strings.EqualFold(name, key) {
			val = strings.TrimSpace(v)
		}
	}
	return val
}
