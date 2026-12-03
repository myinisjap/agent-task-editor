# Spike: Qwen headless allowlist auto-deny outside yolo mode

Date: 2026-01 (run during spike task)
`qwen --version`: `0.25.2` (installed at `/usr/local/bin/qwen`)

## Result: blocked, no auth configured

The CLI is installed but not logged in. `~/.qwen` holds no credentials or settings, only extension-store, extensions, installation_id, output-language.md and skills. No model calls were made and no spend was incurred. The allowlist and deny-rule behaviour is therefore **not yet verified**.

### Test 1 (allowlist, auto-edit)

Command, run in a scratch temp dir:

```
timeout 180 qwen --approval-mode auto-edit --allowed-tools "Bash(echo *)" \
  --output-format stream-json --max-tool-calls 6 \
  "Run the shell command 'echo hi', then run 'ls', then reply done"
```

Exit code: `1`. stderr was empty. stdout was a single line:

```json
{"type":"result","subtype":"error_during_execution","is_error":true,"duration_ms":0,"num_turns":0,"usage":{"input_tokens":0,"output_tokens":0},"permission_denials":[],"error":{"message":"No auth type is selected. Please configure an auth type (e.g. via settings or `--auth-type`) before running in non-interactive mode."}}
```

(Session and uuid fields are redacted.)

### Test 2 (deny rule, yolo)

Not run, because it would fail with the same auth error.

## Useful facts from `qwen --help` (0.25.2)

- The positional prompt runs one-shot. `-p` is deprecated.
- `--approval-mode` accepts `plan|default|auto-edit|auto|yolo`.
- `--allowed-tools` and `--exclude-tools` take arrays.
- `-o` accepts `text|json|stream-json`.
- `--max-tool-calls N` aborts the run with exit code 55. Use it as a spend guard.
- The result event has a `permission_denials` array. This is probably where denials are reported, but it is unconfirmed.
- Non-interactive mode needs an auth type, set in settings or via `--auth-type`.

## Conclusion

Unknown. Re-run the two tests after `qwen` is authenticated, either by interactive login or with `--auth-type` plus the matching API key env var. Things to check on the re-run:

- Whether `ls` is auto-denied or hangs.
- The tool-name syntax: `Bash(...)` versus `run_shell_command(...)`.
- Whether `touch x && rm x` is split and checked part by part.
- Whether a denial ends the run.
