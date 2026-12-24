// Runs the real App (the real data router) with a guarded page: useBlocker
// throws outside a data router, so this catches a router regression that the
// createMemoryRouter-based page tests cannot.
import { describe, it, expect, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'

const YAML = 'name: W\nlabels:\n  - name: a\n    sort_order: 0\n  - name: b\n    sort_order: 1\n    is_terminal: true\ntransitions:\n  - from: a\n    to: b\n'
const wf = { id: 'w1', name: 'W', description: '', labels: [], transitions: [], created_at: '', updated_at: '' }

vi.mock('./api/client', async () => {
  const actual = await vi.importActual<typeof import('./api/client')>('./api/client')
  return {
    ...actual,
    authedRawFetch: () => Promise.resolve({ ok: true, text: () => Promise.resolve(YAML) }),
    api: {
      ...actual.api,
      workflows: { ...actual.api.workflows, list: () => Promise.resolve([wf]), get: () => Promise.resolve(wf) },
    },
  }
})
vi.mock('./components/shared/ApiTokenGate', () => ({ default: ({ children }: { children: React.ReactNode }) => <>{children}</> }))
vi.mock('./stores/health', async () => {
  const actual = await vi.importActual<typeof import('./stores/health')>('./stores/health')
  return { ...actual, useHealthPolling: () => {} }
})
vi.mock('./lib/useHumanNeededNotifications', () => ({ useHumanNeededNotifications: () => {} }))

import App from './App'

describe('App router', () => {
  it('renders a guarded page and asks before a nav link drops an edit', async () => {
    window.history.pushState({}, '', '/pipeline/workflow')
    render(<App />)
    const yaml = (await screen.findByPlaceholderText('Enter YAML…')) as HTMLTextAreaElement
    await waitFor(() => expect(yaml.value).toBe(YAML))
    await userEvent.type(yaml, '# x')
    expect(screen.getByTestId('dirty-indicator')).toBeInTheDocument()
    await userEvent.click(screen.getAllByRole('link', { name: /Board/ })[0])
    expect(await screen.findByRole('dialog', { name: 'Discard unsaved changes?' })).toBeInTheDocument()
    expect(window.location.pathname).toBe('/pipeline/workflow')
    await userEvent.click(screen.getByRole('button', { name: 'Discard changes' }))
    await waitFor(() => expect(window.location.pathname).toBe('/board'))
  })
})
