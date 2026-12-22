# Use Alurai in OpenCode chat (`/run-flow`)

`/run-flow` is optional. It is registered by the **Alurai OpenCode server
plugin** (`examples/opencode/plugins/alurai.ts`), installed by
`alurai install-command`. It is not built into the `alurai` binary and needs no
custom agent or command markdown file.

Install or upgrade the plugin first if you have not already:
[Install Alurai](01-install.md#2-optional-install-the-run-flow-plugin-in-opencode).

The plugin exposes a small set of leading command flags (`--flow`,
`--resume`/`--resume=<run-id>`, `--save-output`, `--`) and maps them to
`alurai`'s CLI, plus an `alurai_respond` tool for replying to a `waiting_human`
run. For the complete CLI flag list, defaults, exit codes, and flag syntax, see
[CLI reference](07-cli-reference.md). Flags that are only available on the CLI
(for example `-timeout`, `-log-level`, `-dir`, `-harness`, `-bin`,
`-parent-session`) cannot be passed through `/run-flow`.

## File installed

Global installation writes (a project-local install uses
`<project>/.opencode/` instead):

- `plugins/alurai.ts` — OpenCode server plugin. On load it registers:
  - the `/run-flow` command (with leading `--flow <path>` / `--flow=<path>`,
    `--resume` / `--resume=<run-id>`, and `--save-output` flags; `--` ends flag
    parsing),
  - the `alurai_run` tool used by the current chat agent to invoke `alurai`, and
  - the `alurai_respond` tool used by the current chat agent to approve
    (`action: "continue"`) or revise (`action: "revise"`, required `feedback`
    verbatim) a `waiting_human` run owned by this chat session, with optional
    explicit `run_id` when needed. Unknown properties are ignored and invalid
    actions/empty feedback/unsafe run ids are rejected without spawning.

Each `/run-flow` command stores a pending request keyed by the chat session
(10-minute expiry): either a `run` request (`input`, optional `flow`,
`save_output`) or a `resume` request (optional explicit `run-id`,
`save_output`, and whether the candidate is `waiting_human`). The `alurai_run`
tool schema declares no properties, so the agent calls it without arguments; the
tool consumes that request once and ignores any arguments supplied by the model
(including any `flow` field the model might invent).

For a `run` request the plugin spawns `alurai run -parent-session
<chat-session-id> -dir .` (plus `-flow <path>` only when `--flow` was given,
and `-save-output` only when requested) in the project directory, passing the
input as one `-input` argument and the flow path as a separate `-flow` argument.
For a `resume` request it spawns `alurai resume -parent-session
<chat-session-id> -dir .` (plus `-save-output` when requested, `-continue` when
the selected candidate is `waiting_human`, and the explicit run ID when given;
never `-input` or `-flow`). `alurai_respond` spawns `alurai resume <run-id>
-continue` or `alurai resume <run-id> -feedback <text>` with `-dir .` and
`-parent-session <chat-session-id>` (plus `-save-output` when the waiting state
for that run was recorded with it). All spawns use direct argv with no shell,
and the plugin sends `SIGINT` to `alurai` when the tool is canceled.

OpenCode discovers project plugins under `.opencode/plugins/` and global
plugins under `~/.config/opencode/plugins/` (or `$XDG_CONFIG_HOME/opencode/plugins/`).
The plugin uses `opencode api`; both `alurai` and `opencode` must be reachable
from OpenCode's environment (`PATH`, or `ALURAI_BIN=/path/to/alurai`).

## Usage

From OpenCode chat in your project:

```text
/run-flow shopping cart feature
```

or without flow input:

```text
/run-flow
```

To save full run artifacts and logs under `.alurai/runs/`, add one or more
leading flags immediately after `/run-flow` (core run state and successful step
outputs are always saved for resume; `--save-output` adds prompts, events,
stderr, and the log):

```text
/run-flow --save-output shopping cart feature
```

To select a flow file for this chat run, add a leading `--flow <value>` or
`--flow=<value>` flag (single-dash aliases `-flow`/`-flow=` are also accepted;
value can be a bare filename searched in project then global `flows/`, a path
relative to the project directory, or absolute):

```text
/run-flow --flow ringkas-dokumen.yaml ringkas dokumen ini
/run-flow --flow .alurai/flows/bugfix.yaml perbaiki login timeout
/run-flow --save-output --flow=.alurai/flows/development.yaml tambah fitur
/run-flow --flow .alurai/flows/bugfix.yaml
/run-flow --flow .alurai/flows/development.yaml --save-output tambah fitur
```

### Resuming in chat

Continue an unfinished run (stopped, failed, timed out, interrupted, or killed)
in the same project from this chat session:

```text
# Automatic only when exactly one resumable run exists for this chat session.
/run-flow --resume

# Choose one explicitly (required when more than one candidate exists).
/run-flow --resume=20261222T105200Z-e0cdcf2e

# Also keep full artifacts for attempts run after resume.
/run-flow --save-output --resume=20261222T105200Z-e0cdcf2e
```

- `/run-flow --resume` must not be combined with input text or `--flow`; the
  plugin rejects that with a clear error before any model turn or spawn.
  `--resume` is bare; pass a run ID only as `--resume=<run-id>` (or
  `-resume=<run-id>`). `--resume=` with an empty or syntactically invalid run
  ID is rejected.
- Before submitting anything, the plugin runs `alurai resume -check` as a
  pre-check. With `--resume` (no run ID) it filters candidates to the project
  directory and `parent_session_id` equal to this chat session: 0 candidates is
  an error, 1 candidate is resumed, and more than 1 prints a safe candidate
  list (`run_id`, flow name, status, last step, progress, updated time) and
  asks you to use `/run-flow --resume=<run-id>`; it never chooses automatically.
  With `--resume=<run-id>` the selected run must belong to this project and
  chat session and be resumable (not succeeded, not locked by an active
  process); otherwise it fails with a clear error.
- If the selected resumable run has status `waiting_human`, `/run-flow
  --resume` (or `/run-flow --resume=<run-id>`) passes `-continue` to `alurai
  resume`, so it approves the reviewed output and continues the flow. To request
  a revision instead, reply in chat via `alurai_respond` (action `revise`) or
  use terminal `alurai resume <run-id> -feedback "<text>"`.
- The pre-check is read-only and runs before the pending invocation, hidden
  instruction, or harness. After it succeeds, the agent calls `alurai_run`
  once without arguments; the plugin ignores model arguments and resumes the
  bound run with `-parent-session <chat-session> -dir .` (plus `-save-output`,
  `-continue` for a waiting run, and the explicit run ID when present).
  Cancellation uses the same interrupt path without a retry.
- The resumed run uses its saved `flow.yaml` snapshot (validated offline
  against the project directory), not the latest flow file; `prompt_file` and
  `.File` references are re-read for new attempts. Succeeded steps are not
  rerun; failed/interrupted steps run again as the next attempt under the same
  run ID. See
  [Resuming an unfinished run](03-running-terminal.md#resuming-an-unfinished-run).
- For a waiting run the deterministic fallback is terminal `alurai resume
  <run-id> -continue` or `alurai resume <run-id> -feedback "<text>"` (and
  `/run-flow --resume=<run-id>` for continue). A plain chat message such as
  `lanjutkan` or `resume` is **not** a `/run-flow --resume` command; while a
  run is actively `waiting_human` for this chat session, its reply is classified
  by the parent agent per the hidden instruction and handled through
  `alurai_respond` (best effort; see [Human verification gates in
  chat](#human-verification-gates-in-chat)).

### Human verification gates in chat

When a flow step declares `human_gate`, the run (or `/run-flow --resume`, or
`alurai_respond`) returns a `waiting_human` report. The chat tool result is
formatted as a review message with:

- `Status: waiting_human`, flow, run ID, steps, gate step, gate round, gate
  question, state, and artifacts, and
- the reviewed step's Markdown output under **Output to review**, followed by a
  short prompt telling you to reply to approve (for example `lanjutkan` or
  `continue`) or describe the changes you want.

The hidden instruction on the parent turn after the tool result tells the model
to display the reviewed output and gate question and **wait** for your reply; it
must not continue or revise on its own. On your next chat reply, a hidden
context instruction classifies the message best-effort:

- An approval/continue reply (for example `lanjutkan`, `setuju`, `approve`,
  `continue`, `ok`) tells the parent to call `alurai_respond` once with action
  `continue`.
- A request for changes tells the parent to call `alurai_respond` once with
  action `revise` and `feedback` set to your message **verbatim** (not
  summarized or shortened). The tool enforces the action, the session/project
  binding, and the verbatim argv spawn.

`alurai_respond` selects only a `waiting_human` run owned by this project and
`parent_session_id`; it never picks a run from another chat session. If more
than one `waiting_human` run matches this session, it refuses to guess and
returns a safe candidate list (`run_id`, flow, status, progress) with explicit
options: call `alurai_respond` again with an explicit `run_id`, run `alurai
resume <run-id> -continue` or `-feedback <text>` in the terminal, or use
`/run-flow --resume=<run-id>` to continue. It calls read-only `alurai resume
-check` before spawning any mutating resume; non-waiting runs in the same
session do not block selecting the single waiting run.

Revision semantics in chat:

- On `/run-flow`, a revision reuses the gated step's native child session when
  it still exists: the same subagent receives a short prompt with your feedback
  and an instruction to return only the complete revised output. Only the new
  assistant turn is read, and the same session is kept for later revisions.
- If the child session is gone/deleted (404/410/session not found), the revision
  creates a new child session under the same parent chat and sends the
  re-rendered initial step prompt plus your feedback block. Terminal mode
  (`-parent-session` omitted) always uses a new `opencode run` process with the
  re-rendered prompt plus feedback. The new session id is stored for later
  revisions.
- Each successful revision updates the effective step output/JSON and asks the
  gate question again (`waiting_human` with the incremented gate round). There
  is no revision limit; only your decision to continue (or stop/abandon) ends
  the loop. A failed/timed-out/invalid-JSON revision keeps the previous output
  and `waiting_human` state so you can reply with feedback again or approve.
- Feedback is stored in local run state/prompt artifacts as sensitive data and
  is passed verbatim to `alurai` as a direct argument (no shell). It is not
  echoed in logs, safe errors, or candidate lists; the reviewed output and gate
  question are shown in chat by design.

The plugin's waiting state (run ID, save flag) is in memory with a 10-minute
TTL, and OpenCode's chat-message hook was not verified for this integration.
After a plugin restart, TTL expiry, or a model misclassification, the context
hook may not inject the waiting instruction, but explicit `alurai_respond`
still runs the read-only `-check` binding and the deterministic terminal
`alurai resume` / `/run-flow --resume=<run-id>` paths remain available.

### Flag parsing

Only the leading flags below are supported in chat. They are parsed by the
plugin before `alurai` is spawned, so their syntax is slightly stricter than
the CLI flags documented in [CLI reference](07-cli-reference.md):

| Chat flag | Value syntax | Notes |
|---|---|---|
| `--flow <path>` or `--flow=<path>` | Space-separated or `=` | Single-dash aliases `-flow` / `-flow=` are accepted. Last value wins. |
| `--resume` | Bare flag (no value) | Single-dash alias `-resume` is accepted. Automatic only when exactly one candidate matches this chat session/project. A `waiting_human` candidate is continued automatically (`-continue`). |
| `--resume=<run-id>` | `=` form only | Single-dash alias `-resume=<run-id>` is accepted. Run ID must match `[A-Za-z0-9][A-Za-z0-9._-]{0,127}`. `--resume=` (empty) is rejected. Cannot be combined with `--flow` or input. |
| `--save-output` | Bare flag (no value) | Single-dash alias `-save-output` is accepted. `--save-output=true` is not recognized in chat. |
| `--` | End of flags | Everything after it is literal input. |

- Flags are only parsed directly after `/run-flow`; `--save-output`/`-save-output`,
  `--flow`/`-flow`, and `--resume`/`-resume` may be repeated and combined in
  any order (last value wins for `--flow` and `--resume=<run-id>`).
- `--resume` and `--resume=<run-id>` cannot be combined with a non-empty input
  or `--flow`; the plugin rejects those combinations with a clear error before
  submitting a chat prompt, creating a pending invocation, or spawning
  `alurai`. `--resume` may be combined with `--save-output`.
- `--flow` without a value, or with an empty value (`--flow=`), is rejected with
  an error before the plugin submits a chat prompt or spawns `alurai`. If
  `--flow` is followed by another token, that token is treated as the path (even
  when it looks like an unknown `--flag`); the CLI then fails clearly if no such
  file exists.
- Use `--` to end flag parsing when the input itself starts with `--`; a later
  `--flow` or `--save-output` (for example
  `/run-flow shopping cart feature --save-output`) is literal input, not a flag:

  ```text
  /run-flow -- --save-output tokens
  /run-flow -- --flow .alurai/flows/bugfix.yaml is literal input
  /run-flow fix login --flow .alurai/flows/bugfix.yaml
  ```

- Paths with spaces are not reliably supported in `/run-flow` (there is no
  shell quoting parser); use the terminal for those. In chat the path is passed
  to `alurai` as a direct process argument (no shell), and relative paths
  resolve against the OpenCode session's project directory.
- If no `--flow` is given, the project `.alurai/flows/flow.yaml` (then the
  global flows fallback) is used. See [Flow resolution](05-flow-resolution.md).
- Before submitting the chat prompt, the plugin runs `alurai validate` for
  the selected flow (or the default flow when omitted); a missing, unreadable,
  non-regular, or invalid flow is rejected immediately with an error and no
  user prompt, model turn, step, or run folder. `--flow` never falls back
  to the default flow when the selected file fails.

## What happens

1. `/run-flow` appears in OpenCode's command menu as a plugin-registered
   command. Running it keeps the **current agent** (Build, Plan, etc.); there is
   no extra runner agent and no agent switch.
2. The plugin command handler parses leading flags in a loop (`--flow <path>`,
   `--flow=<path>`, `--resume`, `--resume=<run-id>`, `--save-output`; `--` ends
   flag parsing) directly after `/run-flow`. For `--resume` it first runs the
   read-only `alurai resume -check` pre-check and rejects missing, ambiguous,
   succeeded, locked, or wrong-session runs with a clear error before any chat
   prompt, pending invocation, or spawn. Otherwise it submits the command as a
   **regular user chat prompt** (`ctx.session.prompt`). The chat column
   therefore shows the exact command the user typed (`/run-flow ...`) as a
   normal user message, just like any other chat turn. The hidden instruction
   asks the current agent to call the plugin tool `alurai_run` once without
   arguments. It is generic and contains no user input, flow path, save flag,
   or resume run ID; it is stored in message metadata and injected into the
   outgoing model context by the plugin's scoped context hook, and is never
   rendered in the chat bubble. The parsed run request (`input`, optional
   `flow`, `save_output`) or resume request (optional explicit `run-id`,
   `save_output`, waiting-continue flag) is stored as a pending invocation for
   that session (10-minute expiry), not left to the model to forward.
3. The current agent calls `alurai_run` without arguments (its schema declares
   no properties); the tool consumes the pending invocation once, ignoring any
   model-supplied arguments. For a `run` request it
   spawns `alurai run -parent-session <chat-session> -dir .` (plus `-flow <path>`
   when selected and `-save-output` when requested) and passes non-empty input
   as a separate `-input` argument. For a `resume` request it spawns `alurai
   resume -parent-session <chat-session> -dir .` plus `-save-output` when
   requested, `-continue` when the selected run is `waiting_human`, and the
   explicit run ID when present (no `-input`/`-flow`). Both use direct argv with
   no shell quoting or expansion. For a `waiting_human` run, the current agent
   can later call `alurai_respond` (or use `/run-flow --resume` to continue) as
   described in [Human verification gates in
   chat](#human-verification-gates-in-chat).
4. Alurai's deterministic engine validates the flow and runs each step
   sequentially. It calls the same `alurai run` engine, so flows with bounded `route` loops/`.Loop`, per-step
   `prompt_file`/skill templates, and `on_failure` retry/failure `goto`/
   `.Failure` work in `/run-flow` mode with the same validation, bounds,
   per-attempt artifacts, `run.json` fields, and privacy rules as terminal runs
   (see [Write flows](02-writing-flows.md#bounded-routing-and-loops-route),
   [Per-step skill files](02-writing-flows.md#per-step-skill-files-prompt_file),
   and [Failure handling](02-writing-flows.md#failure-handling-on_failure)). In
   this mode the OpenCode harness uses `opencode api` to:
   - create a native child session with `parentID` = the chat session and title
     `Alurai: <step-id>` (each step appears in OpenCode's Subagents panel),
   - prompt the child session, then poll `GET /api/session/{id}` with backoff
     until `outcome` is terminal (transient poll errors are retried; the
     experimental `/wait` endpoint is not used),
   - after each child reaches a terminal outcome (or is interrupted on
     cancel/timeout), leave OpenCode's native `<background-result
     kind="subagent">` notification untouched: the harness does not call the
     parent session inbox or delete/filter notifications. OpenCode can show the
     native subagent completion notification (checkmark) in the main chat and
     may add background-result content or additional parent turns; each step
     still remains visible in the Subagents panel,
   - fetch every page of `GET /api/session/{id}/message` (following
     `cursor.next`), extract assistant text and tool errors, then continue to
     the next step. Step failure follows the flow's effective `on_failure`
     policy (default fail-fast: stop immediately); cancellation calls the child
     session's `/interrupt` endpoint and never retries or jumps. After a step
     succeeds (and its `output` JSON validates), a `human_gate` stops with
     `waiting_human` before route/next step instead of continuing; a revision
     reuses that child session (short prompt, new-turn output only) or falls
     back to a new child session under the same parent with the re-rendered
     initial prompt plus the feedback block.
5. While `alurai_run` runs, the normal assistant tool call shows the running
   state in the chat column, and step progress (`Alurai: <step-id> (i/N)`) is
   reported through safe `context.progress` metadata derived from Alurai's
   stderr. Each step also remains visible in the **Subagents** panel as
   `Alurai: <step-id>`. Progress metadata contains only step IDs/indices and
   never includes input/prompt/output. The plugin does not create synthetic
   chat notices; the user sees a normal user message, a normal tool call, and a
   normal assistant Markdown reply (plus any native OpenCode subagent
   notifications as described in step 4). The plugin parses Alurai's
   deterministic report and returns a clean Markdown result for the current
   agent to relay verbatim:
   - success: the **last step's output** is the main Markdown content
     (rendered normally: headings, lists, code blocks, Unicode), followed by a
     `---` separator and compact metadata (`Status`, `Flow`, `Run ID`, `Steps`,
     `State`, `Artifacts`). Raw stdout headers, `output:`, stderr, and
     `exit_code: 0` are not shown in chat;
   - waiting_human: a review message with `Status: waiting_human`, flow/run/
     steps metadata, `Gate step`, `Gate round`, `Gate question`, `State`,
     `Artifacts`, and the reviewed step output under `Output to review`; the
     hidden instruction on that turn asks the parent to display it and wait,
     and the next user reply drives `alurai_respond` (continue or revise). The
     report never includes prompt, `.File`, feedback, stderr, or `exit_code: 0`;
   - failure: a safe summary with `Status: failed`, flow/run/step metadata,
     `Failed step` when present, a fixed safe error category (for example
     `step output failed validation`, `step timed out`, `step execution
     failed`) instead of the raw error/stderr, `State` with the run directory,
     and `Artifacts:` showing `core-only` (or the saved path when full
     artifacts are enabled) plus `Detail: .alurai/runs/<run-id>/alurai.log.jsonl`
     only when that log file exists;
   - cancellation: one safe `Alurai run canceled.` status (stored as the tool
     result when OpenCode interrupts the tool/turn) without retry,
     `on_failure` jump, or raw output; the parent turn may end as
     `interrupted`, and the session remains usable for the next command.
   Alurai does not remove or filter native subagent notifications: the Go child
   harness makes no parent-inbox requests, and the plugin's fail-open context
   hook only injects the hidden instruction into the latest relevant user turn
   (skipping messages with source `subagent`, `shell`, or `codemode` and
   internal progress notices) and filters only Alurai's own internal progress
   notices. Native OpenCode completion notifications (checkmark),
   `<background-result kind="subagent">` messages, and any resulting additional
   parent turns are expected native behavior; each step remains in the
   Subagents panel.
6. Core run state is always saved under `<project>/.alurai/runs/<run-id>/`
   (`run.json`, `flow.yaml` snapshot, successful step output files, lock), so
   `--resume` can continue an unfinished run even if the original run did not
   use `--save-output`. With `--save-output`, prompts, events, stderr,
   `alurai.log.jsonl`, and rendered skill/prompt content are saved too. For
   child-session steps, `NN_<id>.events.ndjson` holds the collected OpenCode
   session messages as JSON lines, and `session_id` in `run.json` is the native
   child session ID. Human-gate revisions are new attempts (`attempt-N` artifacts
   and `run.json` entries) that never overwrite earlier ones; feedback, reviewed
   output, and prompt content stored in state/artifacts are sensitive local data.
   Without `--save-output`, the chat metadata says
   `Artifacts: core-only` (plus the `State:` path), and no prompt/events/stderr
   or log files exist. Core state and output files can contain your input and
   model output; treat `.alurai/runs/` as sensitive local data and exclude it
   from git.

## Notes and limitations

- The plugin tool runs inside the OpenCode server, not in the chat shell tool,
  so long web-research steps are not cut off by the shell tool's foreground
  limit. Child completion is detected by polling the session; canceling the
  tool interrupts the running child session.
- `/run-flow` depends on the current agent calling `alurai_run` once without
  arguments in response to the hidden instruction injected into the normal
  `/run-flow ...` user prompt. The hidden instruction is generic (no input,
  flow path, save flag, or run ID), and the parsed `input`, `flow`,
  `save_output`, or resume run ID are bound by the plugin and cannot be changed
  by any model tool arguments. The pending binding expires after 10 minutes if
  the tool is never called. For guaranteed unattended execution (scripts/CI),
  use terminal `alurai run`.
- The plugin binds the **flow path** you selected, not a snapshot of its
  contents. If the file changes between `/run-flow` and the tool executing (for
  example a model with write permission edits it), the new contents run. Treat
  flow files and referenced `prompt_file`/skill/`.File` files like
  code/configuration: they execute/are read with your OpenCode permissions, and
  `prompt_file`/`.File` files are read again per attempt. Paths outside the
  project and symlinks are followed; the complete selected flow file is always
  copied into the run snapshot `flow.yaml`, and the absolute path appears in
  `run.json` and the logs (the chat report itself still prints only
  `flow: <name>`). There is no flow path sandbox. For a resumed run, Alurai uses
  the saved `flow.yaml` snapshot and ignores later changes to the project flow
  file; `prompt_file`/`.File` files are still read again for new attempts.
- Saved runs are never cleaned up automatically; delete old
  `.alurai/runs/<run-id>/` folders yourself when you no longer need them.
  `alurai runs list` and `alurai runs clean` do not exist yet.
- Resume of interrupted/failed/waiting runs is driven by `/run-flow --resume`
  or `/run-flow --resume=<run-id>` (a waiting run is continued automatically).
  Outside an active `waiting_human` reply handled through `alurai_respond`, a
  plain chat message such as `lanjutkan` is not intercepted and will be handled
  as an ordinary model turn. OpenCode's `chat.message` hook was not verified for
  this integration, so there is no direct chat-message interception; the
  hidden context instruction plus `alurai_respond` is the chat path, and CLI
  `alurai resume` is the deterministic fallback.
- Human-gate reply classification is performed by the parent model following
  the hidden instruction; it can misclassify a message. The tool enforces the
  bound session/project, action, and verbatim feedback, rejects ambiguity
  between multiple waiting runs, and accepts an explicit `run_id`; use the
  terminal/fallback path when deterministic handling is required.
- Waiting state tracked by the plugin is in memory (10-minute TTL). After a
  plugin restart or TTL expiry the context hook no longer injects the waiting
  instruction, but `alurai_respond` still performs the read-only `-check`
  binding and `/run-flow --resume` / terminal `alurai resume` still work.
- Human revisions are unlimited by design (only your decision ends the gate);
  automatic `route`/`on_failure` loops remain bounded by `max_rounds` and
  `retry.max_attempts`. A failed/timed-out/invalid-JSON revision keeps the
  previous output and `waiting_human`; it does not trigger an automatic retry or
  `on_failure` jump. Saved runs (including feedback/output) are never cleaned up
  automatically and are not encrypted; delete `.alurai/runs/<run-id>/` yourself
  when done.
- After `/run-flow`, your session keeps its current agent and sticks to normal
  follow-up behavior; no switch back is needed.
- The command uses Alurai's defaults: `-dir .` (the session's project
  directory), no per-step timeout (`-timeout 0`), log level `info`, core state
  always saved and full artifacts **only with `--save-output`**, and the
  selected leading `--flow` file or, if omitted, the project's
  `.alurai/flows/flow.yaml` or global flow fallback. For other flags (for
  example `-timeout 20m`, `-log-level debug`), use the terminal or `alurai run
  -parent-session <id>` directly; see [CLI reference](07-cli-reference.md).
  Two runs in the same project that modify the same files at the same time are
  not coordinated (the lock is per run, not per project).
- Alurai stays generic: the installed plugin reads the selected flow file (or
  the current project's `.alurai/flows/flow.yaml`); nothing is tied to a
  specific example project.
- Native child sessions still have the chat session as parent and remain
  visible in the **Subagents** panel; each step runs in its own child session.
  Alurai does not remove, cancel, or filter native OpenCode
  `<background-result kind="subagent">` notifications: the child harness makes
  no parent-inbox requests, and the plugin's context hook only injects the
  hidden instruction into the latest relevant user turn and filters Alurai's
  own progress notices. OpenCode may therefore display a native subagent
  completion notification (checkmark), include background-result content in the
  parent context, or trigger an additional parent chat turn. This is native
  OpenCode behavior; each step still remains visible in the Subagents panel.
  The actual flow work happens in those child sessions; the parent chat agent
  only invokes `alurai_run`, relays the formatted Markdown result verbatim, and
  stays on its own agent.
- Chat display is deterministic and does not add a summarizing LLM call. Only
  the last step's output is shown as the main content (intermediate step
  outputs are not dumped into chat), and output is kept verbatim. If that
  output ends with an unclosed Markdown code fence, the metadata block after the
  separator can render inside that fence; close fences in flow prompts or use
  terminal/artifacts for full inspection. Failure messages intentionally show a
  fixed safe category rather than raw provider/harness error text; rerun with
  `--save-output` to get the `Detail:` log path, or use terminal `alurai run`
  for full diagnostics. Preflight `alurai resume -check` errors are also
  reduced to safe categories or the safe candidate list; details are not echoed
  to chat. Preflight `alurai validate` errors are likewise reduced
  to fixed safe categories; a missing flow path is still reported by name
  (for example `flow file "<path>" not found`) so the user can fix it, while
  validator details are not echoed to chat. Output is untrusted flow/model
  content rendered by OpenCode's Markdown renderer; `alurai_run` does not add
  new tools or permissions for the parent model.
- The plugin must be installed and loaded; `alurai` must be visible to
  OpenCode's plugin process (`PATH` or `ALURAI_BIN`) and `opencode` must be
  visible for `opencode api`. Install/upgrade the binary and plugin together:
  after upgrading, run `alurai install-command -force` (or `-global -force`)
  and reload OpenCode. An old plugin with a new binary may still request tool
  arguments or filter subagent notifications; a new plugin with an old binary
  still uses the old child-harness behavior. Progress is surfaced through the
  normal tool running state, safe `context.progress` metadata, and the Subagents
  panel; Alurai does not stream child tokens into the main chat column.
- If `/run-flow` does not appear, or reports that `alurai`, `opencode`, or the
  `alurai_run` tool is missing, see
  [Troubleshooting](08-permissions-and-troubleshooting.md#troubleshooting).
