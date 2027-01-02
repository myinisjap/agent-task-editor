### Changed

- **Built-in Tester, Worker and Planner templates updated.** The Tester now checks that each changed behaviour has a test that would catch a revert, and tries the change, instead of re-running the full suite. The Worker commits its work before finishing. The Planner asks for a changelog entry in whatever way the repo describes, not only in `CHANGELOG.md`.
