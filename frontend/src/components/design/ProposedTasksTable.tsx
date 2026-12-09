import { Fragment, useState } from 'react'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import type { DesignProposedTask } from '../../api/client'
import { useReposStore } from '../../stores/repos'

export default function ProposedTasksTable({ tasks }: { tasks: DesignProposedTask[] }) {
  const repos = useReposStore((s) => s.repos)
  const [open, setOpen] = useState<string | null>(null)
  const repoName = (id: string | null) => (id ? (repos.find((r) => r.id === id)?.name ?? id) : 'this repo')
  return (
    <section aria-label="Proposed tasks" className="mt-4">
      <h2 className="text-sm font-semibold text-fg mb-2">
        Proposed tasks{' '}
        <span className="ml-1 rounded bg-surface-raised px-1.5 py-0.5 text-xs text-fg-muted">{tasks.length}</span>
      </h2>
      {tasks.length === 0 ? (
        <p className="text-xs text-fg-muted">No proposed tasks in this revision.</p>
      ) : (
        <div className="overflow-x-auto border border-border rounded">
          <table className="w-full text-xs text-left">
            <thead className="bg-surface-raised text-fg-muted">
              <tr>
                <th className="px-2 py-1">#</th>
                <th className="px-2 py-1">Title</th>
                <th className="px-2 py-1">Phase</th>
                <th className="px-2 py-1">Repo</th>
                <th className="px-2 py-1">Depends on</th>
                <th className="px-2 py-1">File scope</th>
              </tr>
            </thead>
            <tbody>
              {tasks.map((t) => (
                <Fragment key={t.id}>
                  <tr
                    className="border-t border-border cursor-pointer hover:bg-surface-raised text-fg"
                    onClick={() => setOpen(open === t.id ? null : t.id)}
                    aria-expanded={open === t.id}
                  >
                    <td className="px-2 py-1">T{t.ordinal}</td>
                    <td className="px-2 py-1">{t.title}</td>
                    <td className="px-2 py-1">{t.phase}</td>
                    <td className="px-2 py-1">{repoName(t.repo_id)}</td>
                    <td className="px-2 py-1">
                      {t.depends_on.map((d) => (
                        <span key={d} className="mr-1 rounded bg-surface-raised px-1">T{d}</span>
                      ))}
                    </td>
                    <td className="px-2 py-1 font-mono">{t.file_scope.join(', ')}</td>
                  </tr>
                  {open === t.id && (
                    <tr key={`${t.id}-d`} className="border-t border-border bg-surface">
                      <td colSpan={6} className="px-3 py-2 text-fg text-xs">
                        <ReactMarkdown remarkPlugins={[remarkGfm]}>{t.description}</ReactMarkdown>
                      </td>
                    </tr>
                  )}
                </Fragment>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}
