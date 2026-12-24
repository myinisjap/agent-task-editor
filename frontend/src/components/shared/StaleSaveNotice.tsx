interface Props {
  /** What was being saved, e.g. "agent" or "workflow". */
  what: string
  /** A request is in flight; disables both buttons. */
  busy?: boolean
  onLoadNewer: () => void
  onSaveAnyway: () => void
}

/**
 * Shown when the server refused a save with 409 stale_revision: the record
 * changed somewhere else since it was loaded. The caller keeps the person's
 * edits; the two buttons are the only ways forward.
 */
export default function StaleSaveNotice({ what, busy = false, onLoadNewer, onSaveAnyway }: Props) {
  return (
    <div role="alert" className="rounded border border-amber-600 bg-amber-950/40 p-3 text-sm text-amber-100 flex flex-col gap-2">
      <p>This {what} was changed somewhere else since you opened it. Your edits are still here.</p>
      <div className="flex gap-2">
        <button type="button" disabled={busy} onClick={onLoadNewer} className="px-3 py-1 rounded bg-slate-700 hover:bg-slate-600 disabled:opacity-50">
          Load the newer version
        </button>
        <button type="button" disabled={busy} onClick={onSaveAnyway} className="px-3 py-1 rounded bg-amber-600 hover:bg-amber-500 text-white disabled:opacity-50">
          Save anyway
        </button>
      </div>
    </div>
  )
}
