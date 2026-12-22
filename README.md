# Alurai

**AI flows as code for OpenCode** — deterministic control plane; the LLM stays inside OpenCode.

Alurai is a small Go program that reads one YAML file describing ordered agent
steps and runs them deterministically. It has two execution modes:

| Mode | Trigger | Step sessions | Best for |
|---|---|---|---|
| **Terminal** | `alurai run ...` | One `opencode run` process per step (archived top-level sessions) | scripts, CI, deterministic/unattended runs |
| **OpenCode chat** | `/run-flow [--flow ...] <input>` | One **native OpenCode child session** per step (`parentID` = chat session), visible in the **Subagents** panel | interactive use where you want to see the agent(s) at work |

In both modes, validation, step ordering, bounded failure handling (retries
and optional failure jumps; fail-fast by default), optional per-step human
verification gates (`human_gate`: pause as `waiting_human` for approve/continue
or unlimited feedback revisions with `.Human` context, reusing the chat child
session when available), optional timeout, always saved core run state for
resuming (`alurai resume`, `/run-flow --resume`), optional full artifacts/logs
(`-save-output`), and the deterministic final report belong to Alurai (Go), not
to the chat model.

> **Scope:** Alurai makes the **flow** deterministic, not the model. It does not
> replace OpenCode or control how the AI reasons. Agents, models, skills, MCP
> servers, tools, commands, and permissions still follow your OpenCode
> configuration; Alurai validates and orders the steps, then runs each step
> through OpenCode with those settings.

> Status: **working MVP** (tested 21 Dec 2026 with OpenCode v2.6.5).

## Quick start

Requirements: **Go 1.27.4+** and **OpenCode v2.6.5** on `PATH`, already
authenticated with a usable model. See [Install Alurai](docs/01-install.md) for
prerequisites, alternatives (`go install`, `ALURAI_BIN`), and plugin setup.

Build the CLI and put it on `PATH`:

```bash
cd /path/to/alurai
go build -o bin/alurai ./cmd/alurai
export PATH="/path/to/alurai/bin:$PATH"
```

Add a flow to a project, validate it, and run it:

```bash
cd /path/to/project
mkdir -p .alurai/flows
cp /path/to/alurai/examples/flow.yaml .alurai/flows/flow.yaml

alurai validate
alurai run -input "shopping cart feature"
```

Every run saves its core state and step outputs under `.alurai/runs/<run-id>/`
(`run.json`, `flow.yaml` snapshot, successful step outputs, and a lock) so an
unfinished run can continue later with `alurai resume`. A flow step with
`human_gate` stops with status `waiting_human` (exit `0`, lock released, no
waiting timeout) and can be approved (`alurai resume <run-id> -continue`) or
revised (`alurai resume <run-id> -feedback "<changes>"`) without a revision
limit. Core state can contain your input, model output, reviewed output, and
feedback: add `.alurai/runs/` to `.gitignore` and do not share it. Pass
`-save-output` to also save full artifacts and logs (rendered prompts, raw
events, stderr, `alurai.log.jsonl`). See
[Artifacts and logs](docs/06-artifacts-and-logs.md) and
[Resuming runs](docs/03-running-terminal.md#resuming-an-unfinished-run).

For a complete flow using every currently supported field and prompt variable,
see [`examples/flow-complete.yaml`](examples/flow-complete.yaml) and
[Write flows](docs/02-writing-flows.md#complete-example). Steps can keep their
prompt templates in separate skill files (`prompt_file`, for example
`.alurai/skills/<step-id>/SKILL.md`), and optional `on_failure` policies provide
bounded retries (`delay`/`backoff`) plus failure `goto` with `.Failure` context
(see [Failure handling](docs/02-writing-flows.md#failure-handling-on_failure)).

Optional — use `/run-flow` from OpenCode chat:

```bash
alurai install-command -global   # or run without -global inside a project
```

Reload OpenCode (`opencode reload` or `/reload`), then in chat in your project:

```text
/run-flow shopping cart feature
```

`/run-flow` appears as a normal user chat message; its hidden instruction asks
the agent to call `alurai_run` once without arguments (the plugin binds input,
flow, flags, and resume state). Native OpenCode subagent completion
notifications remain enabled and each step stays visible in the Subagents panel
(`Alurai: <step-id>`), so OpenCode may show a completion notice, background
result, or additional parent turn. The assistant replies with a normal Markdown
chat message: the last step's output is the main rendered content, followed by
compact metadata (status, flow, run ID, steps, state, artifacts). Progress
appears through the tool running state; failures show a safe summary instead of
raw report/stderr output. For a `waiting_human` report the agent shows the
reviewed output and gate question, then waits for your reply (`alurai_respond`
handles continue or verbatim feedback in that chat session). Continue an
unfinished run in chat with `/run-flow --resume` or
`/run-flow --resume=<run-id>`. See
[Use Alurai in OpenCode chat](docs/04-using-in-opencode.md).

## Documentation

| Page | What it covers |
|---|---|
| [Install Alurai](docs/01-install.md) | Prerequisites, building the CLI, `PATH`, installing/upgrading the OpenCode plugin |
| [Write flows](docs/02-writing-flows.md) | YAML format, step fields, prompt variables, per-step skill files (`prompt_file`), validated JSON output, bounded routes/loops, failure handling (`on_failure`), human verification gates (`human_gate`/`.Human`), validation rules |
| [Run flows from the terminal](docs/03-running-terminal.md) | `validate`, `run`, `resume` (including waiting-human continue/feedback), report examples, timeouts, cancellation |
| [Use Alurai in OpenCode chat](docs/04-using-in-opencode.md) | `/run-flow` flags (`--flow`, `--resume`, `--save-output`), `alurai_respond`, child sessions, waiting-human review, limitations |
| [Flow resolution](docs/05-flow-resolution.md) | Default and global flow locations, `-flow` rules |
| [Artifacts and logs](docs/06-artifacts-and-logs.md) | Always-saved core state, `-save-output`, `run.json` (including human-gate state), logs, resume layout, inspection |
| [CLI reference](docs/07-cli-reference.md) | Every flag, default, and exit code, including `resume -continue/-feedback` |
| [Permissions and troubleshooting](docs/08-permissions-and-troubleshooting.md) | OpenCode permissions, human-gate privacy/safety, and fixes for common errors |
| [Development and scope](docs/09-development-and-scope.md) | Build/test commands, MVP scope, roadmap |
| [Guide index](docs/README.md) | All pages and suggested reading paths |

## Name

- Product: **Alurai**
- Repo / module / binary: `alurai`
- Origin: *alur* (Indonesian for "flow") + *AI* — **Alurai** reflects the idea
  of defining the *alur* (flow) first, then putting AI inside it:
  *alur dulu, AI di dalamnya*.
