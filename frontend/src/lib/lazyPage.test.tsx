import { useLayoutEffect } from 'react'
import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, fireEvent, act } from '@testing-library/react'
import { lazyPage } from './lazyPage'
import ErrorBoundary from '../components/shared/ErrorBoundary'

const Page = () => <div>PAGE</div>

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((a, b) => { resolve = a; reject = b })
  return { promise, resolve, reject }
}

afterEach(() => vi.restoreAllMocks())

describe('lazyPage', () => {
  it('shows placeholder then page', async () => {
    const d = deferred<{ default: typeof Page }>()
    const load = vi.fn(() => d.promise)
    const X = lazyPage(load)
    render(<X />)
    expect(screen.getByText('Loading…')).toBeTruthy()
    await act(async () => { d.resolve({ default: Page }) })
    expect(await screen.findByText('PAGE')).toBeTruthy()
    expect(screen.queryByText('Loading…')).toBeNull()
    expect(load).toHaveBeenCalledTimes(1)
  })

  it('renders synchronously when already loaded', async () => {
    const X = lazyPage(() => Promise.resolve({ default: Page }))
    await X.preload()
    const { unmount } = render(<X />)
    expect(screen.getByText('PAGE')).toBeTruthy()
    expect(screen.queryByText('Loading…')).toBeNull()
    unmount()
    render(<X />)
    expect(screen.queryByText('Loading…')).toBeNull()
  })

  it('reaches the error boundary and retry loads again', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const load = vi.fn()
      .mockRejectedValueOnce(new Error('chunk failed'))
      .mockResolvedValueOnce({ default: Page })
    const X = lazyPage(load)
    render(<ErrorBoundary><X /></ErrorBoundary>)
    expect(await screen.findByText('chunk failed')).toBeTruthy()
    fireEvent.click(screen.getByText('Retry'))
    expect(await screen.findByText('PAGE')).toBeTruthy()
    expect(load).toHaveBeenCalledTimes(2)
  })

  it('ignores a load resolving after unmount', async () => {
    const err = vi.spyOn(console, 'error').mockImplementation(() => {})
    const d = deferred<{ default: typeof Page }>()
    const X = lazyPage(() => d.promise)
    const { unmount } = render(<X />)
    unmount()
    await act(async () => { d.resolve({ default: Page }) })
    expect(err).not.toHaveBeenCalled()
    render(<X />)
    expect(screen.getByText('PAGE')).toBeTruthy()
  })

  it('re-renders when the chunk loads between render and effect', async () => {
    const X = lazyPage(() => ({ then: (cb: (m: { default: typeof Page }) => void) => cb({ default: Page }) }) as unknown as Promise<{ default: typeof Page }>)
    function Early() {
      useLayoutEffect(() => { void X.preload() }, [])
      return null
    }
    render(<><X /><Early /></>)
    expect(await screen.findByText('PAGE')).toBeTruthy()
  })

  it('preload shares the download', async () => {
    const d = deferred<{ default: typeof Page }>()
    const load = vi.fn(() => d.promise)
    const X = lazyPage(load)
    void X.preload()
    void X.preload()
    render(<X />)
    await act(async () => { d.resolve({ default: Page }) })
    expect(await screen.findByText('PAGE')).toBeTruthy()
    expect(load).toHaveBeenCalledTimes(1)
  })
})
