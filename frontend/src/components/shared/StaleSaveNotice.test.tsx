import { render, screen, fireEvent } from '@testing-library/react'
import { describe, it, expect, vi } from 'vitest'
import StaleSaveNotice from './StaleSaveNotice'

describe('StaleSaveNotice', () => {
  it('says the record changed and offers both choices', () => {
    const onLoadNewer = vi.fn()
    const onSaveAnyway = vi.fn()
    render(<StaleSaveNotice what="agent" onLoadNewer={onLoadNewer} onSaveAnyway={onSaveAnyway} />)
    expect(screen.getByRole('alert').textContent).toContain('This agent was changed somewhere else')
    fireEvent.click(screen.getByText('Load the newer version'))
    fireEvent.click(screen.getByText('Save anyway'))
    expect(onLoadNewer).toHaveBeenCalledOnce()
    expect(onSaveAnyway).toHaveBeenCalledOnce()
  })

  it('disables both buttons while busy', () => {
    render(<StaleSaveNotice what="repo" busy onLoadNewer={() => {}} onSaveAnyway={() => {}} />)
    expect((screen.getByText('Save anyway') as HTMLButtonElement).disabled).toBe(true)
    expect((screen.getByText('Load the newer version') as HTMLButtonElement).disabled).toBe(true)
  })
})
