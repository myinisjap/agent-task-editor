# Spike: live Claude CLI output for `--max-budget-usd` and `--json-schema`

Date: 2026-12-03 (sandbox clock)
`claude --version`: `2.1.325 (Claude Code)`
Model: `--model haiku` (reported as `claude-haiku-5-5`). The CLI was already logged in. Total spend was under $0.001.

All runs used a scratch temp dir containing `a.txt` (2 lines) and `b.txt` (1 line). Stdout, stderr and the exit code were captured separately. Every run printed this on stderr: `Warning: no stdin data received in 3s, proceeding without it. ... redirect stdin explicitly: < /dev/null`. Pass `< /dev/null` when spawning.

## `--max-budget-usd`

`--help` says "Maximum dollar amount to spend on API calls (only works with --print)".

Commands:

```
claude -p "List the files in this directory and count the lines in each" --output-format stream-json --verbose --model haiku --max-turns 2 --max-budget-usd <cap>
```

| | cap `0.001` | cap `0.0001` |
|---|---|---|
| cap hit? | No. The run finished normally. | Yes |
| `result` event present | yes | yes (the last line) |
| `subtype` | `success` | `error_max_budget_usd` |
| `is_error` | false | **true** |
| `terminal_reason` | `completed` | `budget_exhausted` |
| `errors` | none | `["Reached maximum budget ($0.0001)"]` |
| `total_cost_usd` | 0.000436115 | 0.00025263 |
| `num_turns` | 2 | 2 |
| exit code | 0 | **1** |
| stderr | stdin warning only | stdin warning only |

The `0.001` cap was higher than this trivial run's real cost, so it was not hit. The `0.0001` cap was hit, but `total_cost_usd` (0.00025) ended above the cap. Cost is evidently checked between turns or API calls, so the cap can be overshot.

Raw final events, cap `0.0001`. The long `assistant` text and `modelUsage` content is trimmed, and the `usage` object is shortened:

```jsonl
{"type":"assistant","message":{"model":"claude-haiku-5-5","role":"assistant","content":[{"type":"thinking","thinking":"","signature":"..."}]}}
{"type":"assistant","message":{"model":"claude-haiku-5-5","role":"assistant","content":[{"type":"text","text":"The directory contains six files and no subdirectories: ..."}]}}
{"type":"result","subtype":"error_max_budget_usd","is_error":true,"num_turns":2,"stop_reason":"end_turn","terminal_reason":"budget_exhausted","errors":["Reached maximum budget ($0.0001)"],"total_cost_usd":0.00025263,"duration_ms":3106,"duration_api_ms":1402,"usage":{"input_tokens":4,"cache_creation_input_tokens":0,"cache_read_input_tokens":1614,"output_tokens":104},"permission_denials":[],"session_id":"0e2b7273-c8a7-44b2-a376-2b0f5d66c98c","uuid":"3c534edf-017c-4e6b-a823-9ab608c56884"}
```

Raw `result` event, cap `0.001` (success). The `usage` and `modelUsage` content is trimmed:

```jsonl
{"type":"result","subtype":"success","is_error":false,"num_turns":2,"stop_reason":"end_turn","terminal_reason":"completed","total_cost_usd":0.000436115,"usage":{"input_tokens":6,"cache_creation_input_tokens":1971,"cache_read_input_tokens":1614,"output_tokens":346},"result":"The directory contains 4 files: ...","session_id":"321964ff-fe8e-4c54-bda9-13d62a043a5c"}
```

### Implications for ATE
- Hitting the cap still gives a well-formed `result` event with `total_cost_usd` and `usage`. A stream parser that reads `result` would record cost correctly.
- The run is clearly an error: `is_error:true`, subtype `error_max_budget_usd` and exit code 1. The dispatcher must not treat it like a normal success. It should map this subtype to a distinct "budget exhausted" failure. Today a non-zero exit would probably show up as a generic CLI failure.
- Any partial work (tool calls already made) is not rolled back.
- The cap is a soft limit, not a hard one.

## `--json-schema`

`--help` says "JSON Schema for structured output validation (only works with --print)". It takes the schema as an inline JSON string.

```
claude -p "Reply with outcome ok" --output-format stream-json --verbose --model haiku --max-turns 2 --json-schema '{"type":"object","properties":{"outcome":{"type":"string"}},"required":["outcome"]}'
```

Result: exit 0, `subtype:"success"`, `is_error:false`, `num_turns:2`, `total_cost_usd:0.0002384`, and stderr held only the stdin warning.

The payload appears in two places:
1. An `assistant` event with a `tool_use` content block named `StructuredOutput`. The validated object is in `message.content[].input`.
2. The final `result` event, in the `structured_output` field as a real JSON object. The `result` field also holds the same JSON as a string.

Raw lines (trimmed):

```jsonl
{"type":"assistant","message":{"model":"claude-haiku-5-5","role":"assistant","content":[{"type":"tool_use","id":"toolu_01GSCdcTpu1iSz8t2sJGy6Eq","name":"StructuredOutput","input":{"outcome":"ok"},"caller":{"type":"direct"}}]},"session_id":"1f1296c7-d1fc-42d1-a89b-f328886692a1"}
{"type":"result","subtype":"success","is_error":false,"num_turns":2,"stop_reason":"tool_use","terminal_reason":"completed","total_cost_usd":0.0002384,"result":"{\"outcome\":\"ok\"}","structured_output":{"outcome":"ok"},"session_id":"1f1296c7-d1fc-42d1-a89b-f328886692a1"}
```

### Implications for ATE
- `result.structured_output` is a machine-readable object. It could carry or replace the outcome that the agent currently reports through `signal_complete`. For example, the schema could be `{"outcome":{"enum":["success","failure"]},"summary":{"type":"string"}}`.
- The schema is enforced through a synthetic `StructuredOutput` tool. That adds a tool call and a turn: this run had `num_turns:2`. `--max-turns` budgets must allow for it.
- Not tested: what happens when the model fails to produce valid output (retries, error subtype). Check this before relying on the flag.
- Not tested: combining the flag with an agent doing real tool work.

## Caveats
- `--max-turns` is not listed in `claude --help`, but the CLI accepted it with `-p`. It was not exercised to the point of triggering `error_max_turns`.
- Each result comes from a single run. Costs and the exact overshoot will vary.
- Event shapes are from CLI 2.1.325 and may change.
