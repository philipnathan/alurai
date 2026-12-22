# CLI reference

```text
alurai validate [-flow string] [flow.yaml]
alurai run [-input string] [-dir string] [-timeout duration] [-harness string] [-bin string] [-log-level string] [-parent-session string] [-save-output] [-flow string] [flow.yaml]
alurai resume [-dir string] [-timeout duration] [-log-level string] [-save-output] [-parent-session string] [-check] [-continue | -feedback string] [run-id]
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
  `-log-level`, `-parent-session`, `-flow`, `-feedback`) accept both a space and
  `=`: `--flow bugfix.yaml` or `--flow=bugfix.yaml`; `-input "x"` or
  `-input=x`; `-feedback "text"` or `-feedback="text"`.
- **Boolean flags** (`-save-output`, `-check`, `-continue`, `-global`, `-force`)
  take no separate value: write `--save-output` or `-save-output`. On the CLI
  you may also write `--save-output=true` or `--save-output=false`, but never
  `--save-output true` (the word `true` would become a positional argument).
- Because Go's `flag` package parses flags first, flags must come **before** the
  optional flow file or `run-id` argument for `run` and `validate`. Correct:
  `alurai run -input "..." flow.yaml` and `alurai resume <run-id>`; incorrect:
  `alurai run flow.yaml -input "..."`. `resume` additionally normalizes one
  optional `run-id` so it may appear before, between, or after flags (for example
  `alurai resume <run-id> -continue -dir .` as well as
  `alurai resume -dir . -continue <run-id>`). `-flow` cannot be combined with
  the positional `flow.yaml` argument; use one or the other.
- For `/run-flow` in OpenCode chat, only leading `--flow <path>`,
  `--flow=<path>`, `--resume`, `--resume=<run-id>`, and bare `--save-output` are
  recognized (single-dash aliases `-flow`, `-flow=`, `-resume`, `-resume=`,
  `-save-output` are also accepted); `--` ends flag parsing. See
  [Use Alurai in OpenCode chat](04-using-in-opencode.md#flag-parsing).
  `--save-output=true` is not supported in chat.

## `run` flags

| Flag | Default | Meaning |
|---|---|---|
| `-input` | `""` | Value for `{{ .Input }}` |
| `-dir` | `.` | Project root; OpenCode runs here and `.alurai/runs/` is created here. Must exist and be a directory. Relative `-flow` paths and relative `{{ .File "path" }}`/`prompt_file` paths in step prompts resolve against this directory |
| `-timeout` | `0` | Per-step attempt timeout; `0` disables it (no deadline); each retry attempt gets a fresh timeout; negative is invalid |
| `-harness` | `opencode` | Harness to use; MVP only supports `opencode` |
| `-bin` | `opencode` | Path/name of the OpenCode executable |
| `-log-level` | `info` | `debug\|info\|warn\|error` for `alurai.log.jsonl` (written only with `-save-output`); other values = exit 2 |
| `-parent-session` | `""` | OpenCode parent session ID; runs each step as a native child session via `opencode api` instead of `opencode run` (used by `/run-flow`) |
| `-save-output` | `false` | Also save full artifacts under `.alurai/runs/<run-id>/` (per-attempt prompt, output, events, stderr, and `alurai.log.jsonl`). Core state (`run.json`, flow snapshot, successful step outputs, lock) is always saved; without this flag no prompt/events/stderr/log files exist and reports show `artifacts: core-only`. Rendered `NN_<id>.prompt.txt` includes content inserted by `.File` and the rendered `prompt_file` skill template, while `alurai.log.jsonl` never contains prompt or file content. Repeated attempts (loop, retry, failure goto, resume) use `NN_<id>.attempt-N.*` |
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
`max_rounds`), any `human_gate` mapping (only optional `question`), any
flow/step `on_failure` policy (`retry`, `max_attempts`, `delay`, `backoff`,
`max_delay`, `action`, `goto`, `max_rounds`) in pre-passes, and dry-run renders
every prompt (including `.Steps.<id>.JSON` references using deterministic
sample values for required fields of prior steps and the zero
`.Loop`/`.Failure`/`.Human` contexts). Invalid
output/schema/route/human_gate/on_failure configuration, `prompt`/`prompt_file`
misuse, or template/file references fail with exit code `1` and a clear error
on stderr.

No CLI flags are added for `.File`, `prompt_file`, validated JSON output, or
`on_failure`; `validate` has no `-dir` flag. It resolves and reads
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
without `on_failure` the run fails fast (exit code `1`). Core state is always
written per attempt; with `-save-output`, full artifacts are also written per
attempt (including raw invalid output). `run.json`, logs, stderr, and the
failure report remain free of raw invalid output/field values/undeclared field
names (log-safe failure errors are used for `.Failure.Error` and logs). A run
that recovers via retry/`on_failure` `goto` exits `0` and reports `status:
succeeded` with failed attempts still listed in `steps:`/`run.json`.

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
steps, OR conditions, and full JSON Schema.

## Human verification gates

Steps may declare an optional `human_gate` mapping (`question` optional, mapping
empty uses a deterministic default) that pauses the run after the step succeeds
(and its output JSON validates) with status `waiting_human` and exit code `0`,
before route evaluation or the next step. Gate behavior, revision sessions,
`.Human` template context, and limits are described in
[Write flows](02-writing-flows.md#human-verification-gates-human_gate). No new
`run`/`validate` flags are added; `resume` gains the human actions below.
`run` and `resume -feedback` print the deterministic `waiting_human` report
(safe gate metadata, reviewed output only; no prompt/`.File`/feedback/stderr/
`exit_code`), and revision attempts use next-numbered `.attempt-N` artifacts
without overwriting earlier attempts. Human revisions are unlimited (bounded
only by human actions), while `route`/`on_failure` loops remain bounded. A
failed/timed-out/invalid-JSON revision keeps the previous effective output and
`waiting_human` without automatic `on_failure` retry/goto. In chat, the plugin
adds an `alurai_respond` tool and hidden waiting instruction; see
[Use Alurai in OpenCode chat](04-using-in-opencode.md#human-verification-gates-in-chat).

`run` always saves core state/output under `.alurai/runs/<run-id>/`; with
`-save-output` it also saves prompt/events/stderr/log artifacts. Reports,
core state, output files, and artifacts can contain raw model output (including
validated JSON values, reviewed human-gate output, and feedback); treat
`.alurai/runs/` and the report as sensitive local data and exclude
`.alurai/runs/` from git. Feedback is limited to 1 MiB (1,048,576 bytes);
oversized feedback is rejected as invalid usage (exit `2`) without changing
state.

## `resume` flags

| Flag | Default | Meaning |
|---|---|---|
| `-dir` | `.` | Project root containing `.alurai/runs/`; must exist and be a directory; relative `prompt_file`/`.File`/`flow.yaml` snapshot validation resolves here |
| `-timeout` | stored value | Override the run's stored per-step timeout for attempts after resume; `0` disables it; negative is invalid (exit `2`). Without the flag, the timeout saved at run creation (or last override) is used |
| `-log-level` | `info` | `debug\|info\|warn\|error` for the operational log (written when full artifacts are enabled); other values exit `2` |
| `-save-output` | `false` | OR-enable full artifacts (prompt, events, stderr, log) for attempts after resume. A run created with `-save-output` keeps it even if omitted; this flag never disables a stored `true` |
| `-parent-session` | `""` | OpenCode parent session ID for native child sessions on new attempts; also filters automatic candidate selection to that parent session. The stored `parent_session_id` in `run.json` is not overwritten by resume. Without the flag, new attempts use the terminal harness |
| `-check` | `false` | Run only candidate selection/pre-check and print safe JSON; no state/file changes, no lock, no report, no harness call. Exits `0` only when exactly one valid run is selected; cannot be combined with `-continue`/`-feedback` (exit `2`) |
| `-continue` | `false` | Approve a `waiting_human` run and continue from after the gate (evaluates pending route/next step without rerunning the gated step). Required exactly once on a `waiting_human` run unless `-feedback` is used; rejected (exit `2`) on any other run status |
| `-feedback` `<text>` | `""` | Revision feedback for a `waiting_human` run: one verbatim argv argument, non-empty/non-whitespace, at most 1 MiB. Reruns the gated step as a new attempt and returns the new `waiting_human` report; rejected (exit `2`) if empty/oversized, combined with `-continue`, or used on a non-waiting run. Not echoed in logs/errors |
| `[run-id]` | auto | Optional safe run ID (`[A-Za-z0-9][A-Za-z0-9._-]{0,127}`). With it, only that run in `-dir` is considered; without it, the 0/1/more-than-1 rule applies. May appear before or after flags on `resume` |

`resume` does not accept `-flow`, `-input`, `-bin`, or `-harness`; unknown
flags or more than one positional argument exit `2`. It invokes `opencode`
from `PATH`.

Candidate selection:

- **0 candidates** (no run id): exit `1`, `no resumable run`.
- **1 candidate** (no run id): resumed automatically.
- **More than 1 candidate** (no run id): never auto-selected; prints a
  deterministic list with safe metadata (`run_id`, flow name, status,
  `last_step`, `progress`, `updated_at`), exits `1`, and asks for a run ID. The
  list never includes input, prompts, raw output, feedback, or raw errors.
- **Explicit run ID**: must exist in `-dir`, belong to this project, not have
  status `succeeded`, and not be locked by an active process. Invalid/unsafe,
  missing, succeeded, locked, or corrupt-state runs are rejected with exit `1`
  without calling the harness or modifying state. Resumable statuses include
  `failed`, `interrupted`, `waiting_human`, and unfinished `running` runs with
  valid state and no active lock.

Resume uses the saved `flow.yaml` snapshot (validated offline against `-dir`),
not the latest project flow file; `prompt_file` and `.File` references are read
again per new attempt. Already succeeded steps are not rerun; failed or
interrupted steps run again as new attempts with the next attempt number and
the same `run_id`. `route` and failure-jump counters are not reset (so
`max_rounds` still applies and an exhausted limit fails safely); the retry
budget is fresh for a step execution started after resume; restored `.Loop`,
`.Failure`, `.Human`, `.Steps.<id>.Output`, and `.Steps.<id>.JSON` keep
following prompts identical. Corrupt/missing state or output files (including
output over 64 MiB, an invalid JSON contract, or a bad human-gate previous
output reference) are rejected safely before the harness is called. A stale
lock from a dead owner is cleared on Unix after taking the OS lock; non-Unix
locks fail closed while present. A resumed run that completes exits `0`; a
`waiting_human` report also exits `0`; post-resume failures follow the normal
report/exit rules. `-parent-session` selects child-session mode for revisions
(reuse stored child session, or fallback to a new child session with the
re-rendered initial prompt + feedback); without it terminal mode always starts a
new process with the re-rendered prompt + feedback. Human actions are validated
before state mutation or harness calls (usage errors exit `2`). A waiting run
has no timeout and releases its lock until resume re-acquires it. There is no
`alurai runs list` or `alurai runs clean` command yet; delete old
`.alurai/runs/<run-id>/` directories manually.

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
| `0` | Success (`validate` OK / `run` completed all steps including a recovered retry or `on_failure` `goto`, or stopped at a `human_gate` with `waiting_human` / `resume` completed or returned a `waiting_human` report, or `-check` found exactly one valid run / command installed) |
| `1` | Validation failure, exhausted step failure, timeout, runtime/IO error, exhausted `route`/`on_failure` rounds, rejected/unresumable run (`resume`: no candidates, ambiguous multiple candidates listed, explicit run missing/succeeded/locked/corrupt), existing integration file without `-force` |
| `2` | Invalid CLI usage (bad flag/argument, missing `-dir`, negative `-timeout`, invalid `-log-level`, human action errors on `resume`: both/neither of `-continue`/`-feedback` on `waiting_human`, empty/whitespace/oversized feedback, human flags on non-waiting run, `-check` combined with human flags, etc.) |
