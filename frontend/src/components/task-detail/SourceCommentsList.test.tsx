import { describe, it, expect } from 'vitest'
import { render, screen } from '@testing-library/react'
import SourceCommentsList from './SourceCommentsList'
import type { TaskSourceComment } from '../../api/client'

const base: TaskSourceComment = {
  id: 'c1',
  task_id: 't1',
  external_id: 'e1',
  author: 'intake:ci',
  body: 'boom',
  external_created_at: '2026-01-01T00:00:00Z',
  created_at: '2026-01-01T00:00:00Z',
  repeat_count: 1,
  last_seen_at: null,
}

describe('SourceCommentsList', () => {
  it('shows how many times a repeated event was seen', () => {
    render(<SourceCommentsList comments={[{ ...base, repeat_count: 17, last_seen_at: '2026-01-02T00:00:00Z' }]} />)
    expect(screen.getByTestId('repeat-count')).toHaveTextContent(/seen 17 times, last at/)
  })

  it('shows no counter when seen once', () => {
    render(<SourceCommentsList comments={[base]} />)
    expect(screen.getByText('boom')).toBeInTheDocument()
    expect(screen.queryByTestId('repeat-count')).toBeNull()
  })
})
