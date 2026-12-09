import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import HtmlMockupViewer from './HtmlMockupViewer'
import { api } from '../../api/client'

vi.mock('../../api/client', async (orig) => {
  const mod = await orig<typeof import('../../api/client')>()
  return { ...mod, api: { ...mod.api, design: { fetchFileText: vi.fn() } } }
})

const HTML = '<!doctype html><html><body><script>1</script>hi</body></html>'

describe('HtmlMockupViewer', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(api.design.fetchFileText).mockResolvedValue(HTML)
  })

  it('sandboxes and injects CSP', async () => {
    render(<HtmlMockupViewer taskId="t" revNumber={1} path="m.html" />)
    const f = await screen.findByTitle('m.html')
    expect(f.tagName).toBe('IFRAME')
    expect(f.getAttribute('sandbox')).toBe('allow-scripts')
    expect(f.hasAttribute('src')).toBe(false)
    const doc = f.getAttribute('srcdoc')!
    const meta = doc.indexOf('http-equiv="Content-Security-Policy"')
    expect(meta).toBeGreaterThan(-1)
    expect(meta).toBeLessThan(doc.indexOf('<html'))
    expect(meta).toBeLessThan(doc.indexOf('<script'))
  })

  it('viewport toggle changes width', async () => {
    const user = userEvent.setup()
    render(<HtmlMockupViewer taskId="t" revNumber={1} path="m.html" />)
    const f = await screen.findByTitle('m.html')
    expect(f.style.width).toBe('1280px')
    await user.click(screen.getByRole('button', { name: /Tablet/ }))
    expect(f.style.width).toBe('820px')
    expect(screen.getByRole('button', { name: /Tablet/ })).toHaveAttribute('aria-pressed', 'true')
    await user.click(screen.getByRole('button', { name: /Phone/ }))
    expect(f.style.width).toBe('390px')
  })

  it('opens a sandboxed wrapper in a new tab', async () => {
    const user = userEvent.setup()
    let blob: Blob | undefined
    URL.createObjectURL = vi.fn((b: Blob | MediaSource) => {
      blob = b as Blob
      return 'blob:x'
    })
    URL.revokeObjectURL = vi.fn()
    const open = vi.spyOn(window, 'open').mockReturnValue(null)
    render(<HtmlMockupViewer taskId="t" revNumber={1} path="m.html" />)
    await screen.findByTitle('m.html')
    await user.click(screen.getByRole('button', { name: 'Open in new tab' }))
    expect(open).toHaveBeenCalledWith('blob:x', '_blank', expect.stringContaining('noopener'))
    const text = await new Promise<string>((res) => {
      const r = new FileReader()
      r.onload = () => res(String(r.result))
      r.readAsText(blob!)
    })
    expect(text).toContain('sandbox="allow-scripts"')
    expect(text).not.toContain('allow-same-origin')
  })

  it('shows fetch errors', async () => {
    vi.mocked(api.design.fetchFileText).mockRejectedValue(new Error('boom'))
    render(<HtmlMockupViewer taskId="t" revNumber={1} path="m.html" />)
    expect(await screen.findByText('boom')).toBeInTheDocument()
  })
})
