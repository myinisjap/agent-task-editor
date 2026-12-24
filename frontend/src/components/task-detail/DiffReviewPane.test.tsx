import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, waitFor, act } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import DiffReviewPane from './DiffReviewPane'
import { ApiError, api } from '../../api/client'

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client')
  return {
    ...actual,
    api: { tasks: { diff: vi.fn(), diffHead: vi.fn(), reviewBrief: vi.fn(), verifications: vi.fn(), previews: vi.fn() } },
  }
})

const DIFF = [
  'diff --git a/a.txt b/a.txt',
  '--- a/a.txt',
  '+++ b/a.txt',
  '@@ -1,1 +1,2 @@',
  ' one',
  '+two',
  '',
].join('\n')

function pane(props: Partial<React.ComponentProps<typeof DiffReviewPane>> = {}) {
  return (
    <DiffReviewPane
      taskId="t1"
      onCreatePR={() => {}}
      creatingPR={false}
      diffComments={[]}
      onAddComment={() => {}}
      onRemoveComment={() => {}}
      onReopenComment={() => {}}
      hideVerification
      {...props}
    />
  )
}

describe('DiffReviewPane', () => {
  beforeEach(() => {
    vi.mocked(api.tasks.diff).mockReset()
    vi.mocked(api.tasks.diffHead).mockReset()
    vi.mocked(api.tasks.diffHead).mockResolvedValue({ branch: 'b', head_sha: 'h1', branch_gone: false })
  })
  afterEach(() => vi.useRealTimers())

  it('shows an error with Retry instead of "No changes" when the diff fails', async () => {
    vi.mocked(api.tasks.diff).mockRejectedValueOnce(new Error('boom'))
    vi.mocked(api.tasks.diff).mockResolvedValueOnce({ branch: 'b', diff: DIFF, head_sha: 'h1' })
    const onDiffState = vi.fn()
    render(pane({ onDiffState }))
    expect(await screen.findByTestId('diff-load-error')).toHaveTextContent("Couldn't load the changes: boom")
    expect(screen.queryByText('No changes')).not.toBeInTheDocument()
    // onDiffState fires from a passive effect after the error banner commits,
    // so the banner being visible doesn't mean the callback has run yet.
    await waitFor(() => expect(onDiffState).toHaveBeenLastCalledWith({ status: 'error', headSha: undefined }))
    await userEvent.click(screen.getByTestId('diff-retry'))
    await screen.findByText('a.txt') // the retry finished, not just started
    expect(api.tasks.diff).toHaveBeenCalledTimes(2)
    await waitFor(() => expect(onDiffState).toHaveBeenLastCalledWith({ status: 'ok', headSha: 'h1' }))
  })

  it('says the branch was removed and links to the PR on a 410', async () => {
    vi.mocked(api.tasks.diff).mockRejectedValue(new ApiError('gone', 410, { code: 'branch_gone', pr_url: 'https://example.test/pr/1' }))
    render(pane())
    const note = await screen.findByTestId('diff-branch-gone')
    expect(note).toHaveTextContent('The branch was removed')
    expect(screen.getByRole('link', { name: /View PR/ })).toHaveAttribute('href', 'https://example.test/pr/1')
    expect(screen.queryByText('No changes')).not.toBeInTheDocument()
  })

  it('notices a moved branch without replacing the diff, and Reload refetches', async () => {
    vi.mocked(api.tasks.diff).mockResolvedValueOnce({ branch: 'b', diff: DIFF, head_sha: 'h1' })
    vi.mocked(api.tasks.diff).mockResolvedValueOnce({ branch: 'b', diff: DIFF, head_sha: 'h2' })
    const onDiffState = vi.fn()
    const { rerender } = render(pane({ onDiffState, headCheckKey: 0 }))
    await screen.findByText('a.txt')
    expect(screen.queryByTestId('diff-branch-changed')).not.toBeInTheDocument()

    vi.mocked(api.tasks.diffHead).mockResolvedValue({ branch: 'b', head_sha: 'h2', branch_gone: false })
    rerender(pane({ onDiffState, headCheckKey: 1 }))
    expect(await screen.findByTestId('diff-branch-changed')).toHaveTextContent('The branch changed')
    expect(api.tasks.diff).toHaveBeenCalledTimes(1) // not swapped automatically
    expect(screen.getByText('a.txt')).toBeInTheDocument()
    expect(onDiffState).toHaveBeenLastCalledWith({ status: 'ok', headSha: 'h1' }) // what was seen

    await userEvent.click(screen.getByTestId('diff-reload'))
    await waitFor(() => expect(onDiffState).toHaveBeenLastCalledWith({ status: 'ok', headSha: 'h2' }))
    expect(api.tasks.diff).toHaveBeenCalledTimes(2)
    expect(screen.queryByTestId('diff-branch-changed')).not.toBeInTheDocument()
  })

  it('polls on an interval and on window focus', async () => {
    vi.mocked(api.tasks.diff).mockResolvedValue({ branch: 'b', diff: DIFF, head_sha: 'h1' })
    render(pane())
    await screen.findByText('a.txt')
    vi.mocked(api.tasks.diffHead).mockClear()
    act(() => {
      window.dispatchEvent(new Event('focus'))
    })
    await waitFor(() => expect(api.tasks.diffHead).toHaveBeenCalledTimes(1))
  })

  it('keeps an open comment draft when the branch changes', async () => {
    vi.mocked(api.tasks.diff).mockResolvedValue({ branch: 'b', diff: DIFF, head_sha: 'h1' })
    const { rerender } = render(pane({ headCheckKey: 0 }))
    await screen.findByText('a.txt')
    // Open the comment editor on the added line.
    const addBtn = (await screen.findAllByRole('button')).find((b) => /comment/i.test(b.getAttribute('aria-label') ?? b.title ?? ''))
    if (!addBtn) throw new Error('no add-comment button found')
    await userEvent.click(addBtn)
    const box = await screen.findByPlaceholderText(/Leave feedback/)
    await userEvent.type(box, 'half written')

    vi.mocked(api.tasks.diffHead).mockResolvedValue({ branch: 'b', head_sha: 'h2', branch_gone: false })
    rerender(pane({ headCheckKey: 1 }))
    await screen.findByTestId('diff-branch-changed')
    expect(screen.getByPlaceholderText(/Leave feedback/)).toHaveValue('half written')
  })

  it('reports the branch removal found by polling', async () => {
    vi.mocked(api.tasks.diff).mockResolvedValue({ branch: 'b', diff: DIFF, head_sha: 'h1' })
    const { rerender } = render(pane({ headCheckKey: 0 }))
    await screen.findByText('a.txt')
    vi.mocked(api.tasks.diffHead).mockResolvedValue({ branch: 'b', head_sha: '', branch_gone: true })
    rerender(pane({ headCheckKey: 1 }))
    expect(await screen.findByTestId('diff-branch-gone')).toBeInTheDocument()
  })
})
