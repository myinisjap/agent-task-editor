// Editor round trip over the seeded workflows. Order when seeds or the editor
// change (see backend/internal/api/handlers/workflows_roundtrip_test.go):
//   1. Go: UPDATE_GOLDEN=1 go test ./internal/api/handlers -run TestSeededWorkflows_Golden
//   2. here: npx vitest run -u src/lib/workflowEdit.roundtrip.test.ts
//   3. Go: go test ./internal/api/handlers -run TestSeededWorkflows_EditorRoundTrip
import { describe, it, expect } from 'vitest'
import type { Workflow } from '../api/client'
import golden from './__fixtures__/seeded-workflows.json'
import {
  draftFromWorkflow,
  draftToWorkflow,
  serializeDraft,
  updateLabel,
  validateDraft,
} from './workflowEdit'

const workflows = golden as unknown as Workflow[]
const slug = (name: string) => name.toLowerCase().replace(/ /g, '-')

describe('editor round trip over seeded workflows', () => {
  it('has the three seeded workflows', () => {
    expect(workflows.map((w) => w.name).sort()).toEqual(['Default', 'Design', 'PR review'])
  })

  describe.each(workflows.map((w) => [w.name, w] as const))('%s', (name, wf) => {
    it('serialises the editor save body (one colour changed)', async () => {
      const draft = draftFromWorkflow(wf)
      expect(validateDraft(draft)).toEqual([])
      const edited = updateLabel(draft, draft.labels[0].name, { color: '#123456' })
      const body = JSON.stringify(JSON.parse(serializeDraft(edited)), null, 2) + '\n'
      await expect(body).toMatchFileSnapshot(`./__fixtures__/editor-save/${slug(name)}.json`)
    })

    it('draftToWorkflow(draftFromWorkflow(wf)) keeps every non-id field', () => {
      const back = draftToWorkflow(draftFromWorkflow(wf), wf)
      const strip = (w: Workflow) => ({
        ...w,
        labels: w.labels.map(({ id: _i, workflow_id: _w, ...l }) => l),
        transitions: w.transitions.map(({ id: _i, workflow_id: _w, ...t }) => t),
      })
      expect(strip(back)).toEqual(strip(wf))
    })
  })
})

describe('field carry guard', () => {
  // Every field set to a non-default value: when a field is added to the schema
  // and the editor does not carry it, the compile-time guard in workflowEdit.ts
  // fails; this checks the runtime emits what the draft carries.
  const full = {
    id: 'w', name: 'Full', description: 'desc', created_at: 'c', updated_at: 'u', is_default: false,
    kind: 'design', design_target_workflow_id: 'tw', design_target_label: 'tl', design_save_path: 'p/{slug}/',
    labels: [
      {
        id: 'l', workflow_id: 'w', name: 'a', display_name: 'A', color: '#111111', sort_order: 0,
        agent_ignore: 1, is_terminal: 0, create_pr: 1, wip_limit: 2, wip_limit_hard: 1,
        verify_mode: 'custom', verify_command: 'make', pr_feedback_label: 'b', design_gate: 1, autonomy: null,
      },
      {
        id: 'm', workflow_id: 'w', name: 'b', display_name: '', color: '#222222', sort_order: 1,
        agent_ignore: 0, is_terminal: 1, create_pr: 0, wip_limit_hard: 0, verify_mode: 'inherit', verify_command: '',
      },
    ],
    transitions: [
      { id: 't', workflow_id: 'w', from_label: 'a', to_label: 'b', trigger_type: 'human', agent_config_id: 'ag', path: 'success' },
    ],
  } as unknown as Required<Workflow>

  it('serializeDraft emits a key for every carried field', () => {
    const doc = JSON.parse(serializeDraft(draftFromWorkflow(full)))
    expect(Object.keys(doc).sort()).toEqual(
      ['description', 'design_save_path', 'design_target_label', 'design_target_workflow', 'kind', 'labels', 'name', 'transitions'],
    )
    expect(Object.keys(doc.labels[0]).sort()).toEqual(
      ['agent_ignore', 'color', 'create_pr', 'design_gate', 'display_name', 'name', 'pr_feedback_label', 'sort_order',
        'verify_command', 'verify_mode', 'wip_limit', 'wip_limit_hard'].sort(),
    )
    expect(Object.keys(doc.transitions[0]).sort()).toEqual(['agent_config', 'from', 'path', 'to', 'trigger'])
  })
})
