import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import AutoMergeBadge from './AutoMergeBadge'

describe('AutoMergeBadge', () => {
  it('renders nothing without state', () => {
    const { container } = render(<AutoMergeBadge autoMerge={null} />)
    expect(container).toBeEmptyDOMElement()
  })
  it('shows the blocking reason', () => {
    render(<AutoMergeBadge autoMerge={{ state: 'waiting', reason: 'checks_pending', message: '2 check(s) still pending' }} />)
    expect(screen.getByText(/Auto-merge when green · 2 check\(s\) still pending/)).toBeInTheDocument()
  })
  it('shows waiting for approval and the rejection block', () => {
    const { rerender } = render(<AutoMergeBadge autoMerge={{ state: 'waiting', reason: 'awaiting_approval', message: 'waiting for your approval' }} />)
    expect(screen.getByText(/Auto-merge when green · waiting for your approval/)).toBeInTheDocument()
    rerender(<AutoMergeBadge autoMerge={{ state: 'waiting', reason: 'rejected', message: 'changes were requested on the task; waiting for it to pass review again' }} />)
    expect(screen.getByText(/changes were requested/)).toBeInTheDocument()
  })
  it('shows merging', () => {
    render(<AutoMergeBadge autoMerge={{ state: 'merging', reason: '', message: '' }} />)
    expect(screen.getByText('Auto-merging…')).toBeInTheDocument()
  })
})
