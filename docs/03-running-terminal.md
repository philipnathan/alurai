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
report to stdout. By default it does **not** save run artifacts; add
`-save-output` to write `.alurai/runs/<run-id>/` (flow snapshot, `run.json`,
logs, and prompt/output/events/stderr files per step attempt):

```bash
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

## How a run works

1. You write a flow in `.alurai/flows/flow.yaml` at the root of your project.
2. `alurai validate` checks the YAML, step rules, `output` contracts, `route`
   configuration (including `when` conditions, `goto`, and `max_rounds`),
   templates (including `.Steps.<id>.JSON` and `.Loop` references), and every
   file referenced by `{{ .File "path" }}` in the prompt **without** calling a
   model or creating run artifacts. Templates with JSON references are dry-run
   with deterministic sample values for required fields of previous steps and
   the zero loop context (`From=""`, `Round=0`, empty `Outcome`). Relative
   `.File` paths resolve against the current working directory for `validate`.
   Route configuration is validated before prompts are rendered or `.File`
   files are read.
3. `alurai run` validates the flow first (using `-dir` as the project root for
   relative `.File` paths) and executes the steps one by one. Each step prompt
   is rendered when that step starts, and every `.File` reference is read again
   at that moment; validation is not a snapshot. If a referenced file was
   changed to a new valid content, the step uses the latest content. If it was
   deleted, replaced by a directory/non-regular file, made unreadable, or grows
   beyond the 1 MiB (1,048,576 byte) limit before the step is rendered, that
   step fails before the agent harness is called, the remaining steps do not
   run, and the error names the reference path and reason. With `-save-output`
   the rendered `NN_<id>.prompt.txt` includes the inserted file content; the
   operational `alurai.log.jsonl` never contains prompt or file content. Without
   `-save-output`, no `.alurai/runs/` folder is created.
4. Each step then runs:
   - **terminal mode** (default): each step runs through
     `opencode run --format json --archived`;
   - **OpenCode child-session mode** (`-parent-session`, used by `/run-flow`):
     each step creates a native OpenCode child session via `opencode api`,
     prompts it, polls the session outcome until it finishes, and collects all
     message pages, linked to the chat session with `parentID`.
   Each step's output is passed into the next step's prompt; the first failure
   stops the remaining steps. After the harness succeeds, a step that declares
   `output` has its final text parsed and validated as exactly one JSON object
   against the declared schema. An invalid output (prose, code fence, trailing
   content, broken JSON, missing required field, type/enum mismatch, duplicate
   key, or undeclared field) fails that step before it is considered successful;
   later steps do not run, the run ends `failed`, and the process exits with
   code `1`. There is no automatic retry or repair. Alurai never adds JSON
   instructions to the prompt; those must be written in the flow.
   For a step with validated JSON and a `route` array, routes are evaluated in
   declaration order after validation succeeds. The first matching route either
   jumps back to its earlier `goto` step (incrementing that route's counter and
   updating `.Loop`) or fails the run when that route's `max_rounds` is
   exhausted. Execution continues sequentially from the target, so QA runs
   again after a security rework. Step errors, timeouts, cancellation, empty
   output, and invalid JSON do not evaluate routes and are never retried.
5. A deterministic final report is printed to stdout and progress goes to
   stderr. With `-save-output`, Alurai creates `.alurai/runs/<run-id>/` and
   stores the flow snapshot, `run.json`, the operational log, and four artifact
   files per attempted step (including a failed output-validation step, whose
   `NN_<id>.output.txt` holds the raw invalid output). Attempt 1 uses
   `NN_<id>.*`; repeated attempts of the same step use
   `NN_<id>.attempt-N.*` so they never overwrite each other. `run.json` records
   one entry per attempt with additive `attempt`, `loop_from`, and `loop_round`
   fields. Without `-save-output`, nothing is written under `.alurai/runs/`.
   Prompt artifacts (`NN_<id>.prompt.txt`) can contain project file content
   inserted via `.File` and values substituted from validated `.JSON` fields or
   `.Loop.Outcome`; treat `.alurai/runs/` as sensitive local data and keep it
   out of git.

`run` is synchronous: there is no background job or daemon. `SIGINT`/`SIGTERM`
(`Ctrl+C`), tool cancellation, or an optional per-step `-timeout` cancel the
active step context. In terminal mode `opencode` receives `SIGINT` as a process
group so its session and tool shells are interrupted (forced exit after the
5-second `WaitDelay`). In child-session mode Alurai calls the child session's
`/interrupt` endpoint. In `/run-flow` mode, canceling the wrapper kills the
`alurai` process and propagates the interruption to the running child session.

## Example final reports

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

A failed JSON output validation report looks like this (stderr and the report
never include the raw output, field values, or undeclared field names):

```text
status: failed
run_id: 20261220T125400Z-0123abcd
flow: review-json
steps: qa=succeeded, summary=failed
failed_step: summary
error: step #2 "summary": invalid JSON output at field "feedback": expected type string
artifacts: not saved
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
artifacts: not saved
```

The success report's `steps:` line likewise lists every attempt in execution
order, so a repeated step id can appear multiple times; the `output:` section
still contains only the last successful step's output.

Without `-save-output`, failure reports use `artifacts: not saved` and stderr
has no `detail:` line (there is no log file).

Suppose OpenCode only writes the failure to stderr instead of emitting an error
event; then the `error:` line uses `; stderr: <detail>` instead of `: <detail>`.

When artifacts are saved, report paths follow the `-dir` value exactly as given:
with the default `-dir .` the report shows relative paths such as
`.alurai/runs/<run-id>/`; with `-dir /path/to/project` it shows absolute paths
such as `/path/to/project/.alurai/runs/<run-id>/`. The same applies to the
`detail:` line printed to stderr on failure.

## Report and exit semantics

- `validate` prints `OK: "<name>", <N> step` (or `steps`) to stdout. Invalid
  `output` or `route` configuration, invalid `.Steps.<id>.JSON` references, or
  invalid `.Loop` access exit with code `1` and print only safe errors to
  stderr, without calling a model or writing `.alurai/runs/`.
- On a successful `run`, `output:` contains only the **last step's** output
  (even when that step has a validated JSON contract, it is still the raw final
  text, not re-serialized). All step attempt outputs are in the
  `NN_<id>.output.txt` / `NN_<id>.attempt-N.output.txt` files when artifacts
  are saved.
- A failed run still prints the deterministic report to stdout. With
  `-save-output`, it also prints `detail: <...>/alurai.log.jsonl` to stderr;
  without it, the report says `artifacts: not saved` and there is no `detail:`
  line. Failed JSON output validation and `max_rounds` failures follow this
  same fail-fast report shape and exit with code `1`.
- If a run fails before a run is created (including invalid `output`/`route`
  config or template validation), stdout is empty and the error only goes to
  stderr. No harness call, report, or `.alurai/runs/` directory is created.
- On success, the report `output:` and with `-save-output` the raw step
  artifacts can contain model output and substituted JSON/Loop values. Treat
  them as sensitive local data; `alurai.log.jsonl`, `run.json` errors, and
  stderr never contain raw model output, field values, or snippets.
- Exit codes are listed in [CLI reference](07-cli-reference.md#exit-codes).

Artifacts and log file details are in
[Artifacts and logs](06-artifacts-and-logs.md).
