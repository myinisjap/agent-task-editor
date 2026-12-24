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
  // Only a paused shared server login is fixed by signing in; an own-key account needs its key updated.
  if (prov && paused.some((p) => p.provider === prov && p.shared_login)) return true
  return c.status === 'error' || c.status === 'warn'
}

export const LOGIN_HELP: Record<string, string> = {
  claude: 'Open the link, sign in, then paste the code here.',
  codex_cli: 'Open the link and enter the code shown.',
  opencode: 'Pick a provider and follow the prompts.',
  antigravity: 'Open the sign-in link, sign in with Google, then paste the authorization code (or the full callback URL) here and press Enter.',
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
  return parseExitInfo(data)?.code ?? null
}

// parseExitInfo also reports already_signed_in (server skipped the login CLI).
export function parseExitInfo(data: string): { code: number; alreadySignedIn: boolean } | null {
  try {
    const v = JSON.parse(data)
    if (v && v.type === 'exit') {
      return { code: typeof v.exit_code === 'number' ? v.exit_code : -1, alreadySignedIn: v.already_signed_in === true }
    }
  } catch { /* not JSON */ }
  return null
}

// eslint-disable-next-line no-control-regex
const ANSI_RE = /\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)/g

export function stripAnsi(s: string): string {
  return s.replace(ANSI_RE, '').replace(/\r\n/g, '\n').replace(/\r/g, '')
}

export const LOGIN_BUF_MAX = 64 * 1024

// appendCapped adds an ANSI-stripped output chunk to buf, keeping the last max chars.
export function appendCapped(buf: string, chunk: string, max = LOGIN_BUF_MAX): string {
  return (buf + stripAnsi(chunk)).slice(-max)
}

const URL_CONT_RE = /^[A-Za-z0-9\-._~:/?#[\]@!$&'()*+,;=%]+$/

// unwrapUrls joins hard-wrapped URLs. Heuristic: a line holding a URL that runs
// to end of line (no whitespace after the URL start) absorbs the following lines
// while the previous segment looks full-width (>= WRAP_MIN chars, since terminals
// wrap at the column limit) and the next is non-empty, whitespace-free, URL-charset
// only and not itself a new URL.
const WRAP_MIN = 40
function unwrapUrls(text: string): string {
  const lines = text.split('\n')
  const out: string[] = []
  for (let i = 0; i < lines.length; i++) {
    let line = lines[i]
    const at = line.search(/https?:\/\//)
    if (at >= 0 && !/\s/.test(line.slice(at))) {
      let seg = line
      while (
        seg.length >= WRAP_MIN &&
        i + 1 < lines.length &&
        URL_CONT_RE.test(lines[i + 1]) &&
        !/^https?:\/\//.test(lines[i + 1])
      ) {
        seg = lines[++i]
        line += seg
      }
    }
    out.push(line)
  }
  return out.join('\n')
}

// lastCompleteUrl returns the most recent URL in text that is terminated by
// whitespace; a URL at the very end of text only counts when quiet is true.
export function lastCompleteUrl(text: string, quiet = false): string | null {
  const t = unwrapUrls(text)
  const re = /https?:\/\/[^\s"'<>]+/g
  let last: string | null = null
  let m: RegExpExecArray | null
  while ((m = re.exec(t))) {
    if (m.index + m[0].length >= t.length && !quiet) continue
    last = m[0]
  }
  return last
}

export function firstUrl(text: string): string | null {
  const m = /https?:\/\/[^\s"'<>]+/.exec(stripAnsi(text))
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
