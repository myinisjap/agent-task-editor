import { X } from 'lucide-react'
import { useCallback, useEffect, useState } from 'react'
import { PageFrame, Icon } from '../components/ui'
import { api, type ModelPricing, type UnpricedModel } from '../api/client'
import ConfirmDialog from '../components/shared/ConfirmDialog'
import HelpModal from '../components/shared/HelpModal'
import { PricingHelp } from '../components/shared/pageHelp'

// PricingRow is the editable form-state shape for one row of the table —
// prices are kept as strings while editing so an in-progress/invalid number
// doesn't get silently clamped, mirroring the pattern used by the log
// retention / backup settings forms on HealthPage.
interface PricingRow {
  model: string
  inputPer1M: string
  outputPer1M: string
  // Empty means "no cached rate": cached input tokens bill at the input price.
  cachedInputPer1M: string
  // Empty means "no cache-write rate": cache-write tokens (claude/qwen_code's
  // cache_creation_input_tokens) bill at the input price.
  cacheWriteInputPer1M: string
}

function toFormRow(r: ModelPricing): PricingRow {
  return {
    model: r.model,
    inputPer1M: String(r.input_per_1m),
    outputPer1M: String(r.output_per_1m),
    cachedInputPer1M: r.cached_input_per_1m == null ? '' : String(r.cached_input_per_1m),
    cacheWriteInputPer1M: r.cache_write_input_per_1m == null ? '' : String(r.cache_write_input_per_1m),
  }
}

interface SavePayload {
  model: string
  input_per_1m: number
  output_per_1m: number
  cached_input_per_1m: number | null
  cache_write_input_per_1m: number | null
}

export default function PricingSettingsPage() {
  const [rows, setRows] = useState<PricingRow[]>([])
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  // loaded flips true after the first successful list and gates every editing
  // control: Save replaces the whole table, so it must never be reachable with
  // rows that were not actually loaded. loadError is separate from the save
  // error so a failed reload does not discard the user's edits.
  const [loaded, setLoaded] = useState(false)
  const [loadError, setLoadError] = useState('')
  const [version, setVersion] = useState<string | null>(null)
  const [pendingClear, setPendingClear] = useState<SavePayload[] | null>(null)
  const [saved, setSaved] = useState(false)
  const [showHelp, setShowHelp] = useState(false)
  const [unpriced, setUnpriced] = useState<UnpricedModel[]>([])

  // Best-effort: a failure here just hides the panel, never the page.
  const loadUnpriced = useCallback(() => {
    Promise.resolve()
      .then(() => api.modelPricing.unpriced())
      .then((data) => setUnpriced(data ?? []))
      .catch(() => setUnpriced([]))
  }, [])

  const load = useCallback(() => {
    setLoading(true)
    setLoadError('')
    setError('')
    setSaved(false)
    api.modelPricing
      .list()
      .then((data) => {
        setRows(data.rows.map(toFormRow))
        setVersion(data.version)
        setLoaded(true)
      })
      .catch((e) => setLoadError(e instanceof Error ? e.message : String(e)))
      .finally(() => setLoading(false))
    loadUnpriced()
  }, [loadUnpriced])

  useEffect(() => {
    load()
  }, [load])

  function updateRow(i: number, patch: Partial<PricingRow>) {
    setRows((rs) => rs.map((r, idx) => (idx === i ? { ...r, ...patch } : r)))
  }

  function addRow() {
    setRows((rs) => [
      ...rs,
      { model: '', inputPer1M: '0', outputPer1M: '0', cachedInputPer1M: '', cacheWriteInputPer1M: '' },
    ])
  }

  function addUnpriced(model: string) {
    setRows((rs) =>
      rs.some((r) => r.model === model)
        ? rs
        : [...rs, { model, inputPer1M: '', outputPer1M: '', cachedInputPer1M: '', cacheWriteInputPer1M: '' }],
    )
  }

  function removeRow(i: number) {
    setRows((rs) => rs.filter((_, idx) => idx !== i))
  }

  function save() {
    setError('')
    setSaved(false)
    let payload: SavePayload[]
    try {
      payload = buildPayload()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
      return
    }
    if (payload.length === 0) {
      setPendingClear(payload)
      return
    }
    void doSave(payload, false)
  }

  function buildPayload(): SavePayload[] {
      const seen = new Set<string>()
      return rows.map((r) => {
        const model = r.model.trim()
        if (!model) throw new Error('Model must not be empty')
        if (seen.has(model)) throw new Error(`Duplicate model "${model}"`)
        seen.add(model)
        if (r.inputPer1M.trim() === '' || r.outputPer1M.trim() === '') {
          throw new Error(`Enter input and output prices for "${model}"`)
        }
        const inputPer1M = Number(r.inputPer1M)
        const outputPer1M = Number(r.outputPer1M)
        if (!Number.isFinite(inputPer1M) || inputPer1M < 0) {
          throw new Error(`Input price for "${model}" must be a number >= 0`)
        }
        if (!Number.isFinite(outputPer1M) || outputPer1M < 0) {
          throw new Error(`Output price for "${model}" must be a number >= 0`)
        }
        let cachedInputPer1M: number | null = null
        if (r.cachedInputPer1M.trim() !== '') {
          cachedInputPer1M = Number(r.cachedInputPer1M)
          if (!Number.isFinite(cachedInputPer1M) || cachedInputPer1M < 0) {
            throw new Error(`Cached input price for "${model}" must be a number >= 0, or empty`)
          }
        }
        let cacheWriteInputPer1M: number | null = null
        if (r.cacheWriteInputPer1M.trim() !== '') {
          cacheWriteInputPer1M = Number(r.cacheWriteInputPer1M)
          if (!Number.isFinite(cacheWriteInputPer1M) || cacheWriteInputPer1M < 0) {
            throw new Error(`Cache-write price for "${model}" must be a number >= 0, or empty`)
          }
        }
        return {
          model,
          input_per_1m: inputPer1M,
          output_per_1m: outputPer1M,
          cached_input_per_1m: cachedInputPer1M,
          cache_write_input_per_1m: cacheWriteInputPer1M,
        }
      })
  }

  async function doSave(payload: SavePayload[], confirmEmpty: boolean) {
    setSaving(true)
    try {
      const updated = await api.modelPricing.update(payload, { version, confirmEmpty })
      setRows(updated.rows.map(toFormRow))
      setVersion(updated.version)
      setSaved(true)
      loadUnpriced()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setSaving(false)
    }
  }

  return (
    <PageFrame title="Model Pricing" headerClassName="mb-2" help={{ onClick: () => setShowHelp(true), title: 'About model pricing' }}>
      <p className="text-sm text-fg-muted mb-6">
        USD price per 1M tokens used to estimate run cost for the <code className="text-fg-muted">codex_cli</code>/<code className="text-fg-muted">antigravity</code>{' '}
        provider, plus the mid-run cost watchdog on{' '}
        <code className="text-fg-muted">claude</code>/<code className="text-fg-muted">qwen_code</code> — the{' '}
        <code className="text-fg-muted">claude</code> and <code className="text-fg-muted">opencode</code> CLIs'
        own final reported cost is authoritative and unaffected. A model with no row here falls back to an internal,
        approximate hardcoded table; a run whose model matches neither is flagged "cost unknown" in its run history
        instead of silently showing $0. Cached $/1M prices the prompt-cache hits{' '}
        <code className="text-fg-muted">codex_cli</code> reports (and <code className="text-fg-muted">claude</code>/
        <code className="text-fg-muted">qwen_code</code>'s cache-read tokens); leave it empty to bill them at the
        input price. Cache-write $/1M prices <code className="text-fg-muted">claude</code>/
        <code className="text-fg-muted">qwen_code</code>'s cache-creation tokens (writing a prompt prefix into the
        cache for the first time); leave it empty to bill them at the input price too. Changes take effect on the
        very next run — no restart needed.
      </p>

      {showHelp && (
        <HelpModal title="About Model Pricing" onClose={() => setShowHelp(false)}>
          <PricingHelp />
        </HelpModal>
      )}

      {!loaded && loadError && (
        <div className="mb-4 bg-red-900/40 border border-red-700 text-red-200 text-sm px-3 py-2 rounded-lg flex items-center gap-3">
          <span>{loadError}</span>
          <button onClick={load} disabled={loading} className="ml-auto px-2 py-0.5 text-xs bg-surface-sunken hover:bg-border disabled:opacity-50 text-fg rounded-lg transition-colors">
            Retry
          </button>
        </div>
      )}
      {loaded && loadError && (
        <div className="mb-4 bg-red-900/40 border border-red-700 text-red-200 text-sm px-3 py-2 rounded-lg flex items-center gap-3">
          <span>Reload failed: {loadError}. Your edits are kept.</span>
          <button onClick={load} disabled={loading || saving} className="ml-auto px-2 py-0.5 text-xs bg-surface-sunken hover:bg-border disabled:opacity-50 text-fg rounded-lg transition-colors">
            Retry
          </button>
        </div>
      )}
      {error && (
        <div className="mb-4 bg-red-900/40 border border-red-700 text-red-200 text-sm px-3 py-2 rounded-lg">
          {error}
        </div>
      )}
      {saved && !error && (
        <div className="mb-4 bg-green-900/30 border border-green-700 text-green-300 text-sm px-3 py-2 rounded-lg">
          Pricing table saved.
        </div>
      )}

      {loaded && unpriced.length > 0 && (
        <div
          data-testid="unpriced-models"
          className="mb-4 bg-amber-900/30 border border-amber-700 text-amber-200 text-sm px-3 py-2 rounded-lg"
        >
          <p className="mb-2">
            Models used by runs with no price: these runs were recorded as cost unknown and budgets can't account for
            them. Add a row to price future runs.
          </p>
          <ul className="flex flex-col gap-1">
            {unpriced.map((u) => (
              <li key={u.model} className="flex items-center gap-3" data-testid={`unpriced-${u.model}`}>
                <code className="text-amber-100">{u.model}</code>
                <span className="text-xs text-amber-300">
                  {u.run_count} {u.run_count === 1 ? 'run' : 'runs'}, last seen {u.last_seen}
                </span>
                <button
                  onClick={() => addUnpriced(u.model)}
                  disabled={saving || loading}
                  aria-label={`Add row for ${u.model}`}
                  className="ml-auto px-2 py-0.5 text-xs bg-surface-sunken hover:bg-border disabled:opacity-50 text-fg rounded-lg transition-colors"
                >
                  Add row
                </button>
              </li>
            ))}
          </ul>
        </div>
      )}

      {!loaded ? (
        loading ? <div className="text-sm text-fg-subtle">Loading…</div> : null
      ) : (
        <div className="flex flex-col gap-2">
          <div className="grid grid-cols-[1fr_72px_72px_72px_72px_auto] sm:grid-cols-[1fr_120px_120px_120px_120px_auto] gap-2 text-xs text-fg-subtle px-1">
            <span>Model</span>
            <span>Input $/1M</span>
            <span>Output $/1M</span>
            <span>Cached $/1M</span>
            <span>Cache write $/1M</span>
            <span />
          </div>

          {rows.map((row, i) => (
            <div key={i} className="grid grid-cols-[1fr_72px_72px_72px_72px_auto] sm:grid-cols-[1fr_120px_120px_120px_120px_auto] gap-2 items-center">
              <input
                type="text"
                value={row.model}
                onChange={(e) => updateRow(i, { model: e.target.value })}
                placeholder="e.g. claude-sonnet-4-5"
                disabled={saving}
                className="px-2 py-1.5 bg-surface-sunken border border-border rounded-lg text-fg disabled:opacity-50"
              />
              <input
                type="number"
                min={0}
                step="any"
                value={row.inputPer1M}
                onChange={(e) => updateRow(i, { inputPer1M: e.target.value })}
                disabled={saving}
                className="px-2 py-1.5 bg-surface-sunken border border-border rounded-lg text-fg disabled:opacity-50"
              />
              <input
                type="number"
                min={0}
                step="any"
                value={row.outputPer1M}
                onChange={(e) => updateRow(i, { outputPer1M: e.target.value })}
                disabled={saving}
                className="px-2 py-1.5 bg-surface-sunken border border-border rounded-lg text-fg disabled:opacity-50"
              />
              <input
                type="number"
                min={0}
                step="any"
                value={row.cachedInputPer1M}
                onChange={(e) => updateRow(i, { cachedInputPer1M: e.target.value })}
                placeholder="= input"
                aria-label={`Cached input price for ${row.model || 'row'}`}
                disabled={saving}
                className="px-2 py-1.5 bg-surface-sunken border border-border rounded-lg text-fg disabled:opacity-50"
              />
              <input
                type="number"
                min={0}
                step="any"
                value={row.cacheWriteInputPer1M}
                onChange={(e) => updateRow(i, { cacheWriteInputPer1M: e.target.value })}
                placeholder="= input"
                aria-label={`Cache-write price for ${row.model || 'row'}`}
                disabled={saving}
                className="px-2 py-1.5 bg-surface-sunken border border-border rounded-lg text-fg disabled:opacity-50"
              />
              <button
                onClick={() => removeRow(i)}
                disabled={saving}
                aria-label={`Remove ${row.model || 'row'}`}
                className="px-2 py-1.5 text-sm text-fg-muted hover:text-danger disabled:opacity-50"
              >
                <Icon icon={X} size="md" />
              </button>
            </div>
          ))}

          {rows.length === 0 && <p className="text-xs text-fg-subtle px-1 py-2">No pricing rows yet.</p>}

          <div className="flex items-center gap-3 mt-2">
            <button
              onClick={addRow}
              disabled={saving || loading}
              className="px-3 py-1.5 text-sm bg-surface-sunken hover:bg-border disabled:opacity-50 text-fg rounded-lg transition-colors"
            >
              + Add row
            </button>
            <button
              onClick={save}
              disabled={saving || loading}
              className="px-3 py-1.5 text-sm bg-accent hover:bg-accent/90 disabled:opacity-50 text-on-accent rounded-lg transition-colors"
            >
              {saving ? 'Saving…' : 'Save pricing table'}
            </button>
            <button
              onClick={load}
              disabled={saving || loading}
              className="px-3 py-1.5 text-sm bg-surface-sunken hover:bg-border disabled:opacity-50 text-fg rounded-lg transition-colors"
            >
              {loading ? 'Reloading…' : 'Reload'}
            </button>
          </div>
        </div>
      )}

      {pendingClear && (
        <ConfirmDialog
          title="Delete every pricing row?"
          confirmLabel="Delete all prices"
          destructive
          onCancel={() => setPendingClear(null)}
          onConfirm={async () => {
            const p = pendingClear
            setPendingClear(null)
            await doSave(p, true)
          }}
        >
          This removes every row from the pricing table. Runs on codex_cli, antigravity and qwen_code will fall back to the
          built-in table, or be flagged cost unknown.
        </ConfirmDialog>
      )}
    </PageFrame>
  )
}
