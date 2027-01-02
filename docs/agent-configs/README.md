# Agent configs (live snapshot)

These files record the Claude agent configs that run this repository's own
pipeline on the project's ate board, as read from the board on 2027-01-02. One
YAML file per agent: labels, model, effort, limits, escalation ladder,
plugins and the full system prompt. Provider configs are referred to by
model (`opus`, `sonnet`, `haiku`) because their ids are per install. The
fallback provider `Agy` is the antigravity provider config (gemini-helium-high).

| File | Labels | Model | Effort |
|---|---|---|---|
| [planner-claude.yaml](planner-claude.yaml) | `plan` | opus (fallback: Agy) | default |
| [worker-claude.yaml](worker-claude.yaml) | `work` | sonnet (ladder: sonnet high, opus high) | default |
| [tester-claude.yaml](tester-claude.yaml) | `testing` | haiku (fallback: Agy) | default |
| [reviewer-claude.yaml](reviewer-claude.yaml) | `agent-review`, `pr-review` | sonnet (fallback: Agy) | high |
| [triage-claude.yaml](triage-claude.yaml) | `triage` | sonnet | low |
| [pr-fixer-claude.yaml](pr-fixer-claude.yaml) | `pr-fix` | sonnet (ladder: sonnet high) | medium |
| [lesson-distiller-claude.yaml](lesson-distiller-claude.yaml) | `distill` | sonnet | medium |

The disabled `qwen_code` agents on the board are not recorded here.

## Relation to the built-in templates

`frontend/src/lib/agentTemplates.ts` holds the templates offered under
Pipeline → Agents → Templates and by the Get started "staff the workflow"
button. Their prompts match these snapshots word for word. Other differences:

- The Reviewer template covers only `agent-review`; the live reviewer also
  takes `pr-review`, which only exists if you set up the review-only PR path.
- The Lesson distiller template is a plain agent on a `distill` label that
  writes proposed lessons into its task notes, for running from a weekly
  schedule. It is separate from the built-in lesson distill feature
  (`POST /repos/{id}/lessons/distill`, see [lessons.md](../lessons.md)),
  which stores `proposed` lessons directly.
- PR-fixer has no template: its prompt names this repo's Go/React gates and
  migration directory.

Templates copy the limits that don't depend on a provider (turns, timeout,
effort, session resume) but leave cost caps at 0, plugins empty, no
escalation ladder and no fallback providers, and keep review fan-out off (the
live reviewer has it on at 400 lines / 15 files), since those depend on the provider configs you pick.
`agentTemplates.test.ts` fails if a template prompt drifts from its snapshot.

## Keeping it in sync

When you change an agent on the board (Pipeline → Agents or the board MCP's
`update_agent`), update its YAML file here in the same PR as any template
change, and the template prompt if the change is generic.
