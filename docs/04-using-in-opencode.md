# Use Alurai in OpenCode chat (`/run-flow`)

`/run-flow` is optional. It is registered by the **Alurai OpenCode server
plugin** (`examples/opencode/plugins/alurai.ts`), installed by
`alurai install-command`. It is not built into the `alurai` binary and needs no
custom agent or command markdown file.

Install or upgrade the plugin first if you have not already:
[Install Alurai](01-install.md#2-optional-install-the-run-flow-plugin-in-opencode).

The plugin exposes a small set of leading command flags (`--flow`,
`--save-output`, `--`) and maps them to `alurai`'s CLI. For the complete CLI
flag list, defaults, exit codes, and flag syntax, see
[CLI reference](07-cli-reference.md). Flags that are only available on the CLI
(for example `-timeout`, `-log-level`, `-dir`, `-harness`, `-bin`,
`-parent-session`) cannot be passed through `/run-flow`.

## File installed

Global installation writes (a project-local install uses
`<project>/.opencode/` instead):

- `plugins/alurai.ts` — OpenCode server plugin. On load it registers:
  - the `/run-flow` command (with leading `--flow <path>` / `--flow=<path>` and
    `--save-output` flags; `--` ends flag parsing), and
  - the `alurai_run` tool used by the current chat agent to invoke `alurai`.

Each `/run-flow` command stores a pending request (`input`, optional `flow`,
`save_output`, 10-minute expiry) keyed by the chat session. The `alurai_run`
tool consumes that request once and ignores the arguments supplied by the model
(including any `flow` field the model might invent).

The plugin spawns `alurai run -parent-session <chat-session-id> -dir .` (plus
`-flow <path>` only when `--flow` was given, and `-save-output` only when
requested) in the project directory, passes the input as one `-input` argument
and the flow path as a separate `-flow` argument (direct argv, no shell), and
sends `SIGINT` to `alurai` when the tool is canceled.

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

To save this run's artifacts under `.alurai/runs/`, add one or more leading
flags immediately after `/run-flow` (default is not to save):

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

### Flag parsing

Only the leading flags below are supported in chat. They are parsed by the
plugin before `alurai` is spawned, so their syntax is slightly stricter than
the CLI flags documented in [CLI reference](07-cli-reference.md):

| Chat flag | Value syntax | Notes |
|---|---|---|
| `--flow <path>` or `--flow=<path>` | Space-separated or `=` | Single-dash aliases `-flow` / `-flow=` are accepted. Last value wins. |
| `--save-output` | Bare flag (no value) | Single-dash alias `-save-output` is accepted. `--save-output=true` is not recognized in chat. |
| `--` | End of flags | Everything after it is literal input. |

- Flags are only parsed directly after `/run-flow`; `--save-output`/`-save-output`
  and `--flow`/`-flow` may be repeated and combined in any order (last value
  wins).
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
   `--flow=<path>`, `--save-output`; `--` ends flag parsing) directly after
   `/run-flow` and submits the command as a **regular user chat prompt**
   (`ctx.session.prompt`). The chat column therefore shows the exact command
   the user typed (`/run-flow ...`) as a normal user message, just like any
   other chat turn. The hidden instruction that tells the current agent to call
   the plugin tool `alurai_run` once is stored in message metadata and
   injected into the outgoing model context by the plugin's scoped context
   hook; it is never rendered in the chat bubble. The parsed `input`, optional
   `flow`, and `save_output` are stored as a pending invocation for that
   session (10-minute expiry), not left to the model to forward.
3. The current agent calls `alurai_run`; the tool consumes the pending
   invocation once, ignoring model-supplied arguments, then spawns `alurai run
   -parent-session <chat-session> -dir .` (plus `-flow <path>` when selected and
   `-save-output` when requested) and passes non-empty input as a separate
   `-input` argument (direct argv, no shell quoting or expansion; empty input
   omits `-input`).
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
     cancel/timeout), best-effort removes that child's pending synthetic
     `<background-result kind="subagent">` notification from the parent session
     inbox via `GET /api/session/{parent}/inbox` and a scoped
     `DELETE /api/session/{parent}/inbox/{id}` (matched by structured metadata
     `source=subagent` + `childID`), so finishing a child does not add raw
     subagent-result blocks or extra assistant turns to the main chat transcript,
   - fetch every page of `GET /api/session/{id}/message` (following
     `cursor.next`), extract assistant text and tool errors, then continue to
     the next step. Step failure follows the flow's effective `on_failure`
     policy (default fail-fast: stop immediately); cancellation calls the child
     session's `/interrupt` endpoint and never retries or jumps.
5. While `alurai_run` runs, the normal assistant tool call shows the running
   state in the chat column, and step progress (`Alurai: <step-id> (i/N)`) is
   reported through safe `context.progress` metadata derived from Alurai's
   stderr. Each step also remains visible in the **Subagents** panel as
   `Alurai: <step-id>`. Progress metadata contains only step IDs/indices and
   never includes input/prompt/output. The plugin does not create synthetic
   chat notices; the user sees a normal user message, a normal tool call, and a
   normal assistant Markdown reply. The plugin parses Alurai's deterministic
   report and returns a clean Markdown result for the current agent to relay
   verbatim:
   - success: the **last step's output** is the main Markdown content
     (rendered normally: headings, lists, code blocks, Unicode), followed by a
     `---` separator and compact metadata (`Status`, `Flow`, `Run ID`, `Steps`,
     `Artifacts`). Raw stdout headers, `output:`, stderr, and `exit_code: 0`
     are not shown in chat;
   - failure: a safe summary with `Status: failed`, flow/run/step metadata,
     `Failed step` when present, a fixed safe error category (for example
     `step output failed validation`, `step timed out`, `step execution
     failed`) instead of the raw error/stderr, and `Artifacts: not saved` or
     the saved path plus `Detail: .alurai/runs/<run-id>/alurai.log.jsonl`;
   - cancellation: one safe `Alurai run canceled.` status (stored as the tool
     result when OpenCode interrupts the tool/turn) without retry,
     `on_failure` jump, or raw output; the parent turn may end as
     `interrupted`, and the session remains usable for the next command.
   If a pending subagent notification cannot be removed by the inbox cleanup
   (for example a version/API mismatch or a race), a scoped context-hook
   fallback hides only notifications whose structured metadata matches a
   verified Alurai child session from the parent model context. It never
   matches by title or message text. Verified child IDs are retained for a
   bounded 10-minute window after the run ends so a notification delivered on
   the model turn after `alurai_run` returns is still filtered; after that TTL
   the state is pruned.
6. With `--save-output`, artifacts, `run.json`, `flow.yaml` snapshot,
   `alurai.log.jsonl`, and rendered skill/prompt content are written to
   `<project>/.alurai/runs/<run-id>/`. For child-session steps,
   `NN_<id>.events.ndjson` holds the collected OpenCode session messages as JSON
   lines, and `session_id` in `run.json` is the native child session ID. Without
   the flag, the chat metadata says `Artifacts: not saved` and no run directory
   is created. Terminal stdout and saved artifacts keep their existing
   deterministic formats.

## Notes and limitations

- The plugin tool runs inside the OpenCode server, not in the chat shell tool,
  so long web-research steps are not cut off by the shell tool's foreground
  limit. Child completion is detected by polling the session; canceling the
  tool interrupts the running child session.
- `/run-flow` depends on the current agent calling `alurai_run` once in response
  to the hidden instruction injected into the normal `/run-flow ...` user
  prompt; the parsed `input`, `flow`, and `save_output` are bound by the plugin
  and cannot be changed by the model's tool arguments.
  The pending binding expires after 10 minutes if the tool is never called. For
  guaranteed unattended execution (scripts/CI), use terminal `alurai run`.
- The plugin binds the **flow path** you selected, not a snapshot of its
  contents. If the file changes between `/run-flow` and the tool executing (for
  example a model with write permission edits it), the new contents run. Treat
  flow files and referenced `prompt_file`/skill/`.File` files like
  code/configuration: they execute/are read with your OpenCode permissions, and
  `prompt_file`/`.File` files are read again per attempt. Paths outside the
  project and symlinks are followed; with `--save-output` the complete selected
  flow file is copied into the run snapshot, and the absolute path appears in
  `run.json` and the logs (the chat report itself still prints only
  `flow: <name>`). There is no flow path sandbox.
- Saved runs are never cleaned up automatically; delete old
  `.alurai/runs/<run-id>/` folders yourself when you no longer need them.
- After `/run-flow`, your session keeps its current agent and sticks to normal
  follow-up behavior; no switch back is needed.
- The command uses Alurai's defaults: `-dir .` (the session's project
  directory), no per-step timeout (`-timeout 0`), log level `info`, artifacts
  **not saved** (use leading `--save-output` to save them), and the selected
  leading `--flow` file or, if omitted, the project's `.alurai/flows/flow.yaml`
  or global flow fallback. For other flags (for example `-timeout 20m`,
  `-log-level debug`), use the terminal or `alurai run -parent-session <id>`
  directly; see [CLI reference](07-cli-reference.md).
- Alurai stays generic: the installed plugin reads the selected flow file (or
  the current project's `.alurai/flows/flow.yaml`); nothing is tied to a
  specific example project.
- Native child sessions still have the chat session as parent and remain
  visible in the **Subagents** panel; each step runs in its own child session.
  Alurai's child harness cancels only that child's own pending
  `<background-result kind="subagent">` notification from the parent inbox, and
  the plugin's context-hook fallback covers the model context for verified
  Alurai child IDs (retained for 10 minutes after the run so delayed
  notifications are also filtered). Other subagents and user messages are never
  matched.
  The actual flow work happens in those child sessions; the parent chat agent
  only invokes `alurai_run`, relays the formatted Markdown result verbatim, and
  stays on its own agent. Cleanup is best-effort: an OpenCode version whose
  inbox API differs, or a notification already delivered before cleanup, may
  still exist in stored transcript history; upgrade the binary and plugin,
  run `alurai install-command -force`, and reload OpenCode.
- Chat display is deterministic and does not add a summarizing LLM call. Only
  the last step's output is shown as the main content (intermediate step
  outputs are not dumped into chat), and output is kept verbatim. If that
  output ends with an unclosed Markdown code fence, the metadata block after the
  separator can render inside that fence; close fences in flow prompts or use
  terminal/artifacts for full inspection. Failure messages intentionally show a
  fixed safe category rather than raw provider/harness error text; rerun with
  `--save-output` to get the `Detail:` log path, or use terminal `alurai run`
  for full diagnostics. Preflight `alurai validate` errors are likewise reduced
  to fixed safe categories; a missing flow path is still reported by name
  (for example `flow file "<path>" not found`) so the user can fix it, while
  validator details are not echoed to chat. Output is untrusted flow/model
  content rendered by OpenCode's Markdown renderer; `alurai_run` does not add
  new tools or permissions for the parent model.
- The plugin must be installed and loaded; `alurai` must be visible to
  OpenCode's plugin process (`PATH` or `ALURAI_BIN`) and `opencode` must be
  visible for `opencode api`. Do not combine old plugin versions with new
  chat/inbox behavior: after upgrading, run `alurai install-command -force`
  (or `-global -force`) and reload OpenCode. A new plugin with an old `alurai`
  binary still formats/progresses but cannot clean up subagent inbox
  notifications; an old plugin with a new binary still gets inbox cleanup but
  may show the raw report. Progress is surfaced through the normal tool running
  state, safe `context.progress` metadata, and the Subagents panel; Alurai does
  not stream child tokens into the main chat column.
- If `/run-flow` does not appear, or reports that `alurai`, `opencode`, or the
  `alurai_run` tool is missing, see
  [Troubleshooting](08-permissions-and-troubleshooting.md#troubleshooting).
