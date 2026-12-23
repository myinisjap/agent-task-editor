# Skills library

A provider-neutral library of [Agent Skills](https://agentskills.io): a folder
with a `SKILL.md` (YAML frontmatter with `name` and `description`, then
instructions) plus optional files such as scripts or references. Claude Code,
Codex CLI, Qwen Code and opencode all read this format, so one skill can serve
every provider (unlike Claude plugins, which are Claude-only).

Skills are **trusted admin config**: they are managed through the normal API
token only and are never reachable with the MCP sidecar's scoped tokens (run or
chat), so an agent cannot create or change skills.

## Storage

Skill folders live on disk under `SKILLS_DIR` (default `skills` in the `DB_PATH` directory, `/data/skills` in Docker; next to the
database / `UPLOAD_DIR`) as `<SKILLS_DIR>/<name>/SKILL.md` + files. Back this
directory up together with the database. The `skills` table indexes them
(`name` unique slug, `description` from frontmatter, `enabled`), and the join
tables `agent_config_skills` and `repo_skills` attach skills to agent configs
and repos.

## Validation

- `SKILL.md` must start with a `---` frontmatter block containing `name`
  (lowercase slug: `a-z`, `0-9`, single hyphens, max 64 chars) and
  `description` (non-empty, max 1024 chars).
- Zip uploads: max 1 MB (compressed and uncompressed), at most 200 files;
  `SKILL.md` at the zip root or inside a single top-level folder. Entries with
  `..` segments, absolute paths, backslashes, drive letters or symlinks reject
  the whole upload.

## Attaching skills

`PUT /agents/{id}/skills` and `PUT /repos/{id}/skills` replace the attached set
with `{"skill_ids": [...]}`. At run start the **union** of the agent config's
and the repo's *enabled* skills is used. See [api.md](api.md#skills).

## Materialization

At run start (new or reused worktree) each skill is copied into the directory
the run's provider scans, relative to the worktree root. The directories were
checked against the CLI versions pinned in `backend/Dockerfile`:

| Provider | Directory |
|---|---|
| `claude` | `.claude/skills/<name>/` |
| `codex_cli` | `.agents/skills/<name>/` |
| `qwen_code` | `.qwen/skills/<name>/` |
| `opencode` | `.opencode/skills/<name>/` |
| `antigravity` | `.agents/skills/<name>/` (unverified) |

- **Repo skills win.** If the worktree already contains that skill folder (the
  repo commits its own), it is left untouched and a log line is written.
  Folders we placed carry a `.ate-managed-skill` marker and are refreshed on
  the next run.
- **Never committed.** Each materialized path (`/.agents/skills/<name>/`, …) is
  appended to the repo's `.git/info/exclude` (shared by all its worktrees), so
  it never shows in `git status`, commits or PR diffs.
- Failures are logged and never fail the run.

Capability support per provider is tracked in
`frontend/src/lib/providerCapabilities.ts` (the "Skills library" row of the
[agents.md](agents.md) matrix).

## Managing skills in the UI

- **Settings → Skills** (`/settings/skills`): lists every skill with its
  description, an enabled toggle and where it is attached (agents and repos).
  Add a skill by pasting a SKILL.md or uploading a zip (max 1 MB); **View**
  shows SKILL.md and the file list; **Delete** asks for an in-page confirmation
  and also detaches the skill. The "attached to" data comes from the
  `agent_config_ids` / `repo_ids` fields on `GET /skills`.
- **Pipeline → Agents → agent config → Advanced → Skills**: attach skills to one
  agent. An amber note appears if the agent's provider has no skills support.
- **Repos → Edit → Skills**: attach skills repo-wide (every run on that repo).
  The create form has no picker; attach after creating the repo.

### Claude

Claude runs with `--bare`, which removes native skill discovery and the `Skill`
tool, so the skills are copied as above and also **listed in the system prompt**
(name, description, absolute `SKILL.md` path) with an instruction to read the
file with `Read` when it applies. Only skills that are enabled, attached to the
agent or repo, and really present in the worktree are listed. The list is
sent again on resumed runs, review passes and PR reviews. Descriptions are
flattened to one line, stripped of control characters and fence markers, cut to
200 characters, and the list is capped (20 entries / 4 KB). A skill that is
enabled but missing on disk is reported in the run log and not listed. Plugin
skills are not supported in task runs.
