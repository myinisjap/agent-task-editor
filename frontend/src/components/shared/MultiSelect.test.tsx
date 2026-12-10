import { useState } from 'react'
import { describe, it, expect, vi } from 'vitest'
import { render, screen, fireEvent } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import MultiSelect, { filterOptions, type MultiSelectOption } from './MultiSelect'

const OPTS: MultiSelectOption[] = [
  { value: 'a', label: 'alpha', description: 'owner1/x' },
  { value: 'b', label: 'beta', description: 'owner2/y' },
  { value: 'c', label: 'gamma', description: 'owner1/z' },
]

function Harness({ initial = [], onChange, options = OPTS, disabled }: { initial?: string[]; onChange?: (v: string[]) => void; options?: MultiSelectOption[]; disabled?: boolean }) {
  const [v, setV] = useState<string[]>(initial)
  return (
    <MultiSelect options={options} value={v} label="Also touches" testId="ms" disabled={disabled}
      onChange={(n) => { setV(n); onChange?.(n) }} />
  )
}
const input = () => screen.getByTestId('ms-input')

describe('filterOptions', () => {
  it('matches label and description case-insensitively', () => {
    expect(filterOptions(OPTS, 'ALP').map((o) => o.value)).toEqual(['a'])
    expect(filterOptions(OPTS, 'owner1').map((o) => o.value)).toEqual(['a', 'c'])
    expect(filterOptions(OPTS, '')).toEqual(OPTS)
  })
})

describe('MultiSelect', () => {
  it('renders label and placeholder', () => {
    render(<Harness />)
    expect(screen.getByText('Also touches')).toBeInTheDocument()
    expect(input()).toHaveAttribute('placeholder', 'Search…')
    expect(screen.queryByRole('listbox')).toBeNull()
  })

  it('opens on focus', async () => {
    render(<Harness />)
    await userEvent.click(input())
    expect(screen.getByRole('listbox')).toBeInTheDocument()
    expect(input()).toHaveAttribute('aria-expanded', 'true')
  })

  it('moves the active option with arrows, Home and End', async () => {
    render(<Harness />)
    await userEvent.click(input())
    const active = () => input().getAttribute('aria-activedescendant')
    expect(active()).toBe(screen.getByTestId('ms-option-a').id)
    await userEvent.keyboard('{ArrowDown}')
    expect(active()).toBe(screen.getByTestId('ms-option-b').id)
    await userEvent.keyboard('{End}')
    expect(active()).toBe(screen.getByTestId('ms-option-c').id)
    await userEvent.keyboard('{ArrowDown}')
    expect(active()).toBe(screen.getByTestId('ms-option-a').id)
    await userEvent.keyboard('{ArrowUp}')
    expect(active()).toBe(screen.getByTestId('ms-option-c').id)
    await userEvent.keyboard('{Home}')
    expect(active()).toBe(screen.getByTestId('ms-option-a').id)
  })

  it('toggles with Enter and click, keeps list open, preserves pick order', async () => {
    const onChange = vi.fn()
    render(<Harness onChange={onChange} />)
    await userEvent.click(input())
    await userEvent.click(screen.getByTestId('ms-option-c'))
    await userEvent.keyboard('{Enter}')
    expect(onChange).toHaveBeenLastCalledWith(['c', 'a'])
    expect(screen.getByRole('listbox')).toBeInTheDocument()
    expect(screen.getByTestId('ms-option-a')).toHaveAttribute('aria-selected', 'true')
    await userEvent.click(screen.getByTestId('ms-option-c'))
    expect(onChange).toHaveBeenLastCalledWith(['a'])
  })

  it('filters on typing and clears the query after toggle', async () => {
    render(<Harness />)
    await userEvent.type(input(), 'bet')
    expect(screen.queryByTestId('ms-option-a')).toBeNull()
    await userEvent.keyboard('{Enter}')
    expect(input()).toHaveValue('')
    expect(screen.getByTestId('ms-option-a')).toBeInTheDocument()
  })

  it('Backspace on empty input removes last value', async () => {
    const onChange = vi.fn()
    render(<Harness initial={['a', 'b']} onChange={onChange} />)
    await userEvent.click(input())
    await userEvent.keyboard('{Backspace}')
    expect(onChange).toHaveBeenLastCalledWith(['a'])
  })

  it('chip × removes and refocuses input', async () => {
    const onChange = vi.fn()
    render(<Harness initial={['a', 'b']} onChange={onChange} />)
    await userEvent.click(screen.getByRole('button', { name: 'Remove alpha' }))
    expect(onChange).toHaveBeenLastCalledWith(['b'])
    expect(input()).toHaveFocus()
    expect(screen.getByRole('list', { name: 'Picked Also touches' })).toBeInTheDocument()
  })

  it('Escape clears query, then closes, without reaching window', async () => {
    const spy = vi.fn()
    window.addEventListener('keydown', spy)
    render(<Harness />)
    await userEvent.type(input(), 'al')
    await userEvent.keyboard('{Escape}')
    expect(input()).toHaveValue('')
    expect(screen.getByRole('listbox')).toBeInTheDocument()
    await userEvent.keyboard('{Escape}')
    expect(screen.queryByRole('listbox')).toBeNull()
    const callsBefore = spy.mock.calls.filter((c) => c[0].key === 'Escape').length
    expect(callsBefore).toBe(0)
    await userEvent.keyboard('{Escape}')
    expect(spy.mock.calls.filter((c) => c[0].key === 'Escape').length).toBe(1)
    window.removeEventListener('keydown', spy)
  })

  it('Tab closes the list', async () => {
    render(<Harness />)
    await userEvent.click(input())
    await userEvent.tab()
    expect(screen.queryByRole('listbox')).toBeNull()
  })

  it('shows a no-match row', async () => {
    render(<Harness />)
    await userEvent.type(input(), 'zzz')
    expect(screen.getByText('No matches for "zzz"')).toBeInTheDocument()
    expect(screen.queryAllByRole('option')).toHaveLength(0)
  })

  it('does not render chips for values missing from options', () => {
    render(<Harness initial={['a', 'gone']} />)
    expect(screen.getByTestId('ms-chip-a')).toBeInTheDocument()
    expect(screen.getAllByRole('listitem')).toHaveLength(1)
  })

  it('Clear all empties the picks', async () => {
    const onChange = vi.fn()
    render(<Harness initial={['a', 'b']} onChange={onChange} />)
    await userEvent.click(input())
    expect(screen.getByText('2 picked')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Clear all' }))
    expect(onChange).toHaveBeenLastCalledWith([])
  })

  it('disabled never opens', async () => {
    render(<Harness initial={['a']} disabled />)
    expect(input()).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Remove alpha' })).toBeDisabled()
    fireEvent.focus(input())
    fireEvent.click(screen.getByRole('button', { name: 'Open list' }))
    expect(screen.queryByRole('listbox')).toBeNull()
  })
})
