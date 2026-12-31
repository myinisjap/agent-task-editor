import { useEffect, useReducer, useState, type ComponentType, type FunctionComponent } from 'react'

type Mod<P> = { default: ComponentType<P> }

export interface LazyPage<P> extends FunctionComponent<P> {
  preload: () => Promise<ComponentType<P>>
}

/**
 * Code-split page loader that never suspends. React.lazy + Suspense waits out
 * a ~300 ms fallback throttle even when the chunk arrives immediately; this
 * re-renders as soon as the load resolves. Load errors are thrown during
 * render so the nearest ErrorBoundary shows them; a retry calls load() again.
 */
// eslint-disable-next-line @typescript-eslint/no-explicit-any
export function lazyPage<P extends object = any>(load: () => Promise<Mod<P>>): LazyPage<P> {
  let Loaded: ComponentType<P> | null = null
  let pending: Promise<ComponentType<P>> | null = null

  const preload = (): Promise<ComponentType<P>> => {
    if (Loaded) return Promise.resolve(Loaded)
    if (!pending) {
      pending = load().then(
        (m) => (Loaded = m.default),
        (err) => {
          pending = null
          throw err
        },
      )
    }
    return pending
  }

  function LazyPageComponent(props: P) {
    const [, force] = useReducer((x: number) => x + 1, 0)
    const [error, setError] = useState<unknown>(null)
    if (error) throw error
    useEffect(() => {
      // The chunk may have finished loading between render and this effect;
      // re-render so we don't stay on the placeholder.
      if (Loaded) {
        force()
        return
      }
      let alive = true
      preload().then(
        () => { if (alive) force() },
        (e) => { if (alive) setError(e ?? new Error('failed to load page')) },
      )
      return () => { alive = false }
    }, [])
    if (Loaded) {
      const C = Loaded
      return <C {...props} />
    }
    return <div className="p-6 text-slate-400 text-sm">Loading…</div>
  }
  LazyPageComponent.displayName = 'LazyPage'
  return Object.assign(LazyPageComponent, { preload })
}
