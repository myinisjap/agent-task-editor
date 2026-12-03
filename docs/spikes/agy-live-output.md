# Spike: live `agy` output shapes

Captured against a real, logged-in agy. No production code changed; the last section lists follow-ups.

## Environment
- `agy --version`: **1.5.21** (the task text said 1.5.22; the installed one is 1.5.21)
- Date: 2026-12-03, Linux 6.8.0-139-generic
- Every call ran in a scratch temp dir with `AGY_CLI_DISABLE_AUTO_UPDATE=true`. No `--settings`.
- The login was present, so the runs worked.

## 1. stream-json

Command: `agy -p "Create a file hello.txt containing hi, then reply done" --output-format stream-json --dangerously-skip-permissions --add-dir <tmpdir>`

Raw stdout. `init.tools` is trimmed to 3 of 60 names and `<TMPDIR>` replaces the temp path. Nothing else is edited.

```jsonl
{"event":"init","conversation_id":"4517886c-2b2a-4a75-ae55-1dfc7a689bb9","init":{"cwd":"<TMPDIR>","tools":["ask_custom_permission","ask_permission","ask_question","...57 more elided"],"permission_mode":"always-proceed"}}
{"event":"step_update","step_update":{"conversation_id":"4517886c-2b2a-4a75-ae55-1dfc7a689bb9","step_index":0,"state":"DONE","step_type":"user_input"}}
{"event":"step_update","step_update":{"conversation_id":"4517886c-2b2a-4a75-ae55-1dfc7a689bb9","step_index":1,"state":"DONE","step_type":"agent_response","duration_seconds":2.235202647,"usage":{"input_tokens":9983,"output_tokens":120,"thinking_tokens":75,"cache_read_tokens":0,"total_tokens":10103}}}
{"event":"step_update","step_update":{"conversation_id":"4517886c-2b2a-4a75-ae55-1dfc7a689bb9","step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"write_file","tool_info":{"name":"write_file","parameters":{"Path":"<TMPDIR>/hello.txt"}}}}
{"event":"step_update","step_update":{"conversation_id":"4517886c-2b2a-4a75-ae55-1dfc7a689bb9","step_index":2,"state":"DONE","step_type":"tool","tool_name":"write_file","duration_seconds":0.513153253,"tool_info":{"name":"write_file","parameters":{"Path":"<TMPDIR>/hello.txt"}}}}
{"event":"step_update","step_update":{"conversation_id":"4517886c-2b2a-4a75-ae55-1dfc7a689bb9","step_index":3,"state":"ACTIVE","step_type":"agent_response","text_delta":"done"}}
{"event":"step_update","step_update":{"conversation_id":"4517886c-2b2a-4a75-ae55-1dfc7a689bb9","step_index":3,"state":"DONE","step_type":"agent_response","text_delta":"\n","duration_seconds":2.405920577,"usage":{"input_tokens":2242,"output_tokens":149,"thinking_tokens":147,"cache_read_tokens":7934,"total_tokens":2391}}}
{"event":"result","result":{"conversation_id":"4517886c-2b2a-4a75-ae55-1dfc7a689bb9","status":"SUCCESS","response":"done\n","duration_seconds":5.024147945,"num_turns":1,"usage":{"input_tokens":12225,"output_tokens":269,"thinking_tokens":222,"cache_read_tokens":7934,"total_tokens":12494}}}
```

stderr was empty. `hello.txt` was created and contains `hi`.

### Field analysis
Every line is `{"event": "<type>", "<type>": {...}}`. The discriminator key is **`event`** (not `type`). The payload is **nested under a key named after the event**.

- **`init`**: `event`, `conversation_id` (top level), `init`. `init` holds `cwd`, `tools` (array of strings) and `permission_mode` (`always-proceed`). There is no model field.
- **`step_update`**: nested under `step_update`. Keys: `conversation_id`, `step_index` (int), `state`, `step_type`. Optional keys: `duration_seconds`, `usage`, `text_delta`, `tool_name`, `tool_info`.
  - The status field is **`state`** (not `status`). Values seen: `ACTIVE`, `DONE`.
  - `step_type` values seen: `user_input`, `agent_response`, `tool`, and `system_message` (resume only).
  - Tool step (file write): `step_type:"tool"`, `tool_name:"write_file"`, `tool_info:{name, parameters:{Path}}`. It is sent twice: `ACTIVE`, then `DONE` with `duration_seconds`.
  - Text steps: `step_type:"agent_response"`, text in **`text_delta`**. The `ACTIVE` event carries the text (`done`). The `DONE` event carries `text_delta:"\n"` and per-step `usage`.
  - `user_input` has no text.
  - Per-step `usage` keys: `input_tokens, output_tokens, thinking_tokens, cache_read_tokens, total_tokens`.
- **`result`**: confirmed nested as `result.{...}`. Keys: `conversation_id`, `status` (`SUCCESS`), `response` (full final text), `duration_seconds`, `num_turns`, `usage{input_tokens, output_tokens, thinking_tokens, cache_read_tokens, total_tokens}`. `finished_reason` did not appear on success.

## 2. `agy --output-format json models`

"Fetching available models..." goes to **stderr**. Stdout is only this JSON:

```json
{"conversation_id":"","status":"SUCCESS","response":"gemini-4-hydrogen-high\tGemini 4 Hydrogen (High)\ngemini-4-hydrogen-xhigh\tGemini 4 Hydrogen (XHigh)\ngemini-4-hydrogen-medium\tGemini 4 Hydrogen (Medium)\ngemini-4-hydrogen-low\tGemini 4 Hydrogen (Low)\n","duration_seconds":0,"num_turns":0,"usage":{"input_tokens":0,"output_tokens":0,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":0},"command":{"name":"models","data":{"models":[{"id":"gemini-4-hydrogen-high","label":"Gemini 4 Hydrogen (High)"},{"id":"gemini-4-hydrogen-xhigh","label":"Gemini 4 Hydrogen (XHigh)"},{"id":"gemini-4-hydrogen-medium","label":"Gemini 4 Hydrogen (Medium)"},{"id":"gemini-4-hydrogen-low","label":"Gemini 4 Hydrogen (Low)"}]}}}
```

Structure: a result-style envelope (`conversation_id, status, response, duration_seconds, num_turns, usage`) plus `command.{name, data.models[]}`. Each model is `{id,label}`. There is no default flag and no top-level `models` key. `response` is a tab-separated text version of the same list.

## 3. Credential files under `~/.gemini/` (names only)
- `config/{.migrated, config.json, mcp_config.json, projects/default-cli-project.json}`
- `antigravity-cli/antigravity-oauth-token`
- `antigravity-cli/{settings.json, installation_id, jetski_state.pbtxt, conversation_summaries.db*, jetbox_summaries_proto.pb, cli.log (symlink)}`
- `antigravity-cli/{conversations/<id>.db, brain/<id>/, presence/<id>.lock, implicit/*.pb, cache/*.json, log/cli-*.log, builtin/, crashes/}`

`~/.gemini/antigravity-cli/antigravity-oauth-token` **exists** and is the file that indicates a completed login. It matches the path ate's login watcher waits for. Contents were not read. The home directory in this environment was `/home/agent`.

## 4. Resume
`agy --conversation 4517886c-2b2a-4a75-ae55-1dfc7a689bb9 -p "reply again" --output-format stream-json --dangerously-skip-permissions --add-dir <tmpdir>`

Resume worked. `init` and `result` carry the **same** `conversation_id`. `step_index` continues from the first run (4, 5, 6) and `result.num_turns` is 2. A new `step_type:"system_message"` step appeared. `result.usage` is cumulative across the conversation. Raw lines (`init.tools` cut):

```jsonl
{"event":"init","conversation_id":"4517886c-2b2a-4a75-ae55-1dfc7a689bb9","init":{"cwd":"<TMPDIR>","tools":["..."],"permission_mode":"always-proceed"}}
{"event":"step_update","step_update":{"conversation_id":"4517886c-2b2a-4a75-ae55-1dfc7a689bb9","step_index":4,"state":"DONE","step_type":"user_input"}}
{"event":"step_update","step_update":{"conversation_id":"4517886c-2b2a-4a75-ae55-1dfc7a689bb9","step_index":5,"state":"DONE","step_type":"system_message","duration_seconds":0.000158593}}
{"event":"step_update","step_update":{"conversation_id":"4517886c-2b2a-4a75-ae55-1dfc7a689bb9","step_index":6,"state":"ACTIVE","step_type":"agent_response","text_delta":"done"}}
{"event":"step_update","step_update":{"conversation_id":"4517886c-2b2a-4a75-ae55-1dfc7a689bb9","step_index":6,"state":"DONE","step_type":"agent_response","text_delta":"\n","duration_seconds":2.346737771,"usage":{"input_tokens":2398,"output_tokens":144,"thinking_tokens":142,"cache_read_tokens":8127,"total_tokens":2542}}}
{"event":"result","result":{"conversation_id":"4517886c-2b2a-4a75-ae55-1dfc7a689bb9","status":"SUCCESS","response":"done\n","duration_seconds":13.072564663,"num_turns":2,"usage":{"input_tokens":14623,"output_tokens":413,"thinking_tokens":364,"cache_read_tokens":16061,"total_tokens":15036}}}
```

## Discrepancies vs current ate code (follow-ups only; no code changed)
Compared against `backend/internal/agent/providers/parse_agy.go` and `antigravity_models.go`.

1. **Step payload nesting (high).** `classifyAgyJSON` reads `step_type`, `status` and text from the top-level object. Live, they are under `step_update`. Every step gets an empty `step_type`, so it falls into the non-tool branch. Tool calls are never logged as tool calls and the max_turns `ToolStep` counting never fires.
2. **Result nesting (high).** `status`, `usage`, `conversation_id` and `response` are read from the top level. They are under `result`. `IsResult` is still set, but status, usage and session id are empty, so token accounting and the OUTCOME extraction from `response` are lost.
3. **Status field name.** The parser reads `status`/`step_status`. Live it is `state` (`ACTIVE`/`DONE`). With the payload unwrapped, `state` still needs adding, or `ACTIVE` steps would be treated as done. `step_index` is present for `StepKey` dedup.
4. **Text key.** Agent text is in `text_delta`, which is not in `agyTextKeys`. It is a delta, and the DONE event carries a trailing `"\n"`. The full text is in `result.response`.
5. **Step vocabulary.** Live `step_type` values are `user_input`, `agent_response`, `tool`, `system_message`. `agent_response` and `system_message` are not in `agyNonToolSteps`, so once unwrapped they would count as tool steps. The tool step is `tool`, with `tool_name` and `tool_info`.
6. **Session id.** `init.conversation_id` is top level, so the init parse works. On `result` it is nested (see 2).
7. **Discriminator.** `event` is read as a fallback after `type`, so this works.
8. **Models parsing (high).** The live object has no top-level `models`/`data`/`items`. The list is at `command.data.models[]` with `{id,label}`. `parseAntigravityModels` would return "no models parsed". No default is flagged, so the default would be the first entry, `gemini-4-hydrogen-high`. `id` is already in `agyNameKeys`. The progress line is on stderr, so stdout JSON parsing is fine as long as stdout is captured alone.
9. **Token path.** `~/.gemini/antigravity-cli/antigravity-oauth-token` is correct and present after login. No change needed.
10. `init` has no model field, so `Model` stays empty at init.
