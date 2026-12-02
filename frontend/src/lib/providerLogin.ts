import type { ProviderCheck, PausedProvider } from '../api/client'

// Health row id -> provider kind (see backend/internal/health/health_providers.go).
export const CHECK_ID_TO_PROVIDER: Record<string, string> = {
  claude_cli: 'claude',
  codex_cli: 'codex_cli',
  opencode_cli: 'opencode',
  antigravity: 'antigravity',
  qwen_cli: 'qwen_code',
}

export function providerForCheck(c: ProviderCheck): string | undefined {
  return CHECK_ID_TO_PROVIDER[c.id]
}

// Providers the backend login terminal supports (qwen_code answers 422).
export const LOGIN_PROVIDERS = ['claude', 'codex_cli', 'opencode', 'antigravity']

export function supportsCliLogin(provider: string | undefined): boolean {
  return !!provider && LOGIN_PROVIDERS.includes(provider)
}

export function isInstalled(c: ProviderCheck): boolean {
  return !/not found on PATH/i.test(c.detail ?? '')
}

export function needsSignIn(c: ProviderCheck, paused: PausedProvider[] = []): boolean {
  if (!isInstalled(c)) return false
  const prov = providerForCheck(c)
  if (/no credentials detected/i.test(c.detail ?? '')) return true
  if (prov && paused.some((p) => p.provider === prov)) return true
  return c.status === 'error' || c.status === 'warn'
}

export const LOGIN_HELP: Record<string, string> = {
  claude: 'Open the link, sign in, then paste the code here.',
  codex_cli: 'Open the link and enter the code shown.',
  opencode: 'Pick a provider and follow the prompts.',
  antigravity: 'Unverified flow: follow the prompts in the terminal.',
}

// Env vars accepted as an API key, per provider (docs/providers/*.md).
export const API_KEY_VARS: Record<string, string[]> = {
  claude: ['ANTHROPIC_API_KEY'],
  codex_cli: ['OPENAI_API_KEY'],
  antigravity: ['GEMINI_API_KEY'],
  opencode: ['OPENAI_API_KEY', 'ANTHROPIC_API_KEY', 'GEMINI_API_KEY', 'GOOGLE_API_KEY'],
  qwen_code: ['OPENAI_API_KEY', 'GEMINI_API_KEY', 'GOOGLE_API_KEY'],
}

// parseExitFrame returns the exit code from the server's final text frame
// {"type":"exit","exit_code":N}, or null if the frame is something else.
export function parseExitFrame(data: string): number | null {
  try {
    const v = JSON.parse(data)
    if (v && v.type === 'exit') return typeof v.exit_code === 'number' ? v.exit_code : -1
  } catch { /* not JSON */ }
  return null
}

// eslint-disable-next-line no-control-regex
const ANSI_RE = /\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)/g

export function firstUrl(text: string): string | null {
  const m = /https?:\/\/[^\s"'<>]+/.exec(text.replace(ANSI_RE, ''))
  return m ? m[0] : null
}

// mergeEnvKey sets one key in a provider config's env JSON string. Existing
// keys are kept verbatim: reads return "***" for every value and the server
// treats "***" on PUT as "keep stored value" (omitted keys are deleted).
export function mergeEnvKey(envJson: string | undefined, key: string, value: string): string {
  let obj: Record<string, unknown> = {}
  try {
    const v = JSON.parse(envJson || '{}')
    if (v && typeof v === 'object' && !Array.isArray(v)) obj = v
  } catch { /* treat invalid as empty */ }
  obj[key] = value
  return JSON.stringify(obj)
}

export function envHasKey(envJson: string | undefined, key: string): boolean {
  try {
    const v = JSON.parse(envJson || '{}')
    return !!v && typeof v === 'object' && key in v
  } catch { return false }
}

export function signInHref(provider?: string): string {
  return '/settings/health' + (provider ? `?signin=${encodeURIComponent(provider)}` : '')
}
