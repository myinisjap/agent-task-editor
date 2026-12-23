package providers

// CLIEnvOptions tunes how a provider CLI environment is built.
type CLIEnvOptions struct {
	// Interactive is true for the chat terminal (the CLI reads and refreshes
	// its own login files) and false for headless task runs. See
	// ClaudeCredentialEnv for the Claude differences.
	Interactive bool
}

// CredentialEnv applies the provider's credential rules to env, which must be
// mergeEnv(providerBaseEnv(allowlist), cfgEnv) (plus anything the caller adds).
// It is the single implementation shared by task runners and the chat
// terminal: it withholds the server's own keys when the config sets a base URL
// or credentials of its own, and errors rather than falling back to the
// server's account when the config's credentials are unusable.
func CredentialEnv(provider string, env []string, cfgEnv map[string]string, opts CLIEnvOptions) ([]string, error) {
	return credentialEnv(provider, env, cfgEnv, opts, defaultClaudeTokenSources)
}

func credentialEnv(provider string, env []string, cfgEnv map[string]string, opts CLIEnvOptions, src claudeTokenSources) ([]string, error) {
	switch provider {
	case "claude":
		return claudeCredentialEnv(env, cfgEnv, src, opts)
	case "codex_cli", "qwen_code":
		if envOverridesKey(cfgEnv, "OPENAI_BASE_URL") {
			// Custom endpoint from the provider config: don't send the
			// backend's own inherited OpenAI key there (a key the config
			// supplies is kept).
			env = dropInheritedEnv(env, cfgEnv, "OPENAI_API_KEY")
		}
	}
	return env, nil
}

// ProviderEnv builds the CLI env for a provider from the server's allowlisted
// environment plus the provider config's env, with the credential rules applied.
func ProviderEnv(provider string, cfgEnv map[string]string, opts CLIEnvOptions) ([]string, error) {
	return providerEnv(provider, cfgEnv, opts, defaultClaudeTokenSources)
}

func providerEnv(provider string, cfgEnv map[string]string, opts CLIEnvOptions, src claudeTokenSources) ([]string, error) {
	allow, ok := providerEnvAllowlists[provider]
	if !ok {
		allow = commonBaseEnvKeys
	}
	env := mergeEnv(providerBaseEnv(allow), cfgEnv)
	return credentialEnv(provider, env, cfgEnv, opts, src)
}
