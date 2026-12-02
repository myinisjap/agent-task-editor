package health

// ProviderCredFiles returns the credential files for a provider, relative to
// the credential home. Index 0 is the primary file the CLI writes on sign-in
// (the login manager watches that one); Health accepts any of them.
func ProviderCredFiles(provider string) []string {
	switch provider {
	case "claude":
		return []string{".claude/.credentials.json"}
	case "codex_cli":
		return []string{".codex/auth.json"}
	case "antigravity":
		return []string{
			".gemini/antigravity-cli/antigravity-oauth-token",
			".gemini/oauth_creds.json",
			".gemini/google_accounts.json",
			".gemini/credentials.json",
			".gemini/mcp-oauth-tokens.json",
		}
	case "qwen_code":
		return []string{".qwen/oauth_creds.json"}
	case "opencode":
		return []string{".local/share/opencode/auth.json"}
	}
	return nil
}

// CredHome returns the home directory the provider CLIs use.
func CredHome() (string, error) { return defaultCredHome() }

func credFilesExist(d Deps, provider string) bool {
	home, err := d.CredHome()
	if err != nil {
		return false
	}
	for _, f := range ProviderCredFiles(provider) {
		if d.CredExists(home + "/" + f) {
			return true
		}
	}
	return false
}
