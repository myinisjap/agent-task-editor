import { useState } from 'react'
import type { ModelList } from '../../api/client'
import { CLAUDE_MODELS } from './constants'

export default function ModelSelector({ provider, model, onChange, modelList, fetchingModels }: {
  provider: string
  model: string
  onChange: (model: string) => void
  modelList: ModelList | null
  fetchingModels: boolean
}) {
  if (provider === 'claude') {
    return (
      <select
        value={model}
        onChange={(e) => onChange(e.target.value)}
        className="input"
      >
        {CLAUDE_MODELS.map((m) => (
          <option key={m.value} value={m.value}>{m.label}</option>
        ))}
      </select>
    )
  }

  if (modelList && modelList.models.length > 0) {
    return <ListModelSelect model={model} onChange={onChange} models={modelList.models} />
  }

  return (
    <input
      value={model}
      onChange={(e) => onChange(e.target.value)}
      className="input"
      placeholder={fetchingModels ? 'Loading models...' : 'e.g. sonnet (empty = use env var)'}
    />
  )
}

const CUSTOM = '__custom__'

function ListModelSelect({ model, onChange, models }: {
  model: string
  onChange: (model: string) => void
  models: string[]
}) {
  const [custom, setCustom] = useState(false)
  const isCustom = custom || (model !== '' && !models.includes(model))
  return (
    <div className="space-y-1">
      <select
        aria-label="Model"
        value={isCustom ? CUSTOM : model}
        onChange={(e) => {
          if (e.target.value === CUSTOM) {
            setCustom(true)
          } else {
            setCustom(false)
            onChange(e.target.value)
          }
        }}
        className="input"
      >
        <option value="">Use $MODEL env var</option>
        {models.map((m) => (
          <option key={m} value={m}>{m}</option>
        ))}
        <option value={CUSTOM}>Custom…</option>
      </select>
      {isCustom && (
        <input
          aria-label="Custom model"
          value={model}
          onChange={(e) => onChange(e.target.value)}
          className="input"
          placeholder="Custom model id"
        />
      )}
    </div>
  )
}
