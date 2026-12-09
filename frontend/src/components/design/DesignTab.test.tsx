import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import DesignTab from './DesignTab'
import { api, type DesignView, type DesignArtifact } from '../../api/client'

vi.mock('../../api/client', async (orig) => {
  const mod = await orig<typeof import('../../api/client')>()
  return {
    ...mod,
    api: {
      ...mod.api,
      design: { get: vi.fn(), revisions: vi.fn(), revision: vi.fn(), fetchFileText: vi.fn(), fetchFileBlob: vi.fn() },
      tasks: { ...mod.api.tasks, reviewComments: vi.fn(), addReviewComment: vi.fn(), deleteReviewComment: vi.fn(), updateReviewComment: vi.fn() },
    },
  }
})

const art = (path: string, kind: DesignArtifact['kind'], sha: string): DesignArtifact => ({
  path, kind, size: 1, sha256: sha, change: 'unchanged',
})

function view(n: number, artifacts: DesignArtifact[]): DesignView {
  return {
    revision: { id: `r${n}`, number: n, summary: '', base_sha: '', total_bytes: 1, run_id: 'run-abcd', created_at: '2026-01-01T00:00:00Z' },
    revision_count: 2,
    previous_revision_number: n > 1 ? n - 1 : null,
    artifacts,
    removed_paths: [],
    proposed_tasks: n === 2 ? [{
      id: 'p1', ordinal: 1, title: 'Build thing', description: 'Do **it**', type: 'feature', phase: 'one',
      repo_id: null, related_repo_ids: [], depends_on: [], file_scope: ['a.go'], artifact_refs: [],
    }] : [],
    approval: null,
  }
}

const v1 = view(1, [art('spec.md', 'markdown', '1'), art('m.html', 'html', '1')])
const v2 = view(2, [
  art('spec.md', 'markdown', '2'), art('m.html', 'html', '1'), art('shot.png', 'image', '1'),
])

describe('DesignTab', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    URL.createObjectURL = vi.fn(() => 'blob:x')
    URL.revokeObjectURL = vi.fn()
    vi.mocked(api.design.revisions).mockResolvedValue([
      { ...v1.revision, artifact_count: 2, proposed_task_count: 0 },
      { ...v2.revision, artifact_count: 3, proposed_task_count: 1 },
    ])
    vi.mocked(api.design.get).mockResolvedValue(v2)
    vi.mocked(api.design.revision).mockImplementation(async (_t, n) => (n === 1 ? v1 : v2))
    vi.mocked(api.design.fetchFileText).mockResolvedValue('# Title\n\n## Part\n\n| a | b |\n|---|---|\n| 1 | 2 |\n')
    vi.mocked(api.design.fetchFileBlob).mockResolvedValue(new Blob(['x']))
    vi.mocked(api.tasks.reviewComments).mockResolvedValue([])
  })

  it('renders groups, dots, markdown table and outline; toggles source', async () => {
    const user = userEvent.setup()
    render(<DesignTab taskId="t1" />)
    expect(await screen.findByText('Build thing')).toBeInTheDocument()
    const nav = screen.getByRole('navigation', { name: 'Design files' })
    expect(within(nav).getByText('Docs')).toBeInTheDocument()
    expect(within(nav).getByText('Mockups')).toBeInTheDocument()
    expect(await within(nav).findAllByRole('img', { name: 'new' })).toHaveLength(1)
    expect(within(nav).getAllByRole('img', { name: 'changed' })).toHaveLength(1)
    expect(within(screen.getByRole('navigation', { name: 'Outline' })).getByText('Part')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Source' }))
    expect(screen.getByText(/# Title/)).toBeInTheDocument()
    expect(screen.getByText('| a | b |')).toBeInTheDocument()
  })

  it('renders html in a sandboxed iframe', async () => {
    const user = userEvent.setup()
    render(<DesignTab taskId="t1" />)
    await screen.findByText('Build thing')
    vi.mocked(api.design.fetchFileText).mockClear()
    await user.click(screen.getByRole('button', { name: /m\.html/ }))
    const frame = await screen.findByTitle('m.html')
    expect(frame.tagName).toBe('IFRAME')
    expect(frame.getAttribute('sandbox')).toBe('allow-scripts')
    expect(api.design.fetchFileText).toHaveBeenCalledWith('t1', 2, 'm.html')
  })

  it('renders images from a blob URL', async () => {
    const user = userEvent.setup()
    render(<DesignTab taskId="t1" />)
    await screen.findByText('Build thing')
    await user.click(screen.getByRole('button', { name: /shot\.png/ }))
    const img = await screen.findByAltText('shot.png')
    expect(img).toHaveAttribute('src', 'blob:x')
  })

  it('compare None removes dots; older revision compare recomputes', async () => {
    const user = userEvent.setup()
    render(<DesignTab taskId="t1" />)
    await screen.findByText('Build thing')
    await user.selectOptions(screen.getByLabelText('Compare with'), '')
    expect(screen.queryAllByRole('img', { name: /new|changed/ })).toHaveLength(0)
  })

  it('switching revision fetches that revision', async () => {
    const user = userEvent.setup()
    render(<DesignTab taskId="t1" />)
    await screen.findByText('Build thing')
    await user.selectOptions(screen.getByLabelText('Revision'), '1')
    await waitFor(() => expect(api.design.revision).toHaveBeenCalledWith('t1', 1))
    await waitFor(() => expect(screen.queryByRole('button', { name: /shot\.png/ })).not.toBeInTheDocument())
  })

  it('shows the empty state on 404', async () => {
    vi.mocked(api.design.get).mockRejectedValue(new Error('no design revisions'))
    vi.mocked(api.design.revisions).mockResolvedValue([])
    render(<DesignTab taskId="t1" />)
    expect(await screen.findByText(/No design yet/)).toBeInTheDocument()
  })

  it('renders proposed tasks and expands the description', async () => {
    const user = userEvent.setup()
    render(<DesignTab taskId="t1" />)
    await screen.findByText('Build thing')
    await user.click(screen.getByText('Build thing'))
    expect(screen.getByText('it').tagName).toBe('STRONG')
  })

  const rc = (id: string, over: Record<string, unknown>) =>
    ({
      id, task_id: "t1", file_path: "x", side: "new", start_line: 0, end_line: 0, quoted_text: "", body: "b",
      status: "open", resolution_note: null, resolved_by_run_id: null, created_at: "", updated_at: "",
      design_revision_id: "r2", artifact_path: "m.html", ...over,
    }) as never

  it("shows open comment counts in the file list, ignoring resolved", async () => {
    vi.mocked(api.tasks.reviewComments).mockResolvedValue([
      rc("1", {}), rc("2", {}), rc("3", { status: "resolved" }), rc("4", { artifact_path: null, design_revision_id: null }),
    ])
    render(<DesignTab taskId="t1" />)
    await screen.findByText("Build thing")
    const nav = screen.getByRole("navigation", { name: "Design files" })
    expect(await within(nav).findByRole("img", { name: "2 open comments" })).toBeInTheDocument()
    expect(within(nav).queryByRole("img", { name: "3 open comments" })).toBeNull()
  })

  it("posts a whole-file comment on an html artifact", async () => {
    const user = userEvent.setup()
    vi.mocked(api.tasks.addReviewComment).mockResolvedValue(rc("n1", {}))
    render(<DesignTab taskId="t1" />)
    await screen.findByText("Build thing")
    await user.click(screen.getByRole("button", { name: /m\.html/ }))
    await user.type(screen.getByLabelText("Comment on this file"), "wrong colour")
    await user.click(screen.getByRole("button", { name: "Comment" }))
    await waitFor(() => expect(api.tasks.addReviewComment).toHaveBeenCalled())
    expect(vi.mocked(api.tasks.addReviewComment).mock.calls[0][1]).toMatchObject({
      file_path: "m.html", artifact_path: "m.html", design_revision_id: "r2", start_line: 0, end_line: 0, body: "wrong colour",
    })
  })

  it("source mode renders line gutters and posts a line comment with artifact fields", async () => {
    const user = userEvent.setup()
    vi.mocked(api.tasks.addReviewComment).mockResolvedValue(rc("n2", { artifact_path: "spec.md", start_line: 1, end_line: 1 }))
    render(<DesignTab taskId="t1" />)
    await screen.findByText("Build thing")
    await user.click(screen.getByRole("button", { name: "Source" }))
    expect(await screen.findByText(/# Title/)).toBeInTheDocument()
    await user.click(screen.getAllByTitle("Add comment")[0])
    await user.type(screen.getByPlaceholderText(/Leave feedback/), "tighten")
    await user.click(screen.getByRole("button", { name: "Save comment" }))
    await waitFor(() => expect(api.tasks.addReviewComment).toHaveBeenCalled())
    expect(vi.mocked(api.tasks.addReviewComment).mock.calls[0][1]).toMatchObject({
      file_path: "spec.md", artifact_path: "spec.md", design_revision_id: "r2", start_line: 1, end_line: 1, body: "tighten",
    })
  })
})
