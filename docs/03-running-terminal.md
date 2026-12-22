# Run flows from the terminal

This page covers terminal execution. For `/run-flow` in OpenCode chat, see
[Use Alurai in OpenCode chat](04-using-in-opencode.md). For the full list of
flags and defaults, see [CLI reference](07-cli-reference.md).

## Quick run

From your project root (after [installing](01-install.md) and writing a flow):

```bash
cd /path/to/project
alurai validate
alurai run -input "shopping cart feature"
```

Or without input:

```bash
alurai run
```

`alurai run` is synchronous: it prints progress to stderr and the deterministic
report to stdout. Every run saves its core state and successful step outputs
under `.alurai/runs/<run-id>/` (`flow.yaml` snapshot, `run.json`, output files,
and lock) so it can be resumed later. Add `-save-output` to also save full
artifacts and logs (rendered prompts, raw events, stderr, and
`alurai.log.jsonl`):

```bash
alurai run -input "shopping cart feature"
alurai run -input "shopping cart feature" -save-output
```

To run from another directory, point `-dir` at the project root:

```bash
alurai run -dir /path/to/project -input "shopping cart feature"
```

A relative `-flow` path resolves against the project root (`-dir`), not the
shell's current directory. An absolute path or a path outside the project (for
example via `..`) is also accepted because you chose it explicitly. Relative
`{{ .File "path" }}` references inside prompts also resolve against `-dir`
(whereas `alurai validate` resolves them against its current working
directory), regardless of where the flow YAML file lives:

```bash
alurai run -dir /path/to/project -flow ringkas-dokumen.yaml -input "ringkas dokumen"
alurai run -dir /path/to/project -flow .alurai/flows/bugfix.yaml -input "perbaiki login timeout"
alurai run -dir /path/to/project -flow /shared/flows/review.yaml -input "review changes" -save-output
```

See [Flow resolution](05-flow-resolution.md) for bare-filename vs path rules.
If you only need terminal/CI usage, you can stop here; the `/run-flow` plugin is
optional.

If a flow step declares `human_gate`, `alurai run` stops after that step with
status `waiting_human` and exit code `0` instead of continuing (see
[Human verification gates](02-writing-flows.md#human-verification-gates-human_gate)).
Continue or revise the reviewed step later with `alurai resume <run-id>
-continue` or `alurai resume <run-id> -feedback "<your changes>"`.

## How a run works

1. You write a flow in `.alurai/flows/flow.yaml` at the root of your project.
2. `alurai validate` checks the YAML, step rules, `prompt`/`prompt_file`
   exclusivity and every `prompt_file`, `output` contracts, `route`
   configuration (including `when` conditions, `goto`, and `max_rounds`),
   `on_failure` policies (including retries, `goto`, and `max_rounds`),
   `human_gate` configuration (mapping with only optional `question`),
   templates (including `.Steps.<id>.JSON`, `.Loop`, `.Failure`, and `.Human`
   references), and every file referenced by `{{ .File "path" }}` in the prompt
   **without** calling a model or creating run artifacts. Templates with JSON
   references are dry-run with deterministic sample values for required fields
   of previous steps and the zero loop/failure/human contexts (`Loop.From=""`,
   `Loop.Round=0`, empty `Outcome`; `Failure.Step=""`, `Failure.Round=0`,
   `Failure.Error=""`; `Human.Feedback=""`, `Human.Round=0`,
   `Human.PreviousOutput=""`). Relative `prompt_file` and `.File` paths resolve
   against the current working directory for `validate`. Output, route,
   `human_gate`, and `on_failure` configuration are validated before prompts are
   rendered or files are read.
3. `alurai run` validates the flow first (using `-dir` as the project root for
   relative `prompt_file`/`.File` paths) and executes the steps one by one. Each
   step prompt is loaded (inline `prompt` or the current `prompt_file` content)
   and rendered when that attempt starts, and every `.File` reference is read
   again at that moment; validation is not a snapshot. If a referenced file was
   changed to a new valid content, the attempt uses the latest content. If it
   was deleted, replaced by a directory/non-regular file, made unreadable, or
   grows beyond the 1 MiB (1,048,576 byte) limit before the attempt renders, that
   attempt fails before the agent harness is called; prompt loading/rendering
   errors are not retried by `on_failure` (a configured failure `goto` still
   applies after retries are exhausted), cancellation always stops immediately,
   and the error names the reference path and reason. With `-save-output` the
   rendered `NN_<id>.prompt.txt` includes the prompt file and `.File` content;
   the operational `alurai.log.jsonl` never contains prompt or file content.
   Without `-save-output`, no prompt, events, stderr, or log files are created
   (core state and output files are still saved for resume).
4. Each step attempt then runs:
   - **terminal mode** (default): each step runs through
     `opencode run --format json --archived`;
   - **OpenCode child-session mode** (`-parent-session`, used by `/run-flow`):
     each step creates a native OpenCode child session via `opencode api`,
     prompts it, polls the session outcome until it finishes, and collects all
     message pages, linked to the chat session with `parentID`.
   Each step's output is passed into the next step's prompt. After the harness
   succeeds, a step that declares `output` has its final text parsed and
   validated as exactly one JSON object against the declared schema. An invalid
   output (prose, code fence, trailing content, broken JSON, missing required
   field, type/enum mismatch, duplicate key, or undeclared field) counts as a
   step failure and is never evaluated by `route`. Alurai never adds JSON
   instructions to the prompt; those must be written in the flow.
   On failure, the effective `on_failure` policy may retry the step attempt
   (bounded by `retry.max_attempts`, with `delay`/`backoff`/`max_delay`; each
   attempt gets a fresh rendered prompt and its own timeout; retryable failures
   are harness errors, timeouts, empty output, and JSON output validation;
   prompt/file/template errors, cancellation, and artifact errors are not
   retried). After retries are exhausted, `action: abort` (default) fails the
   run, or `action: goto` jumps to another step at most `max_rounds` times and
   exposes `.Failure.Step`, `.Failure.Round`, and `.Failure.Error`. After a
   step succeeds (and its validated JSON output passes, if declared), a step
   with `human_gate` stops the run **before** route evaluation and before the
   next step: the attempt is recorded `succeeded`, output/state are saved, the
   lock is released, and the run ends `waiting_human` (exit code `0`, no
   timeout). It never pauses for a failed attempt; failures use `on_failure` as
   usual. When a successful step has validated JSON and a `route` array (after
   the gate is continued, if any), routes are evaluated in declaration order;
   the first matching route either jumps back to its earlier `goto` step
   (incrementing that route's counter and updating `.Loop`) or fails the run
   when that route's `max_rounds` is exhausted. Execution continues sequentially
   from the target, so QA runs again after security rework. Failed steps never
   evaluate routes and cancellation never retries or jumps.
5. A deterministic final report is printed to stdout and progress goes to
   stderr. Every run creates `.alurai/runs/<run-id>/` and stores the core state:
   the flow snapshot, `run.json`, the raw output of each successful step attempt,
   and the run lock. With `-save-output`, it additionally stores the operational
   log and four artifact files per attempted step (including failed retries and
   output-validation attempts, whose `.output.txt` holds the raw output). Attempt
   1 uses `NN_<id>.*`; repeated attempts of the same step (route loops, failure
   `goto` re-entries, retries, human-gate revisions, and resume attempts) use
   `NN_<id>.attempt-N.*` so they never overwrite each other. `run.json` records
   one entry per attempt with additive `attempt`, `retry_attempt`, `loop_from`,
   `loop_round`, `failure_from`, and `failure_round` fields, plus additive
   run-level fields, the human-gate cursor/context, and a resume cursor (see
   [Artifacts and logs](06-artifacts-and-logs.md)). The
   report always shows `state: <run-dir>/`; `artifacts:` shows the run directory
   when full artifacts are enabled or `core-only` otherwise. Without
   `-save-output`, no prompt/events/stderr/log files are created. Prompt
   artifacts (`NN_<id>.prompt.txt`, only with `-save-output`) can contain project
   file/skill content and values substituted from validated `.JSON` fields,
   `.Loop.Outcome`, or `.Failure.Error`; core state and output files contain your
   input and model output. Treat `.alurai/runs/` as sensitive local data, add it
   to `.gitignore`, and do not share it.

`run` is synchronous: there is no background job or daemon. `SIGINT`/`SIGTERM`
(`Ctrl+C`), tool cancellation, or an optional per-step `-timeout` cancel the
active step attempt context. In terminal mode `opencode` receives `SIGINT` as a
process group so its session and tool shells are interrupted (forced exit after
the 5-second `WaitDelay`). In child-session mode Alurai calls the child session's
`/interrupt` endpoint. In `/run-flow` mode, canceling the wrapper kills the
`alurai` process and propagates the interruption to the running child session.
Cancellation never retries (including while waiting between retries) and never
takes an `on_failure` `goto`; `-timeout` applies to each attempt separately.

## Resuming an unfinished run

`alurai resume` continues an unfinished run in the same project from the exact
point recorded in its `run.json` state. Every run (terminal or `/run-flow`)
saves that core state, so resume does not require the original run to have used
`-save-output`.

```text
alurai resume [-dir string] [-timeout duration] [-log-level string] [-save-output] [-parent-session string] [-check] [-continue | -feedback string] [run-id]
```

`resume` does not accept `-flow` or `-input` (the flow snapshot and input are
read from the run state); it also has no `-bin`/`-harness` flags and invokes
`opencode` from `PATH`. Unknown flags or extra positional arguments exit `2`.
`-dir` defaults to `.` and must be an existing directory. `-timeout`, when
passed, overrides the run's stored per-step timeout for attempts after resume
(`0` disables; negative exits `2`); it applies to actual step/revision attempts,
not to time spent waiting for a human. `-parent-session` selects child-session
mode for new attempts; without it resume uses the terminal harness. `-log-level`
accepts `debug|info|warn|error` and applies to the operational log when full
artifacts are enabled. `-continue` approves a `waiting_human` run and continues
the flow; `-feedback <text>` reruns the gated step with that feedback and returns
the new `waiting_human` report. On a `waiting_human` run exactly one of the two is
required; on any other run status both are rejected. The `run-id` may appear
before or after flags on `resume`.

### Candidate selection (0 / 1 / more than 1)

The same rule applies to the CLI and the `/run-flow --resume` chat flag:

1. **Explicit `run-id`**: resume only that run. It must belong to this project
   (`-dir`), must not have already `succeeded`, and must not be locked by an
   active process. Unsafe/invalid run IDs are rejected without falling back to
   automatic selection.
2. **No `run-id`**: Alurai scans resumable runs in `-dir` (status `failed`,
   `interrupted`, `waiting_human`, or `running`/unfinished with no active lock
   and valid state). `succeeded` runs are never candidates.
   - **0 candidates**: exit `1` with `error: no resumable run found in "..."`.
   - **1 candidate**: resumed automatically.
   - **More than 1 candidate**: Alurai never picks one automatically. It prints
     a deterministic list of safe candidate metadata (`run_id`, flow name,
     status, `last_step`, `progress`, `updated_at`), exits `1`, and asks you to
     pass a run ID. Input, prompts, raw output, feedback, and raw errors are
     never included in the list.

When `-parent-session` is given without an explicit run ID, automatic candidate
selection is filtered to runs created for that parent session. `-check` runs
only the candidate selection/pre-check and prints safe JSON (`mode`, `ok`,
`reason`, `selected_run_id`, `candidates[]`) without changing state, taking a
lock, writing a report, or calling the harness; it exits `0` only when exactly
one valid resumable run is selected.

### What resume executes

- **Flow snapshot**: resume loads and validates the `flow.yaml` snapshot saved
  in `.alurai/runs/<run-id>/` offline against `-dir` before any step runs. Edits
  to your project flow YAML after the run started do **not** affect resume. A
  missing or invalid snapshot fails resume safely before the harness is called.
- **Prompt files are re-read**: `prompt_file`/skill files and `{{ .File "..." }}`
  paths are read again whenever a new attempt renders, so edits to those files
  after the run started are visible on resume (the same 1 MiB/regular-file rules
  apply). The prompt for the next step is rendered from the restored `.Input`,
  `.Steps.<id>.Output`, `.Steps.<id>.JSON`, `.Loop`, `.Failure`, and `.Human`
  state, so it matches an uninterrupted run when those files are unchanged.
- **Succeeded steps are not rerun**: the run ID stays the same, and a successful
  step's latest attempt output is reused. A step that failed or was interrupted
  mid-execution runs again as a **new attempt** with the next attempt number
  (`NN_<id>.attempt-N.*`); earlier attempts and artifacts remain recorded and
  are never overwritten. If an output file needed for resume is missing,
  modified, or invalid for its JSON schema, resume fails safely without calling
  the harness or overwriting state.
- **Counters persist; retries are fresh**: `route` counters per route entry and
  failure-jump counters per step are not reset by resume, so `max_rounds` bounds
  still apply and an already-exhausted limit fails safely again. The retry
  budget (`on_failure.retry.max_attempts`) is counted fresh for a step execution
  that starts after resume, while old attempts stay in `run.json` and the
  report. Pending `route`/`on_failure` transitions recorded in state are honored,
  and `on_failure`/`abort`/`goto` behaves as usual after resume. A resumed run
  that completes ends `succeeded` (exit `0`); later failures follow the normal
  report and exit-code rules.
- **Waiting human review (`waiting_human`)**: a run paused at a `human_gate`
  (exit `0`, lock released, no timer) requires exactly one of `-continue` or
  `-feedback <text>`. `-continue` continues from after the gate without rerunning
  the gated step, evaluates pending `route`/next step using the existing
  effective output, and can finish `succeeded`/`failed` or pause at another gate.
  `-feedback` reruns only the gated step as the next attempt with the feedback:
  in child-session mode (`-parent-session`) it reuses the stored child session
  with a short prompt and only the new assistant turn's output; if the session is
  gone (404/410/not found) or in terminal mode (no `-parent-session`) it starts a
  new child session/`opencode run` process with the re-rendered initial prompt
  plus a human-input block. A successful revision updates the effective
  `.Steps.<id>.Output`/`.JSON`, increments the revision round, writes separate
  `.attempt-N` artifacts, and returns `waiting_human` with the report of the new
  output (exit `0`). Rounds are unlimited. A failed/timed-out/invalid-JSON
  revision records the failed attempt, keeps the previous effective output and
  `waiting_human` status, and never triggers automatic `on_failure` retry/goto;
  send feedback again or continue. The first `-feedback` returns the waiting
  report, not a final success report. Feedback is verbatim (single argv argument,
  no shell), non-empty, at most 1 MiB (`1,048,576` bytes); invalid/oversized
  feedback or combining/omitting both actions on a waiting run exits `2` without
  changing state or calling the harness. Human actions on a non-waiting run also
  exit `2`. `-check` is read-only and recognizes `waiting_human` candidates;
  `-check` cannot be combined with `-continue`/`-feedback`.
- **Rejections and locks**: a `succeeded` run cannot be resumed (start a new run
  instead, exit `1`). A run whose lock is held by an active process is rejected
  without calling the harness; a waiting run releases the lock when it stops and
  resume re-acquires it. A stale lock left by a dead process is cleared safely on
  Unix after acquiring the OS lock; on non-Unix systems the fallback lock fails
  closed while any lock file exists. Corrupt or incomplete state is rejected with
  a clear safe error.
- **Full artifacts**: `-save-output` on resume enables full artifacts (prompt,
  events, stderr, log) for attempts run after resume. A run created with
  `-save-output` keeps that setting on later resumes even if the flag is omitted
  (the flag only OR-enables it; it never disables a stored `true`). Without it,
  only core state and successful step outputs are updated. Human-gate revision
  attempts follow the same rules and never overwrite earlier attempts; feedback
  stored in state/prompt artifacts is sensitive local data (see
  [Artifacts and logs](06-artifacts-and-logs.md)).

Examples:

```bash
# One resumable run in this project: resumes automatically.
alurai resume

# More than one candidate: list safe metadata, then choose explicitly.
alurai resume -dir /path/to/project 20261222T105200Z-e0cdcf2e

# Override the per-step timeout and keep full artifacts for new attempts.
alurai resume -dir /path/to/project -timeout 20m -save-output <run-id>

# A waiting_human run: approve/continue, or request one revision with feedback.
alurai resume <run-id> -continue
alurai resume <run-id> -feedback "tambahkan AC untuk validasi input kosong"

# Chat mode: continue the single run for this chat session, or name one.
# /run-flow --resume
# /run-flow --resume=<run-id>
```

A resumed run's report keeps all prior attempts in `steps:` and adds new ones,
for example `plan=succeeded, implement=failed, implement=succeeded`.

## Example final reports

Successful run with `-save-output` (`alurai run` stdout, exit code `0`):

```text
status: succeeded
run_id: 20261220T125249Z-cc20714e
flow: hello
steps: greet=succeeded
state: .alurai/runs/20261220T125249Z-cc20714e/
artifacts: .alurai/runs/20261220T125249Z-cc20714e/
output:
hello from shopping cart feature
```

Without `-save-output` (the default), core state is still saved, so `state:`
still appears; only the `artifacts:` line changes to `core-only` (and no
prompt/events/stderr/log files exist in the run directory):

```text
status: succeeded
run_id: 20261220T125249Z-cc20714e
flow: hello
steps: greet=succeeded
state: .alurai/runs/20261220T125249Z-cc20714e/
artifacts: core-only
output:
hello from shopping cart feature
```

Failed run with `-save-output` (`alurai run` stdout, exit code `1`; stderr also
gets the `detail:` line because the log file exists):

```text
status: failed
run_id: 20261220T125335Z-8c8fd825
flow: hello
steps: greet=failed
failed_step: greet
error: step #1 "greet": opencode exited with code 1: Model unavailable: fake/missing-model
state: .alurai/runs/20261220T125335Z-8c8fd825/
artifacts: .alurai/runs/20261220T125335Z-8c8fd825/
```

A failed JSON output validation report looks like this (stderr and the report
never include the raw output, field values, or undeclared field names):

```text
status: failed
run_id: 20261220T125400Z-0123abcd
flow: review-json
steps: qa=succeeded, summary=failed
failed_step: summary
error: step #2 "summary": invalid JSON output at field "feedback": expected type string
state: .alurai/runs/20261220T125400Z-0123abcd/
artifacts: core-only
```

A bounded loop failure report shows every attempt up to the triggering step and
uses only safe route metadata in the error:

```text
status: failed
run_id: 20261220T125500Z-89abcdef
flow: qa-rework
steps: implement=succeeded, qa=succeeded, implement=succeeded, qa=succeeded, implement=succeeded, qa=succeeded
failed_step: qa
error: step #2 "qa": route to "implement" exceeded max_rounds (2)
state: .alurai/runs/20261220T125500Z-89abcdef/
artifacts: core-only
```

The success report's `steps:` line likewise lists every attempt in execution
order, so a repeated step id can appear multiple times (including attempts from
before a resume); the `output:` section still contains only the last successful
step's output. A run that recovered via retry or `on_failure` `goto` reports
`status: succeeded` (exit code `0`) but still lists failed attempts in `steps:`
and `run.json`:

```text
status: succeeded
run_id: 20261222T041500Z-1122aabb
flow: retry-recover
steps: plan=failed, plan=succeeded, review=succeeded
state: .alurai/runs/20261222T041500Z-1122aabb/
artifacts: core-only
output:
REVIEW_OK
```

A `waiting_human` report (`alurai run` or `alurai resume -feedback` stdout, exit
code `0`) shows safe gate metadata and the reviewed step output only; it never
prints the prompt, `.File` content, feedback, stderr, or `exit_code: 0`:

```text
status: waiting_human
run_id: 20261222T090000Z-5566eeff
flow: design-review
steps: plan=succeeded, tech_design=succeeded
state: .alurai/runs/20261222T090000Z-5566eeff/
artifacts: core-only
gate_step: tech_design
gate_round: 0
gate_question: "Apakah technical design ini sudah sesuai? Balas 'lanjutkan' atau berikan perubahan."
output:
<reviewed effective output of tech_design>
```

`gate_question` is a JSON-quoted single-line string (escapes newlines/Unicode
deterministically). `-feedback` returns the same report shape for the new
output with `gate_round` incremented after a successful revision. The reviewed
output and question are intended for the human reviewer; treat them as
sensitive local data.

A recovered failure `goto` looks similar (`qa=failed, implement=succeeded,
qa=succeeded`) because `.Failure` routed execution to the recovery step. If the
failure jump limit is reached, the failure report is deterministic and safe:

```text
status: failed
run_id: 20261222T041600Z-3344ccdd
flow: failure-limit
steps: implement=succeeded, qa=failed, implement=succeeded, qa=failed
failed_step: qa
error: step #2 "qa": on_failure goto "implement" exceeded max_rounds (1)
state: .alurai/runs/20261222T041600Z-3344ccdd/
artifacts: core-only
```

Without `-save-output` (and without a stored full-artifact setting from an
earlier resume), failure reports use `artifacts: core-only` and stderr has no
`detail:` line (there is no log file).

Suppose OpenCode only writes the failure to stderr instead of emitting an error
event; then the `error:` line uses `; stderr: <detail>` instead of `: <detail>`.

Report paths follow the `-dir` value exactly as given: with the default `-dir .`
the report shows relative paths such as `.alurai/runs/<run-id>/`; with
`-dir /path/to/project` it shows absolute paths such as
`/path/to/project/.alurai/runs/<run-id>/`. The same applies to the `detail:`
line printed to stderr on failure.

## Report and exit semantics

- `validate` prints `OK: "<name>", <N> step` (or `steps`) to stdout. Invalid
  `output`, `route`, `human_gate`, or `on_failure` configuration, invalid
  `prompt`/`prompt_file` usage or referenced prompt files, invalid
  `.Steps.<id>.JSON` references, or invalid `.Loop`/`.Failure`/`.Human` access
  exit with code `1` and print only safe errors to stderr, without calling a
  model or writing `.alurai/runs/`.
- On a successful `run` or `resume`, `output:` contains only the **last step's**
  output (even when that step has a validated JSON contract, it is still the raw
  final text, not re-serialized). Successful step attempt outputs are always
  saved in `NN_<id>.output.txt` / `NN_<id>.attempt-N.output.txt`; failed
  attempts' raw output files are saved only with `-save-output`. Failed attempts
  from retries or recovered `on_failure` `goto` jumps remain visible in
  `steps:`/`run.json` while the run status is `succeeded`; resume preserves old
  attempts (including human-gate revisions) and appends new ones.
- A `waiting_human` run is not a failure: its report starts with `status:
  waiting_human`, uses the gate report shape above, and exits `0` on `run` and
  `resume` (including `-feedback` returning a new waiting report). Real failures
  still report `status: failed` and exit `1`; invalid human flags/usage exit `2`.
  A `waiting_human` report never contains `failed_step`/`error` on success and
  never prints `exit_code: 0`; the reviewed output is shown by design while
  prompts, `.File` content, feedback, stderr, and raw errors stay out of logs,
  errors, and safe metadata.
- A failed run still prints the deterministic report to stdout. The report
  always contains `state: <run-dir>/` for runs that reached run creation;
  `artifacts:` is the run directory path when full artifacts are enabled and
  `core-only` otherwise. When a log file actually exists (`-save-output`, or a
  run previously saved with it), stderr also gets `detail:
  <...>/alurai.log.jsonl`; otherwise there is no `detail:` line. Failed JSON
  output validation (after retries), exhausted step failures, and
  `route`/`on_failure` `max_rounds` failures follow this same deterministic
  report shape and exit with code `1`.
- If a run fails before a run is created (including invalid
  `output`/`route`/`human_gate`/`on_failure` config or template/prompt_file
  validation), stdout is empty and the error only goes to stderr. No harness
  call, report, or `.alurai/runs/` directory is created. A resume rejected by
  preflight (no candidate, invalid run ID, already succeeded, active lock,
  corrupt state, or missing/conflicting human action on a waiting run) prints
  only a safe error to stderr and exits `1`, except invalid human flag usage
  (missing/both actions, empty/whitespace/oversized feedback, human flags on a
  non-waiting run, `-check` combined with human flags) which exits `2` before
  mutating state or calling the harness.
- On success (including recoveries), the report `output:`, core state/output
  files, and (with `-save-output`) the raw step artifacts can contain model
  output and substituted JSON/Loop/Failure values. Treat them as sensitive local
  data; `alurai.log.jsonl`, the report, and stderr never contain raw invalid
  output, field values, or snippets beyond a bounded harness stderr tail in
  harness errors, though `run.json`/output files and restored resume state do
  store raw output and validated JSON values.
- Exit codes are listed in [CLI reference](07-cli-reference.md#exit-codes).

Artifacts and log file details are in
[Artifacts and logs](06-artifacts-and-logs.md).
