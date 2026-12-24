// Reads the workflow YAML (the text exported by GET /workflows/{id}/export.yaml
// and accepted by PUT /workflows/{id}/yaml) into the few fields the client-side
// reachability check needs. It uses a real YAML parser, so anything the server
// exports parses here too: nested autonomy lists, block scalars, comments,
// flow collections, anchors.
//
// It is NOT the judge of the document. The server (gopkg.in/yaml.v3 plus the
// workflow rules) decides what saves. Callers must treat a throw from here as
// "could not check", send the text anyway and show the server's answer.

import YAML from 'yaml'

export type ParsedWorkflowLabel = {
  name: string
  sortOrder: number
  isTerminal: boolean
  agentIgnore: boolean
}

export type ParsedWorkflowTransition = {
  from: string
  to: string
  /** `agent`, `human` or `both`; undefined when the YAML omits it. */
  trigger?: string
}

export type ParsedWorkflow = {
  name: string
  labels: ParsedWorkflowLabel[]
  transitions: ParsedWorkflowTransition[]
}

const isRecord = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)

const str = (v: unknown): string => (v === null || v === undefined ? '' : String(v))

/** Parse workflow YAML. Throws when the text is not valid YAML or not a mapping. */
export function parseWorkflowYaml(text: string): ParsedWorkflow {
  const doc: unknown = YAML.parse(text)
  if (!isRecord(doc)) throw new Error('Workflow YAML must be a mapping with name, labels and transitions.')
  const labels = Array.isArray(doc.labels) ? doc.labels : []
  const transitions = Array.isArray(doc.transitions) ? doc.transitions : []
  return {
    name: str(doc.name),
    labels: labels.filter(isRecord).map((l, i) => ({
      name: str(l.name),
      sortOrder: typeof l.sort_order === 'number' ? l.sort_order : i,
      isTerminal: l.is_terminal === true,
      agentIgnore: l.agent_ignore === true,
    })),
    transitions: transitions.filter(isRecord).map((t) => ({
      from: str(t.from),
      to: str(t.to),
      ...(t.trigger === undefined || t.trigger === null ? {} : { trigger: str(t.trigger) }),
    })),
  }
}

/**
 * Prefix a server YAML error with its line ("Line 5: ..."). The server's
 * yaml.v3 messages carry "line N"; messages without one are returned as is.
 */
export function withYamlLine(message: string): string {
  const m = /line (\d+)/.exec(message)
  return m ? `Line ${m[1]}: ${message}` : message
}
