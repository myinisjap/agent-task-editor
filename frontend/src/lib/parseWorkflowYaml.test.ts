import { describe, it, expect } from 'vitest'
import { parseWorkflowYaml, withYamlLine } from './parseWorkflowYaml'
import { validateWorkflow } from './validateWorkflow'

// Shapes the server exports (see backend handlers/workflow_yaml_test.go round-trip tests).
export const EXPORTED_ASK_ON_FLAGS = `name: Gated
labels:
  - name: not_ready
    color: '#111111'
    sort_order: 0
    agent_ignore: true
  - name: review
    color: '#222222'
    sort_order: 1
    verify_mode: custom
    verify_command: |
      make lint
      make test
    autonomy:
      mode: on_flags
      ask_on:
        - migration
        - dependencies
  - name: auto-gate
    color: '#333333'
    sort_order: 2
    autonomy:
      mode: auto
  - name: done
    color: '#444444'
    sort_order: 3
    is_terminal: true
transitions:
  - from: not_ready
    to: review
    trigger: agent
  - from: review
    to: auto-gate
    trigger: human
    path: success
  - from: auto-gate
    to: done
    trigger: human
    path: success
`

describe('parseWorkflowYaml', () => {
  it('parses name, labels and transitions', () => {
    const wf = parseWorkflowYaml(EXPORTED_ASK_ON_FLAGS)
    expect(wf.name).toBe('Gated')
    expect(wf.labels.map((l) => l.name)).toEqual(['not_ready', 'review', 'auto-gate', 'done'])
    expect(wf.labels[0]).toEqual({ name: 'not_ready', sortOrder: 0, isTerminal: false, agentIgnore: true })
    expect(wf.labels[3].isTerminal).toBe(true)
    expect(wf.transitions[1]).toEqual({ from: 'review', to: 'auto-gate', trigger: 'human' })
  })

  it('accepts Ask on flags lists, auto mode, multi-line verify commands and comments', () => {
    const withComments = `# my workflow\n${EXPORTED_ASK_ON_FLAGS.replace('    sort_order: 1\n', '    sort_order: 1 # second\n')}`
    for (const text of [EXPORTED_ASK_ON_FLAGS, withComments]) {
      expect(validateWorkflow(parseWorkflowYaml(text))).toEqual([])
    }
  })

  it('handles CRLF and flow style', () => {
    const wf = parseWorkflowYaml('name: "My Flow"\r\nlabels:\r\n  - {name: start, sort_order: 0}\r\n')
    expect(wf.name).toBe('My Flow')
    expect(wf.labels[0].name).toBe('start')
  })

  it('throws on invalid YAML and on non-mapping documents', () => {
    expect(() => parseWorkflowYaml('name: [unclosed')).toThrow()
    expect(() => parseWorkflowYaml('- a\n- b\n')).toThrow(/mapping/)
    expect(() => parseWorkflowYaml('')).toThrow(/mapping/)
  })
})

describe('withYamlLine', () => {
  it('prefixes the line number the server reported', () => {
    expect(withYamlLine('invalid yaml: yaml: line 5: mapping values are not allowed')).toBe('Line 5: invalid yaml: yaml: line 5: mapping values are not allowed')
    expect(withYamlLine('unmarshal errors:\n  line 3: cannot unmarshal')).toMatch(/^Line 3: /)
  })
  it('leaves messages without a line alone', () => {
    expect(withYamlLine('workflow must have at least one label')).toBe('workflow must have at least one label')
  })
})
