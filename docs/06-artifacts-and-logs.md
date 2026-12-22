# Artifacts and logs

Every run saves its **core state** under `.alurai/runs/<run-id>/` so an
unfinished run can be continued later with `alurai resume` (or
`/run-flow --resume` in chat). Core state is always written, even without
`-save-output`. Full **diagnostic artifacts** — rendered prompts, raw OpenCode
events, stderr, and `alurai.log.jsonl` — are opt-in: pass `-save-output` to
`alurai run` / `alurai resume` (or a leading `--save-output` to `/run-flow`).
With `-save-output` the current run's core state is extended with the full
artifact set, for every attempt.

Chat mode (`/run-flow`) uses the same core state and artifact layout;
child-session messages are collected into `NN_<id>.events.ndjson` when full
artifacts are enabled, and the child session ID is stored as `session_id` in
`run.json`. Native OpenCode subagent notifications (`<background-result
kind="subagent">`) are OpenCode chat behavior, not Alurai artifacts: Alurai
does not remove or filter them (OpenCode may show a completion notice or
additional parent turn), and they are not written under `.alurai/runs/`.

Each run gets `.alurai/runs/<run-id>/` under the `-dir` project root
(`run-id = YYYYMMDDTHHMMSSZ-<8 random hex>` UTC):

```text
.alurai/runs/<run-id>/
  flow.yaml                    # flow snapshot at run start (raw bytes; always saved)
  run.json                     # state, attempts, resume cursor (always saved, atomic)
  lock                         # owner PID + advisory lock while a process owns the run
  NN_<id>.output.txt           # successful step attempt 1 raw final output (always saved)
  NN_<id>.attempt-N.output.txt # successful step attempt N >= 2 raw final output (always saved; includes retries/loops/human revisions/resume)
  # With -save-output, additionally for every attempt (including failed ones):
  NN_<id>.prompt.txt           # rendered prompt (includes prompt_file/.File content and substituted values)
  NN_<id>.events.ndjson        # terminal mode: raw OpenCode NDJSON; /run-flow child mode: collected session messages JSONL
  NN_<id>.stderr.txt           # OpenCode stderr
  NN_<id>.attempt-N.prompt.txt # attempt N >= 2 of the same step (same suffix for output/events/stderr)
  NN_<id>.attempt-N.events.ndjson
  NN_<id>.attempt-N.stderr.txt
  alurai.log.jsonl             # operational JSONL log, no prompt/output content
```

Without `-save-output`, no `.prompt.txt`, `.events.ndjson`, `.stderr.txt`, or
`alurai.log.jsonl` files are created, and the corresponding path fields in
`run.json` (`prompt_file`, `raw_file`, `stderr_file`) are `""`. Only successful
step attempts get an output file in this mode; failed attempts have
`output_file: ""`. The `lock` file stays in place after release with its content
cleared (on Unix); a failed run's `run.json`, `steps[]`, failed attempt
metadata, and error message are still saved.

Saved runs are kept until you delete them; Alurai has no retention policy or
automatic cleanup. `alurai runs list` / `alurai runs clean` (or any other run
listing/cleanup command) are not implemented yet.

## Inspecting a saved run

Example inspection from the project root:

```bash
# Replace <run-id> with the value from the report's run_id field.
jq '{status, error, steps}' .alurai/runs/<run-id>/run.json
jq . .alurai/runs/<run-id>/alurai.log.jsonl   # when the run used -save-output
```

- **`run.json`**: run/step status (`running`/`succeeded`/`failed`/
  `interrupted`/`waiting_human`), `session_id`, `exit_code`, `tool_errors`,
  duration, artifact file paths, error, and the resume cursor. Rewritten
  atomically (temporary file in the same directory, then rename) after every
  attempt and every state transition before the next step starts; output files
  are written before the `run.json` entry that references them. Each entry in
  `steps[]` represents one attempt in execution order; a step that runs again
  due to a `route` loop, an `on_failure` `goto`, a retry, a human-gate revision,
  or a resume after a failed/interrupted attempt adds another entry (the same
  `id` may appear multiple times). Existing fields are preserved; additive
  fields are:
  - per attempt: `attempt` (1-based per step id), `retry_attempt` (1-based
    attempt within the current step execution), `loop_from`, `loop_round`,
    `failure_from`, and `failure_round` recording the loop/failure context when
    the attempt started (`""`/`0` before any respective jump); `attempts`
    remains `1` per entry with `version` remaining `1`;
  - run-level: `parent_session_id` (from `-parent-session`), `timeout` (stored
    `time.Duration` string), `save_output`, `resume_count` (incremented on each
    resume), `updated_at`, and `resume`: `version`, `next` (`kind` =
    `step`/`route_limit`/`failure_limit`/`complete`/`human_gate`, plus
    target/max rounds), `step_outputs` (per successful step: latest attempt
    number, output file name, SHA-256, size, and validated JSON object when the
    step has an `output` contract), `last_output_step_id`, `loop`, `failure`,
    `human_gate` (nullable object with `step_id`, `question`, `round`, and
    `session_id`; `null` when the run is not at a gate), `human` (object with
    `feedback`, `round`, and previous-output reference), `route_counters`,
    `failure_counters`, and `attempts` per step.
  - `waiting_human` state: `status: "waiting_human"`, empty `error` and empty
    `finished_at` (the run is not final), `next.kind: "human_gate"`,
    `next.step_id` equal to the gated step, and `resume.human_gate` populated.
    The gate `round` starts at `0` (the initial gate) and increments on each
    successful revision (`1`, `2`, ...); `session_id` is the reusable child
    session token only in child-session mode and stays empty in terminal mode.
    `resume.human.previous_output_ref` stores
    `step_id`, `attempt`, `file`, `sha256`, and `size` of the earlier successful
    output instead of copying the full output into `run.json`; on load/resume
    that file is verified (name, size, SHA-256, successful attempt) and used to
    reconstruct `.Human.PreviousOutput` fail-closed. An inline
    `previous_output` field is still accepted for compatibility with existing
    state and omitted once a reference is present. `resume.human_gate` is always
    serialized (as `null` when absent); DTOs without the new fields load as zero
    values.

  `flow_path` is the effective flow path: when selected with `-flow` it is the
  resolved absolute path; default and positional invocations keep their prior
  form. The `flow.yaml` snapshot is the selected flow's raw bytes (including
  `prompt_file` paths and `on_failure` configuration, but not the referenced
  prompt/skill file contents); resume uses this snapshot, not the latest project
  flow file. For a failed JSON output validation or a `max_rounds`
  route/`on_failure` failure, `error` contains only safe step/route/limit
  metadata and a reason; it never contains raw model output, field values,
  feedback, JSON snippets, or undeclared field names. On a `route` `max_rounds`
  failure the triggering step's entry remains `succeeded` and `failed_step` in
  the report names that triggering step; on an `on_failure` `goto` limit failure
  the last attempt remains `failed` and `failed_step` names that step. Failed
  attempts from a retry or recovered `on_failure` `goto` remain recorded
  `failed` even when the run later ends `succeeded`. `run.json` is bounded to
  16 MiB and `flow.yaml` to 1 MiB; files larger than those limits are rejected.
- **`lock`**: contains the owner process PID while a run or resume is active.
  A `waiting_human` run releases the lock when it stops and resume re-acquires it
  for continue/feedback; an active lock rejects resume. On Unix
  an advisory `flock` is also held; a stale lock left by a dead PID is cleared
  safely after the OS lock is acquired. On non-Unix platforms the fallback
  creates the lock with exclusive create and fails closed while any lock entry
  exists (no automatic stale takeover). A malformed or symlinked lock fails
  closed.
- **`alurai.log.jsonl`** (with `-save-output`): operational log built on
  `log/slog` JSON handler, one JSON object per line with UTC RFC3339 timestamp
  in the `time` field, `level`, `msg`, `component`, `run_id`, `flow_name`, and
  step fields (`step_id`, `step_index`, `attempt`, `retry_attempt`, `loop_from`,
  `loop_round`, `failure_from`, `failure_round`, `duration_ms`, `session_id`,
  `exit_code`, `tool_errors`, `output_bytes`, etc.). Resume logs `resume
  started`/`resume finished` with `resume_count`, `timeout_ms`, and
  `save_output`. Route decision logs add `route_index` (1-based YAML order),
  `target`, `round`, and `max_rounds`; a route limit failure is logged at error
  level with the same metadata and a safe error message. Retry logs use `step
  failed; retrying` at WARN with `error` (log-safe), `next_retry_attempt`,
  `max_attempts`, and `retry_in_ms`; recovered retries log no ERROR. Failure
  `goto` logs `step failed; routing on failure` at WARN plus `failure route
  selected` at INFO with `failure_target`, `failure_round`, and `max_rounds`; an
  exhausted failure jump limit logs one ERROR with safe error and metadata.
  Human-gate logs are operational only: `gate waiting` (`gate_step`,
  `gate_round`), `gate continue` (with `step_id`/`gate_round`), and `feedback
  revision`/`feedback revision failed` (step id, revision round,
  `feedback_bytes`, `previous_output_bytes`, safe error class); the final `run
  waiting for human` summary logs `status`, `gate_step`, `gate_round`,
  `duration_ms`, and `steps_recorded`.
- **Never logged**: prompt content (including content inserted by
  `{{ .File "path" }}`, loaded from `prompt_file`/skill files, and values
  substituted from validated `.JSON` fields, `.Loop.Outcome`, `.Failure.Error`,
  or `.Human`), referenced file content, model output, raw NDJSON, OpenCode
  stderr, environment variables, credentials, JSON field values, or human
  feedback. Output-validation and route/failure failures log only safe
  metadata/errors (`.Failure.Error` and log `error` use the log-safe error
  message without stderr tails).
- **Prompt artifacts** (`-save-output`): `NN_<id>.prompt.txt` contains the
  complete rendered prompt for attempt 1, including content read through
  `.File`, the rendered `prompt_file`/skill template, validated JSON values,
  loop feedback, substituted `.Failure`/`.Human` values, and the human-gate
  feedback block on fallback/terminal revisions; attempt N ≥ 2 (including each
  human-gate revision) uses `NN_<id>.attempt-N.prompt.txt`. The `flow.yaml`
  snapshot keeps the original flow template (`prompt_file`,
  `{{ .File "..." }}`, `.Steps.<id>.JSON...`, `.Loop...`, `.Failure...`,
  `.Human...`, `human_gate`, `on_failure`), not the inserted content.
  Skill/prompt files and `.File` files are read again per attempt (including
  after resume) and are not separately snapshotted; their latest rendered
  content is captured in the prompt artifact when `-save-output` is set.
- **Step outputs**: with a validated JSON `output` contract,
  `NN_<id>.output.txt` (or `.attempt-N.output.txt`) is always the raw final
  assistant text (not normalized or re-serialized). With `-save-output`, the
  four artifact files are written for every failed attempt too (including JSON
  failures and retries), so the output file contains the raw invalid output
  for local diagnosis. Without `-save-output`, failed attempts have no output
  file, while successful attempts still store their raw output for resume.
  Human-gate revisions follow the same attempt numbering: a successful revision
  writes the next `.attempt-N.output.txt` and becomes the effective output, while
  a failed revision keeps the earlier effective output/state and records the
  failed attempt (its output file exists only with `-save-output`).
  `run.json`, the log, the failure report, and stderr remain free of raw invalid
  output and sensitive field values (harness errors in the CLI report/run.json
  may include a bounded stderr tail; the operational log never does). On resume,
  the stored output files for succeeded steps are verified (size, SHA-256, JSON
  schema re-validation when applicable) and any human-gate `previous_output_ref`
  is verified the same way; a missing, modified, oversized (over 64 MiB), or
  non-regular output file makes resume fail safely with a clear error before
  calling the harness.
- **Privacy and permissions**: `.alurai/runs/` always contains project data:
  `run.json` includes `input`, step errors/metadata, and the resume state
  (including validated JSON values for steps with `output` contracts), and the
  output files contain raw model answers. For human gates, `run.json` also
  records the feedback, revision round, gate question, and previous-output file
  reference; prompt artifacts include the feedback block and `.Human` values.
  With `-save-output`, prompts, events, stderr, and logs are added. Treat
  `.alurai/runs/` as sensitive local data: exclude it from git (add
  `.alurai/runs/` to `.gitignore`) and do not share it. New run directories are
  created with owner-only `0700` permissions and run files with `0600` so other
  local users cannot read them. There is no encryption at rest and no automatic
  cleanup. JSON validation only checks shape/types/enum against the schema, not
  whether string content is safe, so state, artifacts, feedback, and prompts
  can still contain prompt injection or sensitive model data; loops, human
  revisions, and resume attempts can create multiple copies of that sensitive
  data.
- The successful report's `output:` section still prints the last step's output
  and may contain sensitive model data or substituted JSON values. A
  `waiting_human` report instead prints `status: waiting_human`, safe run/gate
  metadata (`gate_step`, `gate_round`, JSON-quoted `gate_question`), `state:`,
  `artifacts:`, and the reviewed effective step output under `output:`; it never
  includes the prompt, `.File` content, feedback, stderr, raw errors, or
  `exit_code: 0`. The reviewed output and question are shown to the human by
  design, while logs/errors/candidate lists stay free of feedback and raw
  output. Reports include `state:` (the run directory where core state is always
  saved) and either `artifacts: core-only` (no `-save-output`) or `artifacts:
  <run-dir>/` (full artifacts enabled). The `steps:` line lists each attempt in
  execution order with its status (repeated step ids and failed attempts from
  retries/recovered failure jumps/human revisions/resume appear more than once),
  but metadata never contains prompts, feedback, raw output, or raw
  `.Failure.Error` details beyond the log-safe error. In terminal mode the
  rendered prompt is passed to `opencode` via argv and may be visible in the
  process list.
- Resume itself does not read or modify the project's latest flow file: it
  validates and runs the run directory's `flow.yaml` snapshot offline against
  `-dir` and restores saved state. See
  [Run flows from the terminal](03-running-terminal.md#resuming-an-unfinished-run)
  for candidate selection and semantics.
- For more detailed logs, rerun or resume with `-save-output -log-level debug`:

  ```bash
  alurai run -dir /path/to/project -input "shopping cart feature" -save-output -log-level debug
  alurai resume -dir /path/to/project -save-output -log-level debug <run-id>
  ```
