package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The interactive claude CLI asks "Detected a custom API key in your
// environment ... use this API key?" (default No) the first time it sees an
// ANTHROPIC_API_KEY it has not approved. Answering No (or Enter) makes it fall
// back to the server's own login, i.e. the wrong account. So when the provider
// config supplies the key we record the approval the same way the CLI does:
// customApiKeyResponses.approved holds the last 20 characters of the key in the
// CLI's global config file.

// renameFile is os.Rename; a variable so tests can simulate EBUSY.
var renameFile = os.Rename

// claudeKeyID is what claude stores to identify an approved key.
func claudeKeyID(key string) string {
	if len(key) > 20 {
		return key[len(key)-20:]
	}
	return key
}

// claudeGlobalConfigPath is the CLI's global config file: <CLAUDE_CONFIG_DIR>/
// .claude.json when that is set, else ~/.claude.json.
func claudeGlobalConfigPath(env []string) (string, error) {
	for i := len(env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(env[i], "CLAUDE_CONFIG_DIR="); ok && strings.TrimSpace(v) != "" {
			return filepath.Join(strings.TrimSpace(v), ".claude.json"), nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude.json"), nil
}

// preapproveClaudeAPIKey marks key as approved in the CLI's global config,
// preserving every other field. The key is never logged or put in an error.
func preapproveClaudeAPIKey(env []string, key string) error {
	if strings.TrimSpace(key) == "" {
		return nil
	}
	path, err := claudeGlobalConfigPath(env)
	if err != nil {
		return err
	}
	top := map[string]json.RawMessage{}
	mode := os.FileMode(0o600)
	if b, rerr := os.ReadFile(path); rerr == nil {
		if fi, serr := os.Stat(path); serr == nil {
			mode = fi.Mode().Perm()
		}
		if len(strings.TrimSpace(string(b))) > 0 {
			if jerr := json.Unmarshal(b, &top); jerr != nil {
				return fmt.Errorf("claude config %s is not valid JSON; not editing it", path)
			}
		}
	} else if !os.IsNotExist(rerr) {
		return fmt.Errorf("read claude config: %w", rerr)
	}
	resp := map[string]json.RawMessage{}
	if raw, ok := top["customApiKeyResponses"]; ok {
		_ = json.Unmarshal(raw, &resp)
	}
	var approved, rejected []string
	if raw, ok := resp["approved"]; ok {
		_ = json.Unmarshal(raw, &approved)
	}
	if raw, ok := resp["rejected"]; ok {
		_ = json.Unmarshal(raw, &rejected)
	}
	id := claudeKeyID(key)
	for _, a := range approved {
		if a == id {
			return nil
		}
	}
	approved = append(approved, id)
	kept := rejected[:0]
	for _, r := range rejected {
		if r != id {
			kept = append(kept, r)
		}
	}
	if kept == nil {
		kept = []string{}
	}
	resp["approved"], _ = json.Marshal(approved)
	resp["rejected"], _ = json.Marshal(kept)
	top["customApiKeyResponses"], _ = json.Marshal(resp)
	out, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".claude.json.ate-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(out); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := renameFile(tmp.Name(), path); err != nil {
		// A single-file bind mount (Docker) cannot be replaced by rename (EBUSY);
		// write the same content in place instead.
		if werr := os.WriteFile(path, out, mode); werr != nil {
			return fmt.Errorf("write claude config: %w", werr)
		}
	}
	return nil
}
