import Field from './Field'
import { getCapability } from '../../lib/providerCapabilities'

export interface BrokenList {
  raw: string
  error: string
}

function BrokenBanner({ field, broken, onCopy }: { field: string; broken: BrokenList; onCopy: () => void }) {
  return (
    <div role="alert" className="mb-2 rounded border border-red-800/60 bg-red-950/30 px-3 py-2 text-xs text-red-300">
      <p>
        The stored {field} can't be read, so runs of this agent are blocked until you fix it: {broken.error}
      </p>
      <pre className="mt-1 whitespace-pre-wrap break-all font-mono text-red-200/90">{broken.raw}</pre>
      <button type="button" className="mt-1 underline" onClick={onCopy}>
        Copy into editor
      </button>
    </div>
  )
}

// Allow/denylists are edited as one pattern per line (values are the raw text,
// not JSON); the page converts to/from the stored JSON array.
export default function CommandFilterEditor({
  provider,
  allowlist,
  denylist,
  allowlistBroken,
  denylistBroken,
  onAllowlistChange,
  onDenylistChange,
}: {
  provider: string
  allowlist: string
  denylist: string
  allowlistBroken?: BrokenList
  denylistBroken?: BrokenList
  onAllowlistChange: (v: string) => void
  onDenylistChange: (v: string) => void
}) {
  const allowlistCap = getCapability(provider, 'commandAllowlist')
  const denylistCap = getCapability(provider, 'commandDenylist')

  return (
    <>
      <p className="sm:col-span-2 rounded border border-amber-800/60 bg-amber-950/30 px-3 py-2 text-xs text-amber-300/90">
        These lists are guardrails, not a sandbox. They match command prefixes, so an agent can get
        around them with <code className="font-mono">sh -c</code>, <code className="font-mono">env</code>,
        an interpreter or a script. Don't rely on them to contain an untrusted or prompt-injected agent.
      </p>

      <Field label="Command allowlist (one pattern per line)" className="sm:col-span-2">
        {allowlistBroken && (
          <BrokenBanner field="command_allowlist" broken={allowlistBroken} onCopy={() => onAllowlistChange(allowlistBroken.raw)} />
        )}
        <textarea
          value={allowlist}
          aria-label="Command allowlist"
          onChange={(e) => onAllowlistChange(e.target.value)}
          rows={4}
          className="input resize-y font-mono text-xs"
          placeholder={'git *\nnpm test\ngo *'}
        />
        <p className="mt-1 text-xs text-slate-500">
          Leave empty for no list. If non-empty, only run_bash/Bash commands matching a pattern here are allowed.
          "*" is a wildcard. Best-effort string matching; an agent can bypass it.{' '}
          {allowlistCap.support !== 'full' && allowlistCap.note}
        </p>
      </Field>

      <Field label="Command denylist (one pattern per line)" className="sm:col-span-2">
        {denylistBroken && (
          <BrokenBanner field="command_denylist" broken={denylistBroken} onCopy={() => onDenylistChange(denylistBroken.raw)} />
        )}
        <textarea
          value={denylist}
          aria-label="Command denylist"
          onChange={(e) => onDenylistChange(e.target.value)}
          rows={4}
          className="input resize-y font-mono text-xs"
          placeholder={'rm -rf *\ncurl *\nsudo *'}
        />
        <p className="mt-1 text-xs text-slate-500">
          Leave empty for no list. Commands matching any pattern here are always denied, checked before the allowlist.{' '}
          {denylistCap.support !== 'full' && denylistCap.note}
        </p>
      </Field>
    </>
  )
}
