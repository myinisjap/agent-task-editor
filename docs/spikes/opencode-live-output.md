# Spike: does `opencode --continue` resume another worktree's session?

Date: 2026-12-03 (system clock). opencode version: `1.19.1`.

## Question
ate's opencode chat terminal runs `opencode --continue` (`backend/internal/agent/terminal.go`), described as cwd/project-scoped. Could it resume a headless session from a different worktree of the same repo?

## Setup and commands
Scratch repo in a temp dir with one empty commit and worktrees `wt-a`, `wt-b` (`git worktree add ../wt-a`, `../wt-b`).

Model calls could not succeed: `opencode auth list` shows 0 credentials (only `GITHUB_TOKEN` from the environment), and Copilot rejects it with "Personal Access Tokens are not supported for this endpoint". opencode still creates a session before the API error, so session scoping could be tested with no spend. The reply text could not be checked.

```
(wt-a) opencode run --format json --title spike-a -- "reply with A"   -> ses_dc58fae70ffeaSJOp7BRWombTV
(wt-b) opencode run --format json --title spike-b -- "reply with B"   -> ses_dc58fa2aaffeaqnvt70j3YWeXW
opencode session list [--format json]   (run from wt-a, wt-b and main)
(wt-a) opencode run --continue --format json -- "which letter?"
(main) opencode run --continue --format json -- "which letter?"
```

## Results
- `opencode session list` gives the same output from wt-a, wt-b and main. It lists both spike-a and spike-b. The JSON has a per-session `directory` (`.../wt-a`, `.../wt-b`). So listing is per repo/project (the worktrees share a project), and each session records its own worktree directory.
- `--continue` from wt-a resumed `ses_dc58fae7...` (spike-a, wt-a's own session). wt-b's session was more recent, so it was not picked.
- `--continue` from main created a new session (`ses_dc58f7084...`). It did not pick a worktree's session.

## Answers
(a) Sessions are listed per project (shared across worktrees), but each carries its own directory.
(b) `--continue` selected the session whose directory matches the cwd, not the most recent one across the project.

## Implication for ate
The "cwd-scoped" claim holds for `--continue` in opencode 1.19.1. A chat terminal opened in a task worktree should resume that worktree's own session, not another task's. Recommendation only, with no code change: if a task worktree can hold several sessions, `--continue` resumes only the latest one in that directory. If exact targeting matters, pass `--session <id>` using the sessionID from the headless run's JSON events.

## Caveats
- Behaviour is specific to 1.19.1. Directory matching may change.
- Only one session per directory was tested, so how "latest" is chosen within one directory was not examined.
- wt-b ran last, which would have biased results toward wt-b, and the result did not favour it.
- Sessions were errored runs (no model reply). Successful runs may differ in ordering, though scoping is unlikely to.
- Spike sessions were deleted and the temp dir removed.
