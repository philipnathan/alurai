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

Included: one ordered YAML flow, `.Input`/`.Steps.<id>.Output` templates and
explicit `{{ .File "path" }}` prompt file includes (literal content from paths
written in the flow, 1 MiB per file),
optional per-step `agent`/`model`, offline validation, explicit flow selection
via `-flow <path>` on `run`/`validate` and leading `--flow <path>` /
`--flow=<path>` on `/run-flow` (multiple flow files per project, no fallback
when explicitly selected), an optional per-step timeout (`-timeout`, disabled
by default; the same limit applies to every step), fail-fast, opt-in artifacts
+ `run.json` (`-save-output`, off by default), JSONL logs, a deterministic final
report, `alurai install-command`, and the `/run-flow` OpenCode integration
(plugin-registered `/run-flow` command and `alurai_run` tool, native child
sessions for each step, no extra agent). In child-session mode, completion is
detected by polling the session outcome and all message pages are collected.

Not included yet (roadmap): retry, routing/loops, `shell` steps/gates, validated
JSON output, human gates/approval via server API, tracker, dashboard,
`config.yaml` (project-level config), separate timeout values per step, automatic
cleanup/retention for saved runs, a flow registry/auto-discovery or short flow
names/aliases (`--flow bugfix`), additional `/run-flow` flags beyond `--flow`
and `--save-output`, interactive flow pickers, and flow path sandboxing.
