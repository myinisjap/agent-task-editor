import { render, screen, fireEvent } from '@testing-library/react'
import { test, expect, vi } from 'vitest'
import MessageComposer from './MessageComposer'

function setup(directMode = false, extra: { sent?: boolean; disabled?: boolean; disabledReason?: string } = {}) {
  const onSend = vi.fn(() => extra.sent ?? true)
  const onToggleDirect = vi.fn()
  render(
    <MessageComposer
      onSend={onSend}
      directMode={directMode}
      onToggleDirect={onToggleDirect}
      disabled={extra.disabled}
      disabledReason={extra.disabledReason}
    />,
  )
  return { onSend, onToggleDirect }
}

test('sends text with carriage return and clears', () => {
  const { onSend } = setup()
  const ta = screen.getByLabelText('Message') as HTMLTextAreaElement
  fireEvent.change(ta, { target: { value: 'hi' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  expect(onSend).toHaveBeenCalledWith('hi\r')
  expect(ta.value).toBe('')
})
test('multi-line uses bracketed paste', () => {
  const { onSend } = setup()
  fireEvent.change(screen.getByLabelText('Message'), { target: { value: 'a\nb' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  expect(onSend).toHaveBeenCalledWith('\x1b[200~a\nb\x1b[201~\r')
})
test('empty send is just Enter', () => {
  const { onSend } = setup()
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  expect(onSend).toHaveBeenCalledWith('\r')
})
test('keyboard toggle', () => {
  const { onToggleDirect } = setup()
  fireEvent.click(screen.getByRole('button', { name: /type directly/i }))
  expect(onToggleDirect).toHaveBeenCalled()
})
test('keeps the text when it could not be sent', () => {
  const { onSend } = setup(false, { sent: false })
  const ta = screen.getByLabelText('Message') as HTMLTextAreaElement
  fireEvent.change(ta, { target: { value: 'hi' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  expect(onSend).toHaveBeenCalled()
  expect(ta.value).toBe('hi')
})
test('Send is disabled with the reason shown while not connected, text stays editable', () => {
  const { onSend } = setup(false, { disabled: true, disabledReason: 'Reconnecting…' })
  const send = screen.getByRole('button', { name: 'Send' }) as HTMLButtonElement
  expect(send.disabled).toBe(true)
  expect(screen.getByText('Reconnecting…')).toBeTruthy()
  const ta = screen.getByLabelText('Message') as HTMLTextAreaElement
  fireEvent.change(ta, { target: { value: 'draft' } })
  fireEvent.click(send)
  expect(onSend).not.toHaveBeenCalled()
  expect(ta.value).toBe('draft')
})
