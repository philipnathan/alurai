# Development and scope

## Development

```bash
cd /path/to/alurai
make build     # builds bin/alurai (same as go build -o bin/alurai ./cmd/alurai)
make test      # go test ./... (fully offline; no real model/opencode calls)
make vet       # go vet ./...
make fmt       # gofmt -l .
bun test examples/opencode/plugins/alurai.test.ts  # plugin parse/binding tests
```

The test suite never calls a real model or the OpenCode CLI; integration with
OpenCode was verified manually using fake binaries, a standalone OpenCode
server, and a real flow.

## MVP scope

Included: one ordered YAML flow, `.Input`/`.Steps.<id>.Output` templates,
optional validated JSON output per step (`output: {format: json, schema: ...}`)
with strict parsing/validation and `.Steps.<id>.JSON.<required-field>` access
for later prompts, and explicit `{{ .File "path" }}` prompt file includes
(literal content from paths written in the flow, 1 MiB per file), optional
per-step `agent`/`model`, offline validation including deterministic dry-run
samples for required JSON fields, explicit flow selection via `-flow <path>` on
`run`/`validate` and leading `--flow <path>` / `--flow=<path>` on `/run-flow`
(multiple flow files per project, no fallback when explicitly selected), an
optional per-step timeout (`-timeout`, disabled by default; the same limit
applies to every step), fail-fast, opt-in artifacts + `run.json`
(`-save-output`, off by default), JSONL logs, a deterministic final report,
`alurai install-command`, and the `/run-flow` OpenCode integration
(plugin-registered `/run-flow` command and `alurai_run` tool, native child
sessions for each step, no extra agent). In child-session mode, completion is
detected by polling the session outcome and all message pages are collected.

The validated JSON output subset is intentionally small: only `format: json`,
root `object` (default), non-empty primitive `properties` (`string`, `number`,
`integer`, `boolean`), optional unique `required` names and string `enum`, with
strict rejection of unknown YAML fields/JSON fields, duplicate keys, prose/code
fences, trailing content, and type coercion. It is not full JSON Schema, has no
nested objects/arrays, and does not sanitize string content (prompt injection
and control characters can still appear in valid values). Schema validation
checks shape only, not truth or safety. Alurai never adds JSON instructions to
prompts. Optional fields are validated when present but are not exposed to
templates; only `required` fields appear in `.Steps.<id>.JSON`.

Not included yet (roadmap): retry, routing/loops/`goto`, `shell` steps/gates,
human gates/approval via server API, tracker, dashboard, `config.yaml`
(project-level config), separate timeout values per step, automatic
cleanup/retention for saved runs, a flow registry/auto-discovery or short flow
names/aliases (`--flow bugfix`), additional `/run-flow` flags beyond `--flow`
and `--save-output`, interactive flow pickers, flow path sandboxing, and full
JSON Schema features (nested objects/arrays, `$ref`, `oneOf`/`anyOf`, patterns,
formats, bounds, and type coercion).

The internal package `internal/outputjson` implements the pure, offline,
deterministic JSON parsing/validation and sample generation, including a
string-based validated number type with no error-bearing conversion methods;
`internal/flow` validates contracts, template `.JSON` access, and sanitizes
template execution errors, and `internal/engine` performs
runtime validation after the harness succeeds and before a step is marked
successful. The test suite includes unit tests for configuration/schema,
strict parsing, template/dry-run, engine fail-fast/privacy, CLI with fake
harnesses, and example/docs contract checks; none of them call a real model or
OpenCode binary.
