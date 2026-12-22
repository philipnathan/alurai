# CLI reference

```text
alurai validate [-flow string] [flow.yaml]
alurai run [-input string] [-dir string] [-timeout duration] [-harness string] [-bin string] [-log-level string] [-parent-session string] [-save-output] [-flow string] [flow.yaml]
alurai install-command [-dir string] [-global] [-force]
```

## Flag syntax

Alurai's CLI is built on Go's `flag` package, so every flag name accepts either
one or two leading dashes. The examples in this guide use the single-dash style
shown by `alurai`'s own help text, but both forms are equivalent:

```bash
alurai run -input "task" -save-output
alurai run --input "task" --save-output
alurai run --input="task" --save-output
```

Rules:

- **Value flags** (`-input`, `-dir`, `-timeout`, `-harness`, `-bin`,
  `-log-level`, `-parent-session`, `-flow`) accept both a space and `=`:
  `--flow bugfix.yaml` or `--flow=bugfix.yaml`; `-input "x"` or `-input=x`.
- **Boolean flags** (`-save-output`, `-global`, `-force`) take no separate
  value: write `--save-output` or `-save-output`. On the CLI you may also write
  `--save-output=true` or `--save-output=false`, but never
  `--save-output true` (the word `true` would become a positional argument).
- Because Go's `flag` package parses flags first, flags must come **before** the
  optional flow file argument. Correct:
  `alurai run -input "..." flow.yaml`; incorrect:
  `alurai run flow.yaml -input "..."`. `-flow` cannot be combined with the
  positional `flow.yaml` argument; use one or the other.
- For `/run-flow` in OpenCode chat, only leading `--flow <path>`,
  `--flow=<path>`, and bare `--save-output` are recognized (single-dash
  `-flow`, `-flow=`, `-save-output` aliases are also accepted); `--` ends flag
  parsing. See [Use Alurai in OpenCode chat](04-using-in-opencode.md#flag-parsing).
  `--save-output=true` is not supported in chat.

## `run` flags

| Flag | Default | Meaning |
|---|---|---|
| `-input` | `""` | Value for `{{ .Input }}` |
| `-dir` | `.` | Project root; OpenCode runs here and (with `-save-output`) `.alurai/runs/` is created here. Must exist and be a directory. Relative `-flow` paths and relative `{{ .File "path" }}`/`prompt_file` paths in step prompts resolve against this directory |
| `-timeout` | `0` | Per-step attempt timeout; `0` disables it (no deadline); each retry attempt gets a fresh timeout; negative is invalid |
| `-harness` | `opencode` | Harness to use; MVP only supports `opencode` |
| `-bin` | `opencode` | Path/name of the OpenCode executable |
| `-log-level` | `info` | `debug\|info\|warn\|error` for `alurai.log.jsonl` (written only with `-save-output`); other values = exit 2 |
| `-parent-session` | `""` | OpenCode parent session ID; runs each step as a native child session via `opencode api` instead of `opencode run` (used by `/run-flow`) |
| `-save-output` | `false` | Save run artifacts under `.alurai/runs/<run-id>/` (flow snapshot, `run.json`, per-attempt artifacts, log). Rendered `NN_<id>.prompt.txt` includes content inserted by `.File` and the rendered `prompt_file` skill template, while `alurai.log.jsonl` never contains prompt or file content. Repeated attempts (loop, retry, failure goto) use `NN_<id>.attempt-N.*`. When false, nothing is written under `.alurai/runs/` and reports show `artifacts: not saved` |
| `-flow` | `""` | Select the flow: bare filename (e.g. `ringkas-dokumen.yaml`) is searched in `<dir>/.alurai/flows/` then global `flows/`; a path resolves relative to `-dir` or absolute; never falls back to default `flow.yaml`; cannot be combined with positional `flow.yaml`; empty value invalid; repeated flag uses last value |

See [Flow resolution](05-flow-resolution.md) for the full lookup rules and
[Run flows from the terminal](03-running-terminal.md) for report semantics.

## `validate` flags

| Flag | Default | Meaning |
|---|---|---|
| `-flow` | `""` | Select the flow: bare filename is searched in `.alurai/flows/` then global `flows/`; a path resolves relative to the current directory or absolute; never falls back to default `flow.yaml`; cannot be combined with positional `flow.yaml`; empty value invalid; repeated flag uses last value |

`validate` prints `OK: "<name>", <N> step` (or `steps`) to stdout. It never
calls OpenCode/LLM and never creates files under `.alurai/runs/`. It validates
the YAML, step rules, `prompt`/`prompt_file` exclusivity and referenced prompt
files, any `output` contract, any `route` configuration (`when`, `goto`,
`max_rounds`), any flow/step `on_failure` policy (`retry`, `max_attempts`,
`delay`, `backoff`, `max_delay`, `action`, `goto`, `max_rounds`) in pre-passes,
and dry-run renders every prompt (including `.Steps.<id>.JSON` references using
deterministic sample values for required fields of prior steps and the zero
`.Loop`/`.Failure` contexts). Invalid output/schema/route/on_failure
configuration, `prompt`/`prompt_file` misuse, or template/file references fail
with exit code `1` and a clear error on stderr.

No new CLI flags are introduced for `.File`, `prompt_file`, validated JSON
output, or `on_failure`; `validate` has no `-dir` flag. It resolves and reads
every file referenced by `{{ .File "path" }}` or `prompt_file` in every step,
using the current working directory as the project root for relative paths
(even when the flow file itself is selected with an absolute path from another
directory). Absolute paths and paths with `..` are allowed; each file must be a
regular readable file of at most 1 MiB (1,048,576 bytes). A missing file,
directory, non-regular file, unreadable file, oversized file, invalid template,
or invalid `.File` form makes `validate` exit with code `1` and an error naming
the flow, step, file/reference path, and reason, without creating any run
artifacts.

`run` uses `-dir` as the project root for relative `.File` and `prompt_file`
paths and reads each referenced file again when each attempt prompt is rendered
(including retries). Flow, `output`, `route`, and `on_failure` configuration are
validated before the run is created: an invalid contract/template reference
fails `run` with exit code `1` and only an error on stderr, without calling the
harness, writing a run report, or creating `.alurai/runs/`. At runtime, a step
whose final output does not satisfy its validated JSON contract fails that
attempt; the effective `on_failure` policy may retry it or jump on failure, and
without `on_failure` the run fails fast (exit code `1`). With `-save-output`,
its artifacts are still written per attempt (including raw invalid output);
`run.json`, logs, stderr, and the failure report remain free of raw
output/field values/undeclared field names (log-safe failure errors are used for
`.Failure.Error` and logs). A run that recovers via retry/`on_failure` `goto`
exits `0` and reports `status: succeeded` with failed attempts still listed in
`steps:`/`run.json`.

## Validated JSON output

Steps may declare an optional `output` contract (`format: json` plus a small
`schema` subset) to validate their final assistant output and expose only the
validated required fields to later prompts via `.Steps.<id>.JSON.<field>`. See
[Write flows](02-writing-flows.md#validated-json-output-output) for the contract
fields, strict parsing rules, dry-run values, template access, failure behavior,
and privacy notes. No new CLI flags or subcommands are added; `validate` and
`run` enforce the same contract, and `/run-flow` inherits the behavior through
the engine.

## Bounded routing and loops

A step with a JSON `output` contract may declare `route` entries that jump back
to an earlier step when validated fields match (`when`), up to `max_rounds` per
route entry. The target step receives the reviewer context through `.Loop.From`,
`.Loop.Round`, and `.Loop.Outcome.<required-field>`. A step may also declare
`prompt_file` (a bounded template file, for example a per-step skill) instead
of inline `prompt`, and flow/step `on_failure` policies for bounded retries and
failure jumps with `.Failure.Step`, `.Failure.Round`, and `.Failure.Error`. No
new CLI flags are added; `validate` checks this configuration offline before
reading files, and `run` executes bounded loops/retries/failure jumps with
per-attempt artifacts, additive `run.json` fields (`attempt`, `retry_attempt`,
`loop_from`, `loop_round`, `failure_from`, `failure_round`), and safe
operational logs. See
[Write flows](02-writing-flows.md#bounded-routing-and-loops-route),
[Per-step skill files](02-writing-flows.md#per-step-skill-files-prompt_file),
and [Failure handling](02-writing-flows.md#failure-handling-on_failure) for
syntax, validation, template rules, and privacy notes. Not supported:
`type: shell`, `continue`/skip-on-failure, retry conditions/error-type
expressions, jitter, per-step timeout overrides, conditions referencing other
steps, OR conditions, human approval gates, and full JSON Schema.

`run` reports and artifacts can contain raw model output (including validated
JSON values and loop feedback) on success or with `-save-output`; treat
`.alurai/runs/` and the report as sensitive local data.

## `install-command` flags

| Flag | Default | Meaning |
|---|---|---|
| `-dir` | `.` | Project root for project-local installation; must exist and be a directory. Cannot be combined with `-global` |
| `-global` | `false` | Install the integration under `$XDG_CONFIG_HOME/opencode/` or `~/.config/opencode/` |
| `-force` | `false` | Overwrite an existing plugin file and remove obsolete Alurai command/agent templates |

See [Install Alurai](01-install.md#2-optional-install-the-run-flow-plugin-in-opencode)
for when and how to run `install-command`.

## Exit codes

| Code | Meaning |
|---|---|
| `0` | Success (`validate` OK / `run` completed all steps, including a recovered retry or `on_failure` `goto` / command installed) |
| `1` | Validation failure, exhausted step failure, timeout, runtime/IO error, exhausted `route`/`on_failure` rounds, existing integration file without `-force` |
| `2` | Invalid CLI usage (bad flag/argument, missing `-dir`, etc.) |
