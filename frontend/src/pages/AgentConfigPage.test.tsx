// AgentConfigPage opens on an existing agent (or ?agent=<id>) rather than an
// empty "New Agent Config" form; New and the zero-agent state show the form.
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor, act, fireEvent } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import AgentConfigPage from './AgentConfigPage'
import { useAgentsStore } from '../stores/agents'
import { useWorkflowStore } from '../stores/workflow'
import { useProviderConfigsStore } from '../stores/providerConfigs'
import { api, type AgentConfig } from '../api/client'

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client')
  return {
    ...actual,
    api: {
      ...actual.api,
      skills: { list: vi.fn().mockResolvedValue([]) },
      agents: { setSkills: vi.fn().mockResolvedValue([]), skills: vi.fn().mockResolvedValue([]), versions: vi.fn().mockResolvedValue([]), list: vi.fn().mockResolvedValue([]) },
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

describe('AgentConfigPage skills', () => {
  const sk = (id: string) => ({ id, name: `skill-${id}`, description: '', enabled: true, created_at: '', updated_at: '' })
  const agentSkills = api.agents.skills as unknown as ReturnType<typeof vi.fn>
  const setSkills = api.agents.setSkills as unknown as ReturnType<typeof vi.fn>
  const deferred = <T,>() => {
    let resolve!: (v: T) => void
    const promise = new Promise<T>((res) => { resolve = res })
    return { promise, resolve }
  }
  const ag = (id: string, name: string) => ({ ...mk(id, name), provider_config_id: 'pc1' }) as AgentConfig
  const updateBtn = () => screen.getByRole('button', { name: /^update$/i })
  const chip = (id: string) => screen.getByRole('button', { name: `skill-${id}` })

  beforeEach(() => {
    vi.mocked(api.skills.list).mockResolvedValue([sk('s1'), sk('s2')] as never)
    setSkills.mockReset().mockResolvedValue([])
    agentSkills.mockReset().mockResolvedValue([])
  })

  function withStore(agents: AgentConfig[]) {
    const update = vi.fn().mockImplementation(async (id: string, body: Record<string, unknown>) => ({ config: { ...agents.find((a) => a.id === id), ...body } }))
    const create = vi.fn().mockImplementation(async (body: Record<string, unknown>) => ({ config: { ...ag('new1', 'x'), ...body, id: 'new1' } }))
    setup(agents)
    useAgentsStore.setState({ update, create } as never)
    return { update, create }
  }

  it('failed load then Update sends no skills; Retry recovers', async () => {
    agentSkills.mockRejectedValueOnce(new Error('boom'))
    const { update } = withStore([ag('a', 'alpha')])
    expect(await screen.findByText(/Couldn't load this agent's skills: boom/)).toBeInTheDocument()
    expect(chip('s1')).toBeDisabled()
    await userEvent.click(updateBtn())
    await waitFor(() => expect(update).toHaveBeenCalled())
    expect(setSkills).not.toHaveBeenCalled()
    agentSkills.mockResolvedValue([sk('s1')])
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(chip('s1')).toBeEnabled())
  })

  it('Update during a slow load does not touch skills', async () => {
    const d = deferred<unknown[]>()
    agentSkills.mockReturnValue(d.promise)
    const { update } = withStore([ag('a', 'alpha')])
    expect(await screen.findByText(/Loading this agent's skills/)).toBeInTheDocument()
    expect(chip('s1')).toBeDisabled()
    await userEvent.click(updateBtn())
    await waitFor(() => expect(update).toHaveBeenCalled())
    expect(setSkills).not.toHaveBeenCalled()
    await act(async () => d.resolve([sk('s1')]))
    await waitFor(() => expect(chip('s1')).toBeEnabled())
  })

  it('quick double save sends skills once; unchanged skills are not resent', async () => {
    agentSkills.mockResolvedValue([sk('s1')])
    const { update } = withStore([ag('a', 'alpha')])
    const d = deferred<unknown>()
    update.mockImplementationOnce(async () => { await d.promise; return { config: ag('a', 'alpha') } })
    await waitFor(() => expect(chip('s1')).toBeEnabled())
    await userEvent.click(chip('s2'))
    await userEvent.click(updateBtn())
    // Saving: the button is relabelled/disabled; a second submit must still be ignored.
    fireEvent.click(screen.getByRole('button', { name: /sav/i }))
    await act(async () => d.resolve(undefined))
    await waitFor(() => expect(setSkills).toHaveBeenCalledTimes(1))
    expect(setSkills).toHaveBeenCalledWith('a', ['s1', 's2'])
    await waitFor(() => expect(updateBtn()).toBeEnabled())
    await userEvent.click(updateBtn())
    await waitFor(() => expect(update).toHaveBeenCalledTimes(2))
    expect(setSkills).toHaveBeenCalledTimes(1)
  })

  it('switching agents mid-load never applies the old agent response', async () => {
    const dA = deferred<unknown[]>()
    agentSkills.mockImplementation((id: string) => (id === 'a' ? dA.promise : Promise.resolve([sk('s2')])))
    const { update } = withStore([ag('a', 'alpha'), ag('b', 'beta')])
    await screen.findByText('Edit: alpha')
    await userEvent.click(screen.getByText('beta'))
    await screen.findByText('Edit: beta')
    await waitFor(() => expect(chip('s2')).toBeEnabled())
    await act(async () => dA.resolve([sk('s1')]))
    await userEvent.click(updateBtn())
    await waitFor(() => expect(update).toHaveBeenCalled())
    expect(setSkills).not.toHaveBeenCalled()
    await userEvent.click(chip('s1'))
    await userEvent.click(updateBtn())
    await waitFor(() => expect(setSkills).toHaveBeenCalledWith('b', ['s2', 's1']))
  })

  it('attach failure keeps picks and the next Update retries', async () => {
    withStore([ag('a', 'alpha')])
    await waitFor(() => expect(chip('s1')).toBeEnabled())
    setSkills.mockRejectedValueOnce(new Error('nope'))
    await userEvent.click(chip('s1'))
    await userEvent.click(updateBtn())
    expect(await screen.findByText(/attaching skills failed: nope/)).toBeInTheDocument()
    await waitFor(() => expect(updateBtn()).toBeEnabled())
    await userEvent.click(updateBtn())
    await waitFor(() => expect(setSkills).toHaveBeenCalledTimes(2))
    expect(setSkills).toHaveBeenLastCalledWith('a', ['s1'])
    await waitFor(() => expect(screen.queryByText(/attaching skills failed/)).not.toBeInTheDocument())
  })

  it('unchanged skills are not sent', async () => {
    agentSkills.mockResolvedValue([sk('s1')])
    const { update } = withStore([ag('a', 'alpha')])
    await waitFor(() => expect(chip('s1')).toBeEnabled())
    await userEvent.click(updateBtn())
    await waitFor(() => expect(update).toHaveBeenCalled())
    expect(setSkills).not.toHaveBeenCalled()
  })

  it('new agent with skills attaches them after create', async () => {
    const { create } = withStore([ag('a', 'alpha')])
    await screen.findByText('Edit: alpha')
    await userEvent.click(screen.getByRole('button', { name: '+ New' }))
    await screen.findByText('New Agent Config')
    await waitFor(() => expect(chip('s1')).toBeEnabled())
    await userEvent.type(screen.getByPlaceholderText('e.g. Code Agent'), 'fresh')
    await userEvent.click(chip('s1'))
    await userEvent.click(screen.getByRole('button', { name: /^create/i }))
    await waitFor(() => expect(create).toHaveBeenCalled())
    await waitFor(() => expect(setSkills).toHaveBeenCalledWith('new1', ['s1']))
  })
})
