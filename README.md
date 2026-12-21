# Alurai

**AI flows as code for OpenCode** — deterministic control plane; the LLM stays inside OpenCode.

Alurai is a small Go program that reads one YAML file describing ordered agent
steps and runs them deterministically. It has two execution modes:

- **Terminal** — `alurai run` executes each step through
  `opencode run --format json --archived` (independent top-level sessions).
- **OpenCode chat** — `/run-flow` runs through a small OpenCode plugin; each
  step becomes a **native OpenCode child session** (`parentID` = your chat
  session), visible in the **Subagents** panel, executed sequentially.

In both modes, validation, step ordering, fail-fast, optional timeout, optional
artifact/log persistence (`-save-output`), and the deterministic final report
belong to Alurai (Go), not to the chat model.

> Status: **working MVP** (tested 21 Dec 2026 with OpenCode v2.6.5). Scope and
> non-goals are in the [tech plan](docs/tech-plan.md).

## Prerequisites

- **Go 1.27.4+** (see `go.mod`).
- **OpenCode v2.6.5** on `PATH`, already authenticated with a usable model.
  Verify with:

  ```bash
  opencode --version
  opencode models | head
  ```

- `jq` is optional (only for the inspection examples).

Alurai does not manage accounts, credentials, skills, or MCP configuration;
those stay with OpenCode. `alurai install-command` only writes the `alurai`
OpenCode plugin, which registers the `/run-flow` command and its `alurai_run`
tool in OpenCode's global or project config. No separate agent or command
markdown is installed.

## Try it in an existing project

Alurai can be used in two ways:

| Mode | Trigger | Step sessions | Best for |
|---|---|---|---|
| **Terminal** | `alurai run ...` | One `opencode run` process per step (archived top-level sessions) | scripts, CI, deterministic/unattended runs |
| **OpenCode chat** | `/run-flow [--flow ...] <input>` | One **native OpenCode child session** per step (`parentID` = chat session), visible in the **Subagents** panel | interactive use where you want to see the agent(s) at work |

Terminal mode needs only the `alurai` binary and a flow file. OpenCode chat
mode additionally installs a small OpenCode plugin (it registers `/run-flow`
and the `alurai_run` tool; no custom agent or command markdown is needed).

| Piece | Where it goes | How often |
|---|---|---|
| `alurai` CLI binary | `/path/to/alurai/bin/alurai` (built below), on `PATH` or `ALURAI_BIN` | Once per machine |
| OpenCode `/run-flow` integration (optional) | global under `~/.config/opencode/plugins/`, or `<project>/.opencode/plugins/` (only `alurai.ts`) | Once per machine or per project |
| Flow definition | `<project>/.alurai/flows/flow.yaml` by default (legacy `.alurai/flow.yaml` still recognized), or selected with `-flow` / `--flow` (see [Flow resolution](#flow-resolution)) | Once per project |

**Run artifacts are opt-in.** By default (`-save-output=false`) a run writes
nothing under `.alurai/runs/`: it still validates, executes every step, and
prints the report with the final output (in chat, the agent replies with it),
but no `run.json`, logs, prompts, or outputs are saved to the project. Pass
`-save-output` to `alurai run` (or a leading `--save-output` to `/run-flow`)
to persist artifacts under `.alurai/runs/<run-id>/`. If you use that option in a
git repository, add `.alurai/runs/` to `.gitignore`; saved artifacts can
contain your project data and logs. Alurai never deletes saved runs — removing
old run folders is up to you.

In the commands below, `/path/to/alurai` means the folder where this repository
lives, and `/path/to/project` means the root of your project. They are example
paths, not environment variables; replace them with your actual paths.

### 1. Build and put the `alurai` CLI on `PATH` (once per machine)

```bash
cd /path/to/alurai
go build -o bin/alurai ./cmd/alurai
export PATH="/path/to/alurai/bin:$PATH"
```

Verify:

```bash
alurai
```

It should print usage (and exit with code 2). Add the `export PATH=...` line to
your shell profile (for example `~/.zshrc`) so new terminals keep finding
`alurai`.

Notes:

- The first build may download the Go dependency `gopkg.in/yaml.v3`, so it
  needs network access once (or a populated Go module cache).
- Alternative: `go install ./cmd/alurai` installs to `$(go env GOBIN)` if set,
  otherwise `$(go env GOPATH)/bin` (usually `~/go/bin`). Add that directory to
  `PATH` if needed, then verify with `command -v alurai` (which prints the
  resolved binary path only after the directory is on `PATH`).
- For `/run-flow`, OpenCode's process must be able to find both `alurai` and
  `opencode`: start OpenCode from a shell where `command -v alurai` and
  `command -v opencode` succeed, or set
  `ALURAI_BIN=/absolute/path/to/alurai` before starting OpenCode. The plugin
  calls `opencode api` to create child sessions.
- **Development only:** `make build` is equivalent to the `go build` command
  above; `make test`, `make vet`, and `make fmt` run checks.

### 2. Add a flow to your project

```bash
cd /path/to/project
mkdir -p .alurai/flows
cp /path/to/alurai/examples/flow.yaml .alurai/flows/flow.yaml
```

The starter flow is deliberately simple and uses OpenCode's default agent and
model:

```yaml
name: hello
steps:
  - id: greet
    prompt: |
      Reply with one short sentence: hello from {{ .Input }}
```

Check it (no model is called):

```bash
alurai validate
# OK: "hello", 1 step
```

You can keep multiple flows in one project and select one explicitly. Flows
live together in one place per scope (`flows/`), and the default flow is just
`flow.yaml` inside that folder:

```text
.alurai/
  flows/
    flow.yaml                 # default flow, used without a flag
    development.yaml
    bugfix.yaml
```

Legacy `.alurai/flow.yaml` at the project root is still recognized when
`.alurai/flows/flow.yaml` is absent. The same layout applies globally under
`~/.config/opencode/alurai/flows/` (or `$XDG_CONFIG_HOME/opencode/alurai/flows/`).

Save additional flows under `.alurai/flows/` (each with its own unique `name`)
and validate the selected one without calling a model:

```bash
alurai validate -flow .alurai/flows/development.yaml
alurai validate -flow development.yaml   # bare filename: project flows then global flows
# OK: "development", 3 steps
```

`-flow` accepts either a **bare filename** or a **path**:

- Bare filename (no `/`, e.g. `ringkas-dokumen.yaml`) is searched in
  `<project>/.alurai/flows/` first, then the global alurai `flows/` directory.
  Legacy project/global locations are kept as later fallbacks. If not found,
  the error is concise and lists the searched paths as bullets plus available
  flow files.
- A path (containing `/`, `..`, or absolute) is resolved relative to the
  project root (`-dir` for `run`, or the current directory for `validate`) or
  used directly when absolute; it is tried exactly with no fallback.

A selected flow never falls back to the default `flow.yaml`: if the chosen file
is missing, unreadable, not a regular file, or invalid, the command fails with
exit code `1` and an error naming the path (or searched candidates for a bare
filename). `-flow` cannot be combined with a positional `[flow.yaml]` argument
(exit code `2`), and if repeated, the last value wins.

### 3. Run it from the terminal

```bash
cd /path/to/project
alurai run -input "shopping cart feature"
```

Or without input:

```bash
alurai run
```

`alurai run` is synchronous: it prints progress to stderr and the deterministic
report to stdout. By default it does **not** save run artifacts; add
`-save-output` to write `.alurai/runs/<run-id>/` (flow snapshot, `run.json`,
logs, and prompt/output/events/stderr files per step):

```bash
alurai run -input "shopping cart feature" -save-output
```

To run from another directory, point `-dir` at the project root:

```bash
alurai run -dir /path/to/project -input "shopping cart feature"
```

Select a specific flow file with `-flow`. A bare filename is searched in
`.alurai/flows/` then the global flows directory; a relative path is resolved
against the project root (`-dir`), not the shell's current directory; an
absolute path or a path outside the project (for example via `..`) is also
accepted because you chose it explicitly:

```bash
alurai run -dir /path/to/project -flow ringkas-dokumen.yaml -input "ringkas dokumen"
alurai run -dir /path/to/project -flow .alurai/flows/bugfix.yaml -input "perbaiki login timeout"
alurai run -dir /path/to/project -flow /shared/flows/review.yaml -input "review changes" -save-output
```

If you only need terminal/CI usage, you can stop here. The next two steps add
optional `/run-flow` support in OpenCode chat.

### 4. Optional: install `/run-flow` in OpenCode (once per machine)

```bash
alurai install-command -global
```

This installs one file (or its `$XDG_CONFIG_HOME/opencode/...`
equivalent when `XDG_CONFIG_HOME` is set):

```text
~/.config/opencode/plugins/alurai.ts            # registers /run-flow and alurai_run
```

**Reload OpenCode** (`opencode reload`, or `/reload`) from a shell where
`command -v alurai` and `command -v opencode` succeed, so it loads the plugin
and inherits `PATH` (or start it with `ALURAI_BIN=/path/to/alurai`). The plugin
registers the `/run-flow` command itself; there is no `alurai-runner` agent and
no command markdown file.

If you prefer the integration to live in one project (for example to commit it
with the project), run this from the project root instead:

```bash
cd /path/to/project
alurai install-command
# writes .opencode/plugins/alurai.ts
```

`alurai install-command` refuses to overwrite an existing plugin file; pass
`-force` to replace it. If you previously installed an older Alurai version,
rerun with `-force`: the installer removes the obsolete `commands/run-flow.md`
and `agents/alurai-runner.md` files when they still match an old Alurai
template (custom files are left alone with a note), then reload OpenCode.
`/run-flow` is registered by the **OpenCode plugin** shipped by Alurai — not a
built-in OpenCode command and not an `alurai` subcommand. Details and
limitations are in
[Using Alurai from OpenCode](#using-alurai-from-opencode-run-flow).

### 5. Run it from OpenCode chat

From OpenCode chat in `/path/to/project`:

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

The flow path is bound by the plugin when you submit the command, so the model
cannot change or add it through `alurai_run` arguments. Before sending the
synthetic prompt, the plugin runs `alurai validate` for the selected flow (or the
default flow when omitted); a missing or invalid flow is rejected immediately
without a model turn. If `--flow` is omitted, the project
`.alurai/flows/flow.yaml` (then legacy `.alurai/flow.yaml`, then the global
flows fallback) is used as before.

Flags are only parsed directly after `/run-flow`; `--save-output`/`-save-output`
and `--flow`/`-flow` may be repeated and combined in any order (last value wins).
`--flow` without a value, or with an empty value (`--flow=`), is rejected with an
error before the plugin sends a synthetic prompt or spawns `alurai`. If `--flow` is
followed by another token, that token is treated as the path (even when it
looks like an unknown `--flag`); the CLI then fails clearly if no such file
exists. Use `--` to end flag parsing when the input
itself starts with `--`; a later `--flow` or `--save-output` (for example
`/run-flow shopping cart feature --save-output`) is literal input, not a flag:

```text
/run-flow -- --save-output tokens
/run-flow -- --flow .alurai/flows/bugfix.yaml is literal input
/run-flow fix login --flow .alurai/flows/bugfix.yaml
```

Paths with spaces are not reliably supported in `/run-flow` (there is no shell
quoting parser); use the terminal for those. In chat the path is passed to
`alurai` as a direct process argument (no shell), and relative paths resolve
against the OpenCode session's project directory.

> **Upgrading the plugin:** `--flow` support lives in the OpenCode plugin, not
> in OpenCode itself. After upgrading the `alurai` binary, reinstall the plugin
> with `alurai install-command -force` (or `-global -force`) and reload OpenCode
> (`opencode reload` or `/reload`). An older installed plugin treats `--flow ...`
> as literal input and runs the default flow. Upgrade the binary before the
> plugin; a new plugin talking to an old binary fails when `-flow` is passed.

What happens:

1. The plugin registers `/run-flow` as an OpenCode command, so `/run-flow` shows
   up in the command menu just like another plugin/skill command. Selecting it
   keeps your current agent (Build, Plan, etc.) — there is no extra agent.
2. The command handler parses leading flags in a loop (`--save-output`,
   `--flow <path>`, `--flow=<path>`, repeatable; `--` ends flag parsing) directly
   after `/run-flow` and submits a hidden synthetic prompt to the current
   session. A later `--flow` or `--save-output` stays part of the input.
   Its transcript label is exactly what you typed (`/run-flow ...`); the long
   instruction is hidden from the chat. The synthetic prompt tells the current
   agent to call the plugin tool `alurai_run` once. The plugin binds the parsed
   `input`, `flow`, and `save_output` to this command invocation, so `alurai_run`
   uses those values and ignores whatever arguments the model passes.
3. The plugin (`examples/opencode/plugins/alurai.ts`) spawns `alurai run
   -parent-session <chat-session-id> -dir .` (plus `-flow <path>` when selected
   and `-save-output` when requested) with direct argv, without a shell. Alurai
   remains the deterministic orchestrator, while each flow step runs in a
   **native OpenCode child session** whose `parentID` is your chat session. Step
   sessions appear in OpenCode's **Subagents** panel with titles like
   `Alurai: outline`, and run sequentially and synchronously.
4. Each child result is fed into the next step's prompt. After the last step,
   the agent returns `alurai_run`'s content (report + `exit_code`); on failure
   it also includes stderr (`detail:` line when artifacts were saved). With
   `--save-output`, full evidence is in `/path/to/project/.alurai/runs/<run-id>/`;
   without it, the report says `artifacts: not saved` and no run files are
   written.

Notes:

- The plugin tool runs inside the OpenCode server, not in the chat shell tool,
  so long web-research steps are not cut off by the shell tool's foreground
  limit. Child completion is detected by polling the session; canceling the
  tool interrupts the running child session.
- `/run-flow` depends on the current agent calling `alurai_run` once in response
  to the hidden synthetic prompt; the parsed `input`, `flow`, and `save_output`
  are bound by the plugin and cannot be changed by the model's tool arguments.
  The pending binding expires after 10 minutes if the tool is never called. For
  guaranteed unattended execution (scripts/CI), use terminal `alurai run`.
- What the plugin binds is the **flow path you selected**, not a snapshot of its
  contents. If the file changes between `/run-flow` and the tool executing (for
  example a model with write permission edits it), the new contents run. Treat
  flow files like code/configuration: they execute with your OpenCode
  permissions. Paths outside the project and symlinks are followed; with
  `--save-output` the complete selected flow file is copied into the run
  snapshot, and the absolute path appears in `run.json` and the logs (the
  chat report itself still prints only `flow: <name>`). There is no flow path
  sandbox.
- Saved runs are never cleaned up automatically; delete old
  `.alurai/runs/<run-id>/` folders yourself when you no longer need them.
- After `/run-flow`, your session keeps its current agent and sticks to normal
  follow-up behavior; no switch back is needed.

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

### Example final reports

Successful run with `-save-output` (`alurai run` stdout, exit code `0`):

```text
status: succeeded
run_id: 20261220T125249Z-cc20714e
flow: hello
steps: greet=succeeded
artifacts: .alurai/runs/20261220T125249Z-cc20714e/
output:
hello from shopping cart feature
```

Without `-save-output` (the default), the only difference is the artifacts
line — no run folder is created:

```text
artifacts: not saved
```

Failed run with `-save-output` (`alurai run` stdout, exit code `1`; stderr also
gets the `detail:` line):

```text
status: failed
run_id: 20261220T125335Z-8c8fd825
flow: hello
steps: greet=failed
failed_step: greet
error: step #1 "greet": opencode exited with code 1: Model unavailable: fake/missing-model
artifacts: .alurai/runs/20261220T125335Z-8c8fd825/
```

Without `-save-output`, failure reports use `artifacts: not saved` and stderr
has no `detail:` line (there is no log file).

Suppose OpenCode only writes the failure to stderr instead of emitting an error
event; then the `error:` line uses `; stderr: <detail>` instead of `: <detail>`.

When artifacts are saved, report paths follow the `-dir` value exactly as given:
with the default `-dir .` the report shows relative paths such as
`.alurai/runs/<run-id>/`; with `-dir /path/to/project` it shows absolute paths
such as `/path/to/project/.alurai/runs/<run-id>/`. The same applies to the
`detail:` line printed to stderr on failure.

## How it works

1. You write a flow in `.alurai/flows/flow.yaml` (legacy `.alurai/flow.yaml` is also recognized) at the root of your project.
2. `alurai validate` checks the YAML, step rules, and templates **without**
   calling a model.
3. `alurai run` executes the steps one by one:
   - **terminal mode** (default): each step runs through
     `opencode run --format json --archived`;
   - **OpenCode child-session mode** (`-parent-session`, used by `/run-flow`):
     each step creates a native OpenCode child session via `opencode api`,
     prompts it, polls the session outcome until it finishes, and collects all
     message pages, linked to the chat session with `parentID`.
   Each step's output is passed into the next step's prompt; the first failure
   stops the remaining steps.
4. A deterministic final report is printed to stdout and progress goes to
   stderr. With `-save-output`, Alurai creates `.alurai/runs/<run-id>/` and
   stores the flow snapshot, `run.json`, the operational log, and four artifact
   files per attempted step; without it, nothing is written under
   `.alurai/runs/`.

`run` is synchronous: there is no background job or daemon. `SIGINT`/`SIGTERM`
(`Ctrl+C`), tool cancellation, or an optional per-step `-timeout` cancel the
active step context. In terminal mode `opencode` receives `SIGINT` as a process
group so its session and tool shells are interrupted (forced exit after the
5-second `WaitDelay`). In child-session mode Alurai calls the child session's
`/interrupt` endpoint. In `/run-flow` mode, canceling the wrapper kills the
`alurai` process and propagates the interruption to the running child session.

## Writing flows

The starter flow in `examples/flow.yaml` is a one-step flow:

```yaml
name: hello
steps:
  - id: greet
    prompt: |
      Reply with one short sentence: hello from {{ .Input }}
```

A three-step example with output passing:

```yaml
version: 1
name: ecommerce-feature
steps:
  - id: plan
    prompt: |
      Draft a short plan for: {{ .Input }}
  - id: implement
    type: agent
    # Optional; must be a model available in your OpenCode (`opencode models`):
    # model: opencode-go/deepseek-v4.1-flash
    # Optional; must be an agent known to OpenCode (e.g. .opencode/agents/build.md):
    # agent: build
    prompt: |
      Implement this plan:
      {{ .Steps.plan.Output }}
  - id: review
    prompt: |
      Review the following result:
      {{ .Steps.implement.Output }}
```

> **Permissions for implementation steps:** in terminal mode each step runs
> through `opencode run`, which cannot prompt for permissions. If a step needs
> tools (shell/edit/write) and the project's OpenCode permissions answer `ask`,
> the action is rejected automatically and counted as `tool_errors` (the step
> may still finish with text). In `/run-flow` mode steps run as native child
> sessions with the same OpenCode permission rules. Configure `allow`/`deny`
> permissions in the project (for example `.opencode/opencode.json`) or use an
> agent with suitable permissions before relying on steps that edit files. See
> [OpenCode permissions and assets](#opencode-permissions-and-assets).

Fields:

| Field | Required | Default | Description |
|---|---|---|---|
| `version` | no | `1` | MVP only supports version `1` |
| `name` | yes | – | flow name; appears in the report and `run.json` |
| `steps` | yes | – | at least 1 step, executed in order |
| `steps[].id` | yes | – | unique, matches `^[a-z][a-z0-9_]*$`; used in template references |
| `steps[].type` | no | `agent` | MVP only supports `agent` |
| `steps[].prompt` | yes | – | prompt; supports templates |
| `steps[].agent` | no | OpenCode default | passthrough string to `--agent` |
| `steps[].model` | no | OpenCode default | `provider/model` format; see `opencode models` |

Validation rules:

- YAML is decoded strictly: unknown fields are rejected; only one YAML document
  is allowed.
- Templates use `text/template` with `missingkey=error`:
  - `{{ .Input }}` → the `-input` flag value (empty when omitted or run with no
    arguments via `/run-flow`).
  - `{{ .Steps.<id>.Output }}` → the output of a previous step with id `<id>`.
  - Forward references, self-references, or unknown ids are rejected during
    `validate`/render.
- Literal `{{` must be escaped as `{{ "{{" }}`.
- `validate` does **not** check whether `agent`/`model` exist in OpenCode, and
  does not check permissions. Those are only discovered during `run`.
- If `agent`/`model` are omitted, OpenCode uses its configured default agent and
  model. Only set them when you know they exist in your OpenCode environment.

## Using Alurai from OpenCode (`/run-flow`)

### File installed

`/run-flow` is registered by the **Alurai OpenCode server plugin**
(`examples/opencode/plugins/alurai.ts`), installed by `alurai install-command`.
It is not built into the `alurai` binary and needs no custom agent or command
markdown file.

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

After upgrading the `alurai` binary, reinstall the plugin with
`alurai install-command -force` (add `-global` for a global install) and reload
OpenCode so the new `--flow` parsing is active. Older plugins treat `--flow ...`
as literal input and run the default/global flow.

OpenCode discovers project plugins under `.opencode/plugins/` and global
plugins under `~/.config/opencode/plugins/` (or `$XDG_CONFIG_HOME/opencode/plugins/`).
The plugin uses `opencode api`; both `alurai` and `opencode` must be reachable
from OpenCode's environment (`PATH`, or `ALURAI_BIN=/path/to/alurai`).

### Install options

```bash
# Project-local plugin in <project>/.opencode/plugins/alurai.ts
cd /path/to/project
alurai install-command

# Project-local from anywhere
alurai install-command -dir /path/to/project

# Global plugin in ~/.config/opencode/plugins/alurai.ts
alurai install-command -global

# Overwrite an existing plugin file and clean up old Alurai templates
alurai install-command -force
```

`install-command` refuses to overwrite an existing plugin file without
`-force`. On upgrade it removes the obsolete `commands/run-flow.md` and
`agents/alurai-runner.md` files only when they still match an old Alurai
template (user-modified files are left in place with a note). Run
`opencode reload` (or `/reload`) after installing so the plugin and its
`/run-flow` command are loaded.

### What happens on `/run-flow [--flow ...] [--save-output] <input>`

Leading flags immediately after `/run-flow` are parsed:

- `--flow <value>` or `--flow=<value>` (aliases `-flow`/`-flow=`) selects the
  flow file for this run: a bare filename is searched in project then global
  `flows/`, a path is relative to the project directory, or absolute. If
  repeated, the last value wins.
- `--save-output` enables artifact saving for that run (may repeat).
- Flags may be combined in any order.

`--` ends flag parsing and leaves the rest as literal input. Without a leading
flag or `--`, a later `--flow` or `--save-output` (for example
`/run-flow about --save-output tokens`) stays part of the input. An incomplete
`--flow` (no value, or `--flow=`) is rejected with an error before any
synthetic prompt is sent or `alurai` is spawned. Paths with spaces are not
supported reliably in chat because there is no shell quoting parser; use the
terminal for those.

If no `--flow` is given, the project `.alurai/flows/flow.yaml` (then legacy
`.alurai/flow.yaml`, then the global fallback) is used. Before sending the
synthetic prompt the plugin runs `alurai validate`; a missing, unreadable,
non-regular, or invalid flow is rejected immediately with an error and no
synthetic prompt, model turn, step, or run folder. `--flow` never falls back to
the default flow when the selected file fails.

1. `/run-flow` appears in OpenCode's command menu as a plugin-registered
   command. Running it keeps the **current agent** (Build, Plan, etc.); there is
   no extra runner agent and no agent switch.
2. The plugin command handler parses leading flags in a loop (`--flow <path>`,
   `--flow=<path>`, `--save-output`; `--` ends flag parsing) directly after
   `/run-flow` and submits a hidden synthetic prompt to the current session. Its
   transcript label is exactly what the user typed (`/run-flow ...`), while its
   instruction text is hidden from the chat. It tells the current agent to call
   the plugin tool `alurai_run` once. The parsed `input`, optional `flow`, and
   `save_output` are stored as a pending invocation for that session
   (10-minute expiry), not left to the model to forward.
3. The current agent calls `alurai_run`; the tool consumes the pending
   invocation once, ignoring model-supplied arguments, then spawns `alurai run
   -parent-session <chat-session> -dir .` (plus `-flow <path>` when selected and
   `-save-output` when requested) and passes non-empty input as a separate
   `-input` argument (direct argv, no shell quoting or expansion; empty input
   omits `-input`).
4. Alurai's deterministic engine validates the flow and runs each step
   sequentially. In this mode the OpenCode harness uses `opencode api` to:
   - create a native child session with `parentID` = the chat session and title
     `Alurai: <step-id>` (each step appears in OpenCode's Subagents panel),
   - prompt the child session, then poll `GET /api/session/{id}` with backoff
     until `outcome` is terminal (transient poll errors are retried; the
     experimental `/wait` endpoint is not used),
   - fetch every page of `GET /api/session/{id}/message` (following
     `cursor.next`), extract assistant text and tool errors, then continue to
     the next step. Failure stops the run immediately (fail-fast); cancellation
     calls the child session's `/interrupt` endpoint.
5. The plugin returns Alurai's stdout report plus `exit_code`; on failure it also
   includes stderr (progress, and `detail:` only when artifacts were saved). The
   current agent replies with that tool content.
6. With `--save-output`, artifacts, `run.json`, `flow.yaml` snapshot, and
   `alurai.log.jsonl` are written to `<project>/.alurai/runs/<run-id>/`. For
   child-session steps, `NN_<id>.events.ndjson` holds the collected OpenCode
   session messages as JSON lines, and `session_id` in `run.json` is the native
   child session ID. Without the flag, the report says `artifacts: not saved`
   and no run directory is created.

Requirements and limitations:

- The Alurai plugin must be installed and loaded. `/run-flow` works through the
  current agent calling `alurai_run` once in response to the hidden synthetic
  prompt. For guaranteed unattended execution, use terminal `alurai run`.
- `alurai` must be visible to OpenCode's plugin process (`PATH` or `ALURAI_BIN`);
  `opencode` must be visible for `opencode api`.
- Native child sessions have the chat session as parent; their completion also
  emits OpenCode `<background-result kind="subagent">` synthetic messages into
  the parent transcript. This is OpenCode's native subagent mechanism. The
  actual flow work happens in those child sessions; the parent chat agent only
  invokes `alurai_run`, relays its report, and stays on its own agent.
- The command uses Alurai's defaults: `-dir .` (the session's project directory),
  no per-step timeout (`-timeout 0`), log level `info`, artifacts **not saved**
  (use leading `--save-output` to save them), and the selected leading `--flow`
  file or, if omitted, the project's `.alurai/flows/flow.yaml` (legacy
  `.alurai/flow.yaml`) or global flow fallback.
  For other flags (for example `-timeout 20m`, `-log-level debug`), use the
  terminal or `alurai run -parent-session <id>` directly.
- Alurai stays generic: the installed plugin reads the selected flow file (or
  the current project's `.alurai/flows/flow.yaml` / legacy `.alurai/flow.yaml`);
  nothing is tied to a specific example project.
- The plugin binds the selected flow **path**, not its contents. If the file
  changes before `alurai_run` executes, the updated file runs; paths outside
  the project and symlinks are followed. With `--save-output`, the selected
  flow's full contents are copied to the run's `flow.yaml` snapshot and its
  absolute path is recorded in `run.json` and the logs (the chat report still
  prints only `flow: <name>`). Treat flow files as trusted
  code/configuration; this feature is not a sandbox.
- Do not combine old plugin versions with `--flow` expectations: after
  upgrading, run `alurai install-command -force` and reload OpenCode.

## Flow resolution

| Invocation | Flow file used |
|---|---|
| `alurai run ... -flow <name>` (bare filename) | searched in `<dir>/.alurai/flows/<name>` first, then the global alurai `flows/` directory (legacy project/global locations are later fallbacks); normalized to an absolute path; **no** fallback to the default `flow.yaml` |
| `alurai run ... -flow <path>` / `-flow=<path>` | that path, relative to `-dir` (project root) or absolute; normalized to an absolute path; tried exactly with no fallback |
| `alurai validate -flow <name>` (bare filename) | searched in `<cwd>/.alurai/flows/<name>` first, then the global alurai `flows/` directory; normalized to an absolute path |
| `alurai validate -flow <path>` / `-flow=<path>` | that path, relative to the current working directory or absolute; normalized to an absolute path; tried exactly with no fallback |
| `alurai run ... flow.yaml` (positional argument) | that argument path, relative to the shell cwd, kept as-is; `-dir` still controls OpenCode's cwd and the artifacts root |
| `alurai validate flow.yaml` (positional argument) | that argument path, relative to the shell cwd, kept as-is |
| `alurai run` without `-flow` or argument | `<dir>/.alurai/flows/flow.yaml`, then legacy `<dir>/.alurai/flow.yaml`, then global flows fallback; `<dir>` is `-dir` (default `.`) |
| `alurai validate` without `-flow` or argument | `<cwd>/.alurai/flows/flow.yaml`, then legacy `<cwd>/.alurai/flow.yaml`, then global flows fallback |
| global flow locations | `$XDG_CONFIG_HOME/opencode/alurai/flows/flow.yaml` (or `~/.config/opencode/alurai/flows/flow.yaml`), then legacy `.../alurai/flow.yaml` |

Some usage notes:

- **Positional vs flag.** The legacy positional `[flow.yaml]` is relative to
  the shell cwd and kept as-is. The `-flow` flag accepts a bare filename
  (searched in project `.alurai/flows/` then global `flows/`, alongside legacy
  locations) or a path relative to the project root (`-dir` for `run`, cwd for
  `validate`) or absolute, normalized to an absolute path.
  Passing both `-flow` and a positional flow file is invalid usage (exit code
  `2`); `-flow` with an empty value or missing value is also exit code `2`.
  If `-flow` is repeated, the last value wins. Flags must precede the optional
  positional argument (Go `flag` behavior).
- **Failure does not fall back to the default flow.** When `-flow` is given and
  a bare filename is not found after both project and global stages, or a path
  does not exist, is a directory or other non-regular file, cannot be read, or
  fails validation, `run`/`validate` exit `1` with an error naming the resolved
  path/search candidates and cause (for a missing bare filename it also lists
  available flow files). The default `flow.yaml` is never used as a fallback,
  and no Alurai model call, step, or run folder is created.
- **Outside the project is allowed.** Absolute paths, paths with `..`, and
  symlinks to regular files are accepted; there is no sandbox. A selected file
  must be a regular readable file. With `-save-output`, its bytes are copied to
  the run snapshot `flow.yaml` and `run.json.flow_path` (and log `flow_path`)
  records the resolved absolute path. The report still prints `flow: <name>`
  from the YAML; give each flow file a unique `name` and use `flow_path` /
  `flow.yaml` snapshot for audit.
- `validate` has no `-dir` flag; `-flow` and a positional file argument resolve
  relative to the current working directory. To validate a project flow from
  elsewhere, pass the file path:
  `alurai validate /path/to/project/.alurai/flows/flow.yaml` or
  `alurai validate -flow /path/to/project/.alurai/flows/bugfix.yaml`.
- `validate` never calls OpenCode/LLM and never creates files under
  `.alurai/runs/`.
- Install a global flow when a project has no `.alurai/flows/flow.yaml`. Use
  `~/.config/opencode/alurai/flows/flow.yaml` when `XDG_CONFIG_HOME` is unset:

  ```bash
  mkdir -p ~/.config/opencode/alurai/flows
  cp /path/to/project/.alurai/flows/flow.yaml ~/.config/opencode/alurai/flows/flow.yaml
  alurai run -dir /path/to/project -input "shopping cart feature"
  ```

  If `XDG_CONFIG_HOME` is set, use
  `$XDG_CONFIG_HOME/opencode/alurai/flows/flow.yaml` instead:

  ```bash
  mkdir -p "$XDG_CONFIG_HOME/opencode/alurai/flows"
  cp /path/to/project/.alurai/flows/flow.yaml "$XDG_CONFIG_HOME/opencode/alurai/flows/flow.yaml"
  alurai run -dir /path/to/project -input "shopping cart feature"
  ```

## CLI reference

```text
alurai validate [-flow string] [flow.yaml]
alurai run [-input string] [-dir string] [-timeout duration] [-harness string] [-bin string] [-log-level string] [-parent-session string] [-save-output] [-flow string] [flow.yaml]
alurai install-command [-dir string] [-global] [-force]
```

**Important:** because Go's `flag` package is used, flags must come **before**
the optional flow file argument. Correct:
`alurai run -input "..." flow.yaml`; incorrect:
`alurai run flow.yaml -input "..."`. `-flow` cannot be combined with the
positional `flow.yaml` argument; use one or the other.

`run` flags:

| Flag | Default | Meaning |
|---|---|---|
| `-input` | `""` | Value for `{{ .Input }}` |
| `-dir` | `.` | Project root; OpenCode runs here and (with `-save-output`) `.alurai/runs/` is created here. Must exist and be a directory. Relative `-flow` paths resolve against this directory |
| `-timeout` | `0` | Per-step timeout; `0` disables it (no deadline); negative is invalid |
| `-harness` | `opencode` | Harness to use; MVP only supports `opencode` |
| `-bin` | `opencode` | Path/name of the OpenCode executable |
| `-log-level` | `info` | `debug\|info\|warn\|error` for `alurai.log.jsonl` (written only with `-save-output`); other values = exit 2 |
| `-parent-session` | `""` | OpenCode parent session ID; runs each step as a native child session via `opencode api` instead of `opencode run` (used by `/run-flow`) |
| `-save-output` | `false` | Save run artifacts under `.alurai/runs/<run-id>/` (flow snapshot, `run.json`, artifacts, log). When false, nothing is written under `.alurai/runs/` and reports show `artifacts: not saved` |
| `-flow` | `""` | Select the flow: bare filename (e.g. `ringkas-dokumen.yaml`) is searched in `<dir>/.alurai/flows/` then global `flows/`; a path resolves relative to `-dir` or absolute; never falls back to default `flow.yaml`; cannot be combined with positional `flow.yaml`; empty value invalid; repeated flag uses last value |

`validate` flags:

| Flag | Default | Meaning |
|---|---|---|
| `-flow` | `""` | Select the flow: bare filename is searched in `.alurai/flows/` then global `flows/`; a path resolves relative to the current directory or absolute; never falls back to default `flow.yaml`; cannot be combined with positional `flow.yaml`; empty value invalid; repeated flag uses last value |

`install-command` flags:

| Flag | Default | Meaning |
|---|---|---|
| `-dir` | `.` | Project root for project-local installation; must exist and be a directory. Cannot be combined with `-global` |
| `-global` | `false` | Install the integration under `$XDG_CONFIG_HOME/opencode/` or `~/.config/opencode/` |
| `-force` | `false` | Overwrite an existing plugin file and remove obsolete Alurai command/agent templates |

Exit codes:

| Code | Meaning |
|---|---|
| `0` | Success (`validate` OK / `run` completed all steps / command installed) |
| `1` | Validation failure, step failure, timeout, runtime/IO error, existing integration file without `-force` |
| `2` | Invalid CLI usage (bad flag/argument, missing `-dir`, etc.) |

`validate` prints `OK: "<name>", <N> step` (or `steps`) to stdout.

On a successful `run`, `output:` contains only the **last step's** output. All
step outputs are in the `NN_<id>.output.txt` files when artifacts are saved. A
failed run still prints the deterministic report to stdout. With
`-save-output`, it also prints `detail: <...>/alurai.log.jsonl` to stderr; without
it, the report says `artifacts: not saved` and there is no `detail:` line. If a
run fails before a run is created (for example flow not found/invalid or bad
flags), stdout is empty and the error only goes to stderr.

## Artifacts and logs

Artifacts are **opt-in**: pass `-save-output` (or a leading `--save-output` to
`/run-flow`). Each saved run creates `.alurai/runs/<run-id>/` under the `-dir`
project root (`run-id = YYYYMMDDTHHMMSSZ-<8 random hex>` UTC):

```text
.alurai/runs/<run-id>/
  flow.yaml                  # flow snapshot taken at run time
  NN_<id>.prompt.txt         # rendered prompt for that step
  NN_<id>.output.txt         # step answer
  NN_<id>.events.ndjson      # terminal mode: raw OpenCode NDJSON; /run-flow child mode: collected session messages JSONL
  NN_<id>.stderr.txt         # OpenCode stderr
  run.json                   # status, steps, session_id, exit_code, duration, error
  alurai.log.jsonl           # operational JSONL log, no prompt/output content
```

Without `-save-output`, Alurai does not create `.alurai/runs/` or any run files
and keeps the run state only in memory for the duration of the process (the
final output still goes to stdout/chat). `run_id` and the report shape stay the
same, except the artifacts line reads `artifacts: not saved`.

Saved runs are kept until you delete them; Alurai has no retention policy or
automatic cleanup. Example inspection from the project root:

```bash
# Replace <run-id> with the value from the report's run_id field.
jq '{status, error, steps}' .alurai/runs/<run-id>/run.json
jq . .alurai/runs/<run-id>/alurai.log.jsonl
```

- **`run.json`**: run/step status, `session_id`, `exit_code`, `tool_errors`,
  duration, artifact file paths, error. Rewritten atomically after each step.
  `flow_path` is the effective flow path: when selected with `-flow` it is the
  resolved absolute path; default and positional invocations keep their prior
  form. The `flow.yaml` snapshot is the selected file's bytes.
- **`alurai.log.jsonl`**: operational log built on `log/slog` JSON handler, one
  JSON object per line with UTC RFC3339 timestamp in the `time` field, `level`,
  `msg`, `component`, `run_id`, `flow_name`, and step fields (`step_id`,
  `step_index`, `duration_ms`, `session_id`, `exit_code`, `tool_errors`,
  `output_bytes`, etc.).
- **Never logged**: prompt content, model output, raw NDJSON, OpenCode stderr,
  environment variables, or credentials.
- `run.json`, step artifacts, and `alurai.log.jsonl` may contain your project
  data; treat `.alurai/runs/` as local sensitive data and exclude it from git
  (`.alurai/runs/`). This is one reason saving artifacts is opt-in and off by
  default.
- For more detailed logs, rerun with `-save-output -log-level debug`:

  ```bash
  alurai run -dir /path/to/project -input "shopping cart feature" -save-output -log-level debug
  ```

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

| Symptom | Cause / fix |
|---|---|
| `alurai: command not found` | Add the directory containing the built binary to `PATH`: `export PATH="/path/to/alurai/bin:$PATH"`, or for `go install` use the path printed by `command -v`/`go env GOBIN`/`go env GOPATH`; add the export to your shell profile |
| `/run-flow` is not recognized in OpenCode | Check the plugin file exists (`~/.config/opencode/plugins/alurai.ts` or project `.opencode/plugins/alurai.ts`); run `opencode reload`; install with `alurai install-command` / `-global`; remove any old command/agent templates with `alurai install-command -force` |
| `/run-flow -flow ...` / `--flow ...` is treated as literal input / default flow runs | The installed OpenCode plugin is older and does not parse flow flags. After upgrading the `alurai` binary, run `alurai install-command -force` (or `-global -force`) and reload OpenCode. Also remember flow flags are only recognized as leading flags; after input or `--` they are literal input. |
| `/run-flow` says `alurai` missing / plugin tool to run error | The OpenCode plugin process cannot find the binary. Start OpenCode from a shell where `command -v alurai` succeeds or set `ALURAI_BIN=/absolute/path/to/alurai` before starting OpenCode |
| `/run-flow` replies about `alurai_run` tool missing | The plugin `plugins/alurai.ts` is not loaded. Confirm it exists in global/project `.opencode/plugins/`, run `opencode reload`, or reload OpenCode |
| `/run-flow` replies without running the flow | The current agent must call `alurai_run` once after the plugin's hidden prompt; retry, or use `alurai run` from the terminal for a guaranteed trigger |
| `alurai_run` says `no pending /run-flow invocation for this session` | The agent called the tool without a bound `/run-flow` command, after the 10-minute pending expiry, or after a previous call already consumed it. Start the request with `/run-flow` again |
| Subagent steps do not appear in the panel | Check the plugin is installed and that the flow ran with `-parent-session`; inspect the report (or `run.json` step `session_id` when `--save-output` was used) and `GET /api/session?parentID=<chat-session>` |
| `opencode models` fails with `Managed service port ... already in use` | Another/stale OpenCode background service is holding the port; close other OpenCode instances or restart OpenCode, then retry. It is not an Alurai error |
| `error: flow file not found; searched: ...` | No `-flow`/positional flow was given and none of the default candidates (`<dir>/.alurai/flows/flow.yaml`, legacy `<dir>/.alurai/flow.yaml`, global flow paths) exists. `cd` to the project root, pass `-dir`, or give a flow filename/path/`-flow` |
| error: flow file "<name>" not found<br>searched:<br>&nbsp;&nbsp;- ...<br>available flows: ... | The bare filename passed to `-flow` was not found in the project flows directory or the global flows directory. Fix the filename/path; the bulleted `searched` list shows tried paths and `available flows` shows flows found in those locations |
| `error: flow file not found: "/.../x.yaml"` / `error: flow path "..." is a directory` / `is not a regular file` | The explicit positional file or `-flow` file failed. With `-flow` there is **no** default/global fallback; check the path (relative `-flow` resolves against `-dir`, positional against shell cwd) and that it is a readable regular file. No Alurai model call, step, or run folder was created |
| `error: -flow cannot be combined with a positional flow file argument` / `error: -flow must not be empty` | Invalid usage (exit 2). Use either `-flow <path>` or positional `[flow.yaml]`, not both; give `-flow` a non-empty value |
| `error: flow "..." is invalid: ...` | Fix the YAML per the rules; the error names the flow file path. Run `alurai validate -flow <path>` to check a selected flow offline |
| `/run-flow --flow` fails with `--flow requires a non-empty path` | The chat command requires a value (`--flow <path>` or `--flow=<path>`); the error is reported before any model turn or run. Paths with spaces in chat are not supported reliably; use the terminal |
| `--flow` fails on an older `alurai` binary (`flag provided but not defined: -flow`) | Upgrade the `alurai` binary before installing the new plugin, then run `alurai install-command -force` and reload OpenCode |
| `error: -dir directory "..." not found` / `is not a directory` | `-dir` must exist and be a directory |
| `error: -dir cannot be used with -global` | `install-command -global` takes no project directory; omit `-dir` |
| `error: file already exists: ...` | Use `alurai install-command -force` to overwrite the existing plugin file |
| `error: invalid log level ...` / `-timeout must not be negative` / `harness ... is not supported` | Bad flag value; exit 2; use `debug\|info\|warn\|error`, timeout `>= 0` (`0` disables), harness `opencode` |
| `error: step #N "...": opencode exited with code 1: Model unavailable: ...` | Model is unavailable or misspelled; check `opencode models` or omit `model` to use OpenCode's default |
| `error: step #N "...": empty agent output` | Model finished without any text answer; rerun with `-save-output` and check the step's `stderr.txt`/events, or try another model/prompt |
| `error: step #N "...": step timeout exceeded: opencode did not finish within the time limit` | Only when `-timeout` was set above `0`; the step exceeded that limit. Increase `-timeout`, disable it with `0`, or split the step |
| `step #N "...": run canceled` | The run context was interrupted (`Ctrl+C`/signal or a canceled tool); terminal mode sends `SIGINT` to OpenCode, child-session mode calls the child session's `/interrupt` endpoint |
| `tool_errors` > 0 in `run.json` | A tool action was rejected (`ask`/deny permission); configure OpenCode permissions or adjust the prompt not to use that tool |
| `artifacts: not saved` in the report | Normal default (`-save-output` false): no run files were written. Use `-save-output` (or `/run-flow --save-output ...`) when you want artifacts/logs, then delete old `.alurai/runs/<run-id>/` folders yourself |
| Unexpected output/step behavior | Rerun with `-save-output -log-level debug`, then inspect `NN_<id>.prompt.txt`, `NN_<id>.output.txt`, `NN_<id>.events.ndjson`, and logs |

## Development

```bash
cd /path/to/alurai
make build     # builds bin/alurai (same as go build -o bin/alurai ./cmd/alurai)
make test      # go test ./... (fully offline; no real model/opencode calls)
make vet       # go vet ./...
make fmt       # gofmt -l .
bun test examples/opencode/plugins/alurai.test.ts  # plugin parse/binding tests
```

The test suite never calls a real model or the OpenCode CLI; integration with
OpenCode was verified manually using fake binaries, a standalone OpenCode
server, and a real flow, as noted in `docs/`.

## MVP scope

Included: one ordered YAML flow, `.Input`/`.Steps.<id>.Output` templates,
optional per-step `agent`/`model`, offline validation, explicit flow selection
via `-flow <path>` on `run`/`validate` and leading `--flow <path>` /
`--flow=<path>` on `/run-flow` (multiple flow files per project, no fallback
when explicitly selected), an optional per-step timeout (`-timeout`, disabled
by default; the same limit applies to every step), fail-fast, opt-in artifacts
+ `run.json` (`-save-output`, off by default), JSONL logs, a deterministic final
report, `alurai install-command`, and the `/run-flow` OpenCode integration
(plugin-registered `/run-flow` command and `alurai_run` tool, native child
sessions for each step, no extra agent). In child-session mode, completion is
detected by polling the session outcome and all message pages are collected.

Not included yet (roadmap): retry, routing/loops, `shell` steps/gates, validated
JSON output, human gates/approval via server API, tracker, dashboard,
`config.yaml` (project-level config), separate timeout values per step, automatic
cleanup/retention for saved runs, a flow registry/auto-discovery or short flow
names/aliases (`--flow bugfix`), additional `/run-flow` flags beyond `--flow`
and `--save-output`, interactive flow pickers, and flow path sandboxing.

## Document map

- [Idea, research, and MVP design](docs/ide.md) (Indonesian)
- [MVP tech plan](docs/tech-plan.md) (Indonesian)
- [Implementation steps](docs/implementation-steps.md) (Indonesian)
- [OpenCode v2.6.5 spike results](docs/spike-opencode.md) (Indonesian)
- [Code walkthrough and architecture — single HTML page](docs/cara-kerja-alurai.html) (Indonesian)

## Name

- Product: **Alurai**
- Repo / module / binary: `alurai`
- Origin: *alur* + *AI* — flow first, AI inside.
