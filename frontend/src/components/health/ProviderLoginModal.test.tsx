import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, act } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import ProviderLoginModal from './ProviderLoginModal'

vi.mock('@xterm/xterm', async () => (await import('../../test/xtermMock')).xtermModule)
vi.mock('@xterm/addon-fit', async () => (await import('../../test/xtermMock')).fitModule)
vi.mock('@xterm/addon-web-links', async () => (await import('../../test/xtermMock')).linksModule)
vi.mock('@xterm/xterm/css/xterm.css', () => ({}))
vi.mock('../../api/ws', () => ({ wsTicketParam: vi.fn().mockResolvedValue('?ticket=t') }))
vi.mock('../../api/client', () => ({
  api: { providerLogin: { stop: vi.fn().mockResolvedValue(undefined) } },
}))

import { api } from '../../api/client'

class FakeWS {
  static instances: FakeWS[] = []
  static OPEN = 1
  readyState = 1
  binaryType = ''
  url: string
  onopen: (() => void) | null = null
  onmessage: ((e: { data: unknown }) => void) | null = null
  onclose: ((e: { reason: string }) => void) | null = null
  sent: unknown[] = []
  constructor(url: string) { this.url = url; FakeWS.instances.push(this) }
  send(d: unknown) { this.sent.push(d) }
  close() {}
}

const origWS = globalThis.WebSocket
beforeEach(() => {
  FakeWS.instances = []
  vi.clearAllMocks()
  globalThis.WebSocket = FakeWS as never
})
afterEach(() => { globalThis.WebSocket = origWS })

async function setup() {
  const onClose = vi.fn()
  const onFinished = vi.fn()
  render(<ProviderLoginModal provider="claude" onClose={onClose} onFinished={onFinished} />)
  await vi.waitFor(() => expect(FakeWS.instances.length).toBe(1))
  return { ws: FakeWS.instances[0], onClose, onFinished }
}

describe('ProviderLoginModal', () => {
  it('connects to the login endpoint with the ticket', async () => {
    const { ws } = await setup()
    expect(ws.url).toContain('/api/v1/providers/claude/login?ticket=t')
  })

  it('shows success and refreshes health on exit code 0, without DELETE on close', async () => {
    const user = userEvent.setup()
    const { ws, onFinished, onClose } = await setup()
    act(() => ws.onopen?.())
    act(() => ws.onmessage?.({ data: '{"type":"exit","exit_code":0}' }))
    expect(await screen.findByText('Signed in')).toBeInTheDocument()
    expect(onFinished).toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Close' }))
    expect(api.providerLogin.stop).not.toHaveBeenCalled()
    expect(onClose).toHaveBeenCalled()
  })

  it('adds reauth=1 to the URL when requested', async () => {
    render(<ProviderLoginModal provider="antigravity" reauth onClose={vi.fn()} onFinished={vi.fn()} />)
    await vi.waitFor(() => expect(FakeWS.instances.length).toBe(1))
    expect(FakeWS.instances[0].url).toContain('/login?ticket=t&reauth=1')
  })

  it('says Already signed in for the short-circuit exit frame', async () => {
    const { ws } = await setup()
    act(() => ws.onopen?.())
    act(() => ws.onmessage?.({ data: '{"type":"exit","exit_code":0,"already_signed_in":true}' }))
    expect(await screen.findByText('Already signed in')).toBeInTheDocument()
  })

  it('shows the exit code on failure', async () => {
    const { ws } = await setup()
    act(() => ws.onopen?.())
    act(() => ws.onmessage?.({ data: '{"type":"exit","exit_code":1}' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('exit code 1')
  })

  it('kills the login when closed while running', async () => {
    const user = userEvent.setup()
    const { ws, onClose } = await setup()
    act(() => ws.onopen?.())
    await user.click(screen.getByRole('button', { name: 'Close' }))
    expect(api.providerLogin.stop).toHaveBeenCalledWith('claude')
    expect(onClose).toHaveBeenCalled()
  })

  it('explains the admin-token requirement when the socket closes before opening', async () => {
    const { ws } = await setup()
    act(() => ws.onclose?.({ reason: '' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('admin API token')
  })

  it('offers a link button when the output contains a URL', async () => {
    const { ws } = await setup()
    act(() => ws.onopen?.())
    act(() => ws.onmessage?.({ data: new TextEncoder().encode('visit https://x.test/auth now').buffer }))
    expect(await screen.findByRole('link', { name: 'Open sign-in link' })).toHaveAttribute('href', 'https://x.test/auth')
  })
})
