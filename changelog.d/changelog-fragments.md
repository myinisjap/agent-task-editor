### Changed

- **Changelog entries are now one file per change.** Add `changelog.d/<slug>.md` instead of editing `CHANGELOG.md`; the Prepare Release workflow joins fragments into `[Unreleased]`, and CI validates them (`scripts/changelog-fragments.sh --check`).
