import type { DesignArtifact } from '../../api/client'
import { groupArtifacts, type ChangeKind } from './designFiles'
import type { DesignThumb as Thumb } from './designThumbs'
import DesignThumb from './DesignThumb'

const dotClass: Record<ChangeKind, string> = {
  changed: 'bg-warning',
  new: 'bg-success',
  unchanged: 'bg-border',
}

interface Props {
  artifacts: DesignArtifact[]
  dots: Map<string, ChangeKind> | undefined
  thumbs?: Map<string, Thumb>
  selectedPath: string | null
  onSelect: (path: string) => void
  commentCounts?: Map<string, number>
}

export default function DesignFileList({ artifacts, dots, thumbs, selectedPath, onSelect, commentCounts }: Props) {
  const g = groupArtifacts(artifacts)
  const groups: [string, DesignArtifact[]][] = [
    ['Docs', g.docs],
    ['Mockups', g.mockups],
    ['Other', g.other],
  ]
  return (
    <nav aria-label="Design files" className="md:w-56 shrink-0 border border-border rounded bg-surface p-2 text-xs">
      {groups.map(([name, items]) =>
        items.length === 0 ? null : (
          <div key={name} className="mb-2">
            <h3 className="px-2 py-1 text-[10px] uppercase tracking-wide text-fg-muted">{name}</h3>
            {items.map((a) => {
              const kind = dots?.get(a.path)
              return (
                <button
                  key={a.path}
                  type="button"
                  onClick={() => onSelect(a.path)}
                  aria-current={a.path === selectedPath ? 'true' : undefined}
                  className={`w-full flex flex-wrap items-center gap-x-2 gap-y-1 px-2 py-1 rounded text-left ${
                    a.path === selectedPath ? 'bg-surface-raised text-fg' : 'text-fg-muted hover:text-fg'
                  }`}
                >
                  {kind && (
                    <span
                      role="img"
                      aria-label={kind}
                      title={kind}
                      className={`inline-block w-2 h-2 rounded-full shrink-0 ${dotClass[kind]}`}
                    />
                  )}
                  <span className="truncate flex-1">{a.path}</span>
                  {(commentCounts?.get(a.path) ?? 0) > 0 && (
                    <span
                      role="img"
                      aria-label={`${commentCounts!.get(a.path)} open comments`}
                      className="shrink-0 rounded-full bg-surface-raised px-1.5 text-[10px] text-fg"
                    >
                      💬 {commentCounts!.get(a.path)}
                    </span>
                  )}
                  {name === 'Mockups' && thumbs?.get(a.path) && (
                    <span className="basis-full flex items-end gap-1" data-testid="design-file-thumbs">
                      {thumbs.get(a.path)?.desktop && <DesignThumb img={thumbs.get(a.path)!.desktop!} path={a.path} />}
                      {thumbs.get(a.path)?.phone && <DesignThumb img={thumbs.get(a.path)!.phone!} path={a.path} />}
                    </span>
                  )}
                </button>
              )
            })}
          </div>
        ),
      )}
    </nav>
  )
}
