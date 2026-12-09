import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import DesignThumbStrip from './DesignThumbStrip'
import { api } from '../../api/client'

vi.mock('../../api/client', async (orig) => {
  const mod = await orig<typeof import('../../api/client')>()
  return {
    ...mod,
    authedRawFetch: vi.fn(async () => new Response(new Blob(['x']))),
    api: { ...mod.api, tasks: { ...mod.api.tasks, previews: vi.fn() } },
  }
})

const img = (route: string, width: number) => ({ id: route + width, route, variant: 'after' as const, width, height: 800, url: '/uploads/t1/p.png' })

describe('DesignThumbStrip', () => {
  beforeEach(() => {
    URL.createObjectURL = vi.fn(() => 'blob:x')
    URL.revokeObjectURL = vi.fn()
  })
  it('shows the latest revision thumbnails', async () => {
    vi.mocked(api.tasks.previews).mockResolvedValue({
      capture: { id: 'c', status: 'ok', error: '', created_at: '', finished_at: null, images: [img('design/r3/a.html', 1280), img('design/r3/a.html', 390)] },
    } as never)
    render(<DesignThumbStrip taskId="t1" />)
    expect(await screen.findByAltText('a.html at 1280px')).toBeInTheDocument()
    expect(screen.getByAltText('a.html at 390px')).toBeInTheDocument()
    expect(screen.getByText('a.html')).toBeInTheDocument()
  })
  it('renders nothing without thumbnails', async () => {
    vi.mocked(api.tasks.previews).mockResolvedValue({ capture: null })
    const { container } = render(<DesignThumbStrip taskId="t1" />)
    await waitFor(() => expect(api.tasks.previews).toHaveBeenCalled())
    expect(container).toBeEmptyDOMElement()
  })
})
