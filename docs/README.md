# Alurai documentation

Alurai is a small Go program that runs ordered agent steps from a YAML flow
file through OpenCode. It works in two modes:

- **Terminal** — `alurai run` runs each step through
  `opencode run --format json --archived`; `alurai resume` continues an
  unfinished run from its saved state.
- **OpenCode chat** — `/run-flow` (installed as a small OpenCode plugin) runs
  each step as a native OpenCode child session and resumes with
  `/run-flow --resume` or `/run-flow --resume=<run-id>`. A `human_gate` report
  pauses the run as `waiting_human` and is answered in chat via the
  `alurai_respond` tool (continue or verbatim feedback).

> **Scope:** Alurai makes the **flow** deterministic, not the model. It does not
> replace OpenCode or control how the AI reasons. Agents, models, skills, MCP
> servers, tools, commands, and permissions still follow your OpenCode
> configuration; Alurai validates and orders the steps, then runs each step
> through OpenCode with those settings.

## Guide

| Page | What it covers |
|---|---|
| [Install Alurai](01-install.md) | Prerequisites, building the CLI, `PATH`, installing/upgrading the OpenCode plugin |
| [Write flows](02-writing-flows.md) | YAML format, step fields, prompt variables, per-step skill files (`prompt_file`), validated JSON output, bounded routes/loops, failure handling (`on_failure`), human verification gates (`human_gate`/`.Human`), validation rules |
| [Run flows from the terminal](03-running-terminal.md) | `validate`, `run`, `resume` (waiting-human `-continue`/`-feedback`), report examples, timeouts, cancellation |
| [Use Alurai in OpenCode chat](04-using-in-opencode.md) | `/run-flow` flags (`--flow`, `--resume`, `--save-output`), `alurai_respond`, waiting-human review in chat, how child sessions work, limitations |
| [Flow resolution](05-flow-resolution.md) | Default and global flow locations, `-flow` rules |
| [Artifacts and logs](06-artifacts-and-logs.md) | Always-saved core state, `-save-output`, `run.json` (including human-gate state), logs, resume layout, inspection |
| [CLI reference](07-cli-reference.md) | Every flag, default, and exit code, including `resume -continue/-feedback` |
| [Permissions and troubleshooting](08-permissions-and-troubleshooting.md) | OpenCode permissions, human-gate privacy/safety, and fixes for common errors |
| [Development and scope](09-development-and-scope.md) | Build/test commands, MVP scope, roadmap |

## Suggested reading paths

- **First terminal run:** [Install](01-install.md) → [Write flows](02-writing-flows.md) → [Run from the terminal](03-running-terminal.md)
- **Use it inside OpenCode chat:** [Install](01-install.md) → [Write flows](02-writing-flows.md) → [Use in OpenCode](04-using-in-opencode.md)
- **Looking up a flag or error:** [CLI reference](07-cli-reference.md) · [Flow resolution](05-flow-resolution.md) · [Troubleshooting](08-permissions-and-troubleshooting.md)

[Back to project README](../README.md)
