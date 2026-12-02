import { describe, expect, it } from 'vitest'
import { TEMPLATES } from './agentTemplates'
import planner from '../../../docs/agent-configs/planner-claude.yaml?raw'
import worker from '../../../docs/agent-configs/worker-claude.yaml?raw'
import tester from '../../../docs/agent-configs/tester-claude.yaml?raw'
import reviewer from '../../../docs/agent-configs/reviewer-claude.yaml?raw'
import triage from '../../../docs/agent-configs/triage-claude.yaml?raw'
import distiller from '../../../docs/agent-configs/lesson-distiller-claude.yaml?raw'

// Reads the `system_prompt: |-` block scalar that ends each snapshot file
// (docs/agent-configs/README.md): every following line, minus its 2-space indent.
function snapshotPrompt(yaml: string): string {
  const lines = yaml.split('\n')
  const start = lines.findIndex((l) => l === 'system_prompt: |-')
  expect(start).toBeGreaterThan(-1)
  const body = lines.slice(start + 1)
  while (body.length && body[body.length - 1] === '') body.pop()
  return body.map((l) => l.replace(/^ {2}/, '')).join('\n')
}

// The Reviewer template adds a store_info step the review brief shows.
const REVIEWER_EXTRA =
  '\n6. Before signalling, call mcp__task-editor__store_info with exactly four headings: **Changed**, **Risks**, **Verified**, **Not checked** (one or two bullets each).'

const CASES: Array<[string, string, string]> = [
  ['Planner', planner, ''],
  ['Worker', worker, ''],
  ['Tester', tester, ''],
  ['Reviewer', reviewer, REVIEWER_EXTRA],
  ['Triage', triage, ''],
  ['Lesson distiller', distiller, ''],
]

describe('agent templates match docs/agent-configs snapshots', () => {
  it.each(CASES)('%s prompt', (name, yaml, extra) => {
    const t = TEMPLATES.find((x) => x.name === name)
    expect(t).toBeDefined()
    expect(t!.system_prompt).toBe(snapshotPrompt(yaml) + extra)
  })

  it('covers every template', () => {
    expect(TEMPLATES.map((t) => t.name).sort()).toEqual(CASES.map((c) => c[0]).sort())
  })
})
