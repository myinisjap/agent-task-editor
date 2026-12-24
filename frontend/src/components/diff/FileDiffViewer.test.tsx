import { describe, it, expect } from 'vitest'
import { render, screen, fireEvent } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import FileDiffViewer from './FileDiffViewer'
import type { FileDiff } from '../../lib/parseDiff'

const file: FileDiff = {
  oldPath: 'a.ts',
  newPath: 'a.ts',
  isNew: false,
  isDeleted: false,
  hunks: [
    {
      header: '@@ -1,5 +1,5 @@',
      lines: [1, 2, 3, 4, 5].map((n) => ({ type: 'context' as const, content: `line ${n}`, oldNo: n, newNo: n })),
    },
  ],
}

// The "+" gutter button opens the editor for that line.
const openLine = (n: number) => fireEvent.click(screen.getAllByTitle('Add comment')[n - 1])
const box = () => screen.getByPlaceholderText('Leave feedback on this selection…') as HTMLTextAreaElement
const ui = (scope?: string) => <FileDiffViewer files={[file]} draftScope={scope} onAddComment={() => {}} />

describe('FileDiffViewer comment drafts', () => {
  it('keeps the draft when Escape closes the editor, and restores it on reopen', async () => {
    render(ui('t1'))
    openLine(1)
    await userEvent.type(box(), 'half a thought')
    await userEvent.keyboard('{Escape}')
    expect(screen.queryByPlaceholderText('Leave feedback on this selection…')).not.toBeInTheDocument()
    expect(screen.getByTitle(/Unsaved comment draft/)).toBeInTheDocument()
    openLine(1)
    expect(box().value).toBe('half a thought')
  })

  it('keeps the draft on another line when a different line is opened', async () => {
    render(ui('t1'))
    openLine(1)
    await userEvent.type(box(), 'for line one')
    openLine(5)
    expect(box().value).toBe('')
    await userEvent.type(box(), 'for line five')
    openLine(1)
    expect(box().value).toBe('for line one')
  })

  it('keeps the draft across unmount and remount (tab switch)', async () => {
    const first = render(ui('t1'))
    openLine(2)
    await userEvent.type(box(), 'kept')
    first.unmount()
    render(ui('t1'))
    fireEvent.click(screen.getByTitle(/Unsaved comment draft/))
    expect(box().value).toBe('kept')
  })

  it('clears the draft on Cancel and on Save', async () => {
    const saved: string[] = []
    render(<FileDiffViewer files={[file]} draftScope="t1" onAddComment={(c) => saved.push(c.comment)} />)
    openLine(1)
    await userEvent.type(box(), 'discard me')
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    openLine(1)
    expect(box().value).toBe('')
    await userEvent.type(box(), 'ship me')
    await userEvent.click(screen.getByRole('button', { name: 'Save comment' }))
    expect(saved).toEqual(['ship me'])
    expect(screen.queryByTitle(/Unsaved comment draft/)).not.toBeInTheDocument()
    openLine(1)
    expect(box().value).toBe('')
  })

  it('never shows a draft from another scope, and keeps none without a scope', async () => {
    const first = render(ui('t1'))
    openLine(1)
    await userEvent.type(box(), 'task one only')
    first.unmount()
    const other = render(ui('t2'))
    expect(screen.queryByTitle(/Unsaved comment draft/)).not.toBeInTheDocument()
    openLine(1)
    expect(box().value).toBe('')
    other.unmount()
    const none = render(ui())
    openLine(1)
    await userEvent.type(box(), 'transient')
    none.unmount()
    render(ui())
    openLine(1)
    expect(box().value).toBe('')
  })
})
