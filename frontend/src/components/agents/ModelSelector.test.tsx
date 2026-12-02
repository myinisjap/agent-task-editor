import { useState } from 'react'
import { describe, it, expect } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import ModelSelector from './ModelSelector'

const list = { provider: 'antigravity', default_model: 'gemini-a', models: ['gemini-a', 'gemini-b'] }

function Wrapper({ initial = '', modelList = list }: { initial?: string; modelList?: typeof list }) {
  const [model, setModel] = useState(initial)
  return (
    <ModelSelector provider="antigravity" model={model} onChange={setModel} modelList={modelList} fetchingModels={false} />
  )
}

describe('ModelSelector', () => {
  it('renders list options plus Custom…', () => {
    render(<Wrapper />)
    const opts = screen.getAllByRole('option').map((o) => o.textContent)
    expect(opts).toContain('gemini-a')
    expect(opts).toContain('gemini-b')
    expect(opts).toContain('Custom…')
  })

  it('allows typing a custom value', async () => {
    const user = userEvent.setup()
    render(<Wrapper />)
    await user.selectOptions(screen.getByLabelText('Model'), 'Custom…')
    const input = screen.getByLabelText('Custom model')
    await user.type(input, 'xyz')
    expect(input).toHaveValue('xyz')
  })

  it('keeps a saved value not in the list as custom', () => {
    render(<Wrapper initial="my-new-model" />)
    expect(screen.getByLabelText('Model')).toHaveValue('__custom__')
    expect(screen.getByLabelText('Custom model')).toHaveValue('my-new-model')
  })

  it('falls back to text input for an empty list', () => {
    render(<Wrapper modelList={{ ...list, models: [] }} />)
    expect(screen.queryByRole('combobox')).toBeNull()
    expect(screen.getByRole('textbox')).toBeTruthy()
  })
})
