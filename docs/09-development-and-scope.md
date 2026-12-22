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
for later prompts, bounded routing/loops via optional `route` entries (`when`,
`goto` to an earlier step, `max_rounds` per route entry) with `.Loop.From`,
`.Loop.Round`, and `.Loop.Outcome.<required-field>` context, per-step prompt
templates via `prompt_file` (regular readable file ≤ 1 MiB resolved from the
project root, rendered as a Go template, explicit path, no auto-discovery) for
maintainable per-step skill files such as `.alurai/skills/<id>/SKILL.md`,
flow-level and step-level `on_failure` policies (`retry` with `max_attempts`,
`delay`, `backoff: fixed|exponential`, optional `max_delay`; `action: abort|goto`,
`goto` to any other step, `max_rounds` per failing step) with `.Failure.Step`,
`.Failure.Round`, and `.Failure.Error` context, per-attempt
artifacts/`run.json` entries, and explicit `{{ .File "path" }}` prompt file
includes (literal content from paths written in the flow, 1 MiB per file),
optional per-step `agent`/`model`, offline validation including deterministic
dry-run samples for required JSON fields and zero loop/failure contexts,
explicit flow selection via `-flow <path>` on `run`/`validate` and leading
`--flow <path>` / `--flow=<path>` on `/run-flow` (multiple flow files per
project, no fallback when explicitly selected), an optional per-step attempt
timeout (`-timeout`, disabled by default; the same limit applies to every
attempt), bounded retries/failure jumps, fail-fast default, opt-in artifacts +
`run.json` (`-save-output`, off by default), JSONL logs, a deterministic final
report, `alurai install-command`, and the `/run-flow` OpenCode integration
(plugin-registered `/run-flow` command and `alurai_run` tool, native child
sessions for each step, no extra agent, clean Markdown chat result with compact
safe metadata, safe failure/cancel status, and scoped inbox-notification
cleanup). In child-session mode, completion is detected by polling the session
outcome and all message pages are collected. The plugin submits `/run-flow` as
a regular user chat prompt via `ctx.session.prompt` (so the chat column shows
the typed command as a normal user message), stores the hidden instruction in
message metadata, and injects it only into outgoing model requests through its
scoped context hook; it creates no synthetic chat notices. It parses Alurai's
deterministic report (fail-closed grammar; last step output verbatim; metadata
and failure categories sanitized; no summarizing LLM call, no raw stdout/stderr
or `exit_code: 0` in chat), reports step lines from stderr through safe
`context.progress` metadata and the Subagents panel, and registers a fail-open
context hook scoped to child session IDs from the internal
`ALURAI_PLUGIN_CHILD_EVENTS=1` stderr event lane (not set for terminal runs,
leaving terminal stderr unchanged). The Go child harness best-effort cancels
each Alurai child's own pending `<background-result kind="subagent">` inbox
notification via the public `opencode api` inbox endpoints and never fails a
run when cleanup/list APIs are unavailable; the plugin hook is only a fallback
for verified child IDs, which are retained for a bounded 10-minute TTL after a
run ends so notifications delivered on the next model turn are still filtered.
Terminal stdout/artifacts/log contracts and the engine/flow/store packages are
unchanged by chat formatting. Verified manually on OpenCode v2.6.5 and v2.6.6:
first-run normal user prompt and clean Markdown reply, repeated/multi-step/long
output, failure with and without `--save-output`, cancellation interrupting the
active child without retry, and `--flow`/`--save-output`/`--`/preflight
behavior. On v2.6.5 a canceled tool result is stored once and the parent turn
ends as `interrupted` without an extra assistant turn; a completed child's
inbox notification has structured metadata `source=subagent` + `childID` and
can be removed with the scoped `DELETE /api/session/<parent>/inbox/<id>` call.

The validated JSON output subset is intentionally small: only `format: json`,
root `object` (default), non-empty primitive `properties` (`string`, `number`,
`integer`, `boolean`), optional unique `required` names and string `enum`, with
strict rejection of unknown YAML fields/JSON fields, duplicate keys, prose/code
fences, trailing content, and type coercion. It is not full JSON Schema, has no
nested objects/arrays, and does not sanitize string content (prompt injection
and control characters can still appear in valid values). Schema validation
checks shape only, not truth or safety. Alurai never adds JSON instructions to
prompts. Optional fields are validated when present but are not exposed to
templates; only `required` fields appear in `.Steps.<id>.JSON` and
`.Loop.Outcome`.

Routing/loops are bounded and additive: `route` is optional and only allowed on
steps with a JSON `output` contract; `goto` may only target an earlier step;
`when` conditions compare exact typed values (numbers exactly without `float64`)
with AND semantics; counters are per route entry and never reset; exceeding
`max_rounds` fails the run safely before the target runs; execution continues
sequentially after a jump (so QA runs again after security rework).

Failure handling is bounded and additive: `on_failure` is optional at flow level
(default for all steps) and step level (replaces flow-level entirely; `{}`
resets to default). Retries (`max_attempts` including first, `delay`,
`backoff: fixed|exponential`, optional `max_delay`, no jitter) apply per step
execution and retry only harness/execution errors, per-step timeouts, empty
output, and JSON output validation failures; prompt/file/template errors,
cancellation, and artifact errors never retry. Each attempt has its own
artifacts/`run.json` entry (`attempt`, `retry_attempt`, `loop_from`,
`loop_round`, `failure_from`, `failure_round`) and fresh timeout/prompt. After
retries, `action: abort` (default) fails the run; `action: goto` (any other
existing step, earlier or later) jumps up to `max_rounds` per failing step with
persistent per-step counters and sets `.Failure.Step`, `.Failure.Round`, and
log-safe `.Failure.Error` (template access fail-closed whitelist). Recovered
runs end `succeeded` with failed attempts still recorded; exhausted jumps fail
safely. Step errors never evaluate `route`, and cancellation never retries/jumps.
Flow behavior without `route`/`on_failure` is unchanged except additive
per-attempt metadata.

`prompt_file` is optional per step as an alternative to inline `prompt`
(mutually exclusive); it is loaded as a bounded regular file from the project
root and rendered as the prompt template, with the same `.File`/`.JSON`/`.Loop`/
`.Failure` support and offline validation. Like `.File`, it is re-read per
attempt and its rendered content is stored in prompt artifacts while the
`flow.yaml` snapshot stores only the path.

Not included yet (roadmap): `on_failure` `continue`/skip-on-failure, retry
conditions/error-type expressions, backoff jitter, forward/free `goto` for
successful `route` (failure `on_failure.goto` may target any other step),
conditions referencing other steps, OR conditions/expressions, `shell`
steps/gates, human gates/approval via server API, tracker, dashboard,
`config.yaml` (project-level config), separate timeout values per step, retry
of prompt/validation/cancellation errors, automatic cleanup/retention for saved
runs, a flow registry/auto-discovery or short flow names/aliases (`--flow
bugfix`), additional `/run-flow` flags beyond `--flow` and `--save-output`,
interactive flow pickers, flow path sandboxing, token-by-token child streaming
into the parent chat column, custom TUI presenters for progress metadata, and
full JSON Schema features
(nested objects/arrays, `$ref`, `oneOf`/`anyOf`, patterns, formats, bounds, and
type coercion).

The internal package `internal/outputjson` implements the pure, offline,
deterministic JSON parsing/validation, sample generation, and exact lexical
number comparison, including a string-based validated number type with no
error-bearing conversion methods; `internal/flow` validates contracts, route
configuration, `on_failure` policies, prompt sources (`prompt`/`prompt_file`),
template `.JSON`/`.Loop`/`.Failure` access, and sanitizes template execution
errors, and `internal/engine` performs runtime validation, bounded retry/failure
route evaluation, and per-attempt execution after the harness succeeds and
before a step is marked successful. The test suite includes unit tests for
configuration/schema/route/failure policy, prompt_file loading, exact condition
matching, strict parsing, template/dry-run, engine fail-fast/retries/failure
jumps/privacy/loops, store per-attempt artifacts/fields, CLI with fake
harnesses, and example/docs contract checks; none of them call a real model or
OpenCode binary.
