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
  NN_<id>.prompt.txt         # rendered prompt for that step (includes .File content)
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
  form. The `flow.yaml` snapshot is the selected file's bytes.
- **`alurai.log.jsonl`**: operational log built on `log/slog` JSON handler, one
  JSON object per line with UTC RFC3339 timestamp in the `time` field, `level`,
  `msg`, `component`, `run_id`, `flow_name`, and step fields (`step_id`,
  `step_index`, `duration_ms`, `session_id`, `exit_code`, `tool_errors`,
  `output_bytes`, etc.).
- **Never logged**: prompt content (including content inserted by
  `{{ .File "path" }}`), referenced file content, model output, raw NDJSON,
  OpenCode stderr, environment variables, or credentials.
- `NN_<id>.prompt.txt` contains the complete rendered prompt, including file
  content read through `.File`. The `flow.yaml` snapshot keeps the original
  flow template (`{{ .File "..." }}`), not the inserted content.
- `run.json`, step artifacts, and `alurai.log.jsonl` may contain your project
  data; treat `.alurai/runs/` as local sensitive data and exclude it from git
  (add `.alurai/runs/` to `.gitignore`). This is one reason saving artifacts is
  opt-in and off by default.
- For more detailed logs, rerun with `-save-output -log-level debug`:

  ```bash
  alurai run -dir /path/to/project -input "shopping cart feature" -save-output -log-level debug
  ```
