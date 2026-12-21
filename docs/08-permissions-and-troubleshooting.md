# Permissions and troubleshooting

## OpenCode permissions and assets

- In terminal mode Alurai invokes `opencode run --format json --archived`
  **without** `--auto`. Permission `ask` cannot be prompted in headless mode;
  OpenCode automatically rejects it and the failed `tool_use` event is counted
  in `tool_errors`. `tool_errors > 0` does not automatically fail the step, but
  signals that an action was rejected.
- If a step needs tools (shell/edit/write), configure `allow`/`deny` permissions
  for the project (for example `.opencode/opencode.json`) or define an agent
  with suitable permissions. Alurai only passes through `--agent` and
  `--model`; skills, agents, commands, MCP, and permissions are fully managed by
  OpenCode.
- `/run-flow` is registered by the Alurai OpenCode plugin and uses native child
  sessions (`parentID` = chat session). The chat agent stays on its current
  agent; it only calls `alurai_run` once. Each step is visible in the Subagents
  panel and runs with the same OpenCode permission system as any other session;
  use the same `allow`/`deny` configuration for tools inside steps. The plugin
  process needs `alurai` on `PATH` (or `ALURAI_BIN`) and `opencode` on `PATH`
  for `opencode api`.
- In terminal mode `--archived` keeps per-step sessions out of prominent session
  lists while recording `session_id` in `run.json` when artifacts are saved. In
  `/run-flow` child-session mode, sessions are intentionally visible as
  subagents and their IDs are stored in `run.json` when `--save-output` is used.

## Troubleshooting

### `/run-flow` in OpenCode

If `/run-flow` does not appear in OpenCode's `/` command menu:

- confirm the plugin file exists (`~/.config/opencode/plugins/alurai.ts`,
  `$XDG_CONFIG_HOME/opencode/plugins/alurai.ts`, or
  `<project>/.opencode/plugins/alurai.ts`);
- run `opencode reload` (or `/reload`);
- remove any old `commands/run-flow.md` / `agents/alurai-runner.md` files with
  `alurai install-command -force`, then reload;
- open the chat in `/path/to/project` (or any project when installed globally).

If `/run-flow` reports that `alurai` or the `alurai_run` tool is missing:

- the plugin process cannot find `alurai`, or `plugins/alurai.ts` is not loaded;
- start OpenCode from a shell where `command -v alurai` succeeds, or set
  `ALURAI_BIN=/absolute/path/to/alurai` before starting OpenCode;
- verify `plugins/alurai.ts` exists in global or project `.opencode/plugins/`,
  run `opencode reload`, or reload OpenCode.

| Symptom | Cause / fix |
|---|---|
| `/run-flow` is not recognized in OpenCode | Check the plugin file exists (`~/.config/opencode/plugins/alurai.ts` or project `.opencode/plugins/alurai.ts`); run `opencode reload`; install with `alurai install-command` / `-global`; remove any old command/agent templates with `alurai install-command -force` |
| `/run-flow -flow ...` / `--flow ...` is treated as literal input / default flow runs | The installed OpenCode plugin is older and does not parse flow flags. After upgrading the `alurai` binary, run `alurai install-command -force` (or `-global -force`) and reload OpenCode. Also remember flow flags are only recognized as leading flags; after input or `--` they are literal input. |
| `/run-flow` says `alurai` missing / plugin tool to run error | The OpenCode plugin process cannot find the binary. Start OpenCode from a shell where `command -v alurai` succeeds or set `ALURAI_BIN=/absolute/path/to/alurai` before starting OpenCode |
| `/run-flow` replies about `alurai_run` tool missing | The plugin `plugins/alurai.ts` is not loaded. Confirm it exists in global/project `.opencode/plugins/`, run `opencode reload`, or reload OpenCode |
| `/run-flow` replies without running the flow | The current agent must call `alurai_run` once after the plugin's hidden prompt; retry, or use `alurai run` from the terminal for a guaranteed trigger |
| `alurai_run` says `no pending /run-flow invocation for this session` | The agent called the tool without a bound `/run-flow` command, after the 10-minute pending expiry, or after a previous call already consumed it. Start the request with `/run-flow` again |
| Subagent steps do not appear in the panel | Check the plugin is installed and that the flow ran with `-parent-session`; inspect the report (or `run.json` step `session_id` when `--save-output` was used) and `GET /api/session?parentID=<chat-session>` |
| `/run-flow --flow` fails with `--flow requires a non-empty path` | The chat command requires a value (`--flow <path>` or `--flow=<path>`); the error is reported before any model turn or run. Paths with spaces in chat are not supported reliably; use the terminal |
| `--flow` fails on an older `alurai` binary (`flag provided but not defined: -flow`) | Upgrade the `alurai` binary before installing the new plugin, then run `alurai install-command -force` and reload OpenCode |

### Install, CLI usage, and flow files

| Symptom | Cause / fix |
|---|---|
| `alurai: command not found` | Add the directory containing the built binary to `PATH`: `export PATH="/path/to/alurai/bin:$PATH"`, or for `go install` use the path printed by `command -v`/`go env GOBIN`/`go env GOPATH`; add the export to your shell profile |
| `opencode models` fails with `Managed service port ... already in use` | Another/stale OpenCode background service is holding the port; close other OpenCode instances or restart OpenCode, then retry. It is not an Alurai error |
| `error: flow file not found; searched: ...` | No `-flow`/positional flow was given and none of the default candidates (`<dir>/.alurai/flows/flow.yaml`, global flow paths) exists. `cd` to the project root, pass `-dir`, or give a flow filename/path/`-flow` |
| error: flow file "<name>" not found<br>searched:<br>&nbsp;&nbsp;- ...<br>available flows: ... | The bare filename passed to `-flow` was not found in the project flows directory or the global flows directory. Fix the filename/path; the bulleted `searched` list shows tried paths and `available flows` shows flows found in those locations |
| `error: flow file not found: "/.../x.yaml"` / `error: flow path "..." is a directory` / `is not a regular file` | The explicit positional file or `-flow` file failed. With `-flow` there is **no** default/global fallback; check the path (relative `-flow` resolves against `-dir`, positional against shell cwd) and that it is a readable regular file. No Alurai model call, step, or run folder was created |
| `error: -flow cannot be combined with a positional flow file argument` / `error: -flow must not be empty` | Invalid usage (exit 2). Use either `-flow <path>` or positional `[flow.yaml]`, not both; give `-flow` a non-empty value |
| `error: flow "..." is invalid: ...` | Fix the YAML per the rules; the error names the flow file path. Run `alurai validate -flow <path>` to check a selected flow offline |
| `error: -dir directory "..." not found` / `is not a directory` | `-dir` must exist and be a directory |
| `error: -dir cannot be used with -global` | `install-command -global` takes no project directory; omit `-dir` |
| `error: file already exists: ...` | Use `alurai install-command -force` to overwrite the existing plugin file |
| `error: invalid log level ...` / `-timeout must not be negative` / `harness ... is not supported` | Bad flag value; exit 2; use `debug\|info\|warn\|error`, timeout `>= 0` (`0` disables), harness `opencode` |

### Runs, steps, and artifacts

| Symptom | Cause / fix |
|---|---|
| `error: step #N "...": opencode exited with code 1: Model unavailable: ...` | Model is unavailable or misspelled; check `opencode models` or omit `model` to use OpenCode's default |
| `error: step #N "...": empty agent output` | Model finished without any text answer; rerun with `-save-output` and check the step's `stderr.txt`/events, or try another model/prompt |
| `error: step #N "...": step timeout exceeded: opencode did not finish within the time limit` | Only when `-timeout` was set above `0`; the step exceeded that limit. Increase `-timeout`, disable it with `0`, or split the step |
| `step #N "...": run canceled` | The run context was interrupted (`Ctrl+C`/signal or a canceled tool); terminal mode sends `SIGINT` to OpenCode, child-session mode calls the child session's `/interrupt` endpoint |
| `tool_errors` > 0 in `run.json` | A tool action was rejected (`ask`/deny permission); configure OpenCode permissions or adjust the prompt not to use that tool |
| `artifacts: not saved` in the report | Normal default (`-save-output` false): no run files were written. Use `-save-output` (or `/run-flow --save-output ...`) when you want artifacts/logs, then delete old `.alurai/runs/<run-id>/` folders yourself |
| Unexpected output/step behavior | Rerun with `-save-output -log-level debug`, then inspect `NN_<id>.prompt.txt`, `NN_<id>.output.txt`, `NN_<id>.events.ndjson`, and logs |
