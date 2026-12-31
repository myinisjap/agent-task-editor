import { useCallback, useState, type ReactNode } from 'react'
import type { TaskRow } from '../../api/client'
import { api } from '../../api/client'
import { useTasksStore } from '../../stores/tasks'
import ConfirmDialog from '../shared/ConfirmDialog'

/**
 * Shared by the board columns: `requestDelete` (stable identity, safe to pass
 * to memo(TaskCard)) opens an in-page confirm; `dialog` must be rendered by the
 * column *outside* the card list so clicks inside it don't bubble into a card.
 */
export function useDeleteTaskConfirm(): { requestDelete: (task: TaskRow) => void; dialog: ReactNode } {
  const remove = useTasksStore((s) => s.remove)
  const [pending, setPending] = useState<TaskRow | null>(null)
  const requestDelete = useCallback((task: TaskRow) => setPending(task), [])

  const dialog = pending ? (
    <ConfirmDialog
      destructive
      title="Delete task?"
      confirmLabel="Delete task"
      onCancel={() => setPending(null)}
      onConfirm={async () => {
        await api.tasks.delete(pending.id)
        remove(pending.id)
        setPending(null)
      }}
    >
      <p>
        &quot;{pending.title}&quot; and its agent runs, logs and review comments will be permanently deleted. This can&apos;t
        be undone.
      </p>
    </ConfirmDialog>
  ) : null

  return { requestDelete, dialog }
}
