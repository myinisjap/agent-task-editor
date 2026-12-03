# Spike: Codex live output and rate-limit reset times

**Status: inconclusive. The Codex CLI is installed but not logged in, so no live run was possible.**

## Environment
- `codex --version`: `codex-cli 0.163.0` (at `/usr/local/bin/codex`)
- `codex login status`: `Not logged in`
- Date: 2026-05 (epoch 1796276039 at the time of the check)

Per the task instructions, no live run was attempted without a login. Nothing was spent.

## What was checked
- `codex debug --help` lists only `models`, `app-server` and `prompt-input`. None of them shows plan or limit info. `codex debug models` renders the model catalog, and the other two are for debugging.
- `codex login status` only reports login state (here: not logged in).

## Not observed (needs a logged-in run)
- Raw `codex exec --json` stdout events and the `thread_id`.
- Whether rollout `event_msg` `token_count` lines carry `rate_limits` (`primary`/`secondary`, `used_percent`, `window_minutes`, `resets_at`), and whether `resets_at` is epoch seconds or relative.
- Whether `turn.failed` or `error` events carry a structured kind (`codex_error_info`, `usageLimitExceeded`).

## Implications for ate
`backend/internal/agent/providers/codex_rollout.go` already parses `token_count` events, but only `info.total`. If a logged-in run shows `payload.rate_limits`, a follow-up could read it and feed `agent_rate_limits.blocked_until`. This is unverified.

## To finish the spike
1. Run `codex login`.
2. In a scratch dir, run `codex exec --json --skip-git-repo-check "Reply with the word ok"`.
3. Run `grep '"token_count"' $CODEX_HOME/sessions/**/rollout-*-<thread_id>.jsonl`.
4. Redact secrets, then paste the results here.
