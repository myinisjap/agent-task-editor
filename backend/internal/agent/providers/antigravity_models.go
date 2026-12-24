package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/myinisjap/agent-task-editor/backend/internal/agent"
	"github.com/myinisjap/agent-task-editor/backend/internal/agentuser"
)

const (
	antigravityModelsTTL     = 5 * time.Minute
	antigravityModelsTimeout = 15 * time.Second
	antigravityModelsMaxOut  = 1 << 20
)

type antigravityModelsEntry struct {
	models  []string
	def     string
	expires time.Time
}

// antigravitySignedIn is the sign-in probe (overridden in tests).
var antigravitySignedIn = agent.AntigravitySignedIn

// antigravityModelsArgs builds the argv. UNVERIFIED against a live key-only
// install: agy authenticates before serving `models`, so key-only installs are
// assumed to need modelProvider=gemini. It is a global flag, so it precedes
// the subcommand.
func antigravityModelsArgs(useKey bool) []string {
	if useKey {
		return []string{"--settings", agent.AntigravitySettingsInline, "--output-format", "json", "models"}
	}
	return []string{"--output-format", "json", "models"}
}

var (
	antigravityModelsMu    sync.Mutex
	antigravityModelsCache = map[string]antigravityModelsEntry{}
)

// ListAntigravityModels runs `agy --output-format json models` as the agent
// user with the antigravity env allowlist. Only successful results are cached.
func ListAntigravityModels(ctx context.Context, binary string) ([]string, string, error) {
	if binary == "" {
		binary = "agy"
	}
	env := append(providerBaseEnv(antigravityEnvAllowlist), antigravityDisableAutoUpdateEnv)
	useKey := agent.AntigravityUseGeminiKey(nil, env, antigravitySignedIn)
	cacheKey := binary
	if useKey {
		cacheKey += "|gemini"
	}
	antigravityModelsMu.Lock()
	if e, ok := antigravityModelsCache[cacheKey]; ok && time.Now().Before(e.expires) {
		antigravityModelsMu.Unlock()
		return append([]string(nil), e.models...), e.def, nil
	}
	antigravityModelsMu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, antigravityModelsTimeout)
	defer cancel()
	cmd := newCLICommand(ctx, binary, antigravityModelsArgs(useKey)...)
	cmd.Env = agentuser.Env(env)
	cmd.Dir = os.TempDir()
	var stderr bytes.Buffer
	cmd.Stderr = &limitedBuffer{buf: &stderr, max: 4096}
	out, err := cmd.Output()
	if err != nil {
		line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
		return nil, "", fmt.Errorf("agy models: %w (stderr: %s)", err, line)
	}
	if len(out) > antigravityModelsMaxOut {
		return nil, "", errors.New("agy models: output too large")
	}
	models, def, err := parseAntigravityModels(out)
	if err != nil {
		return nil, "", err
	}
	antigravityModelsMu.Lock()
	antigravityModelsCache[cacheKey] = antigravityModelsEntry{models, def, time.Now().Add(antigravityModelsTTL)}
	antigravityModelsMu.Unlock()
	return models, def, nil
}

type limitedBuffer struct {
	buf *bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.max - l.buf.Len(); room > 0 {
		if len(p) > room {
			l.buf.Write(p[:room])
		} else {
			l.buf.Write(p)
		}
	}
	return len(p), nil
}

var (
	agyNameKeys    = []string{"id", "name", "model", "displayName"}
	agyDefaultFlag = []string{"default", "isDefault", "is_default", "current", "isCurrent", "is_current", "selected"}
	agyWrapKeys    = []string{"models", "data", "items"}
	agyDefaultStr  = []string{"default", "default_model", "defaultModel", "current"}
)

// parseAntigravityModels parses `agy --output-format json models` output.
// Live shape: result-style envelope with command.data.models[] of {id,label}
// (no default flag, so the first entry is the default); other plausible
// shapes are still accepted.
func parseAntigravityModels(data []byte) ([]string, string, error) {
	var v any
	if err := json.Unmarshal(bytes.TrimSpace(data), &v); err != nil {
		return nil, "", fmt.Errorf("agy models: invalid JSON: %w", err)
	}
	var wrapperDefault string
	if obj, ok := v.(map[string]any); ok {
		// Live shape (agy 1.5.21): the list is at command.data.models[].
		if cmd, ok := obj["command"].(map[string]any); ok {
			if d, ok := cmd["data"].(map[string]any); ok {
				obj = d
			}
		}
		var arr any
		for _, k := range agyWrapKeys {
			if a, ok := obj[k].([]any); ok {
				arr = a
				break
			}
		}
		if arr == nil {
			return nil, "", errors.New("agy models: no models parsed")
		}
		for _, k := range agyDefaultStr {
			if s, ok := obj[k].(string); ok && strings.TrimSpace(s) != "" {
				wrapperDefault = strings.TrimSpace(s)
				break
			}
		}
		v = arr
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, "", errors.New("agy models: no models parsed")
	}
	var models []string
	seen := map[string]bool{}
	flagged := ""
	for _, el := range arr {
		name, isDef := "", false
		switch e := el.(type) {
		case string:
			name = strings.TrimSpace(e)
		case map[string]any:
			for _, k := range agyNameKeys {
				if s, ok := e[k].(string); ok && strings.TrimSpace(s) != "" {
					name = strings.TrimSpace(s)
					break
				}
			}
			for _, k := range agyDefaultFlag {
				if b, ok := e[k].(bool); ok && b {
					isDef = true
				}
			}
		}
		if name == "" {
			continue
		}
		if isDef && flagged == "" {
			flagged = name
		}
		if !seen[name] {
			seen[name] = true
			models = append(models, name)
		}
	}
	if len(models) == 0 {
		return nil, "", errors.New("agy models: no models parsed")
	}
	def := models[0]
	if flagged != "" {
		def = flagged
	} else if wrapperDefault != "" && seen[wrapperDefault] {
		def = wrapperDefault
	}
	return models, def, nil
}
