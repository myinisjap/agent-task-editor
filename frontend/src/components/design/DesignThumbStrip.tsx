import { latestThumbRevision, thumbsForRevision } from './designThumbs'
import { useLatestCapture } from './useDesignThumbs'
import DesignThumb from './DesignThumb'

/** Row of the latest design revision's mockup thumbnails (review popup). */
export default function DesignThumbStrip({ taskId }: { taskId: string }) {
  const capture = useLatestCapture(taskId)
  const rev = latestThumbRevision(capture)
  if (rev === null) return null
  const thumbs = thumbsForRevision(capture, rev)
  if (thumbs.size === 0) return null
  return (
    <div data-testid="design-thumb-strip" className="mb-3">
      <h3 className="text-[10px] uppercase tracking-wide text-fg-muted mb-1">Mockups (revision {rev})</h3>
      <ul className="flex gap-3 overflow-x-auto pb-1">
        {[...thumbs.entries()].map(([path, t]) => (
          <li key={path} className="shrink-0">
            <div className="flex items-end gap-1">
              {t.desktop && <DesignThumb img={t.desktop} path={path} size="md" />}
              {t.phone && <DesignThumb img={t.phone} path={path} size="md" />}
            </div>
            <div className="mt-1 text-[10px] text-fg-muted font-mono truncate max-w-[10rem]">{path}</div>
          </li>
        ))}
      </ul>
    </div>
  )
}
