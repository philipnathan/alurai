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

## File includes (`.File`) and repository rules

`{{ .File "path" }}` in `steps[].prompt` reads only paths explicitly written in
the flow. There is no auto-discovery, globbing, or scanning of `docs/*.md`, and
the content is inserted as literal data that is never evaluated again as a
template. Relative paths resolve against the project root: `-dir` for `run`
and the current working directory for `validate`; absolute paths and paths with
`..` are allowed. Each file must be a regular readable file of at most 1 MiB
(1,048,576 bytes).

- Flows are trusted configuration equivalent to scripts: a flow can reference
  any file the Alurai process can read (including absolute paths and `..`) and
  send its content to the model. Review flow files from PRs/branches before
  running them, and do not use untrusted flows in CI with production secrets.
- With `-save-output`, the rendered prompt containing the file content is stored
  in `.alurai/runs/<run-id>/NN_<id>.prompt.txt`. Treat `.alurai/runs/` as
  sensitive local data and do not commit it (add `.alurai/runs/` to
  `.gitignore`). `alurai.log.jsonl` never contains prompt or file content.
- The content is data for the template engine but still text for the model:
  untrusted repo content can act as indirect prompt injection. Only include
  files you trust and keep OpenCode tool permissions (`allow`/`deny`) tight.
- Rules that must always apply to every OpenCode session (not just one flow
  step) are still best configured through OpenCode's instructions mechanism
  (for example `AGENTS.md` / OpenCode instruction configuration). `.File` is an
  explicit per-step include, not a repo-wide rule engine.

## Validated JSON output (`.JSON`) and untrusted model data

A step that declares `output: {format: json, schema: ...}` has its final
assistant text parsed as exactly one JSON object and validated against the
small schema subset. Values are **not sanitized**: schema validation checks
shape/types/enum only. String fields can still contain prompt injection, ANSI
or control characters from the model, and a valid `verdict` is only the model's
claim, not a security guarantee. Treat all model output as untrusted data.

- Only declared `required` fields are exposed to later prompts via
  `.Steps.<id>.JSON.<field>` (or `index .Steps.<id>.JSON "field-name"` for
  non-identifier names). Optional/undeclared fields, `.JSON` on steps without a
  contract, self/forward references, whole-object printing/iteration/aliasing,
  and dynamic keys fail validation and rendering with clear errors.
- `.Steps.<id>.Output` remains the raw final text. `.JSON` values are literal
  template data and are never evaluated as templates again.
- Strict parsing rejects prose, markdown code fences, trailing content, a
  second JSON value, broken/empty output, root non-objects, duplicate keys,
  undeclared fields, missing required fields, type mismatches, and invalid
  enum values. There is no coercion, extraction, repair, or automatic retry.
- Alurai never adds JSON instructions to prompts; write them in the flow.
- On validation failure the step fails fast (no following steps, exit code `1`,
  run `failed` with `failed_step`). Error messages contain the step context,
  root or **declared** schema field path, and reason, but never raw output,
  JSON snippets, field values, actual types, or undeclared field names. This
  applies to stderr, the failure report, `run.json`, and `alurai.log.jsonl`.
- With `-save-output`, the four artifact files for a failed step are still
  written and `NN_<id>.output.txt` keeps the raw invalid output for local
  diagnosis; without `-save-output`, nothing is written under `.alurai/runs/`.
- Substituted `.JSON` values appear in later prompts, `NN_<id>.prompt.txt`
  artifacts, terminal-mode process argv, and possibly the success report (which
  still prints the last step's output). Treat prompts, reports, and saved
  artifacts as sensitive local data.
- `alurai validate` validates output contracts, `route` configuration, and
  dry-runs `.JSON`/`.Loop` templates using deterministic sample values (`enum`
  first value, `string` `"x"`, `number`/`integer` `0`, `boolean` `false`;
  optional fields excluded) and the zero loop context (`From=""`, `Round=0`,
  empty `Outcome`). It stays offline: no model/OpenCode call and no
  `.alurai/runs/` creation. Route configuration is validated before `.File`
  references are read.

## Bounded routing/loops and untrusted feedback

A step with a JSON `output` contract may declare `route` entries that jump back
to an earlier step when validated fields match (`when`), bounded by
`max_rounds` per route entry. The target step reads the reviewer context from
`.Loop.From`, `.Loop.Round`, and `.Loop.Outcome.<required-field>`.

- `goto` can only target an earlier step; `when` keys must be declared
  `required` fields of the step's schema; values must match the property type
  exactly (no coercion, no `float64` precision loss); `max_rounds` must be a
  positive integer. Invalid configuration fails `validate`/`run` before model
  calls, `.File` reads, or artifacts.
- `.Loop.Outcome` exposes only declared `required` fields from the triggering
  reviewer's validated JSON output. Allowed template access is `.Loop.From`,
  `.Loop.Round`, `.Loop.Outcome.<field>`, and
  `index .Loop.Outcome "<literal-field>"`; printing/aliasing/iterating whole
  `.Loop` or `.Loop.Outcome`, dynamic keys, chains, `with`/`range` over those
  objects, and variable aliases are rejected fail-closed. Missing fields fail
  safely without leaking values.
- Guard rework branches with `{{ if .Loop.From }}` or
  `{{ if eq .Loop.From "qa" }}` so dry-run validation with the zero loop context
  passes; unguarded `.Loop.Outcome.<field>` access fails safely during
  `validate`.
- `max_rounds: N` allows at most N jumps per route entry. When the first
  matching route's counter is already at `max_rounds`, the run fails with a safe
  error (step, target, limit only), the triggering step remains `succeeded`, no
  target/following step runs, and no route/feedback values appear in logs,
  errors, or metadata. Execution is sequential after a jump, so after a security
  rework QA runs again before security runs again.
- Step failures (harness error, timeout, cancellation, empty output, invalid
  JSON) remain fail-fast: routes are not evaluated and there is no retry.
- Feedback and other required JSON fields are **not sanitized**: schema
  validation checks shape/types/enum only. Reviewer output can contain prompt
  injection or control characters. Treat it as untrusted data, keep rework
  prompts guarded, bound `max_rounds`, and do not treat a model `verdict` as a
  security guarantee.
- With `-save-output`, each attempt has separate artifacts
  (`NN_<id>.*` for attempt 1, `NN_<id>.attempt-N.*` for later attempts) and its
  own `run.json` entry with additive `attempt`, `loop_from`, and `loop_round`
  fields. Logs contain only operational metadata (`step_id`, `step_index`,
  `attempt`, `loop_from`, `loop_round`, `route_index`, `target`, `round`,
  `max_rounds`) and never prompts, feedback, JSON values, raw output, NDJSON, or
  stderr. Prompt/output artifacts and the success report `output:` can still
  contain sensitive model data; loops may create multiple such local copies.
  New run directories use owner-only `0700` permissions and run files `0600`.
- Not included: `type: shell`, retries for execution failures, forward/free
  `goto`, conditions referencing other steps, OR conditions, human approval
  gates, full JSON Schema, nested objects/arrays, coercion, and automatic
  extraction.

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
| `prompt file "docs/rules.md": file not found (resolved to "...")` | A `{{ .File "path" }}` reference does not exist. Check the path spelling and the resolution root: `-dir` for `run`, cwd for `validate`. Use an absolute path or a project-relative path as needed; no file was read or model called |
| `prompt file "docs": is a directory, not a file` / `is not a regular file` | `.File` points to a directory, FIFO, device, socket, or other non-regular path. Reference a regular readable file; Alurai opens non-blocking and rejects non-regular files without hanging |
| `prompt file "docs/secret.md": cannot be read: permission denied ...` | The Alurai process cannot read the referenced file. Fix OS permissions or choose another file; the error names the path and reason without including file content |
| `prompt file "docs/big.md": is too large (...; limit 1048576 bytes)` | The referenced file exceeds 1 MiB (1,048,576 bytes) per file per reference. Shrink the rule file or split the rules across explicitly referenced files |
| `invalid use of .File: ...` | The `.File` action must be `{{ .File "path" }}` with exactly one non-empty string literal inside `steps[].prompt`. Dynamic paths like `{{ .File .Input }}`, extra arguments, `.File` used as a value/field, or access through a variable/chain receiver such as `{{ $.File ... }}`, `{{ $d.File ... }}`, or `{{ (.).File ... }}` are rejected |
| `validate` finds a file that `run` also finds, or vice versa, with different results | Relative `.File` paths resolve from cwd for `validate` but from `-dir` for `run`; flow file location and positional flow args do not change the root. Run `validate` from the same directory you pass as `-dir`, or use absolute paths |
| `run -dir /project` fails with `file not found` although the file exists in the shell cwd | Relative `.File` paths (and relative `-flow` paths) resolve against `-dir`, not the shell cwd. Put the file under `/project` or use an absolute path |
| `error: -dir directory "..." not found` / `is not a directory` | `-dir` must exist and be a directory |
| `error: -dir cannot be used with -global` | `install-command -global` takes no project directory; omit `-dir` |
| `error: file already exists: ...` | Use `alurai install-command -force` to overwrite the existing plugin file |
| `error: invalid log level ...` / `-timeout must not be negative` / `harness ... is not supported` | Bad flag value; exit 2; use `debug\|info\|warn\|error`, timeout `>= 0` (`0` disables), harness `opencode` |

### Runs, steps, and artifacts

| Symptom | Cause / fix |
|---|---|
| `error: step #N "...": opencode exited with code 1: Model unavailable: ...` | Model is unavailable or misspelled; check `opencode models` or omit `model` to use OpenCode's default |
| `invalid JSON output: missing required field "verdict"` | The step's final output was valid JSON but omitted a field listed in `output.schema.required`. Make the prompt clearly ask for the required fields and JSON-only output; there is no automatic retry or repair |
| `invalid JSON output at root: JSON object contains a field not declared by the output schema` | The model added an undeclared field. Ask for only the declared fields; unknown field names from the model are intentionally not echoed in the error |
| `invalid JSON output at root: invalid JSON syntax` / `expected a single JSON object` / `unexpected trailing content after JSON object` | Output was prose, a markdown code fence, broken JSON, a second value, or not a JSON object. Strict parsing accepts only one trimmed JSON object; Alurai does not extract JSON from prose or fences |
| `invalid JSON output at field "...": expected type ...` / `value is not one of the declared enum values` | The field had the wrong JSON type (no coercion; `null` and nested objects/arrays are invalid for primitive fields), a non-integral value for `integer`, or a string not in `enum`. Fix the prompt or schema declaration; the error never prints the model value |
| `invalid JSON output at root: duplicate field in JSON object` | The object contained a duplicate key (including escape-equivalent keys). Duplicate keys are rejected deterministically |
| `output.format: expected "json"` or `output.schema...: unknown field ...` during `validate`/`run` | Invalid `output` contract: `format` must be `json`, root `type` must be omitted or `object`, `properties` must be non-empty with only primitive `type` (`string`, `number`, `integer`, `boolean`) and optional string `enum`, `required` must list unique declared properties, and unknown YAML fields/duplicate keys are rejected. `run` fails before creating a run, calling the model, or writing `.alurai/runs/` |
| `invalid use of .JSON: .Steps.<id>.JSON field "note" is not a declared required output field` | Templates may reference only `required` fields of a previous step with an `output` contract. Optional/undeclared fields, `.JSON` on steps without contracts, self/forward references, whole-object access, and dynamic `index` keys are rejected at `validate` and render time rather than returning empty values |
| `route[0].goto: goto references an unknown step` / `goto must target an earlier step` / `max_rounds: expected a positive integer` | Invalid `route` configuration. `goto` must be an existing earlier step id, `when` must match required schema fields with exact literal scalar values, and `max_rounds` must be a positive integer. `validate` and `run` reject this before reading `.File`, creating a run, or calling the model |
| `route requires an output contract with format json` | A step declared `route` without `output: {format: json, schema: ...}`. Add a JSON output contract or remove `route` |
| `invalid use of .Loop: ...` | Template tried to print/alias/iterate whole `.Loop` or `.Loop.Outcome`, use a dynamic key, chain, or `with`/`range` over those objects. Use `.Loop.From`, `.Loop.Round`, `.Loop.Outcome.<required-field>`, or `index .Loop.Outcome "<literal>"` only |
| `failed to render prompt: ... map has no entry for key "feedback"` | A prompt accessed `.Loop.Outcome.<field>` before any jump (zero loop during `validate`) or a field not exposed by the triggering schema. Guard rework branches with `{{ if .Loop.From }}` or `{{ if eq .Loop.From "qa" }}` |
| `step #N "qa": route to "implement" exceeded max_rounds (N)` | The first matching route reached its `max_rounds` limit. The target and later steps did not run; the triggering step is recorded as succeeded and is reported as `failed_step`. Increase the bound or make the reviewer pass; errors never include feedback/field values |
| Repeated step ids in report `steps:` / multiple `run.json` entries / `.attempt-N.*` files | Normal when a `route` loop jumps back. Each execution is a separate attempt with its own artifacts and `run.json` entry (`attempt`, `loop_from`, `loop_round`); attempt 1 keeps `NN_<id>.*` names and attempt N ≥ 2 uses `NN_<id>.attempt-N.*` |
| `failed to render prompt: template "prompt" execution failed at line ...` | A template expression failed at runtime (for example `range` over a scalar or a removed conversion method). The diagnostic is intentionally sanitized and never contains model field values; existing `.Steps` access and `missingkey=error` messages still work |
| `invalid template expression: printing or passing the root template data is not allowed` | Root data printed or passed at top level or inside `if` (which does not rebind dot), such as `{{ . }}`, `printf "%v" .`, or aliasing the root, would dump validated JSON and loaded `.File` contents. Access `.Input`, `.Steps.<id>.Output`, `.Steps.<id>.JSON.<required-field>`, or `.File "path"` directly instead; contextual dot inside `with`/`range` (`{{ with .Input }}{{ . }}{{ end }}`, `{{ range .Steps }}{{ . }}{{ end }}`) is allowed |
| `invalid JSON output at root: output is empty` | A step with an `output` contract produced empty/whitespace-only text. Without a contract the older `empty agent output` error applies |
| `error: step #N "...": empty agent output` | Model finished without any text answer; rerun with `-save-output` and check the step's `stderr.txt`/events, or try another model/prompt |
| `error: step #N "...": step timeout exceeded: opencode did not finish within the time limit` | Only when `-timeout` was set above `0`; the step exceeded that limit. Increase `-timeout`, disable it with `0`, or split the step |
| `step #N "...": run canceled` | The run context was interrupted (`Ctrl+C`/signal or a canceled tool); terminal mode sends `SIGINT` to OpenCode, child-session mode calls the child session's `/interrupt` endpoint |
| `tool_errors` > 0 in `run.json` | A tool action was rejected (`ask`/deny permission); configure OpenCode permissions or adjust the prompt not to use that tool |
| `artifacts: not saved` in the report | Normal default (`-save-output` false): no run files were written. Use `-save-output` (or `/run-flow --save-output ...`) when you want artifacts/logs, then delete old `.alurai/runs/<run-id>/` folders yourself |
| Unexpected output/step behavior | Rerun with `-save-output -log-level debug`, then inspect `NN_<id>.prompt.txt`, `NN_<id>.output.txt`, `NN_<id>.events.ndjson` (and `.attempt-N.*` for repeated attempts), and logs. Raw output/values appear only in raw artifacts (when saved) and successful reports, never in `run.json` errors or the operational log |
