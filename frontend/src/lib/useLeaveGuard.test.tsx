import { describe, it, expect, vi } from 'vitest'
import { screen, act } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Link } from 'react-router-dom'
import { renderWithDataRouter } from '../test/renderWithDataRouter'
import { useLeaveGuard } from './useLeaveGuard'

let selectCalls = 0
function Page({ dirty }: { dirty: boolean }) {
  const guard = useLeaveGuard(dirty)
  return (
    <div>
      <Link to="/other">other</Link>
      <Link to="/?q=1">same page</Link>
      <button onClick={() => guard.confirm(() => { selectCalls++ })}>select</button>
      {guard.dialog}
    </div>
  )
}

const routes = (dirty: boolean) => [
  { path: '/', element: <Page dirty={dirty} /> },
  { path: '/other', element: <p>other page</p> },
]

describe('useLeaveGuard', () => {
  it('lets a clean page navigate without asking', async () => {
    const { router } = renderWithDataRouter(routes(false))
    await userEvent.click(screen.getByText('other'))
    expect(router.state.location.pathname).toBe('/other')
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('asks when dirty; Stay keeps the location, Discard leaves', async () => {
    const { router } = renderWithDataRouter(routes(true))
    await userEvent.click(screen.getByText('other'))
    expect(screen.getByRole('dialog', { name: 'Discard unsaved changes?' })).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Stay' }))
    expect(router.state.location.pathname).toBe('/')
    expect(screen.queryByRole('dialog')).toBeNull()
    await userEvent.click(screen.getByText('other'))
    await userEvent.click(screen.getByRole('button', { name: 'Discard changes' }))
    expect(router.state.location.pathname).toBe('/other')
  })

  it('does not block a search-param-only change', async () => {
    const { router } = renderWithDataRouter(routes(true))
    await userEvent.click(screen.getByText('same page'))
    expect(router.state.location.search).toBe('?q=1')
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('confirm() runs at once when clean and asks first when dirty', async () => {
    selectCalls = 0
    const { unmount } = renderWithDataRouter(routes(false))
    await userEvent.click(screen.getByText('select'))
    expect(selectCalls).toBe(1)
    unmount()
    renderWithDataRouter(routes(true))
    await userEvent.click(screen.getByText('select'))
    expect(selectCalls).toBe(1)
    await userEvent.click(screen.getByRole('button', { name: 'Stay' }))
    expect(selectCalls).toBe(1)
    await userEvent.click(screen.getByText('select'))
    await userEvent.click(screen.getByRole('button', { name: 'Discard changes' }))
    expect(selectCalls).toBe(2)
  })

  it('registers beforeunload only while dirty', () => {
    const add = vi.spyOn(window, 'addEventListener')
    const { unmount } = renderWithDataRouter(routes(false))
    expect(add.mock.calls.some((c) => c[0] === 'beforeunload')).toBe(false)
    unmount()
    renderWithDataRouter(routes(true))
    const call = add.mock.calls.find((c) => c[0] === 'beforeunload')
    expect(call).toBeTruthy()
    const ev = new Event('beforeunload', { cancelable: true })
    act(() => { window.dispatchEvent(ev) })
    expect(ev.defaultPrevented).toBe(true)
    add.mockRestore()
  })
})
