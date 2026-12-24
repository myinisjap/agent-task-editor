import { useCallback, useEffect, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { Button, PageFrame } from '../components/ui'
import { api, authedRawFetch, type ProviderCheck, type ProviderCheckStatus } from '../api/client'
import HelpModal from '../components/shared/HelpModal'
import { HealthHelp } from '../components/shared/pageHelp'
import { useHealthStore } from '../stores/health'
import { healthTier, isSnoozable, visibleIssues } from '../lib/healthTiers'
import WorkStoppedCard from '../components/health/WorkStoppedCard'
import { stopReasons } from '../lib/workStopped'
import ProviderLoginModal from '../components/health/ProviderLoginModal'
import ApiKeyForm from '../components/health/ApiKeyForm'
import { isInstalled, needsSignIn, providerForCheck, supportsCliLogin } from '../lib/providerLogin'

const STATUS_META: Record<ProviderCheckStatus, { dot: string; label: string; labelCls: string }> = {
  ok: { dot: 'bg-green-500', label: 'Ready', labelCls: 'text-green-400' },
  info: { dot: 'bg-gray-500', label: 'Not in use', labelCls: 'text-fg-muted' },
  warn: { dot: 'bg-yellow-500', label: 'Warning', labelCls: 'text-yellow-400' },
  error: { dot: 'bg-red-500', label: 'Not ready', labelCls: 'text-danger' },
}

// MIN_INTERVAL_SECONDS mirrors the backend's floor (backup.MinInterval /
// minIntervalSeconds) — kept in lockstep so the form can reject an
// out-of-range value before round-tripping to the server.
const MIN_INTERVAL_SECONDS = 600
// DEFAULT_INTERVAL_SECONDS mirrors the backend's out-of-the-box default
// (once a day), used only as a fallback while settings are still loading.
const DEFAULT_INTERVAL_SECONDS = 86400

// LOG_RETENTION_MIN_INTERVAL_SECONDS mirrors the backend's floor
// (logretention.MinInterval / minLogRetentionIntervalSeconds) — kept in
// lockstep so the form can reject an out-of-range value before
// round-tripping to the server.
const LOG_RETENTION_MIN_INTERVAL_SECONDS = 60
// LOG_RETENTION_DEFAULT_INTERVAL_SECONDS mirrors the backend's
// out-of-the-box default (once an hour), used only as a fallback while
// settings are still loading.
const LOG_RETENTION_DEFAULT_INTERVAL_SECONDS = 3600

// backupFilenameFromContentDisposition extracts the filename from a
// Content-Disposition: attachment; filename="..." header value, falling
// back to a client-side timestamped name if the header is missing/unparseable.
function backupFilenameFromContentDisposition(header: string | null): string {
  if (header) {
    const match = /filename="?([^";]+)"?/.exec(header)
    if (match?.[1]) return match[1]
  }
  const ts = new Date().toISOString().replace(/[:.]/g, '-')
  return `agent-task-editor-backup-${ts}.db`
}

export default function HealthPage() {
  const [checks, setChecks] = useState<ProviderCheck[] | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [backupLoading, setBackupLoading] = useState(false)
  const [backupError, setBackupError] = useState('')
  const [showHelp, setShowHelp] = useState(false)
  const snoozed = useHealthStore((s) => s.snoozed)
  const setSnoozed = useHealthStore((s) => s.setSnoozed)
  const paused = useHealthStore((s) => s.paused)
  const globalCost = useHealthStore((s) => s.globalCost)
  const usageLimits = useHealthStore((s) => s.usageLimits)
  const inUseProviders = useHealthStore((s) => s.inUseProviders)
  const [searchParams, setSearchParams] = useSearchParams()
  const signinParam = searchParams.get('signin')
  // ?signin=<provider> (links from auth failures) opens that provider's login
  // terminal, or the API-key form for providers without a CLI login (qwen).
  const [loginProvider, setLoginProvider] = useState<string | null>(
    supportsCliLogin(signinParam ?? undefined) ? signinParam : null,
  )
  // reauth forces a real login (skips the server's "already signed in" short-circuit).
  const [loginReauth, setLoginReauth] = useState(true)
  const [keyProvider, setKeyProvider] = useState<string | null>(
    signinParam && !supportsCliLogin(signinParam) ? signinParam : null,
  )
  const closeLogin = () => {
    setLoginProvider(null)
    if (searchParams.has('signin')) {
      const next = new URLSearchParams(searchParams)
      next.delete('signin')
      setSearchParams(next, { replace: true })
    }
  }

  // Backup schedule settings (interval/retention count) — see docs/backup.md.
  // intervalMinutes is the form's editable unit (minutes); the API works in
  // seconds, so it's converted at the load/save boundary.
  const [intervalMinutes, setIntervalMinutes] = useState(String(DEFAULT_INTERVAL_SECONDS / 60))
  const [keep, setKeep] = useState('7')
  const [settingsLoading, setSettingsLoading] = useState(true)
  const [settingsSaving, setSettingsSaving] = useState(false)
  const [settingsError, setSettingsError] = useState('')
  const [settingsSaved, setSettingsSaved] = useState(false)

  // Agent log retention settings (retention days / cleanup frequency) —
  // see docs/backup.md#agent-log-retention. logRetentionIntervalMinutes is
  // the form's editable unit (minutes); the API works in seconds, so it's
  // converted at the load/save boundary. days=0 disables cleanup.
  const [logRetentionDays, setLogRetentionDays] = useState('0')
  const [logRetentionIntervalMinutes, setLogRetentionIntervalMinutes] = useState(
    String(LOG_RETENTION_DEFAULT_INTERVAL_SECONDS / 60),
  )
  const [logArchiveEnabled, setLogArchiveEnabled] = useState(false)
  const [logArchiveRetentionDays, setLogArchiveRetentionDays] = useState('0')
  const [logDesignRevisionsKeep, setLogDesignRevisionsKeep] = useState('10')
  const [logArchiveDirConfigured, setLogArchiveDirConfigured] = useState(true)
  const [logRetentionLoading, setLogRetentionLoading] = useState(true)
  const [logRetentionSaving, setLogRetentionSaving] = useState(false)
  const [logRetentionError, setLogRetentionError] = useState('')
  const [logRetentionSaved, setLogRetentionSaved] = useState(false)

  const load = useCallback(() => {
    setLoading(true)
    setError('')
    api.health.providers()
      .then((r) => {
        setChecks(r.checks ?? [])
        useHealthStore.getState().apply(r)
      })
      .catch((e) => setError(String(e)))
      .finally(() => setLoading(false))
  }, [])

  const loadSettings = useCallback(() => {
    setSettingsLoading(true)
    setSettingsError('')
    api.backup.getSettings()
      .then((s) => {
        setIntervalMinutes(String(Math.round(s.interval_seconds / 60)))
        setKeep(String(s.keep))
      })
      .catch((e) => setSettingsError(String(e)))
      .finally(() => setSettingsLoading(false))
  }, [])

  const loadLogRetentionSettings = useCallback(() => {
    setLogRetentionLoading(true)
    setLogRetentionError('')
    api.logRetention.getSettings()
      .then((s) => {
        setLogRetentionDays(String(s.days ?? 0))
        setLogRetentionIntervalMinutes(String(Math.round(s.interval_seconds / 60)))
        setLogArchiveEnabled(!!s.archive_enabled)
        setLogArchiveRetentionDays(String(s.archive_retention_days ?? 0))
        setLogDesignRevisionsKeep(String(s.design_revisions_keep ?? 10))
        setLogArchiveDirConfigured(s.archive_dir_configured !== false)
      })
      .catch((e) => setLogRetentionError(String(e)))
      .finally(() => setLogRetentionLoading(false))
  }, [])

  useEffect(() => { load() }, [load])
  useEffect(() => { loadSettings() }, [loadSettings])
  useEffect(() => { loadLogRetentionSettings() }, [loadLogRetentionSettings])

  const saveSettings = useCallback(async () => {
    setSettingsSaving(true)
    setSettingsError('')
    setSettingsSaved(false)
    try {
      const minutes = Number(intervalMinutes)
      const keepCount = Number(keep)
      if (!Number.isFinite(minutes) || minutes * 60 < MIN_INTERVAL_SECONDS) {
        throw new Error('Backup frequency must be at least 10 minutes')
      }
      if (!Number.isFinite(keepCount) || keepCount < 1) {
        throw new Error('Backups to keep must be at least 1')
      }
      const updated = await api.backup.updateSettings({
        interval_seconds: Math.round(minutes * 60),
        keep: Math.round(keepCount),
      })
      setIntervalMinutes(String(Math.round(updated.interval_seconds / 60)))
      setKeep(String(updated.keep))
      setSettingsSaved(true)
    } catch (e) {
      setSettingsError(e instanceof Error ? e.message : String(e))
    } finally {
      setSettingsSaving(false)
    }
  }, [intervalMinutes, keep])

  const saveLogRetentionSettings = useCallback(async () => {
    setLogRetentionSaving(true)
    setLogRetentionError('')
    setLogRetentionSaved(false)
    try {
      const days = Number(logRetentionDays)
      const minutes = Number(logRetentionIntervalMinutes)
      if (!Number.isFinite(days) || days < 0) {
        throw new Error('Retention days must be 0 (disabled) or greater')
      }
      if (!Number.isFinite(minutes) || minutes * 60 < LOG_RETENTION_MIN_INTERVAL_SECONDS) {
        throw new Error('Cleanup frequency must be at least 1 minute')
      }
      const archiveDays = Number(logArchiveRetentionDays)
      if (!Number.isFinite(archiveDays) || archiveDays < 0) {
        throw new Error('Archived log retention must be 0 (forever) or greater')
      }
      const designKeep = Number(logDesignRevisionsKeep)
      if (!Number.isFinite(designKeep) || designKeep < 0) {
        throw new Error('Design revisions to keep must be 0 (keep all) or greater')
      }
      const updated = await api.logRetention.updateSettings({
        days: Math.round(days),
        interval_seconds: Math.round(minutes * 60),
        archive_enabled: logArchiveEnabled,
        archive_retention_days: Math.round(archiveDays),
        design_revisions_keep: Math.round(designKeep),
      })
      setLogRetentionDays(String(updated.days ?? 0))
      setLogRetentionIntervalMinutes(String(Math.round(updated.interval_seconds / 60)))
      setLogArchiveEnabled(!!updated.archive_enabled)
      setLogArchiveRetentionDays(String(updated.archive_retention_days ?? 0))
      setLogDesignRevisionsKeep(String(updated.design_revisions_keep ?? 10))
      setLogArchiveDirConfigured(updated.archive_dir_configured !== false)
      setLogRetentionSaved(true)
    } catch (e) {
      setLogRetentionError(e instanceof Error ? e.message : String(e))
    } finally {
      setLogRetentionSaving(false)
    }
  }, [logRetentionDays, logRetentionIntervalMinutes, logArchiveEnabled, logArchiveRetentionDays, logDesignRevisionsKeep])

  const downloadBackup = useCallback(async () => {
    setBackupLoading(true)
    setBackupError('')
    try {
      const res = await authedRawFetch(api.backup.url())
      if (!res.ok) {
        const body = await res.json().catch(() => null) as { error?: string } | null
        throw new Error(body?.error ?? `${res.status} ${res.statusText}`)
      }
      const blob = await res.blob()
      const filename = backupFilenameFromContentDisposition(res.headers.get('Content-Disposition'))
      const url = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = filename
      document.body.appendChild(a)
      a.click()
      a.remove()
      URL.revokeObjectURL(url)
    } catch (e) {
      setBackupError(`Backup failed: ${e instanceof Error ? e.message : String(e)}`)
    } finally {
      setBackupLoading(false)
    }
  }, [])

  const problems = visibleIssues(checks ?? [], snoozed).length
  const stop = stopReasons({ globalCost, paused, usageLimits, inUseProviders })
  const resumeProvider = async (p: string, account?: string) => {
    await useHealthStore.getState().resume(p, account)
    load()
  }

  return (
    <PageFrame
      title="Provider Health"
      help={{ onClick: () => setShowHelp(true), title: 'About provider health' }}
      description="Readiness of the agent providers and supporting infrastructure. Fix any red or yellow row before running your first task to avoid a failed run."
      actions={<Button size="sm" loading={loading} onClick={load}>{loading ? 'Checking…' : 'Refresh'}</Button>}
    >

      {loginProvider && (
        <ProviderLoginModal provider={loginProvider} reauth={loginReauth} onClose={closeLogin} onFinished={load} />
      )}

      {showHelp && (
        <HelpModal title="About Provider Health" onClose={() => setShowHelp(false)}>
          <HealthHelp />
        </HelpModal>
      )}

      {error && (
        <div className="mb-4 bg-red-900/40 border border-red-700 text-red-200 text-sm px-3 py-2 rounded-lg">
          {error}
        </div>
      )}

      {checks && !error && stop.items.length > 0 && (
        <WorkStoppedCard
          items={stop.items}
          allStopped={stop.allStopped}
          onResume={(p, a) => void resumeProvider(p, a)}
          onSignIn={(p) => { setLoginReauth(true); setLoginProvider(p) }}
          onUseKey={(p) => setKeyProvider(p)}
        />
      )}

      {checks && !error && (
        <div className="mb-4 text-sm text-fg-muted">
          {problems === 0 && stop.items.length === 0
            ? <span className="text-green-400">All checks passing.</span>
            : problems === 0
            ? <span className="text-danger">Checks pass, but work is held up — see above.</span>
            : <span>{problems} {problems === 1 ? 'item needs' : 'items need'} attention.</span>}
        </div>
      )}

      <div className="flex flex-col gap-2">
        {loading && !checks && (
          <div className="text-sm text-fg-subtle">Running checks…</div>
        )}

        {(checks ?? []).map((c) => {
          const meta = STATUS_META[c.status]
          const tier = healthTier(c)
          const isSnoozed = isSnoozable(c) && snoozed.includes(c.id)
          const prov = providerForCheck(c)
          const canLogin = supportsCliLogin(prov) && isInstalled(c)
          const primary = canLogin && needsSignIn(c, paused)
          return (
            <div
              key={c.id}
              className={`bg-surface-raised border border-border rounded-xl p-4 flex items-start gap-3 ${isSnoozed ? 'opacity-60' : ''}`}
            >
              <span className={`mt-1.5 h-2.5 w-2.5 shrink-0 rounded-full ${meta.dot}`} aria-hidden />
              <div className="flex-1 min-w-0">
                <div className="flex items-center justify-between gap-3">
                  <span className="text-sm font-medium text-fg">{c.name}</span>
                  <span className={`text-xs font-medium ${meta.labelCls}`}>
                    {tier && (
                      <span className="mr-2 rounded bg-surface-sunken px-1.5 py-0.5 text-fg-muted">
                        {isSnoozed ? 'Snoozed' : tier === 'advice' ? 'Advice' : 'Needs attention'}
                      </span>
                    )}
                    {meta.label}
                  </span>
                </div>
                <div className="text-xs text-fg-muted mt-0.5 break-words">{c.detail}</div>
                {c.hint && c.status !== 'ok' && (
                  <div className="text-xs text-fg-subtle mt-1.5 break-words">
                    <span className="text-fg-muted">Fix:</span> {c.hint}
                  </div>
                )}
                {prov && (
                  <div className="mt-2 flex flex-wrap items-center gap-2">
                    {paused.some((p) => p.provider === prov) && (
                      <Button size="sm" variant="primary" data-testid={`row-resume-${prov}`} onClick={() => void resumeProvider(prov)}>
                        Resume
                      </Button>
                    )}
                    {canLogin && prov && (
                      <Button
                        size="sm"
                        variant={primary ? 'primary' : 'secondary'}
                        data-testid={`signin-${prov}`}
                        onClick={() => {
                          setLoginReauth(!primary || paused.some((p) => p.provider === prov))
                          setLoginProvider(prov)
                        }}
                      >
                        {primary ? 'Sign in' : 'Re-authenticate'}
                      </Button>
                    )}
                    <Button
                      size="sm"
                      data-testid={`apikey-${prov}`}
                      onClick={() => setKeyProvider(keyProvider === prov ? null : prov)}
                    >
                      Use API key
                    </Button>
                  </div>
                )}
                {prov && keyProvider === prov && (
                  <ApiKeyForm provider={prov} onDone={() => setKeyProvider(null)} />
                )}
                {isSnoozable(c) && (
                  <label className="mt-2 flex items-center gap-1.5 text-xs text-fg-muted">
                    <input
                      type="checkbox"
                      checked={isSnoozed}
                      onChange={(e) => setSnoozed(c.id, e.target.checked)}
                    />
                    Don&apos;t remind me
                  </label>
                )}
              </div>
            </div>
          )
        })}
      </div>

      <div className="mt-8 pt-6 border-t border-border">
        <h2 className="text-base font-semibold text-fg mb-1">Backup</h2>
        <p className="text-sm text-fg-muted mb-3">
          Download a consistent point-in-time snapshot of the database. Safe to run while
          the app is in use. See <code className="text-fg-muted">docs/backup.md</code> for
          the restore procedure and automatic/scheduled backup options.
        </p>

        {backupError && (
          <div className="mb-3 bg-red-900/40 border border-red-700 text-red-200 text-sm px-3 py-2 rounded-lg">
            {backupError}
          </div>
        )}

        <button
          onClick={downloadBackup}
          disabled={backupLoading}
          className="px-3 py-1.5 text-sm bg-surface-sunken hover:bg-border disabled:opacity-50 text-fg rounded-lg transition-colors"
        >
          {backupLoading ? 'Preparing backup…' : 'Download backup'}
        </button>
      </div>

      <div className="mt-8 pt-6 border-t border-border">
        <h2 className="text-base font-semibold text-fg mb-1">Automatic backup schedule</h2>
        <p className="text-sm text-fg-muted mb-3">
          How often the built-in scheduler writes a snapshot, and how many of the most
          recent snapshots to keep before pruning older ones. Only takes effect if automatic
          backups are enabled (<code className="text-fg-muted">BACKUP_DIR</code> set) — see
          the "Automatic local backups" check above and <code className="text-fg-muted">docs/backup.md</code>.
          Defaults to once a day, keeping the newest 7 snapshots.
        </p>

        {settingsError && (
          <div className="mb-3 bg-red-900/40 border border-red-700 text-red-200 text-sm px-3 py-2 rounded-lg">
            {settingsError}
          </div>
        )}
        {settingsSaved && !settingsError && (
          <div className="mb-3 bg-green-900/30 border border-green-700 text-green-300 text-sm px-3 py-2 rounded-lg">
            Backup settings saved.
          </div>
        )}

        <div className="flex flex-wrap items-end gap-4 mb-3">
          <label className="flex flex-col gap-1 text-sm text-fg-muted">
            Backup frequency (minutes)
            <input
              type="number"
              min={10}
              step={1}
              value={intervalMinutes}
              onChange={(e) => setIntervalMinutes(e.target.value)}
              disabled={settingsLoading || settingsSaving}
              className="w-40 px-2 py-1.5 bg-surface-sunken border border-border rounded-lg text-fg disabled:opacity-50"
            />
            <span className="text-xs text-fg-subtle">Minimum 10 minutes.</span>
          </label>

          <label className="flex flex-col gap-1 text-sm text-fg-muted">
            Backups to keep
            <input
              type="number"
              min={1}
              step={1}
              value={keep}
              onChange={(e) => setKeep(e.target.value)}
              disabled={settingsLoading || settingsSaving}
              className="w-40 px-2 py-1.5 bg-surface-sunken border border-border rounded-lg text-fg disabled:opacity-50"
            />
            <span className="text-xs text-fg-subtle">Minimum 1.</span>
          </label>

          <button
            onClick={saveSettings}
            disabled={settingsLoading || settingsSaving}
            className="px-3 py-1.5 text-sm bg-surface-sunken hover:bg-border disabled:opacity-50 text-fg rounded-lg transition-colors"
          >
            {settingsSaving ? 'Saving…' : 'Save backup settings'}
          </button>
        </div>
      </div>

      <div className="mt-8 pt-6 border-t border-border">
        <h2 className="text-base font-semibold text-fg mb-1">Agent log retention</h2>
        <p className="text-sm text-fg-muted mb-3">
          Logs from finished runs are kept in the database for a set number of days. After that they are deleted, or, if archiving is on, moved into a compressed file that you can still download from the run. Logs for running tasks are never touched. Changes apply on the next cleanup, with no restart.
        </p>

        {logRetentionError && (
          <div className="mb-3 bg-red-900/40 border border-red-700 text-red-200 text-sm px-3 py-2 rounded-lg">
            {logRetentionError}
          </div>
        )}
        {logRetentionSaved && !logRetentionError && (
          <div className="mb-3 bg-green-900/30 border border-green-700 text-green-300 text-sm px-3 py-2 rounded-lg">
            Log retention settings saved.
          </div>
        )}

        {logArchiveEnabled && !logArchiveDirConfigured && (
          <div className="mb-3 bg-yellow-900/30 border border-yellow-700 text-yellow-200 text-sm px-3 py-2 rounded-lg">
            LOG_ARCHIVE_DIR is not set — logs will not be deleted until it is
          </div>
        )}

        <div className="flex flex-wrap items-start gap-4 mb-3">
          <label className="flex flex-col gap-1 text-sm text-fg-muted">
            Keep logs in the database for (days)
            <input
              type="number"
              min={0}
              step={1}
              value={logRetentionDays}
              onChange={(e) => setLogRetentionDays(e.target.value)}
              disabled={logRetentionLoading || logRetentionSaving}
              className="w-40 px-2 py-1.5 bg-surface-sunken border border-border rounded-lg text-fg disabled:opacity-50"
            />
            <span className="text-xs text-fg-subtle max-w-xs">
              {logArchiveEnabled
                ? 'After this, logs are moved to an archive file. 0 keeps them in the database forever.'
                : 'After this, logs are deleted. 0 keeps them forever.'}
            </span>
          </label>

          <div className="flex flex-col gap-1 max-w-sm">
            <label className="flex items-center gap-2 text-sm text-fg-muted">
              <input
                type="checkbox"
                checked={logArchiveEnabled}
                onChange={(e) => setLogArchiveEnabled(e.target.checked)}
                disabled={logRetentionLoading || logRetentionSaving}
              />
              Archive logs instead of deleting them
            </label>
            <span className="text-xs text-fg-subtle">
              Each run's logs are saved as a .jsonl.gz file in the archive folder (LOG_ARCHIVE_DIR, default /data/log-archive) before being removed from the database.
            </span>
          </div>

          {logArchiveEnabled && (
            <label className="flex flex-col gap-1 text-sm text-fg-muted">
              Keep archive files for (days)
              <input
              type="number"
              min={0}
              step={1}
              value={logArchiveRetentionDays}
              onChange={(e) => setLogArchiveRetentionDays(e.target.value)}
              disabled={logRetentionLoading || logRetentionSaving}
              className="w-40 px-2 py-1.5 bg-surface-sunken border border-border rounded-lg text-fg disabled:opacity-50"
            />
              <span className="text-xs text-fg-subtle max-w-xs">Counted from the day a log is archived. 0 keeps archive files forever.</span>
            </label>
          )}


          <label className="flex flex-col gap-1 text-sm text-fg-muted">
            Keep design revisions in full (count)
            <input
              type="number"
              min={0}
              step={1}
              value={logDesignRevisionsKeep}
              onChange={(e) => setLogDesignRevisionsKeep(e.target.value)}
              disabled={logRetentionLoading || logRetentionSaving}
              className="w-40 px-2 py-1.5 bg-surface-sunken border border-border rounded-lg text-fg disabled:opacity-50"
            />
            <span className="text-xs text-fg-subtle max-w-xs">Older revisions of a design task keep only their markdown files. Approved or referenced revisions are never trimmed. 0 keeps all revisions in full.</span>
          </label>
          <label className="flex flex-col gap-1 text-sm text-fg-muted">
            Check for old logs every (minutes)
            <input
              type="number"
              min={1}
              step={1}
              value={logRetentionIntervalMinutes}
              onChange={(e) => setLogRetentionIntervalMinutes(e.target.value)}
              disabled={logRetentionLoading || logRetentionSaving}
              className="w-40 px-2 py-1.5 bg-surface-sunken border border-border rounded-lg text-fg disabled:opacity-50"
            />
            <span className="text-xs text-fg-subtle">Minimum 1.</span>
          </label>

          <button
            onClick={saveLogRetentionSettings}
            disabled={logRetentionLoading || logRetentionSaving}
            className="px-3 py-1.5 text-sm bg-surface-sunken hover:bg-border disabled:opacity-50 text-fg rounded-lg transition-colors"
          >
            {logRetentionSaving ? 'Saving…' : 'Save log retention settings'}
          </button>
        </div>
      </div>
    </PageFrame>
  )
}
