// AgentConfigPage opens on an existing agent (or ?agent=<id>) rather than an
// empty "New Agent Config" form; New and the zero-agent state show the form.
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import AgentConfigPage from './AgentConfigPage'
import { useAgentsStore } from '../stores/agents'
import { useWorkflowStore } from '../stores/workflow'
import { useProviderConfigsStore } from '../stores/providerConfigs'
import type { AgentConfig } from '../api/client'

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    api: {
      ...actual.api,
      skills: { list: vi.fn().mockResolvedValue([]) },
      agents: { skills: vi.fn().mockResolvedValue([]), versions: vi.fn().mockResolvedValue([]), list: vi.fn().mockResolvedValue([]) },
    },
  }
})

const mk = (id: string, name: string): AgentConfig =>
  ({
    id, name, provider_config_id: '', fallback_provider_config_ids: [], escalation_ladder: [], system_prompt: '', labels: '[]',
    max_tokens: 1, timeout_secs: 1, max_turns: 1, max_retries: 0, retry_backoff_secs: 0, enabled: true,
  }) as unknown as AgentConfig

function setup(agents: AgentConfig[], url = '/pipeline/agents') {
  const noop = vi.fn().mockResolvedValue(undefined)
  useAgentsStore.setState({ configs: agents, fetch: noop, fetchClaudeOptions: noop })
  useWorkflowStore.setState({ workflows: [], fetch: noop })
  useProviderConfigsStore.setState({ configs: [], fetch: noop })
  return render(<MemoryRouter initialEntries={[url]}><AgentConfigPage /></MemoryRouter>)
}

beforeEach(() => vi.clearAllMocks())

function setupWithUpdate(agent: AgentConfig) {
  const update = vi.fn().mockImplementation(async (_id: string, body: Record<string, unknown>) => ({ config: { ...agent, ...body } }))
  const view = setup([agent])
  useAgentsStore.setState({ update } as never)
  return { update, view }
}

describe('AgentConfigPage command lists', () => {
  it('round-trips patterns with quotes, commas and backslashes', async () => {
    const patterns = ['a "b"', 'c,d', 'e\\f']
    const { update } = setupWithUpdate({ ...mk('a1', 'alpha'), provider_config_id: 'pc1', command_denylist: JSON.stringify(patterns), command_allowlist: '[]' } as AgentConfig)
    const box = (await screen.findByLabelText('Command denylist')) as HTMLTextAreaElement
    expect(box.value).toBe(patterns.join('\n'))
    await userEvent.click(screen.getByRole('button', { name: /^update$/i }))
    await waitFor(() => expect(update).toHaveBeenCalled())
    const body = update.mock.calls[0][1]
    expect(JSON.parse(body.command_denylist)).toEqual(patterns)
    expect(body.command_allowlist).toBe('[]')
    expect(body.command_lists_broken).toBeUndefined()
  })

  it('clearing the box sends an empty list', async () => {
    const { update } = setupWithUpdate({ ...mk('a1', 'alpha'), provider_config_id: 'pc1', command_denylist: '["curl *"]', command_allowlist: '[]' } as AgentConfig)
    const box = await screen.findByLabelText('Command denylist')
    await userEvent.clear(box)
    await userEvent.click(screen.getByRole('button', { name: /^update$/i }))
    await waitFor(() => expect(update).toHaveBeenCalled())
    expect(update.mock.calls[0][1].command_denylist).toBe('[]')
  })

  it('shows an unreadable stored list and omits it from the save until edited', async () => {
    const { update } = setupWithUpdate({ ...mk('a1', 'alpha'), provider_config_id: 'pc1', command_denylist: '["curl *",]', command_allowlist: '[]' } as AgentConfig)
    expect(await screen.findByRole('alert')).toHaveTextContent(/command_denylist can.t be read/)
    expect(screen.getByText('["curl *",]')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: /^update$/i }))
    await waitFor(() => expect(update).toHaveBeenCalledTimes(1))
    expect(update.mock.calls[0][1]).not.toHaveProperty('command_denylist')
    expect(update.mock.calls[0][1]).toHaveProperty('command_allowlist', '[]')
  })

  it('sends a repaired list once the broken one is edited', async () => {
    const { update } = setupWithUpdate({ ...mk('a1', 'alpha'), provider_config_id: 'pc1', command_denylist: 'curl *', command_allowlist: '[]' } as AgentConfig)
    await screen.findByRole('alert')
    await userEvent.type(await screen.findByLabelText('Command denylist'), 'curl *')
    await userEvent.click(screen.getByRole('button', { name: /^update$/i }))
    await waitFor(() => expect(update).toHaveBeenCalled())
    expect(update.mock.calls[0][1].command_denylist).toBe('["curl *"]')
  })
})

describe('AgentConfigPage', () => {
  it('opens on the first agent', async () => {
    setup([mk('a1', 'alpha'), mk('a2', 'beta')])
    expect(await screen.findByText('Edit: alpha')).toBeInTheDocument()
  })

  it('selects the agent from ?agent=', async () => {
    setup([mk('a1', 'alpha'), mk('a2', 'beta')], '/pipeline/agents?agent=a2')
    expect(await screen.findByText('Edit: beta')).toBeInTheDocument()
  })

  it('shows the empty form after clicking New', async () => {
    setup([mk('a1', 'alpha')])
    await screen.findByText('Edit: alpha')
    await userEvent.click(screen.getByRole('button', { name: '+ New' }))
    await waitFor(() => expect(screen.getByText('New Agent Config')).toBeInTheDocument())
  })

  it('shows the New form when there are no agents', async () => {
    setup([])
    expect(await screen.findByText('New Agent Config')).toBeInTheDocument()
  })
})
