import type { ReactElement } from 'react'
import { render } from '@testing-library/react'
import { createMemoryRouter, RouterProvider, type RouteObject } from 'react-router-dom'

/** Render under a data router (required by useBlocker). */
export function renderWithDataRouter(
  ui: ReactElement | RouteObject[],
  opts: { initialEntries?: string[] } = {},
) {
  const routes = Array.isArray(ui) ? ui : [{ path: '*', element: ui }]
  const router = createMemoryRouter(routes, { initialEntries: opts.initialEntries ?? ['/'] })
  return { router, ...render(<RouterProvider router={router} />) }
}
