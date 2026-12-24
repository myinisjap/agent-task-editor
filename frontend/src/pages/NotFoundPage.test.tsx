import { describe, it, expect } from 'vitest'
import { render, screen } from '@testing-library/react'
import { MemoryRouter, Routes, Route } from 'react-router-dom'
import NotFoundPage, { TaskLinkRedirect } from './NotFoundPage'

function renderAt(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/tasks/tasks/:id" element={<TaskLinkRedirect />} />
        <Route path="/tasks/:id" element={<div>task page</div>} />
        <Route path="*" element={<NotFoundPage />} />
      </Routes>
    </MemoryRouter>,
  )
}

describe('NotFoundPage', () => {
  it('names the missing path and links to the board', () => {
    renderAt('/nope/here')
    expect(screen.getByRole('heading', { name: 'Page not found' })).toBeInTheDocument()
    expect(screen.getByText('/nope/here')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Go to the board' })).toHaveAttribute('href', '/board')
  })

  it('sends /tasks/tasks/:id to the task page', () => {
    renderAt('/tasks/tasks/abc')
    expect(screen.getByText('task page')).toBeInTheDocument()
  })
})
