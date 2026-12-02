package health

// claudeCheck verifies the claude CLI is installed and appears authenticated.
// Authentication is detected heuristically (credential file or env var) rather
// than by invoking the CLI, so a green result means "credentials found", not a
// live token validation.
func claudeCheck(d Deps) Check {
	c := Check{ID: "claude_cli", Name: "Claude CLI"}
	if _, err := d.LookPath("claude"); err != nil {
		c.Status = StatusError
		c.Detail = "claude binary not found on PATH"
		c.Hint = "Install the Claude CLI (npm i -g @anthropic-ai/claude-code) so the claude provider can run."
		return c
	}
	if claudeAuthenticated(d) {
		c.Status = StatusOK
		c.Detail = "claude CLI installed and credentials found"
		return c
	}
	c.Status = StatusWarn
	c.Detail = "claude CLI installed but no credentials detected"
	c.Hint = "Use the Sign in button on this row, or run `claude` once as the agent user, or mount ~/.claude/.credentials.json / set ANTHROPIC_API_KEY. Runs may fail with \"Not logged in\"."
	return c
}

// claudeAuthenticated reports whether Claude credentials appear to be present:
// an ANTHROPIC_API_KEY env var, or a ~/.claude/.credentials.json file.
func claudeAuthenticated(d Deps) bool {
	if d.Getenv("ANTHROPIC_API_KEY") != "" {
		return true
	}
	if home, err := d.CredHome(); err == nil {
		if d.CredExists(home + "/.claude/.credentials.json") {
			return true
		}
	}
	return false
}

// codexCheck verifies the codex CLI is installed and appears authenticated.
// Authentication is detected heuristically (env var or the auth cache file
// the CLI itself writes on `codex login`) rather than by invoking the CLI.
func codexCheck(d Deps) Check {
	c := Check{ID: "codex_cli", Name: "Codex CLI"}
	if _, err := d.LookPath("codex"); err != nil {
		c.Status = StatusError
		c.Detail = "codex binary not found on PATH"
		c.Hint = "Install the Codex CLI (npm i -g @openai/codex) so the codex_cli provider can run."
		return c
	}
	if codexAuthenticated(d) {
		c.Status = StatusOK
		c.Detail = "codex CLI installed and credentials found"
		return c
	}
	c.Status = StatusWarn
	c.Detail = "codex CLI installed but no credentials detected"
	c.Hint = "Use the Sign in button on this row (or run `codex login` as the agent user), or set OPENAI_API_KEY. Runs may fail with a 401 auth error."
	return c
}

// codexAuthenticated reports whether Codex CLI credentials appear to be
// present: an OPENAI_API_KEY env var, or the auth cache file the CLI writes
// to ~/.codex/auth.json on `codex login`.
func codexAuthenticated(d Deps) bool {
	if d.Getenv("OPENAI_API_KEY") != "" {
		return true
	}
	if home, err := d.CredHome(); err == nil {
		if d.CredExists(home + "/.codex/auth.json") {
			return true
		}
	}
	return false
}

// mcpCheck verifies the MCP sidecar binary is configured and present.
func mcpCheck(in Input, d Deps) Check {
	c := Check{ID: "mcp_sidecar", Name: "MCP sidecar"}
	if in.MCPBinary == "" {
		c.Status = StatusWarn
		c.Detail = "MCP_SERVER_PATH is not set"
		c.Hint = "Set MCP_SERVER_PATH to the mcp-server binary to enable signal_complete/request_human for claude/qwen agents."
		return c
	}
	if !d.FileExists(in.MCPBinary) {
		c.Status = StatusError
		c.Detail = "MCP_SERVER_PATH is set but the file does not exist: " + in.MCPBinary
		c.Hint = "Point MCP_SERVER_PATH at the built mcp-server binary."
		return c
	}
	c.Status = StatusOK
	c.Detail = "MCP sidecar configured: " + in.MCPBinary
	return c
}

// antigravityCheck verifies the agy CLI is installed and appears
// authenticated. UNVERIFIED against a live agy: auth is detected heuristically
// from the API-key/ADC env vars or known credential files under ~/.gemini in the agent home (oauth_creds.json, google_accounts.json, ...). A sign-in
// held only in the system keyring cannot be detected, so absence of both is a
// warning, not an error.
func antigravityCheck(d Deps) Check {
	c := Check{ID: "antigravity", Name: "Antigravity CLI (agy)"}
	if _, err := d.LookPath("agy"); err != nil {
		c.Status = StatusError
		c.Detail = "agy binary not found on PATH"
		c.Hint = "Install the Antigravity CLI (build with INSTALL_AGY_CLI=true) so the antigravity provider can run."
		return c
	}
	if antigravityAuthenticated(d) {
		c.Status = StatusOK
		c.Detail = "agy CLI installed and credentials found"
		return c
	}
	c.Status = StatusWarn
	c.Detail = "agy CLI installed but no credentials detected"
	c.Hint = "Use the Sign in button on this row, or run `docker compose exec -u agent backend agy`, or set GEMINI_API_KEY / AGY_ADC_AUTH / GOOGLE_APPLICATION_CREDENTIALS."
	return c
}

func antigravityAuthenticated(d Deps) bool {
	for _, k := range []string{"GEMINI_API_KEY", "AGY_ADC_AUTH", "GOOGLE_APPLICATION_CREDENTIALS"} {
		if d.Getenv(k) != "" {
			return true
		}
	}
	if home, err := d.CredHome(); err == nil {
		// UNVERIFIED which file agy writes, so accept any known candidate.
		for _, f := range []string{"oauth_creds.json", "google_accounts.json", "credentials.json", "mcp-oauth-tokens.json"} {
			if d.CredExists(home + "/.gemini/" + f) {
				return true
			}
		}
	}
	return false
}

// qwenCheck verifies the qwen CLI is installed and appears signed in
// (env API key or ~/.qwen/oauth_creds.json).
func qwenCheck(d Deps) Check {
	c := Check{ID: "qwen_cli", Name: "Qwen CLI"}
	if _, err := d.LookPath("qwen"); err != nil {
		c.Status = StatusError
		c.Detail = "qwen binary not found on PATH (required by qwen_code provider)"
		c.Hint = "Install the qwen CLI and ensure it's on the server's PATH."
		return c
	}
	creds := d.Getenv("OPENAI_API_KEY") != "" || d.Getenv("DASHSCOPE_API_KEY") != ""
	if home, err := d.CredHome(); err == nil && d.CredExists(home+"/.qwen/oauth_creds.json") {
		creds = true
	}
	if creds {
		c.Status = StatusOK
		c.Detail = "qwen CLI installed and credentials found"
		return c
	}
	c.Status = StatusWarn
	c.Detail = "qwen CLI installed but no credentials detected"
	c.Hint = "Run `qwen` once to sign in (Qwen OAuth), or set OPENAI_API_KEY / DASHSCOPE_API_KEY."
	return c
}

// opencodeCheck verifies the opencode CLI is installed and appears signed in
// (auth.json in its data dir). Heuristic only: opencode can also use many
// provider-specific env keys.
func opencodeCheck(d Deps) Check {
	c := Check{ID: "opencode_cli", Name: "opencode CLI"}
	if _, err := d.LookPath("opencode"); err != nil {
		c.Status = StatusError
		c.Detail = "opencode binary not found on PATH (required by opencode provider)"
		c.Hint = "Install the opencode CLI and ensure it's on the server's PATH."
		return c
	}
	found := false
	if x := d.Getenv("XDG_DATA_HOME"); x != "" && d.CredExists(x+"/opencode/auth.json") {
		found = true
	}
	if home, err := d.CredHome(); err == nil && d.CredExists(home+"/.local/share/opencode/auth.json") {
		found = true
	}
	if found {
		c.Status = StatusOK
		c.Detail = "opencode CLI installed and credentials found"
		return c
	}
	c.Status = StatusWarn
	c.Detail = "opencode CLI installed but no credentials detected"
	c.Hint = "Use the Sign in button on this row (or run `opencode auth login` as the agent user), or set the API key env var for the model provider opencode is configured to use."
	return c
}
