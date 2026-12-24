package agent

import (
	"path/filepath"
	"strings"

	"github.com/myinisjap/agent-task-editor/backend/internal/health"
)

// AntigravityModelProviderGemini is the agy `modelProvider` setting value that
// makes agy authenticate with GEMINI_API_KEY (agy ignores the key otherwise).
const AntigravityModelProviderGemini = "gemini"

// AntigravitySettingsInline is the inline --settings JSON for chat / model
// list. It holds no secret; the key itself stays in the env.
const AntigravitySettingsInline = `{"modelProvider":"gemini"}`

func agyEnvValue(env []string, key string) string {
	v := ""
	p := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, p) {
			v = strings.TrimSpace(kv[len(p):])
		}
	}
	return v
}

// AntigravityUseGeminiKey reports whether agy should get modelProvider=gemini.
//
// cfgEnv is the provider/agent config env; env is the effective env (KEY=VAL,
// last wins); signedIn reports whether an agy sign-in token exists (lazy).
// Precedence:
//  1. a non-empty GEMINI_API_KEY in cfgEnv wins, even over a sign-in;
//  2. explicit ADC in cfgEnv (AGY_ADC_AUTH / GOOGLE_APPLICATION_CREDENTIALS) → no;
//  3. no effective key → no; effective ADC → no;
//  4. an inherited key is used only when no agy sign-in token exists, so a
//     signed-in user is never silently moved to metered API billing.
func AntigravityUseGeminiKey(cfgEnv map[string]string, env []string, signedIn func() bool) bool {
	if strings.TrimSpace(cfgEnv["GEMINI_API_KEY"]) != "" {
		return true
	}
	if strings.TrimSpace(cfgEnv["AGY_ADC_AUTH"]) != "" || strings.TrimSpace(cfgEnv["GOOGLE_APPLICATION_CREDENTIALS"]) != "" {
		return false
	}
	if agyEnvValue(env, "GEMINI_API_KEY") == "" {
		return false
	}
	if agyEnvValue(env, "AGY_ADC_AUTH") != "" || agyEnvValue(env, "GOOGLE_APPLICATION_CREDENTIALS") != "" {
		return false
	}
	if signedIn == nil {
		signedIn = AntigravitySignedIn
	}
	return !signedIn()
}

// AntigravitySignedIn reports whether agy's own sign-in token file exists. Only
// the agy-specific token (index 0) counts: the legacy ~/.gemini files can be
// left by the gemini CLI and would break key-only users. A keyring-only
// sign-in cannot be detected.
func AntigravitySignedIn() bool {
	home, err := health.CredHome()
	if err != nil {
		return false
	}
	files := health.ProviderCredFiles("antigravity")
	if len(files) == 0 {
		return false
	}
	_, ok := health.CredStat(filepath.Join(home, files[0]))
	return ok
}

// AntigravityChatArgs returns extra launch args for the agy chat terminal.
func AntigravityChatArgs(cfgEnv map[string]string, env []string, signedIn func() bool) []string {
	if AntigravityUseGeminiKey(cfgEnv, env, signedIn) {
		return []string{"--settings", AntigravitySettingsInline}
	}
	return nil
}
