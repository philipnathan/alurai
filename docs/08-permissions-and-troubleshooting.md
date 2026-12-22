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
  agent; it only calls `alurai_run` once without arguments (the plugin binds
  input, flow, save flag, and resume state; the hidden instruction is generic
  and contains no request details). Each step is visible in the Subagents panel
  and runs with the same OpenCode permission system as any other session; use
  the same `allow`/`deny` configuration for tools inside steps. The plugin
  process needs `alurai` on `PATH` (or `ALURAI_BIN`) and `opencode` on `PATH`
  for `opencode api`. The child harness does not call parent-inbox endpoints
  and does not remove or filter native `<background-result kind="subagent">`
  notifications; the plugin's fail-open context hook only injects the hidden
  instruction into the latest relevant user turn (skipping messages with
  source `subagent`, `shell`, or `codemode` and internal progress notices) and
  filters only Alurai's own progress notices. OpenCode may therefore show a
  native subagent completion notification (checkmark), background-result
  content, or an additional parent chat turn; each step still remains visible
  in the Subagents panel. Chat output shows the final step's Markdown plus safe
  metadata; raw report/stdout/stderr and `exit_code: 0` are not displayed.
- In terminal mode `--archived` keeps per-step sessions out of prominent session
  lists while recording `session_id` in `run.json`; core run state is always
  saved. In `/run-flow` child-session mode, sessions are intentionally visible
  as subagents and their IDs are stored in `run.json` (always saved; full
  artifacts with `--save-output`). Treat `.alurai/runs/` as sensitive local
  data and exclude it from git.

## File includes (`.File`, `prompt_file`) and repository rules

`{{ .File "path" }}` in a step prompt template and `prompt_file: path` on a
step are the two explicitly configured file inputs. There is no auto-discovery,
globbing, or scanning of `docs/*.md`. `.File` content is inserted as literal
data that is never evaluated again as a template, while `prompt_file` content
is used as the step's prompt template and is rendered with `text/template`
(including `.File`). `prompt` and `prompt_file` are mutually exclusive on a
step. Relative paths for both resolve against the project root: `-dir` for
`run` and the current working directory for `validate`; absolute paths and
paths with `..` are allowed. Each file must be a regular readable file of at
most 1 MiB (1,048,576 bytes) and is checked on the same open handle as the
bounded read.

- Flows are trusted configuration equivalent to scripts: a flow can reference
  any file the Alurai process can read (including absolute paths and `..`) and
  send its content to the model. Review flow files and step skill files from
  PRs/branches before running them, and do not use untrusted flows in CI with
  production secrets.
- Core run state is always saved under `.alurai/runs/<run-id>/` and can contain
  your input, raw model output, and validated JSON values; treat it as
  sensitive local data and exclude `.alurai/runs/` from git. With
  `-save-output`, the rendered prompt (including `.File` content and the
  rendered `prompt_file` template) is also stored in
  `.alurai/runs/<run-id>/NN_<id>.prompt.txt` (or `.attempt-N.prompt.txt`).
  `alurai.log.jsonl` never contains prompt or file content. The `flow.yaml`
  snapshot always records the `prompt_file` path but not the skill file's
  bytes; prompt/skill files are read again each attempt (including after
  resume).
- The content is data for the template engine (or template source for
  `prompt_file`) but still text for the model: untrusted repo content can act
  as indirect prompt injection. Only include files you trust and keep OpenCode
  tool permissions (`allow`/`deny`) tight.
- Rules that must always apply to every OpenCode session (not just one flow
  step) are still best configured through OpenCode's instructions mechanism
  (for example `AGENTS.md` / OpenCode instruction configuration). `.File` and
  `prompt_file` are explicit per-step inputs, not a repo-wide rule engine.
- A missing/unreadable/non-regular/oversized `prompt_file` or an invalid
  template inside it fails validation offline and, at runtime, fails that
  attempt before the harness is called. Prompt/file/template errors are not
  retried by `on_failure` (a configured failure `goto` still applies after
  retries are exhausted); cancellation always stops immediately.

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
  enum values. There is no coercion, extraction, or repair; a failed step
  attempt may still be retried or routed only when the effective `on_failure`
  policy says so (default is fail-fast, no retry).
- Alurai never adds JSON instructions to prompts; write them in the flow.
- On validation failure the step attempt fails (no route evaluation). Without
  an `on_failure` retry/goto, the run fails fast: no following step runs, exit
  code `1`, run `failed` with `failed_step`. Error messages contain the step
  context, root or **declared** schema field path, and reason, but never raw
  output, JSON snippets, field values, actual types, or undeclared field names.
  This applies to stderr, the failure report, `run.json`, `.Failure.Error`, and
  `alurai.log.jsonl`.
- Core run state (`run.json`, flow snapshot, successful step output files,
  lock) is always stored, including for failed attempts' safe error metadata;
  the validated JSON values of successful steps are recorded in `run.json`'s
  resume state. With `-save-output`, the four artifact files for every failed
  attempt are also written and `NN_<id>.output.txt` (or `.attempt-N.output.txt`)
  keeps the raw invalid output for local diagnosis. Without `-save-output`, no
  prompt/events/stderr/log files are created and failed attempts have no output
  file; the run directory still exists for resume.
- Substituted `.JSON` values appear in later prompts, `NN_<id>.prompt.txt`
  artifacts, terminal-mode process argv, and possibly the success report (which
  still prints the last step's output). Treat prompts, reports, and saved
  artifacts as sensitive local data.
- `alurai validate` validates output contracts, `route` configuration, and
  `on_failure` policies, and dry-runs `.JSON`/`.Loop`/`.Failure` templates using
  deterministic sample values (`enum` first value, `string` `"x"`,
  `number`/`integer` `0`, `boolean` `false`; optional fields excluded) and the
  zero loop/failure contexts (`Loop.From=""`, `Loop.Round=0`, empty `Outcome`;
  `Failure.Step=""`, `Failure.Round=0`, `Failure.Error=""`). It stays offline:
  no model/OpenCode call and no `.alurai/runs/` creation. Route and `on_failure`
  configuration is validated before any `prompt_file`/`.File` is read.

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
- Step failures never evaluate `route`; by default (no `on_failure`) they are
  fail-fast. With `on_failure`, bounded retries run first, then `abort` or a
  bounded failure `goto` (see `Failure handling` below). Cancellation never
  retries or jumps.
- Feedback and other required JSON fields are **not sanitized**: schema
  validation checks shape/types/enum only. Reviewer output can contain prompt
  injection or control characters. Treat it as untrusted data, keep rework
  prompts guarded, bound `max_rounds`, and do not treat a model `verdict` as a
  security guarantee.
- Each attempt has its own `run.json` entry with additive `attempt`,
  `retry_attempt`, `loop_from`, `loop_round`, `failure_from`, and
  `failure_round` fields; state is always saved so an interrupted or failed run
  can be resumed. With `-save-output`, each attempt also has separate artifacts
  (`NN_<id>.*` for attempt 1, `NN_<id>.attempt-N.*` for later attempts and
  resume attempts). Logs contain only operational metadata (`step_id`,
  `step_index`, `attempt`, `retry_attempt`, `loop_from`, `loop_round`,
  `failure_from`, `failure_round`, `route_index`, `target`, `round`,
  `max_rounds`, `failure_target`, `failure_round`, `max_attempts`,
  `retry_in_ms`) and never prompts, feedback, JSON values, raw output, NDJSON,
  or stderr. Prompt/output artifacts, core output files, and the success report
  `output:` can still contain sensitive model data; loops/retries/resume may
  create multiple such local copies. New run directories use owner-only `0700`
  permissions and run files `0600`.
- Not included: `type: shell`, `continue`/skip-on-failure, retry
  conditions/error-type expressions, backoff jitter, per-step timeout
  overrides, conditions referencing other steps, OR conditions, full JSON
  Schema, nested objects/arrays, coercion, and automatic extraction. Human
  review is provided separately by per-step `human_gate` (below), not by
  `route`.

## Failure handling (`on_failure`) safety notes

- `on_failure.retry` retries a failed step attempt up to `max_attempts` (total
  attempts including the first) with `delay`, `backoff: fixed|exponential`, and
  optional `max_delay`. Retryable errors are harness/execution errors, step
  timeouts, empty output, and validated JSON output failures. Prompt/file/
  template errors, cancellation, and artifact/store write errors are not
  retried; cancellation also stops an in-progress retry delay.
- A retry re-runs the whole step execution after a fresh prompt render and fresh
  timeout. Keep side-effecting steps idempotent or place them after validation;
  prompts, outputs, state, and retried attempts may create duplicate sensitive
  local data under `.alurai/runs/`. Resume follows the same rule: succeeded
  steps are not rerun, while a failed/interrupted step runs as a new attempt
  with a fresh retry budget; route/failure counters are not reset.
- `on_failure.action: abort` (default) fails the run after the last attempt.
  `action: goto` jumps to another step at most `max_rounds` times; unlike
  `route`, the target may be earlier or later (not the current step), and a
  flow-level `goto` cannot be inherited by its own target step (that step must
  define its own `on_failure`). Failure jump counters persist for the run and
  exceed-limit errors include only safe step/target/limit metadata.
- `.Failure.Step`, `.Failure.Round`, and `.Failure.Error` are the only allowed
  `.Failure` template accesses; whole-object printing/aliasing/indexing/range,
  unknown fields, and chains are rejected fail-closed. `.Failure.Error` is the
  log-safe error (no raw output/field values/JSON snippets/stderr tail), but it
  can still contain model/provider error messages; treat it as untrusted data.
  Validate dry-runs with the zero failure context, so guard recovery blocks
  with `{{ if .Failure.Step }}`.

## Human verification gates (`human_gate`) safety notes

- `human_gate` is a strict per-step mapping with only optional `question`
  (`agent` steps only); invalid shapes, unknown fields (including
  `max_revisions`), duplicate keys, and empty/whitespace questions are rejected
  offline with path + YAML line/column before prompts or `prompt_file`/`.File`
  files are read. `human_gate: {}` uses a deterministic default question.
- A gated step pauses in `waiting_human` only after it succeeds and any
  validated JSON output passes, before route/next-step evaluation. Failed,
  timed-out, empty, or invalid-JSON attempts use `on_failure` and never create a
  gate. `waiting_human` is not a failure (exit `0`), has no timeout while waiting
  for a human, releases the per-run lock, and cannot be resumed until it is
  re-acquired.
- `continue` joins after the gate with the existing effective output and
  evaluates pending routes; revisiting the gated step applies the gate again
  and still respects `max_rounds`. `feedback` runs exactly one revision attempt
  and returns `waiting_human`; there is no `max_revisions` and human revisions
  are intentionally unbounded, while automatic `route`/`on_failure` loops stay
  bounded. A failed/timed-out/empty/invalid-JSON revision keeps the previous
  effective output and `waiting_human`, records the failed attempt, and does not
  trigger automatic `on_failure` retry/goto. Feedback is accepted verbatim as a
  single argv argument (no shell), limited to 1 MiB (1,048,576 bytes), and
  rejected with exit `2` when empty/whitespace/oversized or combined/omitted
  incorrectly; validation happens before state mutation or harness calls.
- Revision prompts are untrusted model input: the feedback text (and rendered
  `.Human` values) can contain prompt injection or control characters. Control
  plane decisions stay deterministic in Go, output JSON validation stays strict,
  but the model can still be influenced; keep OpenCode tool permissions tight.
- Child-session reuse in `/run-flow` reuses the stored child session with a
  short feedback prompt and reads only the new assistant turn (message baseline
  before prompting; only new tool errors counted). Missing/deleted sessions
  (404/410/not found/gone) fall back once to a new child session under the same
  parent with the re-rendered initial prompt plus a human-input block; transient
  errors/timeouts are ordinary revision failures. Terminal mode (`-parent-session`
  omitted) never reuses a child session and always starts a new process with the
  re-rendered prompt plus feedback. The new session id is stored for later
  revisions.
- `.Human` template access is fail-closed: only `.Human.Feedback`,
  `.Human.Round`, and `.Human.PreviousOutput` are allowed; whole-object
  printing/aliasing/indexing/iteration, unknown fields, chains, and `with`/
  `range` over `.Human` fail validation/render. `.Human` is zero during
  `validate` and initial runs, fills on revision, and persists to following
  steps until the next revision. The default fallback/terminal revision already
  appends the feedback block; do not echo `.Human.Feedback` again in the gated
  step template or the feedback appears twice. Guard conditional blocks so
  dry-run validation passes with the zero value.
- Privacy: the reviewed step output and gate question are shown in the report
  and chat by design; they are not sanitized semantic content. Prompts, `.File`
  content, feedback, stderr, and raw errors are not logged or shown in safe
  metadata/candidate lists. Feedback, reviewed output, previous-output
  references, and prompts stored under `.alurai/runs/` (state and artifacts,
  `0700`/`0600`) are sensitive local data: there is no encryption at rest and no
  automatic cleanup; treat the run directory accordingly and delete old runs
  yourself. `run.json` is bounded to 16 MiB and `previous_output` is kept as a
  verified reference (`previous_output_ref`) rather than duplicated inline;
  oversized/corrupt references fail resume closed. Feedback larger than 1 MiB is
  rejected before state changes.
- In chat, reply handling is best-effort model classification guided by a
  hidden instruction; the `alurai_respond` tool enforces session/project
  binding, action, and verbatim feedback, refuses ambiguity (>1 `waiting_human`
  candidate) with a safe list, and never spawns a mutating resume for an
  invalid/foreign run. A verified OpenCode `chat.message` hook is not available
  for this integration; explicit CLI/`alurai_respond` and `/run-flow --resume`
  (which continues a waiting run) remain deterministic paths. Waiting plugin
  state is in memory with a 10-minute TTL; after restart/TTL the hidden context
  instruction may not be injected.

## Resume safety, state, and limits

- Resume uses only what is stored under `.alurai/runs/<run-id>/`: the
  `flow.yaml` snapshot (validated offline against `-dir`), `run.json` resume
  cursor, and stored step output files. Changes to the project flow YAML after
  the run started are not loaded on resume. `prompt_file`/skill files and
  `{{ .File "path" }}` files are still read again for each new attempt, so
  changes to those files are visible on resume; the same 1 MiB and
  regular-readable-file rules apply.
- Missing, malformed, or inconsistent state is rejected fail-closed before any
  harness call or state rewrite: missing/corrupt `run.json`, missing/invalid
  `flow.yaml`, missing/modified/oversized output files (the schema is
  re-validated when the step has an `output` contract), wrong attempt
  references, bad human-gate state/question/session token or previous-output
  reference, or an exhausted/invalid counter state. `run.json` is bounded to
  16 MiB, `flow.yaml` to 1 MiB, each stored output read to 64 MiB, feedback to
  1 MiB, and `lock` to 64 bytes. A `waiting_human` run must have a matching
  `human_gate` cursor and recorded effective output; resume requires exactly one
  of `-continue`/`-feedback` (usage errors exit `2`, no state mutation/harness).
- A per-run `lock` (owner PID plus advisory lock on Unix) prevents resuming a
  run that another active process owns; a `waiting_human` run releases it while
  waiting and resume re-acquires it. A stale lock left by a dead PID is
  cleared on Unix after taking the OS lock. On non-Unix systems the fallback
  fails closed while any lock file exists and does not automatically clear
  stale locks. Malformed or symlinked lock/state files fail closed; state is
  written atomically (output files before the `run.json` that references
  them). A `succeeded` run cannot be resumed; `waiting_human` is resumable and
  candidate selection is scoped to project/session as usual.
- Core state under `.alurai/runs/` is always sensitive: `run.json` contains
  `input`, step errors, resume state (including validated JSON values of
  successful steps with an `output` contract), and for human gates the feedback,
  gate question, revision round, and previous-output reference; output files
  contain raw model answers. With `-save-output`, prompt artifacts include
  feedback and `.Human` values. Add `.alurai/runs/` to `.gitignore`, do not
  share it, and remember there is no encryption at rest or automatic cleanup.
  Owner-only `0700` directories and `0600` files limit other local users, not
  local processes or backups. `alurai runs list`/`clean`/retention features are
  not included yet.
- The run lock is per run, not per project: two runs in the same project that
  modify the same files are not coordinated and remain unsupported. Cancellation
  stops the active attempt and never retries or jumps; cancellation during a
  revision keeps the previous output and `waiting_human` and releases the lock.
- Resume of stopped/interrupted/failed/waiting runs is invoked via `alurai
  resume` or `/run-flow --resume` / `/run-flow --resume=<run-id>`; a waiting run
  is continued automatically in chat. Outside an active `waiting_human` reply
  handled through `alurai_respond`, a plain chat message such as `lanjutkan` is
  not treated as a resume command.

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
| `/run-flow` replies without running the flow | The current agent must call `alurai_run` once (without arguments) after the hidden instruction injected into the normal `/run-flow ...` chat prompt; retry, or use `alurai run` from the terminal for a guaranteed trigger |
| `/run-flow` shows notice rows or no normal user chat bubble | The installed plugin is older and still submits synthetic notices. Upgrade the binary, run `alurai install-command -force` (or `-global -force`) so the embedded plugin uses a regular `session.prompt` user message, and reload OpenCode |
| `alurai_run` says `no pending /run-flow invocation for this session` | The agent called the tool without a bound `/run-flow` command, after the 10-minute pending expiry, or after a previous call already consumed it. Start the request with `/run-flow` again |
| Subagent steps do not appear in the panel | Check the plugin is installed and that the flow ran with `-parent-session`; inspect the report (or `run.json` step `session_id`, which is always saved in core state) and `GET /api/session?parentID=<chat-session>` |
| `/run-flow --resume` fails with `no resumable run found` | No unfinished run exists for this project and chat session (or none with valid state). Start a new `/run-flow`; resume does not accept input, so a completed run cannot be resumed |
| `/run-flow --resume` prints a candidate list and asks for a run ID | More than one resumable run matches the project and chat session; Alurai never picks automatically. Copy a listed `run_id` and run `/run-flow --resume=<run-id>` |
| `/run-flow --resume` says `--resume cannot be combined with input` / `--flow` | `/run-flow --resume` takes no input and no `--flow`; use `/run-flow --resume` or `/run-flow --resume=<run-id>` alone (optionally with `--save-output`) |
| `/run-flow --resume` rejects a run as not belonging to this session / no console | Explicit `--resume=<run-id>` only resumes a run whose `parent_session_id` is this chat session and project; start or resume the run from that chat, or use terminal `alurai resume -dir <project> <run-id>` |
| `/run-flow --resume=` fails | `--resume=` requires a non-empty safe run ID; use `/run-flow --resume=<run-id>` or bare `/run-flow --resume` for the single matching run |
| Plain chat message `lanjutkan`/`resume` does not continue an unfinished run | Plain chat messages are not intercepted for general resume; use `/run-flow --resume` or `/run-flow --resume=<run-id>`. While a run is actively `waiting_human`, a reply like `lanjutkan` is handled by the parent agent + `alurai_respond` via hidden instruction (see below) |
| Waiting run does not react to my chat reply | The plugin may have restarted or the in-memory waiting state expired (10-minute TTL), or the model did not follow the hidden instruction. Use explicit `alurai_respond` with action `continue`/`revise` (and `run_id` if ambiguous), or terminal `alurai resume <run-id> -continue|-feedback`; `/run-flow --resume=<run-id>` continues a waiting run |
| `alurai_respond` reports multiple waiting candidates / asks for `run_id` | More than one `waiting_human` run belongs to this chat session/project; Alurai never guesses. Pick a listed `run-id` and call `alurai_respond` with `run_id`, use terminal `alurai resume <run-id> -continue|-feedback`, or `/run-flow --resume=<run-id>` to continue |
| `alurai_respond` rejects `feedback` or `action` | `action` must be `continue` or `revise`; `revise` requires non-empty verbatim `feedback`. Invalid input is rejected without spawning `alurai`; pass `continue` for approval or the user's change request as `feedback` |
| `alurai resume` says `waiting for human` / `-continue and -feedback cannot be combined` / `only valid for runs with status waiting_human` | A `waiting_human` run requires exactly one of `-continue` or `-feedback <text>` (both/neither exits `2`); human flags are invalid (exit `2`) on non-waiting runs. No state changes or harness calls happen on these errors |
| `-feedback must not be empty or whitespace-only` / `feedback exceeds ... bytes` | Feedback must be non-empty (multiline/Unicode allowed, passed verbatim) and at most 1 MiB (1,048,576 bytes); invalid/oversized feedback exits `2` without mutating state or echoing the feedback |
| Revision failed but run is still `waiting_human` with old output | Expected: failed/timed-out/empty/invalid-JSON revisions record a failed attempt, keep the previous effective output and gate, and never trigger automatic `on_failure` retry/goto. Inspect the log/attempt artifacts (with `-save-output`), then send feedback again or `-continue` |
| Chat revision created a new subagent instead of reusing the old one | The original child session was gone/deleted (404/410/not found) or fallback was used; Alurai creates a new child session under the same parent with the re-rendered initial prompt + feedback and stores the new session id. Terminal mode always starts a new process |
| `invalid use of .Human: ...` | Only `.Human.Feedback`, `.Human.Round`, and `.Human.PreviousOutput` are allowed. Do not print/alias/index the whole `.Human` object or use unknown fields/chains; guard blocks with `{{ if .Human.Round }}` because dry-run uses zero values |
| Feedback appears twice in a revision prompt | The default fallback/terminal revision already appends the feedback block. Do not render `.Human.Feedback` again in the gated step's own template; use `.Human` for conditions or for following steps |
| `/run-flow --flow` fails with `--flow requires a non-empty path` | The chat command requires a value (`--flow <path>` or `--flow=<path>`); the error is reported before any model turn or run. Paths with spaces in chat are not supported reliably; use the terminal |
| `--flow` fails on an older `alurai` binary (`flag provided but not defined: -flow`) | Upgrade the `alurai` binary before installing the new plugin, then run `alurai install-command -force` and reload OpenCode |
| Chat still shows raw report fields or `exit_code: 0` | The installed plugin is older/mismatched. Upgrade both, run `alurai install-command -force` (or `-global -force`) so the embedded plugin matches, and reload OpenCode (`opencode reload` / `/reload`) |
| `alurai_run` tool call shows a long `input=...` or other arguments | The installed plugin is older. Upgrade the binary, run `alurai install-command -force` (or `-global -force`), and reload OpenCode. The new tool schema takes no arguments and the hidden instruction is generic; if the model still supplies extra fields, `execute` ignores them and uses only the plugin-bound invocation |
| `<background-result kind="subagent">` or subagent completion notifications appear in the main chat | This is expected native OpenCode behavior: Alurai does not remove, cancel, or filter native subagent notifications, and the plugin context hook only injects the hidden instruction and filters Alurai's own progress notices. Each step still appears in the Subagents panel; OpenCode may also add background-result content or an additional parent turn. Alurai performs no inbox cleanup |
| Chat failure only shows a generic safe error category | This is intentional: raw harness/stderr/error text is not echoed to chat to avoid leaking prompts/files/field values. Rerun with `--save-output` and inspect the `Detail:` path (`.alurai/runs/<run-id>/alurai.log.jsonl`) or use terminal `alurai run` for full safe diagnostics |
| Chat shows `Alurai: <step> (i/N)` progress but not per-step tokens | `/run-flow` never streams child tokens or intermediate step outputs into the parent chat; it shows the normal tool running state, reports step progress as tool progress metadata, and lists every step in the Subagents panel (`Alurai: <step-id>`) |
| Canceling `alurai_run` stops the flow but leaves no final assistant sentence | OpenCode interrupts the parent turn when you cancel the tool; the canceled status is stored once as the tool result and the child session is interrupted with no retry or `on_failure` jump. The chat session can be used again immediately |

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
| `prompt and prompt_file are mutually exclusive` / `prompt is required (or set prompt_file)` / `prompt_file must not be empty` | Each step must set exactly one of inline `prompt` or `prompt_file` with a non-empty value. Remove the other field and provide a path/file |
| `failed to load prompt file: prompt file "..." : file not found / is a directory / is not a regular file / is too large ...` | The step's `prompt_file` (for example `.alurai/skills/<id>/SKILL.md`) is missing, non-regular, unreadable, or over 1 MiB. Relative paths resolve from the project root (`-dir` for `run`, cwd for `validate`), not from the flow file's directory; check the path/permissions/size. Preflight fails before a run or model call |
| `on_failure.retry.max_attempts: expected a positive integer` / `delay: expected a Go duration string` / `action: expected "abort" or "goto"` / `goto: ... references an unknown step` / `max_rounds ...` | Invalid `on_failure` configuration. Use `max_attempts` > 0, duration strings (`2s`, `500ms`), `action: abort|goto`, `goto` as another existing step id (not self), and `max_rounds` > 0 only with `action: goto`; `validate`/`run` reject this before prompts/files/runs |
| `invalid use of .Failure: ...` | Only `.Failure.Step`, `.Failure.Round`, and `.Failure.Error` are allowed. Do not print/alias/index the whole `.Failure` object or use unknown fields/chains; guard recovery prompts with `{{ if .Failure.Step }}` because dry-run uses zero values |
| `step #N "...": on_failure goto "..." exceeded max_rounds (N)` | The step failed again after its allowed failure jumps. The target and later steps did not run; the failed attempt remains recorded failed. Increase `max_rounds` or make recovery address the cause; `.Failure` error text is log-safe only |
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
| `invalid JSON output: missing required field "verdict"` | The step's final output was valid JSON but omitted a field listed in `output.schema.required`. Make the prompt clearly ask for the required fields and JSON-only output. If `on_failure.retry` is configured the attempt may be retried (bounded); otherwise there is no automatic retry/repair (default fail-fast) |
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
| Repeated step ids in report `steps:` / multiple `run.json` entries / `.attempt-N.*` files | Normal when a `route` loop jumps back, `on_failure` retries, or a failure `goto` re-enters a step. Each execution/attempt is recorded separately with its own artifacts and `run.json` entry (`attempt`, `retry_attempt`, `loop_from`, `loop_round`, `failure_from`, `failure_round`); attempt 1 keeps `NN_<id>.*` names and attempt N ≥ 2 uses `NN_<id>.attempt-N.*` |
| `step failed; retrying` in the log / `status: succeeded` with `plan=failed` in `steps:` | A retryable attempt failed and `on_failure.retry` retried it; the attempt remains recorded failed while the later attempt succeeded and the run recovered. Prompt/file/template errors, cancellation, and artifact errors are not retried. Use `-log-level debug` and search `step failed; retrying`/`step failed; routing on failure` for retry/failure-jump metadata |
| `failed to render prompt: template "prompt" execution failed at line ...` | A template expression failed at runtime (for example `range` over a scalar or a removed conversion method). The diagnostic is intentionally sanitized and never contains model field values; existing `.Steps` access and `missingkey=error` messages still work |
| `invalid template expression: printing or passing the root template data is not allowed` | Root data printed or passed at top level or inside `if` (which does not rebind dot), such as `{{ . }}`, `printf "%v" .`, or aliasing the root, would dump validated JSON and loaded `.File` contents. Access `.Input`, `.Steps.<id>.Output`, `.Steps.<id>.JSON.<required-field>`, or `.File "path"` directly instead; contextual dot inside `with`/`range` (`{{ with .Input }}{{ . }}{{ end }}`, `{{ range .Steps }}{{ . }}{{ end }}`) is allowed |
| `invalid JSON output at root: output is empty` | A step with an `output` contract produced empty/whitespace-only text. Without a contract the older `empty agent output` error applies |
| `error: step #N "...": empty agent output` | Model finished without any text answer; rerun with `-save-output` and check the step's `stderr.txt`/events, or try another model/prompt |
| `error: step #N "...": step timeout exceeded: opencode did not finish within the time limit` | Only when `-timeout` was set above `0`; the step exceeded that limit. Increase `-timeout`, disable it with `0`, or split the step |
| `step #N "...": run canceled` | The run context was interrupted (`Ctrl+C`/signal or a canceled tool); terminal mode sends `SIGINT` to OpenCode, child-session mode calls the child session's `/interrupt` endpoint |
| `tool_errors` > 0 in `run.json` | A tool action was rejected (`ask`/deny permission); configure OpenCode permissions or adjust the prompt not to use that tool |
| `artifacts: core-only` in the report | Normal without `-save-output`: core state and successful step outputs were saved under the listed `state:` directory, but prompt/events/stderr/log files were not. Use `-save-output` (or `/run-flow --save-output ...`) when you need full artifacts/logs; run directories are never deleted automatically |
| `artifacts:` shows the run directory path | Full artifacts were enabled (`-save-output` now or stored on the run); prompts, events, stderr, and `alurai.log.jsonl` are present beside core state |
| `error: no resumable run found in "..."` / `error: multiple resumable runs found; pass a run-id` | Resume candidate selection: 0 unfinished runs is an error; more than 1 prints safe `run_id`/flow/status/progress metadata and requires an explicit `alurai resume <run-id>`. It never auto-selects when ambiguous |
| `error: run "..." has already succeeded; start a new run instead` | A completed run cannot be resumed; start `alurai run` (or `/run-flow`) for new work |
| `error: run "..." is locked by process N` / `locked by an active process` | Another `alurai` process owns that run. Wait for it to finish or stop it; a stale lock from a dead PID is cleared automatically on Unix. On non-Unix, remove the stale `lock` only after confirming no owner process is running |
| `error: invalid run id syntax` / `run "..." not found in this project` | The positional `run-id` must match `[A-Za-z0-9][A-Za-z0-9._-]{0,127}` and exist under the `-dir` project's `.alurai/runs/`. An empty `""` argument is rejected, never treated as auto-select |
| `error: run "..." has invalid or unsupported resume state` / `cannot restore output for step ...` | `run.json`, `flow.yaml` snapshot, or a stored step output is missing, modified, invalid for its JSON schema, or over the size limits (16 MiB `run.json`, 1 MiB snapshot, 64 MiB output). Resume refuses to guess or overwrite state; recreate the run or restore the files from backup if you have them |
| `alurai resume` rejects `-flow`/`-input`/`-bin`/`-harness` or unknown flags | `resume` takes only `-dir`, `-timeout`, `-log-level`, `-save-output`, `-parent-session`, `-check`, `-continue`, `-feedback`, and optional `[run-id]`; it reads flow/input from state and uses `opencode` from `PATH`. Invalid usage exits `2` |
| `resume` fails after changing the flow YAML file | Resume deliberately uses the saved `flow.yaml` snapshot, not the edited project flow. `prompt_file`/`.File` files are re-read per new attempt; if those changed, fix/restore them or start a new run |
| `prompt_file`/`.File` error on resume | New attempts re-load those files with the same limits (regular readable file ≤ 1 MiB); fix the file/path. Prompt errors are not retried |
| Unexpected output/step behavior | Rerun with `-save-output -log-level debug`, then inspect `NN_<id>.prompt.txt`, `NN_<id>.output.txt`, `NN_<id>.events.ndjson` (and `.attempt-N.*` for repeated attempts), and logs. Raw output/values appear only in raw artifacts (when saved) and successful reports, never in `run.json` errors or the operational log |
