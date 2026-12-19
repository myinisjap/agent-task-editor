import { useEffect, useState } from 'react'
import { api, type AgentGitHubSettings } from '../../api/client'
import { errMessage } from '../../lib/errMessage'

/**
 * Toggle for handing agents (chat sessions and headless runs) the server's
 * GitHub token as GH_TOKEN, so `gh` and `git push` work for them.
 */
export default function AgentGitHubSection() {
  const [settings, setSettings] = useState<AgentGitHubSettings | null>(null)
  const [error, setError] = useState('')

  useEffect(() => {
    api.agentGitHub
      .get()
      .then(setSettings)
      .catch((e) => setError(errMessage(e)))
  }, [])

  async function save(enabled: boolean) {
    setError('')
    try {
      setSettings(await api.agentGitHub.update({ enabled }))
    } catch (e) {
      setError(errMessage(e))
    }
  }

  if (!settings) return error ? <p className="text-xs text-danger">{error}</p> : null

  return (
    <section className="mt-8 flex flex-col gap-3" data-testid="agent-github-settings">
      <h2 className="text-sm font-semibold text-fg">Agent GitHub access</h2>
      <label className="flex items-center gap-2 text-sm text-fg">
        <input type="checkbox" checked={settings.enabled} onChange={(e) => save(e.target.checked)} />
        Give agents GitHub access (gh / git push) in chat sessions and runs
      </label>
      <p className="text-xs text-fg-muted">
        Passes the server&apos;s GitHub token to the agent as GH_TOKEN. Agents still can&apos;t read the server&apos;s gh
        config, DB or API token.
      </p>
      {!settings.token_available && (
        <p className="text-xs text-warning" data-testid="agent-github-no-token">
          No GitHub token found: set GH_TOKEN/GITHUB_TOKEN or mount ~/.config/gh.
        </p>
      )}
      {error && <p className="text-xs text-danger">{error}</p>}
    </section>
  )
}
