import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { Button } from '../ui'
import { useProviderConfigsStore } from '../../stores/providerConfigs'
import { API_KEY_VARS, envHasKey, mergeEnvKey } from '../../lib/providerLogin'

const inputCls = 'px-2 py-1.5 bg-surface-sunken border border-border rounded-lg text-fg text-sm'

// Writes an API key into the env of the provider config(s) for one provider.
// The stored value is never read back (the API redacts it), and the input is
// cleared after saving.
export default function ApiKeyForm({ provider, onDone }: { provider: string; onDone: () => void }) {
  const allConfigs = useProviderConfigsStore((s) => s.configs)
  const update = useProviderConfigsStore((s) => s.update)
  const configs = allConfigs.filter((c) => c.provider === provider)
  const vars = API_KEY_VARS[provider] ?? []

  const [configId, setConfigId] = useState('')
  const [applyAll, setApplyAll] = useState(false)
  const [key, setKey] = useState(vars[0] ?? '')
  const [value, setValue] = useState('')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)

  useEffect(() => {
    if (useProviderConfigsStore.getState().configs.length === 0) void useProviderConfigsStore.getState().fetch()
  }, [])

  const selected = configs.find((c) => c.id === configId) ?? configs[0]
  const targets = applyAll ? configs : selected ? [selected] : []

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!value || targets.length === 0) return
    setSaving(true)
    setError('')
    setSaved(false)
    try {
      for (const cfg of targets) {
        // eslint-disable-next-line @typescript-eslint/no-unused-vars
        const { id, created_at, updated_at, ...rest } = cfg
        // Existing env keys come back as "***", which the server treats as keep.
        await update(id, { ...rest, env: mergeEnvKey(cfg.env, key, value) })
      }
      setValue('')
      setSaved(true)
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err))
    } finally {
      setSaving(false)
    }
  }

  if (configs.length === 0) {
    return (
      <div className="mt-3 text-xs text-fg-muted">
        No provider config for this provider yet.{' '}
        <Link to="/settings/providers" className="underline">Create one in Settings → Providers</Link>, then add the key here.
      </div>
    )
  }

  return (
    <form onSubmit={submit} className="mt-3 flex flex-col gap-2 border-t border-border pt-3" aria-label="Store API key">
      <div className="flex flex-wrap gap-3 items-end">
        {configs.length > 1 ? (
          <label className="flex flex-col gap-1 text-xs text-fg-muted">
            Provider config
            <select
              value={selected?.id ?? ''}
              onChange={(e) => setConfigId(e.target.value)}
              disabled={applyAll}
              className={inputCls}
            >
              {configs.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
            </select>
          </label>
        ) : (
          <div className="text-xs text-fg-muted">Config: <span className="text-fg">{selected?.name}</span></div>
        )}
        {vars.length > 1 ? (
          <label className="flex flex-col gap-1 text-xs text-fg-muted">
            Variable
            <select value={key} onChange={(e) => setKey(e.target.value)} className={inputCls}>
              {vars.map((v) => <option key={v} value={v}>{v}</option>)}
            </select>
          </label>
        ) : (
          <div className="text-xs text-fg-muted">Variable: <code className="text-fg">{key}</code></div>
        )}
        <label className="flex flex-col gap-1 text-xs text-fg-muted">
          API key
          <input
            type="password"
            autoComplete="off"
            value={value}
            onChange={(e) => { setValue(e.target.value); setSaved(false) }}
            className={inputCls}
          />
        </label>
        <Button size="sm" type="submit" loading={saving} disabled={!value || saving}>Save key</Button>
        <Button size="sm" type="button" onClick={onDone}>Close</Button>
      </div>
      {configs.length > 1 && (
        <label className="flex items-center gap-1.5 text-xs text-fg-muted">
          <input type="checkbox" checked={applyAll} onChange={(e) => setApplyAll(e.target.checked)} />
          Apply to all {configs.length} configs
        </label>
      )}
      {selected && !applyAll && envHasKey(selected.env, key) && (
        <div className="text-xs text-fg-subtle">A value is already stored (hidden); saving replaces it.</div>
      )}
      {saved && <div role="status" className="text-xs text-green-400">Key saved.</div>}
      {error && <div role="alert" className="text-xs text-danger">{error}</div>}
      <div className="text-xs text-fg-subtle">
        The key is used when agents run. The health check only looks at the server&apos;s own environment and login files, so this row may stay yellow, and a paused provider needs Resume.
      </div>
    </form>
  )
}
