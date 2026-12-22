# Artifacts and logs

Artifacts are **opt-in**: pass `-save-output` to `alurai run` (or a leading
`--save-output` to `/run-flow`). By default (`-save-output=false`) a run writes
nothing under `.alurai/runs/`: it still validates, executes every step, and
prints the report with the final output (in chat, the agent replies with it),
but no `run.json`, logs, prompts, or outputs are saved to the project.

Each saved run creates `.alurai/runs/<run-id>/` under the `-dir` project root
(`run-id = YYYYMMDDTHHMMSSZ-<8 random hex>` UTC):

```text
.alurai/runs/<run-id>/
  flow.yaml                  # flow snapshot taken at run time (keeps .File templates)
  NN_<id>.prompt.txt         # rendered prompt for that step (includes .File content and substituted .JSON values)
  NN_<id>.output.txt         # step answer (including raw invalid JSON on output-validation failure)
  NN_<id>.events.ndjson      # terminal mode: raw OpenCode NDJSON; /run-flow child mode: collected session messages JSONL
  NN_<id>.stderr.txt         # OpenCode stderr
  run.json                   # status, steps, session_id, exit_code, duration, safe error
  alurai.log.jsonl           # operational JSONL log, no prompt/output content
```

Without `-save-output`, Alurai does not create `.alurai/runs/` or any run files
and keeps the run state only in memory for the duration of the process (the
final output still goes to stdout/chat). `run_id` and the report shape stay the
same, except the artifacts line reads `artifacts: not saved`.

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
  duration, artifact file paths, error. Rewritten atomically after each step.
  `flow_path` is the effective flow path: when selected with `-flow` it is the
  resolved absolute path; default and positional invocations keep their prior
  form. The `flow.yaml` snapshot is the selected file's bytes. For a failed
  JSON output validation, `error` contains only the step context, root/declared
  schema field path, and reason; it never contains raw model output, field
  values, JSON snippets, or undeclared field names.
- **`alurai.log.jsonl`**: operational log built on `log/slog` JSON handler, one
  JSON object per line with UTC RFC3339 timestamp in the `time` field, `level`,
  `msg`, `component`, `run_id`, `flow_name`, and step fields (`step_id`,
  `step_index`, `duration_ms`, `session_id`, `exit_code`, `tool_errors`,
  `output_bytes`, etc.).
- **Never logged**: prompt content (including content inserted by
  `{{ .File "path" }}` and values substituted from validated `.JSON` fields),
  referenced file content, model output, raw NDJSON, OpenCode stderr,
  environment variables, or credentials. Output-validation failures log only
  the safe error (step, path, reason).
- `NN_<id>.prompt.txt` contains the complete rendered prompt, including file
  content read through `.File` and validated JSON values substituted into the
  prompt. The `flow.yaml` snapshot keeps the original flow template
  (`{{ .File "..." }}` and `.Steps.<id>.JSON...`), not the inserted content.
- With a validated JSON `output` contract, `NN_<id>.output.txt` is always the
  raw final assistant text (not normalized or re-serialized). If JSON
  validation fails and `-save-output` is set, the four artifact files are still
  written for that failed step, so `NN_<id>.output.txt` contains the raw
  invalid output (plus raw events/stderr) for local diagnosis. Without
  `-save-output`, output-validation failures still write nothing under
  `.alurai/runs/`. `run.json`, the log, the failure report, and stderr remain
  free of the raw invalid output and sensitive values.
- `run.json`, step artifacts, and `alurai.log.jsonl` may contain your project
  data; treat `.alurai/runs/` as local sensitive data and exclude it from git
  (add `.alurai/runs/` to `.gitignore`). This is one reason saving artifacts is
  opt-in and off by default. JSON validation only checks shape/types/enum
  against the schema, not whether string content is safe, so artifacts and
  prompts can still contain prompt injection or sensitive model data.
- The successful report's `output:` section still prints the last step's output
  and may contain sensitive model data or substituted JSON values. In terminal
  mode the rendered prompt is passed to `opencode` via argv and may be visible
  in the process list.
- For more detailed logs, rerun with `-save-output -log-level debug`:

  ```bash
  alurai run -dir /path/to/project -input "shopping cart feature" -save-output -log-level debug
  ```
