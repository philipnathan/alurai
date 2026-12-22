# Artifacts and logs

Artifacts are **opt-in**: pass `-save-output` to `alurai run` (or a leading
`--save-output` to `/run-flow`). By default (`-save-output=false`) a run writes
nothing under `.alurai/runs/`: it still validates, executes every step, and
prints the deterministic terminal report with the final output; in chat,
`/run-flow` shows the last step's output as Markdown plus compact metadata
(status, flow, run ID, steps, artifacts), but no `run.json`, logs, prompts, or
outputs are saved to the project.

Each saved run creates `.alurai/runs/<run-id>/` under the `-dir` project root
(`run-id = YYYYMMDDTHHMMSSZ-<8 random hex>` UTC):

```text
.alurai/runs/<run-id>/
  flow.yaml                  # flow snapshot taken at run time (raw bytes; keeps prompt_file/.File/.Loop/.JSON/.Failure/on_failure templates/config)
  NN_<id>.prompt.txt         # rendered prompt for attempt 1 (includes prompt_file/.File content and substituted .JSON/.Loop/.Failure values)
  NN_<id>.output.txt         # step answer for attempt 1 (including raw invalid JSON on output-validation failure)
  NN_<id>.events.ndjson      # terminal mode: raw OpenCode NDJSON; /run-flow child mode: collected session messages JSONL
  NN_<id>.stderr.txt         # OpenCode stderr
  NN_<id>.attempt-N.prompt.txt  # attempt N >= 2 of the same step (retries, route loops, failure goto; same suffix for output/events/stderr)
  run.json                   # status, steps (one entry per attempt), session_id, exit_code, duration, safe error
  alurai.log.jsonl           # operational JSONL log, no prompt/output content
```

Without `-save-output`, Alurai does not create `.alurai/runs/` or any run files
and keeps the run state only in memory for the duration of the process (the
final output still goes to stdout/chat). `run_id` and the terminal report shape
stay the same, except the artifacts line reads `artifacts: not saved`. In chat,
a successful run shows `Artifacts: not saved` under the last step's Markdown
output; a failed run shows the same plus a fixed safe error category instead of
raw stdout/stderr. With `--save-output`, the chat failure result shows the saved
`.alurai/runs/<run-id>/` path and a `Detail:` line pointing to
`alurai.log.jsonl`; the files written and their formats are unchanged.

Saved runs are kept until you delete them; Alurai has no retention policy or
automatic cleanup.

## Inspecting a saved run

Example inspection from the project root:

```bash
# Replace <run-id> with the value from the report's run_id field.
jq '{status, error, steps}' .alurai/runs/<run-id>/run.json
jq . .alurai/runs/<run-id>/alurai.log.jsonl
```

- **`run.json`**: run/step status, `session_id`, `exit_code`, `tool_errors`,
  duration, artifact file paths, error. Rewritten atomically after each attempt.
  Each entry in `steps[]` represents one attempt in execution order; a step
  that runs again due to a `route` loop, an `on_failure` `goto`, or a retry adds
  another entry (the same `id` may appear multiple times). Existing fields are
  preserved; additive fields are `attempt` (1-based per step id), `retry_attempt`
  (1-based attempt within the current step execution), `loop_from`,
  `loop_round`, `failure_from`, and `failure_round` recording the loop/failure
  context when the attempt started (`""`/`0` before any respective jump), and
  `attempts` remains `1` per entry with `version` remaining `1`. `flow_path` is
  the effective flow path: when selected with `-flow` it is the resolved
  absolute path; default and positional invocations keep their prior form. The
  `flow.yaml` snapshot is the selected flow's raw bytes (including
  `prompt_file` paths and `on_failure` configuration, but not the referenced
  prompt/skill file contents). For a failed JSON output validation or a
  `max_rounds` route/`on_failure` failure, `error` contains only safe
  step/route/limit metadata and a reason; it never contains raw model output,
  field values, feedback, JSON snippets, or undeclared field names. On a
  `route` `max_rounds` failure the triggering step's entry remains `succeeded`
  and `failed_step` in the report names that triggering step; on an
  `on_failure` `goto` limit failure the last attempt remains `failed` and
  `failed_step` names that step. Failed attempts from a retry or recovered
  `on_failure` `goto` remain recorded `failed` even when the run later ends
  `succeeded`.
- **`alurai.log.jsonl`**: operational log built on `log/slog` JSON handler, one
  JSON object per line with UTC RFC3339 timestamp in the `time` field, `level`,
  `msg`, `component`, `run_id`, `flow_name`, and step fields (`step_id`,
  `step_index`, `attempt`, `retry_attempt`, `loop_from`, `loop_round`,
  `failure_from`, `failure_round`, `duration_ms`, `session_id`, `exit_code`,
  `tool_errors`, `output_bytes`, etc.). Route decision logs add `route_index`
  (1-based YAML order), `target`, `round`, and `max_rounds`; a route limit
  failure is logged at error level with the same metadata and a safe error
  message. Retry logs use `step failed; retrying` at WARN with `error` (log-safe),
  `next_retry_attempt`, `max_attempts`, and `retry_in_ms`; recovered retries log
  no ERROR. Failure `goto` logs `step failed; routing on failure` at WARN plus
  `failure route selected` at INFO with `failure_target`, `failure_round`, and
  `max_rounds`; an exhausted failure jump limit logs one ERROR with safe error
  and metadata.
- **Never logged**: prompt content (including content inserted by
  `{{ .File "path" }}`, loaded from `prompt_file`/skill files, and values
  substituted from validated `.JSON` fields, `.Loop.Outcome`, or
  `.Failure.Error`), referenced file content, model output, raw NDJSON, OpenCode
  stderr, environment variables, credentials, or JSON field values/feedback.
  Output-validation and route/failure failures log only safe metadata/errors
  (`.Failure.Error` and log `error` use the log-safe error message without
  stderr tails).
- `NN_<id>.prompt.txt` contains the complete rendered prompt for attempt 1,
  including content read through `.File`, the rendered `prompt_file`/skill
  template, validated JSON values, loop feedback, and substituted `.Failure`
  values; attempt N ≥ 2 uses `NN_<id>.attempt-N.prompt.txt`. The `flow.yaml`
  snapshot keeps the original flow template (`prompt_file`, `{{ .File "..." }}`,
  `.Steps.<id>.JSON...`, `.Loop...`, `.Failure...`, `on_failure`), not the
  inserted content. Skill/prompt files and `.File` files are read again per
  attempt and are not separately snapshotted; their latest rendered content is
  captured in the prompt artifact.
- With a validated JSON `output` contract, `NN_<id>.output.txt` (or
  `.attempt-N.output.txt`) is always the raw final assistant text (not
  normalized or re-serialized). If JSON validation fails and `-save-output` is
  set, the four artifact files are still written for every failed attempt
  (including retries), so the output file contains the raw invalid output (plus
  raw events/stderr) for local diagnosis. Without `-save-output`,
  output-validation failures, retries, and loops still write nothing under
  `.alurai/runs/`. `run.json`, the log, the failure report, and stderr remain
  free of the raw invalid output and sensitive field values (harness errors in
  the CLI report/run.json may include a bounded stderr tail; the operational
  log never does).
- `run.json`, step artifacts, and `alurai.log.jsonl` may contain your project
  data; treat `.alurai/runs/` as local sensitive data and exclude it from git
  (add `.alurai/runs/` to `.gitignore`). New run directories are created with
  owner-only `0700` permissions and run files with `0600` so other local users
  cannot read them. This is one reason saving artifacts is opt-in and off by
  default. JSON validation only checks shape/types/enum
  against the schema, not whether string content is safe, so artifacts and
  prompts can still contain prompt injection or sensitive model data; loops can
  create multiple copies of that sensitive data when rework occurs.
- The successful report's `output:` section still prints the last step's output
  and may contain sensitive model data or substituted JSON values. Its
  `steps:` line lists each attempt in execution order with its status (repeated
  step ids and failed attempts from retries/recovered failure jumps appear more
  than once) but metadata never contains prompts, feedback, raw output, or raw
  `.Failure.Error` details beyond the log-safe error. In terminal mode the
  rendered prompt is passed to `opencode` via argv and may be visible in the
  process list.
- For more detailed logs, rerun with `-save-output -log-level debug`:

  ```bash
  alurai run -dir /path/to/project -input "shopping cart feature" -save-output -log-level debug
  ```
