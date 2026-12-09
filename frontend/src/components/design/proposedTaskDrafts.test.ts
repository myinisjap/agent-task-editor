import { describe, it, expect, beforeEach } from 'vitest'
import { renderHook, act } from '@testing-library/react'
import { useProposedTaskDrafts } from './proposedTaskDrafts'

const tasks = [{ ordinal: 1, title: 'One' }, { ordinal: 2, title: 'Two' }]
beforeEach(() => localStorage.clear())

describe('useProposedTaskDrafts', () => {
  it('round-trips to localStorage and clears', () => {
    const { result, unmount } = renderHook(() => useProposedTaskDrafts('t1', 1, tasks))
    act(() => result.current.setDraft(1, { title: 'Uno' }))
    expect(result.current.drafts[1].title).toBe('Uno')
    expect(JSON.parse(localStorage.getItem('ate.designDrafts.t1')!).edits[1].originalTitle).toBe('One')
    unmount()
    const again = renderHook(() => useProposedTaskDrafts('t1', 1, tasks))
    expect(again.result.current.drafts[1].title).toBe('Uno')
    expect(again.result.current.staleWarning).toBeNull()
    act(() => again.result.current.clear())
    expect(localStorage.getItem('ate.designDrafts.t1')).toBeNull()
    expect(again.result.current.drafts).toEqual({})
  })

  it('warns when revision changed and titles differ', () => {
    localStorage.setItem('ate.designDrafts.t1', JSON.stringify({ revision: 1, edits: { 1: { title: 'x', originalTitle: 'Old' } } }))
    const { result } = renderHook(() => useProposedTaskDrafts('t1', 2, tasks))
    expect(result.current.staleWarning).toMatch(/rev 1/)
  })

  it('no warning when titles still match', () => {
    localStorage.setItem('ate.designDrafts.t1', JSON.stringify({ revision: 1, edits: { 1: { title: 'x', originalTitle: 'One' } } }))
    const { result } = renderHook(() => useProposedTaskDrafts('t1', 2, tasks))
    expect(result.current.staleWarning).toBeNull()
  })
})
