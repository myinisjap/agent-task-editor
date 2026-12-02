# Agent configs (live snapshot)

These files record the Claude agent configs that run this repository's own
pipeline on the project's ate board, as read from the board on 2026-12-02. One
YAML file per agent: labels, model, effort, limits, escalation ladder,
plugins and the full system prompt. Provider configs are referred to by
model (`opus`, `sonnet`, `haiku`) because their ids are per install.

| File | Labels | Model | Effort |
|---|---|---|---|
| [planner-claude.yaml](planner-claude.yaml) | `plan` | opus | default |
| [worker-claude.yaml](worker-claude.yaml) | `work` | sonnet (ladder: sonnet high, opus high) | default |
| [tester-claude.yaml](tester-claude.yaml) | `testing` | haiku | default |
| [reviewer-claude.yaml](reviewer-claude.yaml) | `agent-review`, `pr-review` | sonnet | high |
| [triage-claude.yaml](triage-claude.yaml) | `triage` | sonnet | low |
| [pr-fixer-claude.yaml](pr-fixer-claude.yaml) | `pr-fix` | sonnet (ladder: sonnet high) | medium |
| [lesson-distiller-claude.yaml](lesson-distiller-claude.yaml) | `distill` | sonnet | medium |

The disabled `qwen_code` agents on the board are not recorded here.

## Relation to the built-in templates

`frontend/src/lib/agentTemplates.ts` holds the templates offered under
Pipeline → Agents → Templates and by the Get started "staff the workflow"
button. Their prompts are taken from these snapshots, with two differences:

- The Reviewer template adds a final step asking for a `store_info` summary
  under **Changed**, **Risks**, **Verified** and **Not checked**, which the
  [review brief](../workflows.md#review-brief) shows (see
  [mcp-tools.md](../mcp-tools.md#store_info)).
- PR-fixer has no template: its prompt names this repo's Go/React gates and
  migration directory.

Templates copy the limits that don't depend on a provider (turns, timeout,
effort, session resume) but leave cost caps at 0, plugins empty and no
escalation ladder, since those depend on the provider configs you pick.
`agentTemplates.test.ts` fails if a template prompt drifts from its snapshot.

## Keeping it in sync

When you change an agent on the board (Pipeline → Agents or the board MCP's
`update_agent`), update its YAML file here in the same PR as any template
change, and the template prompt if the change is generic.
