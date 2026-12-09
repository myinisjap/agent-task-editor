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

const CASES: Array<[string, string]> = [
  ['Planner', planner],
  ['Worker', worker],
  ['Tester', tester],
  ['Reviewer', reviewer],
  ['Triage', triage],
  ['Lesson distiller', distiller],
]

// Design templates get docs/agent-configs snapshots once they run on the
// project's own board (docs/designs/design-workflow/spec.md section 6).
const NO_SNAPSHOT_YET = ['Designer', 'Design critic']

describe('agent templates match docs/agent-configs snapshots', () => {
  it.each(CASES)('%s prompt', (name, yaml) => {
    const t = TEMPLATES.find((x) => x.name === name)
    expect(t).toBeDefined()
    expect(t!.system_prompt).toBe(snapshotPrompt(yaml))
  })

  it('covers every template', () => {
    expect(TEMPLATES.map((t) => t.name).filter((n) => !NO_SNAPSHOT_YET.includes(n)).sort()).toEqual(
      CASES.map((c) => c[0]).sort(),
    )
  })

  it('design templates carry their contract wording', () => {
    const designer = TEMPLATES.find((t) => t.name === 'Designer')!
    expect(designer.system_prompt).toContain('DESIGN OUTPUT CONTRACT')
    expect(designer.system_prompt).toContain('REFERENCE DESIGN')
    const critic = TEMPLATES.find((t) => t.name === 'Design critic')!
    expect(critic.system_prompt).toContain('store_info')
    expect(designer.system_prompt).toContain('one task per repo')
    expect(designer.system_prompt).toContain('depends_on')
    expect(designer.system_prompt).toContain('also_touches')
    expect(critic.system_prompt).toContain('could have been split')
  })
})
