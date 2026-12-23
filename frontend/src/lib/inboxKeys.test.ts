import { describe, it, expect, vi, afterEach } from 'vitest'
import { renderHook } from '@testing-library/react'
import { inboxKeyAction, useInboxKeyboard, shouldSuppress, __resetInboxKeyGuards, TYPING_GRACE_MS, SELECTION_GRACE_MS } from './inboxKeys'

const ev = (key: string, over: Record<string, unknown> = {}, target: EventTarget | null = document.body) =>
  ({ key, metaKey: false, ctrlKey: false, altKey: false, defaultPrevented: false, target, ...over }) as Parameters<typeof inboxKeyAction>[0]

describe('inboxKeyAction', () => {
  it('maps keys', () => {
    expect(inboxKeyAction(ev('j'))).toBe('next')
    expect(inboxKeyAction(ev('ArrowDown'))).toBe('next')
    expect(inboxKeyAction(ev('k'))).toBe('prev')
    expect(inboxKeyAction(ev('ArrowUp'))).toBe('prev')
    expect(inboxKeyAction(ev('a'))).toBe('approve')
    expect(inboxKeyAction(ev('r'))).toBe('reject')
    expect(inboxKeyAction(ev('h'))).toBe('hold')
    expect(inboxKeyAction(ev('Enter'))).toBe('open')
    expect(inboxKeyAction(ev('o'))).toBe('open')
    expect(inboxKeyAction(ev('Escape'))).toBe('escape')
    expect(inboxKeyAction(ev('?'))).toBeNull()
    expect(inboxKeyAction(ev('x'))).toBeNull()
  })

  it('ignores typing targets and modifiers', () => {
    for (const tag of ['input', 'textarea', 'select']) {
      expect(inboxKeyAction(ev('j', {}, document.createElement(tag)))).toBeNull()
    }
    const ce = document.createElement('div')
    Object.defineProperty(ce, 'isContentEditable', { value: true })
    expect(inboxKeyAction(ev('j', {}, ce))).toBeNull()
    expect(inboxKeyAction(ev('r', { metaKey: true }))).toBeNull()
    expect(inboxKeyAction(ev('a', { ctrlKey: true }))).toBeNull()
    expect(inboxKeyAction(ev('j', { altKey: true }))).toBeNull()
    expect(inboxKeyAction(ev('j', { defaultPrevented: true }))).toBeNull()
  })

  it('leaves Enter on links and buttons alone', () => {
    expect(inboxKeyAction(ev('Enter', {}, document.createElement('button')))).toBeNull()
    expect(inboxKeyAction(ev('Enter', {}, document.createElement('a')))).toBeNull()
    expect(inboxKeyAction(ev('j', {}, document.createElement('button')))).toBe('next')
  })
})

describe('useInboxKeyboard dialog guard', () => {
  const press = (key: string) => window.dispatchEvent(new KeyboardEvent('keydown', { key }))
  afterEach(() => { document.body.innerHTML = ''; __resetInboxKeyGuards() })

  it('stands down for any open dialog by default', () => {
    const fn = vi.fn()
    document.body.innerHTML = '<div role="dialog" data-testid="mine"></div>'
    renderHook(() => useInboxKeyboard(true, fn))
    press('j')
    expect(fn).not.toHaveBeenCalled()
  })

  it('with ownDialogTestId only a different dialog takes the keyboard', () => {
    const fn = vi.fn()
    document.body.innerHTML = '<div role="dialog" data-testid="mine"></div>'
    renderHook(() => useInboxKeyboard(true, fn, { ownDialogTestId: 'mine' }))
    press('j')
    expect(fn).toHaveBeenCalledWith('next')
    document.body.insertAdjacentHTML('beforeend', '<div role="dialog" data-testid="lightbox"></div>')
    press('k')
    expect(fn).toHaveBeenCalledTimes(1)
  })

  it('ignores key repeat and shift', () => {
    expect(inboxKeyAction(ev('a', { repeat: true }) as never)).toBeNull()
    expect(inboxKeyAction(ev('a', { shiftKey: true }) as never)).toBeNull()
    expect(inboxKeyAction(ev('a') as never)).toBe('approve')
  })

  it('shouldSuppress: typing grace blocks keys, escape is exempt, selection grace blocks acting keys only', () => {
    const base = { now: 10_000, lastTypingAt: 0 }
    expect(shouldSuppress({ ...base, action: 'approve' })).toBe(false)
    expect(shouldSuppress({ ...base, action: 'approve', lastTypingAt: 10_000 - TYPING_GRACE_MS + 1 })).toBe(true)
    expect(shouldSuppress({ ...base, action: 'approve', lastTypingAt: 10_000 - TYPING_GRACE_MS })).toBe(false)
    expect(shouldSuppress({ ...base, action: 'escape', lastTypingAt: 9_999 })).toBe(false)
    expect(shouldSuppress({ ...base, action: 'approve', selectionChangedAt: 10_000 - SELECTION_GRACE_MS + 1 })).toBe(true)
    expect(shouldSuppress({ ...base, action: 'next', selectionChangedAt: 9_999 })).toBe(false)
    expect(shouldSuppress({ ...base, action: 'approve', selectionChangedAt: 10_000 - SELECTION_GRACE_MS })).toBe(false)
  })

  it('ignores a shortcut right after typing in a field that has since unmounted', () => {
    const fn = vi.fn()
    document.body.innerHTML = '<textarea id="t"></textarea>'
    renderHook(() => useInboxKeyboard(true, fn))
    const ta = document.getElementById('t')!
    ta.dispatchEvent(new KeyboardEvent('keydown', { key: 'x', bubbles: true }))
    ta.remove()
    press('a')
    expect(fn).not.toHaveBeenCalled()
  })
})
