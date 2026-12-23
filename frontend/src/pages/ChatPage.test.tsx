import { render, waitFor, screen, fireEvent, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { test, expect, vi, beforeEach } from 'vitest'
import ChatPage from './ChatPage'

// The backend marshals an empty list as JSON null (Go nil slice), so
// api.chat.list()/api.repos.list() can resolve to null. ChatPage must coerce
// these to [] — otherwise .find()/.map() throw and blank the page. The first
// test pins that: it feeds null and asserts the page renders instead of crashing.
const h = vi.hoisted(() => {
  class ChatDeleteConflictError extends Error {
    work: unknown
    constructor(work: unknown) { super('conflict'); this.work = work }
  }
  return { ChatDeleteConflictError, del: vi.fn() }
})
let sessions: unknown = null
vi.mock('../api/client', () => ({
  ChatDeleteConflictError: h.ChatDeleteConflictError,
  api: {
    chat: { list: () => Promise.resolve(sessions), get: () => Promise.resolve({ session: null }), delete: h.del },
    repos: { list: () => Promise.resolve(null) },
    providerConfigs: { list: () => Promise.resolve(null) },
  },
}))
vi.mock('../api/ws', () => ({ wsTicketParam: () => Promise.resolve('') }))

beforeEach(() => { sessions = null; h.del.mockReset() })

test('renders without crashing when the API returns null lists', async () => {
  const { container } = render(<MemoryRouter><ChatPage /></MemoryRouter>)
  await waitFor(() => expect(container.textContent).toContain('New terminal'))
  // Empty-state copy proves it rendered past the .find()/.map() calls.
  expect(container.textContent).toContain('Select a terminal')
  // Mobile single-pane logic: with no chat open, the sidebar is shown (not
  // hidden) so the list gets the screen. (Class check, not computed layout —
  // jsdom doesn't evaluate media queries — but the element is located by a
  // stable testid rather than a Tailwind layout class.)
  const sidebar = screen.getByTestId('chat-sidebar')
  expect(sidebar.className).toContain('flex')
  expect(sidebar.className).not.toContain('hidden')
})

test('opening a session mounts the on-screen key bar with the terminal', async () => {
  // Phone keyboards have no Esc/Tab/arrows, so the bar ships with every
  // terminal — this pins that it is actually wired into TerminalView.
  sessions = [{ id: 's1', repo_id: 'r1', provider_config_id: 'p1', title: 'demo' }]
  render(<MemoryRouter><ChatPage /></MemoryRouter>)
  fireEvent.click(await screen.findByText('demo'))
  const bar = await screen.findByTestId('terminal-key-bar')
  expect(bar.className).toContain('md:hidden') // mobile only
  expect(screen.getByRole('button', { name: 'Shift+Tab' })).toBeInTheDocument()
})

// ---- delete confirmation ----
const demo = [{ id: 's1', repo_id: 'r1', provider_config_id: 'p1', title: 'demo' }]

test('X asks first; confirming deletes and removes the row', async () => {
  sessions = demo
  h.del.mockResolvedValue(undefined)
  render(<MemoryRouter><ChatPage /></MemoryRouter>)
  fireEvent.click(await screen.findByLabelText('Delete chat'))
  expect(h.del).not.toHaveBeenCalled()
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Delete chat' }))
  await waitFor(() => expect(h.del).toHaveBeenCalledWith('s1', undefined))
  await waitFor(() => expect(screen.queryByText('demo')).not.toBeInTheDocument())
})

test('409 shows what would be lost and force-confirms', async () => {
  sessions = demo
  h.del.mockRejectedValueOnce(new h.ChatDeleteConflictError({
    branch: 'ate-demo-1', modified_count: 2, untracked_count: 1, unpushed_commits: 3,
    files: ['src/a.ts'], commit_subjects: [],
  }))
  h.del.mockResolvedValue(undefined)
  render(<MemoryRouter><ChatPage /></MemoryRouter>)
  fireEvent.click(await screen.findByLabelText('Delete chat'))
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Delete chat' }))
  expect(await screen.findByText('src/a.ts')).toBeInTheDocument()
  expect(screen.getByText('ate-demo-1')).toBeInTheDocument()
  expect(screen.getByText(/3 commits not on any other branch/)).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Discard 3 changes and delete' }))
  await waitFor(() => expect(h.del).toHaveBeenLastCalledWith('s1', { force: true }))
  await waitFor(() => expect(screen.queryByText('demo')).not.toBeInTheDocument())
})

test('cancel keeps the chat and never deletes', async () => {
  sessions = demo
  render(<MemoryRouter><ChatPage /></MemoryRouter>)
  fireEvent.click(await screen.findByLabelText('Delete chat'))
  fireEvent.click(await screen.findByRole('button', { name: 'Cancel' }))
  expect(h.del).not.toHaveBeenCalled()
  expect(screen.getByText('demo')).toBeInTheDocument()
})

test('a delete error is shown and the chat stays', async () => {
  sessions = demo
  h.del.mockRejectedValue(new Error('boom failure'))
  render(<MemoryRouter><ChatPage /></MemoryRouter>)
  fireEvent.click(await screen.findByLabelText('Delete chat'))
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Delete chat' }))
  expect(await screen.findByText(/boom failure/)).toBeInTheDocument()
  expect(screen.getByText('demo')).toBeInTheDocument()
})

// ---- terminal start failure ----
function stubWebSocket() {
  const made: { onclose?: (ev: { code: number }) => void }[] = []
  class FakeWS {
    static OPEN = 1
    readyState = 0
    binaryType = ''
    onclose?: (ev: { code: number }) => void
    constructor() { made.push(this) }
    send() {}
    close() {}
  }
  vi.stubGlobal('WebSocket', FakeWS)
  return made
}

test('a 4001 close (chat could not start) does not auto-reconnect; other closes do', async () => {
  const made = stubWebSocket()
  sessions = demo
  render(<MemoryRouter><ChatPage /></MemoryRouter>)
  fireEvent.click(await screen.findByText('demo'))
  await waitFor(() => expect(made.length).toBe(1))
  const spy = vi.spyOn(globalThis, 'setTimeout')
  made[0].onclose?.({ code: 4001 })
  expect(spy.mock.calls.some((c) => c[1] === 2000)).toBe(false)
  made[0].onclose?.({ code: 1006 })
  expect(spy.mock.calls.some((c) => c[1] === 2000)).toBe(true)
  spy.mockRestore()
  vi.unstubAllGlobals()
})
