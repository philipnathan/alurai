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
server, and a real flow. Resume, state persistence, locking, corruption paths,
and human-gate flow validation/engine/CLI/plugin behavior are covered by
offline store/engine/CLI tests (including `-race` on store/engine/CLI/harness
and plugin tests with fake binaries). OpenCode's real `Session.Info.outcome`
behavior after a reuse prompt and a `chat.message` hook were not verified live;
the plugin uses the parent-agent + `alurai_respond` path and CLI fallback.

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
`.Failure.Round`, and `.Failure.Error` context, optional per-step `human_gate`
(mapping with optional `question`; default deterministic question) that pauses a
run in `waiting_human` after a successful step and validated JSON (exit `0`, lock
released, no waiting timeout) for chat or CLI approve (`continue`) or unlimited
feedback revisions with `.Human.Feedback`, `.Human.Round`, and
`.Human.PreviousOutput` context (fail-closed; zero value in validate/initial),
per-attempt artifacts/`run.json` entries, and explicit `{{ .File "path" }}`
prompt file includes (literal content from paths written in the flow, 1 MiB per
file),
optional per-step `agent`/`model`, offline validation including deterministic
dry-run samples for required JSON fields and zero loop/failure contexts,
explicit flow selection via `-flow <path>` on `run`/`validate` and leading
`--flow <path>` / `--flow=<path>` on `/run-flow` (multiple flow files per
project, no fallback when explicitly selected), an optional per-step attempt
timeout (`-timeout`, disabled by default; the same limit applies to every
attempt), bounded retries/failure jumps, fail-fast default, always-saved core
run state (`run.json`, `flow.yaml` snapshot, successful step outputs, per-run
lock) with additive resume state and atomic updates, opt-in full artifacts and
logs (`-save-output`: prompts, events, stderr, `alurai.log.jsonl`), `alurai
resume` (deterministic 0/1/more-than-1 candidate selection including
`waiting_human`, explicit run IDs, read-only `-check`, `-continue` and
`-feedback <text>` human actions, `-timeout` override, `-parent-session`,
`-save-output`, rejection of succeeded/active-locked/corrupt runs, stale-lock
cleanup on Unix, bounded outputs/snapshots), `/run-flow --resume` and
`/run-flow --resume=<run-id>` with pre-check and session-ownership validation
(continuing a `waiting_human` run automatically), a deterministic final and
`waiting_human` report, `alurai install-command`, and the `/run-flow` OpenCode
integration (plugin-registered `/run-flow` command, `alurai_run` tool, and
`alurai_respond` tool for waiting-human continue/revise bound to project +
parent session, native child sessions for each step, no extra agent, clean
Markdown chat result with compact safe metadata including reviewed output + gate
question, safe failure/cancel status). In child-session mode, completion
is detected by polling the session outcome and all message pages are collected.
The plugin submits `/run-flow` as a regular user chat prompt via
`ctx.session.prompt` (so the chat column shows the typed command as a normal
user message), stores the hidden instruction in message metadata, and injects
it only into outgoing model requests through its scoped context hook; it
creates no synthetic chat notices. The hidden instruction for run and resume
is generic and contains no user input, flow path, save flag, or resume run ID;
the `alurai_run` tool schema declares no properties (`properties: {}`,
`additionalProperties: false`) so the agent calls it without arguments, and the
tool executes only the plugin-bound pending invocation while ignoring
model-supplied arguments. The `alurai_respond` tool accepts `action`
(`continue`/`revise`), `feedback` (required for revise, passed verbatim), and
optional explicit `run_id`; it filters candidates to `waiting_human` owned by
this project + parent session via read-only `alurai resume -check`, refuses
ambiguity with a safe candidate list, and spawns the matching `resume` argv
without a shell. When a report is `waiting_human`, the plugin also remembers the
waiting run in memory (10-minute TTL) and its context hook injects display-only
or reply-classification instructions for the relevant turns; without a verified
`chat.message` hook this parent-agent flow is best-effort, with CLI
`alurai resume -continue/-feedback` as the deterministic fallback. It parses Alurai's deterministic report (fail-closed
grammar; last step output verbatim; metadata and failure categories sanitized;
no summarizing LLM call, no raw stdout/stderr or `exit_code: 0` in chat) and
reports step lines from stderr through safe `context.progress` metadata and the
Subagents panel. The plugin's fail-open context hook injects the hidden
instruction only into the latest relevant user turn (skipping messages with
source `subagent`, `shell`, or `codemode` and internal progress notices) and
filters only Alurai's own internal progress notices; it does not remove or
filter native `<background-result kind="subagent">` notifications. The Go
child harness does not call parent-inbox endpoints and does not clean up or
hide subagent notifications, so OpenCode may display native subagent
completion notifications (checkmark), background-result content, or additional
parent turns while each step remains visible in the Subagents panel. Terminal
stdout/artifacts/log contracts and the engine/flow/store packages are unchanged
by chat formatting. Earlier chat integration behavior was verified manually on
OpenCode v2.6.5 and v2.6.6: first-run normal user prompt and clean Markdown
reply, repeated/multi-step/long output, failure with and without
`--save-output`, cancellation interrupting the active child without retry, and
`--flow`/`--save-output`/`--`/preflight behavior. On v2.6.5 a canceled tool
result is stored once and the parent turn ends as `interrupted` without an
extra assistant turn. The restored native subagent notifications and the
argument-free `alurai_run` tool call are covered by offline plugin/embed tests;
UI-level rendering and possible extra parent turns still need manual
observation after `alurai install-command -force` and reloading OpenCode.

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
`.Failure`/`.Human` support and offline validation. Like `.File`, it is re-read
per attempt (including new attempts after resume) and its rendered content is
stored in prompt artifacts only with `-save-output` while the `flow.yaml`
snapshot stores only the path.

Human verification gates are additive and deterministic: `human_gate` is strict
validated offline before file reads, stops a successful step before route/next
step with `waiting_human`, and stores additive gate/human state in `run.json`
(`resume.human_gate`, `resume.human`, `previous_output_ref`; older state loads
with zero values). `continue` skips the gated step and evaluates pending routes;
`feedback` runs one revision attempt with no count limit, reusing the child
session in chat (short prompt, only the new assistant turn/output baseline) or
falling back to a re-rendered initial prompt plus human-input block on session
gone/terminal mode, and returning `waiting_human`. Failed/timed-out/invalid-JSON
revisions keep the previous effective output and gate and never trigger
automatic `on_failure` retry/goto. Automatic `route`/`on_failure` loops remain
bounded; human revisions are bounded only by human action. Reviewed output and
gate question are shown in reports/chat by design; feedback/output/prompts are
sensitive local data (no encryption/cleanup) and never appear in logs, safe
errors, or candidate metadata. Feedback is capped at 1 MiB; `run.json` stays
bounded at 16 MiB with verified previous-output references. In chat, the plugin
formats the waiting report, injects a hidden waiting/classification instruction,
and exposes `alurai_respond` bound to the project + parent session with safe
ambiguity handling (no cross-session selection, no guessing on multiple waiting
candidates).

Resume is additive and deterministic: every run saves core state under
`.alurai/runs/<run-id>/`, and `alurai resume` (or `/run-flow --resume` /
`/run-flow --resume=<run-id>`) continues the same run from its saved cursor.
Resume uses the saved `flow.yaml` snapshot (validated offline against `-dir`),
so later project flow edits do not apply; `prompt_file`/`.File` files are
re-read per new attempt. Succeeded steps are not rerun; a failed or interrupted
step runs again as the next attempt with the same run ID, while old attempts
remain in `run.json` and the report. `waiting_human` runs are resumable and
require exactly one of `-continue`/`-feedback`; they release the lock while
waiting and have no waiting timeout. Route/failure counters persist (so
`max_rounds` is still enforced and an exhausted limit fails safely); the retry
budget is fresh for a step execution started after resume. Restored
`.Steps.<id>.Output`/`.JSON`, `.Loop`, `.Failure`, and `.Human` keep prompts
consistent with an uninterrupted run. A succeeded run or a run locked by an
active process cannot be resumed; state/output corruption (including files over
the 16 MiB `run.json`, 1 MiB snapshot, 64 MiB output, or 1 MiB feedback limits)
is rejected safely before any harness call. Core state (which contains input,
model output, validated JSON values, and human feedback) and full artifacts
(with `-save-output`) are sensitive local data under `.alurai/runs/`:
`0700`/`0600` permissions, exclude from git, do not share, no encryption or
automatic cleanup. The per-run lock is not a project lock, so two concurrent
runs in one project that edit the same files are not supported. Chat resume is
`/run-flow --resume` or `/run-flow --resume=<run-id>`; an active `waiting_human`
reply is handled via `alurai_respond` with hidden instruction (best-effort
parent-model classification), while other plain chat messages are not treated
as resume commands.

Not included yet (roadmap): `on_failure` `continue`/skip-on-failure, retry
conditions/error-type expressions, backoff jitter, forward/free `goto` for
successful `route` (failure `on_failure.goto` may target any other step),
conditions referencing other steps, OR conditions/expressions, `shell` steps,
human approval via an OpenCode server API outside the chat/CLI gate (human
review is chat/CLI-based via `human_gate`, unlimited human revisions are
intentional and `max_revisions` is rejected), tracker, dashboard, `config.yaml`
(project-level config), separate timeout values per step, retry of
prompt/validation/cancellation errors, `alurai runs list`/`clean` and automatic
cleanup/retention/encryption for saved runs, cross-process automatic retry,
direct chat-message interception for general resume or waiting replies (no
verified `chat.message`-style hook was available in OpenCode v2.6.6; waiting
replies use the hidden context instruction + `alurai_respond` with best-effort
parent-model classification, `/run-flow --resume` continues a waiting run, and
CLI `alurai resume -continue/-feedback` is the deterministic fallback),
concurrent runs in the same project for steps that modify the same files, a flow
registry/auto-discovery or short flow names/aliases (`--flow bugfix`),
additional `/run-flow` flags beyond `--flow`, `--save-output`, and `--resume`,
interactive flow pickers, flow path sandboxing, token-by-token child streaming
into the parent chat column, custom TUI presenters for progress metadata, and
full JSON Schema features (nested objects/arrays, `$ref`, `oneOf`/`anyOf`,
patterns, formats, bounds, and type coercion).

The internal package `internal/outputjson` implements the pure, offline,
deterministic JSON parsing/validation, sample generation, and exact lexical
number comparison, including a string-based validated number type with no
error-bearing conversion methods; `internal/flow` validates contracts, route
configuration, `on_failure` policies, `human_gate` mappings, prompt sources
(`prompt`/`prompt_file`), template `.JSON`/`.Loop`/`.Failure`/`.Human` access,
and sanitizes template execution errors, and `internal/engine` performs runtime
validation, bounded retry/failure route evaluation, human-gate
pause/continue/revision transitions and session fallback, per-attempt execution
after the harness succeeds and before a step is marked successful, resume state
validation, output/JSON integrity verification (including previous human-output
references), and deterministic candidate selection. The test suite includes
unit tests for configuration/schema/route/failure policy, prompt_file loading,
exact condition matching, strict parsing, template/dry-run, engine
fail-fast/retries/failure jumps/privacy/loops/resume/human-gate revisions and
fallback, store per-attempt artifacts/fields/locks/atomic writes/symlink and
FIFO rejection, CLI with fake harnesses (run and resume including
`-continue`/`-feedback`), plugin tests (including waiting reports/context hook
and `alurai_respond`), and example/docs contract checks; none of them call a
real model or OpenCode binary.
