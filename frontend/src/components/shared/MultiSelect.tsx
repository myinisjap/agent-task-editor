import { useEffect, useId, useRef, useState } from 'react'
import type { KeyboardEvent } from 'react'
import { Check, ChevronDown, X } from 'lucide-react'
import Icon from '../ui/Icon'

export type MultiSelectOption = { value: string; label: string; description?: string }

export function filterOptions(options: MultiSelectOption[], query: string): MultiSelectOption[] {
  const q = query.trim().toLowerCase()
  if (!q) return options
  return options.filter((o) => `${o.label} ${o.description ?? ''}`.toLowerCase().includes(q))
}

export default function MultiSelect({
  options,
  value,
  onChange,
  label,
  placeholder = 'Search…',
  noMatchText = (q: string) => `No matches for "${q}"`,
  testId,
  disabled,
}: {
  options: MultiSelectOption[]
  value: string[]
  onChange: (next: string[]) => void
  label: string
  placeholder?: string
  noMatchText?: (query: string) => string
  testId?: string
  disabled?: boolean
}) {
  const uid = useId()
  const labelId = `${uid}-label`
  const listboxId = `${uid}-listbox`
  const optionId = (v: string) => `${uid}-opt-${v}`
  const rootRef = useRef<HTMLDivElement>(null)
  const inputRef = useRef<HTMLInputElement>(null)
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const [activeIdx, setActiveIdx] = useState(0)
  const [announce, setAnnounce] = useState('')

  const filtered = filterOptions(options, query)
  const isOpen = open && !disabled
  const active = isOpen && filtered.length > 0 ? filtered[Math.min(activeIdx, filtered.length - 1)] : undefined
  const chips = value.map((v) => options.find((o) => o.value === v)).filter((o): o is MultiSelectOption => !!o)

  useEffect(() => {
    if (!isOpen) return
    const onDown = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) setOpen(false)
    }
    document.addEventListener('mousedown', onDown)
    return () => document.removeEventListener('mousedown', onDown)
  }, [isOpen])

  useEffect(() => {
    if (active) document.getElementById(optionId(active.value))?.scrollIntoView?.({ block: 'nearest' })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active?.value])

  const toggle = (v: string) => {
    const opt = options.find((o) => o.value === v)
    const picked = value.includes(v)
    const next = picked ? value.filter((x) => x !== v) : [...value, v]
    onChange(next)
    setQuery('')
    setAnnounce(`${opt?.label ?? v} ${picked ? 'removed' : 'added'}, ${next.length} picked`)
  }

  const remove = (v: string) => {
    toggle(v)
    inputRef.current?.focus()
  }

  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    const n = filtered.length
    switch (e.key) {
      case 'ArrowDown':
        e.preventDefault()
        if (!isOpen) setOpen(true)
        else if (n) setActiveIdx((i) => (i + 1) % n)
        break
      case 'ArrowUp':
        e.preventDefault()
        if (!isOpen) setOpen(true)
        else if (n) setActiveIdx((i) => (i - 1 + n) % n)
        break
      case 'Home':
        if (isOpen) { e.preventDefault(); setActiveIdx(0) }
        break
      case 'End':
        if (isOpen) { e.preventDefault(); setActiveIdx(Math.max(0, n - 1)) }
        break
      case 'Enter':
        if (isOpen) {
          e.preventDefault()
          if (active) toggle(active.value)
        }
        break
      case 'Backspace':
        if (query === '' && value.length > 0) {
          e.preventDefault()
          toggle(value[value.length - 1])
        }
        break
      case 'Escape':
        if (query !== '') {
          e.preventDefault()
          e.stopPropagation()
          e.nativeEvent.stopPropagation()
          setQuery('')
        } else if (isOpen) {
          e.preventDefault()
          e.stopPropagation()
          e.nativeEvent.stopPropagation()
          setOpen(false)
        }
        break
      case 'Tab':
        setOpen(false)
        break
    }
  }

  const tid = (suffix: string) => (testId ? `${testId}-${suffix}` : undefined)

  return (
    <div ref={rootRef} className="flex flex-col gap-1">
      <span id={labelId} className="text-xs font-medium text-fg-muted">{label}</span>
      <div
        className="flex min-h-[38px] flex-wrap items-center gap-1.5 rounded-lg border border-border bg-surface-sunken px-2 py-1 focus-within:ring-1 focus-within:ring-accent"
        onClick={() => {
          if (disabled) return
          setOpen(true)
          inputRef.current?.focus()
        }}
      >
        <div role="list" aria-label={`Picked ${label}`} className="contents">
          {chips.map((o) => (
            <span
              key={o.value}
              role="listitem"
              data-testid={tid(`chip-${o.value}`)}
              className="inline-flex items-center gap-1 rounded-full border border-accent/50 bg-accent/20 px-2 py-0.5 text-xs text-fg"
            >
              {o.label}
              <button
                type="button"
                disabled={disabled}
                aria-label={`Remove ${o.label}`}
                onClick={(e) => { e.stopPropagation(); remove(o.value) }}
                className="inline-flex items-center rounded-full hover:text-fg-muted"
              >
                <Icon icon={X} size="xs" />
              </button>
            </span>
          ))}
        </div>
        <input
          ref={inputRef}
          type="text"
          role="combobox"
          data-testid={tid('input')}
          aria-expanded={isOpen}
          aria-controls={listboxId}
          aria-autocomplete="list"
          aria-activedescendant={active ? optionId(active.value) : undefined}
          aria-labelledby={labelId}
          disabled={disabled}
          placeholder={placeholder}
          value={query}
          onChange={(e) => { setQuery(e.target.value); setActiveIdx(0); setOpen(true) }}
          onFocus={() => { if (!disabled) setOpen(true) }}
          onKeyDown={onKeyDown}
          className="min-w-[6rem] flex-1 bg-transparent text-sm text-fg placeholder:text-fg-subtle focus:outline-none"
        />
        <button
          type="button"
          tabIndex={-1}
          disabled={disabled}
          aria-label={isOpen ? 'Close list' : 'Open list'}
          onClick={(e) => {
            e.stopPropagation()
            if (isOpen) setOpen(false)
            else { setOpen(true); inputRef.current?.focus() }
          }}
          className="inline-flex items-center text-fg-muted"
        >
          <Icon icon={ChevronDown} size="md" />
        </button>
      </div>
      {isOpen && (
        <>
          <ul
            id={listboxId}
            role="listbox"
            aria-multiselectable="true"
            aria-labelledby={labelId}
            className="max-h-60 overflow-y-auto rounded-lg border border-border bg-surface p-1"
          >
            {filtered.length === 0 && (
              <li className="px-2 py-2 text-sm text-fg-subtle">{noMatchText(query)}</li>
            )}
            {filtered.map((o) => {
              const selected = value.includes(o.value)
              return (
                <li
                  key={o.value}
                  id={optionId(o.value)}
                  role="option"
                  aria-selected={selected}
                  data-testid={tid(`option-${o.value}`)}
                  onMouseDown={(e) => e.preventDefault()}
                  onClick={() => toggle(o.value)}
                  className={`flex min-h-11 cursor-pointer items-center gap-2 rounded px-2 sm:min-h-9 ${active?.value === o.value ? 'bg-surface-sunken' : ''}`}
                >
                  <span className="w-4 shrink-0 text-accent-fg">{selected && <Icon icon={Check} size="sm" />}</span>
                  <span className={`text-sm text-fg ${selected ? 'font-semibold' : ''}`}>{o.label}</span>
                  {o.description && (
                    <span className="ml-auto min-w-0 truncate text-xs text-fg-subtle">{o.description}</span>
                  )}
                </li>
              )
            })}
          </ul>
          {value.length >= 2 && (
            <div className="flex items-center justify-between px-1 text-xs text-fg-muted">
              <span>{value.length} picked</span>
              <button
                type="button"
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => { onChange([]); setAnnounce(`${label} cleared, 0 picked`) }}
                className="text-accent-fg hover:underline"
              >
                Clear all
              </button>
            </div>
          )}
        </>
      )}
      <span role="status" aria-live="polite" className="sr-only">{announce}</span>
    </div>
  )
}
