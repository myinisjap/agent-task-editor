# Changelog fragments

Each change adds its own file here instead of editing `CHANGELOG.md`, so
parallel branches don't conflict.

- Name: `changelog.d/<branch-or-task-slug>.md` (unique per change).
- Content: the same markdown used under `[Unreleased]`: one or more
  `### Added` / `### Changed` / `### Deprecated` / `### Removed` / `### Fixed` /
  `### Security` headings, each followed by bullets. The first non-blank line
  must be a `### ` heading; `#` and `##` headings are rejected.

Example (`changelog.d/faster-board.md`):

```markdown
### Changed

- **Board loads faster.** Summary requests skip task descriptions.
```

The "Prepare Release" workflow runs `scripts/changelog-fragments.sh`, which
appends fragments to `[Unreleased]` in filename order and deletes them.

- Validate locally: `scripts/changelog-fragments.sh --check` (CI runs it as the
  `changelog-fragments` check).
- Hotfix tag by hand: run `scripts/changelog-fragments.sh`, commit, then edit
  and tag.

This README is never treated as a fragment.
