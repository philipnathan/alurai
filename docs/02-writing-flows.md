# Write flows

A flow is one YAML file containing ordered agent steps. Save it in
`<project>/.alurai/flows/flow.yaml` for the default flow, or give another flow
file its own unique `name` and select it with `-flow` / `--flow` (see
[Flow resolution](05-flow-resolution.md)).

A step supplies its prompt either inline with `prompt` or from a separate
template file with `prompt_file` (for example `.alurai/skills/<step-id>/SKILL.md`).
`prompt` and `prompt_file` are mutually exclusive; exactly one is required. See
[Per-step skill files](#per-step-skill-files-prompt_file). Optional
`on_failure` controls bounded retries and failure jumps; see
[Failure handling](#failure-handling-on_failure). Optional `human_gate` pauses
the run for chat/CLI human review after a step succeeds; see
[Human verification gates](#human-verification-gates-human_gate).

## Starter flow

The starter flow in `examples/flow.yaml` is deliberately simple and uses
OpenCode's default agent and model:

```yaml
name: hello
steps:
  - id: greet
    prompt: |
      Reply with one short sentence: hello from {{ .Input }}
```

Check it without calling a model:

```bash
alurai validate
# OK: "hello", 1 step
```

## Complete example

A complete flow using every field in the bundled example (`version`, `name`,
`steps`, `id`, `type`, `prompt` / `prompt_file`, optional `agent`, optional
`model`, optional `output`, optional `route`, flow-level and step-level
`on_failure`) and the prompt variables used there, including `.Loop` and
`.Failure`. The optional per-step `human_gate` is covered in
[Human verification gates](#human-verification-gates-human_gate) below and is
not present in the bundled example. A copy is in
[`examples/flow-complete.yaml`](../examples/flow-complete.yaml); the referenced
prompt file is [`examples/skills/plan/SKILL.md`](../examples/skills/plan/SKILL.md):

```yaml
# Complete example of every flow field currently supported by Alurai.
# Remove `agent` / `model` to use OpenCode's default agent and model, or set
# them to values that exist in your OpenCode environment (see `opencode models`).
#
# Optional: put a step's prompt template in its own skill file with
# `prompt_file:`. The path resolves from the project root (`-dir` for run, cwd
# for validate), like `{{ .File "path" }}`. The file must be a regular readable
# file of at most 1 MiB (1,048,576 bytes); its content is rendered as a Go
# template, so it can use .Input, .Steps, .Loop, .Failure, and .File. Use
# `prompt` and `prompt_file` exclusively, never both; there is no auto-discovery.
#
# Optional: include a repository rules file inside a prompt with:
#   prompt: |
#     Follow these rules:
#     {{ .File "docs/rules.md" }}
# Content is inserted literally and is not evaluated as a template. Only paths
# written explicitly in the flow are read. Rules that must always apply to
# every OpenCode session should still be configured through OpenCode's
# instructions mechanism.
#
# Optional: validate a step's final JSON answer with `output` and use the
# declared required fields in later prompts via `.Steps.<id>.JSON.<field>`.
# Alurai does not add JSON instructions to the prompt; write them here.
#
# Optional: route a review step back to an earlier step based on validated JSON
# fields. `goto` may only target an earlier step, `max_rounds` bounds the number
# of jumps per route entry, and the target step reads the reviewer's feedback
# through `.Loop.From`, `.Loop.Round`, and `.Loop.Outcome.<field>`. Guard the
# rework branch so dry-run validation passes with the zero loop context.
#
# Optional: configure failure handling with `on_failure` at flow level (default
# for every step) or step level (replaces the flow-level policy entirely).
# `retry` retries a failed attempt up to `max_attempts` (including the first)
# with `delay`, `backoff: fixed|exponential`, and optional `max_delay`. After
# retries, `action: abort` fails the run (default); `action: goto` jumps to
# another step at most `max_rounds` times and exposes `.Failure.Step`,
# `.Failure.Round`, and `.Failure.Error`. Technical failures, timeouts, empty
# output, and invalid JSON output retry; prompt/file/template errors and
# cancellation do not.
version: 1
name: plan-implement-review
on_failure:
  retry:
    max_attempts: 2
    delay: 2s
    backoff: exponential
    max_delay: 10s
steps:
  - id: plan
    type: agent
    prompt_file: examples/skills/plan/SKILL.md
  - id: implement
    type: agent
    agent: build
    model: opencode-go/deepseek-v4.1-flash
    prompt: |
      {{- if .Failure.Step }}
      {{ .Failure.Step }} failed technically (failure round {{ .Failure.Round }}):
      {{ .Failure.Error }}

      Recover safely and continue the implementation.
      {{- else if eq .Loop.From "qa" }}
      QA rejected the previous implementation (QA rework round {{ .Loop.Round }}).
      Fix the following feedback without breaking existing changes:

      {{ .Loop.Outcome.feedback }}
      {{- else if eq .Loop.From "security" }}
      Security review rejected the previous implementation (security rework round {{ .Loop.Round }}).
      Fix the following findings without breaking the previous QA fixes:

      {{ .Loop.Outcome.feedback }}
      {{- else }}
      Implement the following plan in the current project:

      {{ .Steps.plan.Output }}
      {{- end }}
  - id: review
    type: agent
    prompt: |
      Review the implementation against the original request.

      Original request:
      {{ .Input }}

      Plan:
      {{ .Steps.plan.Output }}

      Implementation:
      {{ .Steps.implement.Output }}

      Answer with ONLY one JSON object and no markdown or code fence:
      {"verdict": "pass" | "changes_requested", "feedback": "..."}
    output:
      format: json
      schema:
        required: [verdict, feedback]
        properties:
          verdict:
            type: string
            enum: [pass, changes_requested]
          feedback:
            type: string
    route:
      - when:
          verdict: changes_requested
        goto: implement
        max_rounds: 3
  - id: security
    type: agent
    prompt: |
      Review the implementation for security issues.

      Original request:
      {{ .Input }}

      Implementation:
      {{ .Steps.implement.Output }}

      Answer with ONLY one JSON object and no markdown or code fence:
      {"verdict": "pass" | "changes_requested", "feedback": "..."}
    output:
      format: json
      schema:
        required: [verdict, feedback]
        properties:
          verdict:
            type: string
            enum: [pass, changes_requested]
          feedback:
            type: string
    route:
      - when:
          verdict: changes_requested
        goto: implement
        max_rounds: 2
    on_failure:
      retry:
        max_attempts: 2
        delay: 1s
        backoff: fixed
      action: goto
      goto: implement
      max_rounds: 1
  - id: report
    type: agent
    prompt: |
      Summarize the review result for the original request:
      {{ .Input }}

      Review verdict: {{ .Steps.review.JSON.verdict }}
      Review feedback: {{ .Steps.review.JSON.feedback }}
      Security verdict: {{ .Steps.security.JSON.verdict }}

      Return a concise summary for the user.
```

`agent` and `model` are optional and must exist in your OpenCode environment
(`opencode models`); omit them to use OpenCode's default agent and model.
`type: agent` is currently the only supported step type. `output` is optional;
see [Validated JSON output](#validated-json-output-output). `route` is optional
and requires an `output` contract; see
[Bounded routing and loops](#bounded-routing-and-loops-route). `prompt_file`
loads a step prompt template from a bounded file (mutually exclusive with
`prompt`); see [Per-step skill files](#per-step-skill-files-prompt_file).
`on_failure` (flow-level default or step-level override) configures retries and
failure jumps; see [Failure handling](#failure-handling-on_failure). Optional
`human_gate` pauses a run for human review after that step; see
[Human verification gates](#human-verification-gates-human_gate).

> **Permissions for implementation steps:** in terminal mode each step runs
> through `opencode run`, which cannot prompt for permissions. If a step needs
> tools (shell/edit/write) and the project's OpenCode permissions answer `ask`,
> the action is rejected automatically and counted as `tool_errors` (the step
> may still finish with text). In `/run-flow` mode steps run as native child
> sessions with the same OpenCode permission rules. Configure `allow`/`deny`
> permissions in the project (for example `.opencode/opencode.json`) or use an
> agent with suitable permissions before relying on steps that edit files. See
> [Permissions and troubleshooting](08-permissions-and-troubleshooting.md#opencode-permissions-and-assets).

## Fields

| Field | Required | Default | Description |
|---|---|---|---|
| `version` | no | `1` | MVP only supports version `1` |
| `name` | yes | – | flow name; appears in the report and `run.json`; must be a single line without control characters |
| `steps` | yes | – | at least 1 step, executed in order |
| `steps[].id` | yes | – | unique, matches `^[a-z][a-z0-9_]*$`; used in template references |
| `steps[].type` | no | `agent` | MVP only supports `agent` |
| `steps[].prompt` | one of `prompt` / `prompt_file` | – | inline prompt template; mutually exclusive with `prompt_file` |
| `steps[].prompt_file` | one of `prompt` / `prompt_file` | – | path to a prompt template file (for example a per-step skill file); mutually exclusive with `prompt` |
| `steps[].agent` | no | OpenCode default | passthrough string to `--agent` |
| `steps[].model` | no | OpenCode default | `provider/model` format; see `opencode models` |
| `steps[].output` | no | – | validated JSON output contract (`format: json` + `schema`); see [Validated JSON output](#validated-json-output-output) |
| `steps[].route` | no | – | bounded routing rules evaluated after validated JSON output; see [Bounded routing and loops](#bounded-routing-and-loops-route) |
| `steps[].human_gate` | no | – | optional mapping with only `question`; pauses the run in `waiting_human` after this step succeeds for review/revision; see [Human verification gates](#human-verification-gates-human_gate) |
| `steps[].on_failure` | no | flow-level or default | step-level failure policy; replaces the flow-level policy entirely; see [Failure handling](#failure-handling-on_failure) |
| `on_failure` (top level) | no | abort, no retry | flow-level default failure policy for steps without their own `on_failure`; see [Failure handling](#failure-handling-on_failure) |

## Prompt variables and helpers

Inside `prompt` templates, Go's `text/template` with `missingkey=error` provides
the following data fields and one explicit file helper:

| Variable | Type | Value | When available |
|---|---|---|---|
| `{{ .Input }}` | string | The `-input` flag value in the terminal, or the input text from `/run-flow`. Empty string when omitted or when `/run-flow` is used without input. | Every step |
| `{{ .Steps.<id>.Output }}` | string | The raw assistant text output of an earlier step whose `id` is `<id>`. Replace `<id>` with that step's id (for example `{{ .Steps.plan.Output }}`). | Only steps after `<id>` |
| `{{ .Steps.<id>.JSON.<field> }}` | string / bool / string-based number | A declared **required** field of a validated JSON output of an earlier step whose `id` is `<id>` and whose `output.format` is `json`. Use `{{ index .Steps.<id>.JSON "field-name" }}` for non-identifier field names. | Only steps after `<id>` with an `output` contract |
| `{{ .Loop.From }}` | string | Step id of the reviewer that triggered the most recent route jump (`""` before any jump). | Every step; zero value during `validate` |
| `{{ .Loop.Round }}` | integer | 1-based round for the route entry that triggered the most recent jump (`0` before any jump). | Every step; zero value during `validate` |
| `{{ .Loop.Outcome.<field> }}` | string / bool / string-based number | A declared **required** field from the validated JSON output of the step that triggered the most recent jump. Use `{{ index .Loop.Outcome "field-name" }}` for non-identifier names. | Every step; empty object during `validate` |
| `{{ .Failure.Step }}` | string | Step id of the step whose final failure triggered the most recent `on_failure` `goto` (`""` before any failure jump). | Every step; zero value during `validate` |
| `{{ .Failure.Round }}` | integer | 1-based failure-jump count for the failing step's policy (`0` before any failure jump). | Every step; zero value during `validate` |
| `{{ .Failure.Error }}` | string | Log-safe error message of the failure that triggered the most recent `on_failure` `goto` (`""` before any failure jump). | Every step; zero value during `validate` |
| `{{ .Human.Feedback }}` | string | The user's feedback for the most recent successful human-gate revision (`""` before any revision). | Every step; zero value during `validate` and on the initial run |
| `{{ .Human.Round }}` | integer | 1-based successful revision round for the gate (`0` before any revision). | Every step; zero value during `validate` and on the initial run |
| `{{ .Human.PreviousOutput }}` | string | Effective output of the gated step before that revision (`""` before any revision). | Every step; zero value during `validate` and on the initial run |
| `{{ .File "path" }}` | string | The literal content of the explicitly named file (see [Including files in prompts](#including-files-in-prompts-file)). | Every step |

- `prompt_file` content is rendered as the step's prompt template, so it can use
  every variable in this table (including `.File`).

- Forward references, self-references, or unknown ids are rejected during
  `validate` / render.
- `.Steps` is a map of previously completed steps. `.Loop` holds the latest
  route context; there are no other built-in variables (no environment
  variables, run metadata, or arbitrary fields). Standard Go `text/template`
  control syntax works, including existing `.Steps` forms such as
  `{{ $.Steps.plan.Output }}`, `{{ with .Steps.plan }}{{ .Output }}{{ end }}`,
  `{{ index .Steps "plan" }}`, `{{ len .Steps }}`, and `{{ range .Steps }}`.
  Contextual dot inside `with`/`range` works normally, for example
  `{{ with .Input }}{{ . }}{{ end }}`,
  `{{ with .File "notes.txt" }}{{ . }}{{ end }}`, or
  `{{ range .Steps }}{{ . }}{{ end }}`.
  Printing or passing the root template data (`{{ . }}` at top level or inside
  `if`, which does not rebind dot, `printf "%v" .`, aliasing the root) is
  rejected so validated JSON values and loaded `.File` contents are not dumped;
  formatting a whole step output or the `.Steps` map also redacts JSON fields.
  `.Loop` access is similarly fail-closed: only `.Loop.From`, `.Loop.Round`,
  `.Loop.Outcome.<field>`, and `index .Loop.Outcome "<literal-field>"` are
  allowed; printing/aliasing/iterating `.Loop` or `.Loop.Outcome`, dynamic keys,
  chains, and `with`/`range` over those objects are rejected.
  `.Failure` access is also fail-closed: only `.Failure.Step`,
  `.Failure.Round`, and `.Failure.Error` are allowed; printing/aliasing/iterating
  or indexing the whole `.Failure` object, unknown subfields, and chains are
  rejected. `.Failure` fields are strings/integers with zero values, so guarded
  or direct access works during dry-run validation (use `.Failure.Step` to
  distinguish recovery from its zero value).
  `.Human` access is fail-closed in the same way: only `.Human.Feedback`,
  `.Human.Round`, and `.Human.PreviousOutput` are allowed; printing/aliasing/
  indexing the whole `.Human` object, unknown subfields, chains, `index`/
  `printf` on the object, and `with`/`range` over it are rejected. See
  [`.Human` template context](#human-template-context).
- Literal `{{` in the flow prompt must be escaped as `{{ "{{" }}`.

## Validated JSON output (`output`)

A step may declare an optional contract for its final assistant output. Alurai
parses the final text as exactly one JSON object, validates it deterministically
against the small schema subset below, and exposes only the validated
**required** fields to later steps via `.Steps.<id>.JSON`. Alurai does not
append or inject JSON instructions into the prompt: write the format
instructions in the step's prompt yourself, as in the QA example:

```yaml
name: review-json
steps:
  - id: qa
    prompt: |
      Review the implementation and answer with ONLY one JSON object without
      markdown or code fences:
      {"verdict": "pass" | "changes_requested", "feedback": "..."}

      Implementation:
      {{ .Input }}
    output:
      format: json
      schema:
        type: object
        required: [verdict, feedback]
        properties:
          verdict:
            type: string
            enum: [pass, changes_requested]
          feedback:
            type: string
  - id: summary
    prompt: |
      Verdict: {{ .Steps.qa.JSON.verdict }}
      Feedback: {{ .Steps.qa.JSON.feedback }}
      Raw output for reference: {{ .Steps.qa.Output }}
```

### Contract fields

`output` is optional per step. When present it must be a mapping with only
`format` and `schema`:

- `format` is required and must be the string `json`. No other format is
  supported.
- `schema` is required and must be a mapping.
- Root `schema.type` is optional; it defaults to `object`, and if present it
  must be `object`.
- `schema.properties` is required, non-empty, and maps field names to property
  definitions. Field names must be non-empty, at most 256 bytes, not
  whitespace-only, and free of control/format characters.
- Each property definition allows only `type` and optional `enum`. `type` is
  required and must be one of the primitive types `string`, `number`, `integer`,
  or `boolean`. Nested `object`/`array` types are not supported.
- `schema.required` is optional. It must be an array of unique property names
  declared in `properties` (it may be empty). Required fields must be present
  in the model's JSON object; fields not listed in `required` are optional and
  may be absent.
- `enum` is optional only on a `string` property. It must be a non-empty array
  of unique strings. `enum` on `number`, `integer`, or `boolean` is rejected.
- Unknown YAML fields inside `output`, `schema`, or a property definition,
  duplicate YAML keys, and malformed schema shapes are rejected by both
  `alurai validate` and `alurai run` with the step context, field path, and
  YAML line/column. `alurai run` performs this validation before creating a run
  or calling the harness.

This is a deliberately small subset, not full JSON Schema. There are no nested
objects/arrays, `$ref`, `oneOf`/`anyOf`, `pattern`, `format`, numeric or string
bounds, or type coercion. Bounded routing back to an earlier step is provided
separately by `route`; retries and failure jumps are provided separately by
`on_failure`; `type: shell` is not supported.

### Strict parsing and runtime validation

After the harness succeeds, Alurai takes the same final assistant text that is
stored in `.Steps.<id>.Output`, trims leading/trailing whitespace, and parses
exactly one JSON value:

- The trimmed value must be a single JSON **object** (`{...}`). Surrounding
  whitespace is allowed. Prose before or after, markdown code fences, trailing
  content, a second JSON value, broken JSON, empty/whitespace-only output, and a
  root array/string/number/boolean/null all fail the step.
- Duplicate JSON keys (including keys that become equal after JSON escape
  decoding) are rejected.
- Fields not declared in `schema.properties` are rejected.
- Every `required` field must be present. Optional fields may be absent, but if
  present they are validated for type and `enum`.
- There is no type coercion: a string is not a number/integer/boolean, `null` is
  not a valid primitive, and nested objects/arrays are rejected for primitive
  properties. `enum` values must match exactly.
- `number` accepts any JSON number literal. `integer` accepts only JSON numbers
  that are mathematically integers: `1`, `-2`, `0`, `1.0`, `1e0`, `150e-1` and
  arbitrarily large integer literals are accepted; `1.5`, `1e-1`, and `"1"` are
  rejected. Numbers are preserved verbatim as a string-based validated number
  value without conversion to `float64`/`int64`, so precision is not lost.
  Leading/trailing whitespace must be JSON whitespace (space, tab, LF, CR);
  invalid UTF-8 and unpaired UTF-16 surrogate escapes are rejected.
- There is no extraction or repair of model output. If the model can't follow
  the contract, the step fails — unless its effective `on_failure` policy allows
  bounded retries (which re-run the whole step attempt) or a bounded failure
  `goto`; see [Failure handling](#failure-handling-on_failure). Routing rules
  are never evaluated for a failed step.

### `.Steps.<id>.JSON` and template access

For a successful step with `output.format: json`, the validated required fields
are available as `.Steps.<id>.JSON`:

- Only fields listed in `schema.required` are exposed. Optional fields are
  validated when present but are never added to `.JSON`; referencing an
  optional field, an undeclared field, or `.JSON` on a step without an `output`
  contract fails `validate` / render with a clear error instead of producing an
  empty value.
- Dot access works for identifier-like names (`{{ .Steps.qa.JSON.verdict }}`).
  Use the built-in `index` with a string literal for non-identifier names:
  `{{ index .Steps.qa.JSON "verdict-code" }}`. Dynamic keys, unknown/optional
  keys, and printing/iterating/aliasing the whole `.JSON` object are rejected.
- `.Steps.<id>.Output` remains the raw final assistant text exactly as before
  (no trimming, normalization, or JSON re-serialization).
- Values are ordinary template data and are never evaluated again as a
  template. A model value containing `{{ .Input }}` or `{{ .File "..." }}`
  stays literal text in the next prompt.
- `missingkey=error` remains enabled. Self-references, forward references, and
  references to steps without a contract fail validation and rendering.

Template type semantics for `.JSON` fields: `string` is a Go string, `boolean`
is a Go `bool`, and `number`/`integer` are a string-based validated number type
without numeric parsing methods. Because this number value behaves like a
string in `text/template`, a zero value such as `0` is non-empty and therefore
truthy in `{{ if .Steps.qa.JSON.count }}`; use `printf "%s"` to render it and
compare it with string literals (for example
`{{ eq (printf "%s" .Steps.qa.JSON.count) "0" }}`) rather than with numeric
template literals.

During `alurai validate`, templates are dry-run rendered offline using
deterministic sample values for required fields of previous steps: `enum` uses
its first value, `string` uses `"x"`, `number`/`integer` use `0`, and `boolean`
uses `false`. Optional fields are not included in the sample. This catches
invalid `.JSON` references without calling a model or harness and without
creating run artifacts.

### Failure, privacy, and logs

- Core run state (`run.json`, `flow.yaml` snapshot, successful step outputs,
  lock) is always saved under `.alurai/runs/<run-id>/` for resume. Without
  `-save-output`, no prompt, events, stderr, or log files are created.
- A JSON output that fails parsing or validation fails the step attempt. By
  default (no `on_failure`) this is fail-fast: following steps are not executed,
  the run ends `failed` with that `failed_step`, and `alurai run` exits with code
  `1`. If the effective `on_failure` policy allows retries, the same step
  execution is retried up to `max_attempts`; after retries are exhausted, the
  configured action (`abort` default, or `goto`) runs. Failure handling never
  evaluates `route`. See [Failure handling](#failure-handling-on_failure).
- With `-save-output`, the four step artifact files are still written for each
  failed attempt; `NN_<id>.output.txt` (or `NN_<id>.attempt-N.output.txt`)
  contains the raw invalid output for local diagnosis. Without `-save-output`,
  no prompt/events/stderr/log files and no output file for the failed attempt
  are created, though the run directory, `run.json`, and safe error metadata
  are always saved.
- Validation errors name the step context, the root or declared schema field
  path, and the reason (for example `step #2 "qa": invalid JSON output: missing
  required field "verdict"`). They never include the raw output, JSON
  snippets, model field values, actual types, or undeclared field names.
  `alurai.log.jsonl`, `run.json`, stderr, and the failure report only receive
  those safe error messages. Template execution errors involving rendered
  prompt values are sanitized to the template name/position and safe reason, so
  a model value can never leak through a template runtime error either.
- Schema validation checks shape only; it is not content sanitization. A valid
  string field (for example `feedback`) can still contain prompt injection,
  newlines, ANSI escapes, or other characters that affect the next model turn.
  Treat model output as untrusted data, verify any security decisions
  independently, and remember that `verdict` is only the model's claim.
- Values substituted into later prompts, core state/output files (always
  saved), `-save-output` artifacts (`NN_<id>.prompt.txt`, events, stderr), and
  the successful report's `output:` section (which still shows the last step's
  output) can contain sensitive model data. `run.json` resume state also stores
  validated JSON values of successful steps. In terminal mode the prompt is
  passed to `opencode` on its argv and may be visible in the process list.
  Treat `.alurai/runs/` as sensitive local data, exclude it from git, and keep
  `-save-output` off when you do not have a further reason to keep prompt/event
  artifacts.

## Bounded routing and loops (`route`)

A step with `output: {format: json, schema: ...}` may declare an optional
`route` array. After the step succeeds and its JSON output is validated, Alurai
evaluates the routes in declaration order. The first route whose `when`
conditions all match (AND) decides whether to jump back to an earlier step.
This enables bounded QA → developer and security → developer loops within one
run:

```yaml
name: qa-rework
steps:
  - id: implement
    prompt: |
      {{- if eq .Loop.From "qa" }}
      Fix the QA feedback (round {{ .Loop.Round }}):
      {{ .Loop.Outcome.feedback }}
      {{- else }}
      Implement: {{ .Input }}
      {{- end }}
  - id: qa
    prompt: |
      Review the implementation and answer with ONLY one JSON object:
      {"verdict": "pass" | "changes_requested", "feedback": "..."}
      {{ .Steps.implement.Output }}
    output:
      format: json
      schema:
        required: [verdict, feedback]
        properties:
          verdict:
            type: string
            enum: [pass, changes_requested]
          feedback:
            type: string
    route:
      - when: { verdict: changes_requested }
        goto: implement
        max_rounds: 3
```

### `route` fields and validation

`route` is optional per step. When present it must be a non-empty array; each
entry must be a mapping with exactly `when`, `goto`, and `max_rounds`. Unknown
or duplicate YAML keys, unknown fields in `when`, and missing fields are
rejected with the step context, configuration path, and YAML line/column.

- `route` is allowed only on a step with `output.format: json`. A step without
  a JSON output contract (or with another format) is rejected before any run
  is created.
- `when` is a non-empty mapping from field name to a literal scalar value. Each
  key must be a property declared in the step's `output.schema.properties` and
  listed in `schema.required`. Optional or unknown fields are rejected.
- `when` values must match the property type:
  - `string`: exact string; if the property declares `enum`, the value must be
    one of the enum members.
  - `boolean`: exact YAML boolean.
  - `number` / `integer`: decimal number literals. For `integer`, the literal
    must be mathematically integral (`1`, `1.0`, `1e0`, and `150e-1` are
    integers; `1.5` is not). Non-decimal forms such as hex, underscores, `NaN`,
    and infinity are rejected.
- `null`, arrays, objects, duplicate keys, and type mismatches are rejected.
- `goto` must be the id of an existing step that appears **earlier** in the
  flow. Self-targets, forward targets, and unknown ids are rejected.
- `max_rounds` must be a positive YAML integer (`> 0`); `0`, negative values,
  strings, floats, booleans, and `null` are rejected.

All route configuration is validated in a pre-pass together with `output`
contracts, before any prompt is rendered or any `{{ .File "path" }}` is read.
Invalid route configuration therefore fails `validate` and `run` before model
calls, `.File` reads, or run artifacts.

At runtime, conditions are compared exactly per type with no trimming, case
folding, or string/boolean/number coercion: `"1"` does not match `1`, and
`true` does not match `"true"`. Numbers are compared numerically and exactly
without `float64` conversion, so `1`, `1.0`, and `1e0` match each other while
large integers that differ are not treated as equal.

### `.Loop` template context and guards

When a route jumps back, Alurai sets the loop context from the triggering
reviewer's attempt:

- `.Loop.From` is the triggering step id (`"qa"` or `"security"`).
- `.Loop.Round` is the 1-based count for that route entry (`1` through
  `max_rounds`).
- `.Loop.Outcome` is the validated JSON object of the triggering attempt,
  containing only its declared `required` fields (the same fields as
  `.Steps.<id>.JSON`). Optional and undeclared fields are never exposed.

The context persists for following steps until the next route jump replaces it.
Before any jump it is the zero value: `From=""`, `Round=0`, and an empty
`Outcome`. `.Steps.<id>.Output` and `.Steps.<id>.JSON` continue to point to the
latest execution of each step.

Allowed template access is `.Loop.From`, `.Loop.Round`,
`.Loop.Outcome.<field>`, and `index .Loop.Outcome "<literal-field>"` for
non-identifier field names. Printing/aliasing/writing the whole `.Loop` or
`.Loop.Outcome`, `with`/`range` over those objects, dynamic keys, chains, and
access through variables/aliases are rejected fail-closed. Missing fields fail
safely through `missingkey=error`/`index` without leaking values.

During `validate`, templates are dry-run with the zero loop context. Guard
rework branches so the dry run does not evaluate `.Loop.Outcome` fields that
are absent before the first jump:

```yaml
{{- if eq .Loop.From "qa" }}
{{ .Loop.Outcome.feedback }}
{{- else }}
{{ .Input }}
{{- end }}
```

An unguarded `{{ .Loop.Outcome.feedback }}` fails safely during `validate`.
`validate` remains offline and never creates run artifacts.

### Execution semantics, counters, and `max_rounds`

- Execution is index-based. After a successful step with validated JSON, routes
  are evaluated in YAML order; the first matching entry is used. If no route
  matches, execution continues to the next step.
- Each route entry has its own counter identified by step position plus route
  position. Counters start at 0, persist for the whole run, and are not reset by
  jumps or repeated executions.
- `max_rounds: N` allows at most N jumps. If the first matching route's counter
  has already reached `max_rounds`, the run fails immediately with a safe error
  such as `step #2 "qa": route to "implement" exceeded max_rounds (3)`. The
  target and following steps do not run, the triggering step remains recorded
  as `succeeded`, `failed_step` names the triggering step, and later route
  entries are not evaluated.
- A successful jump increments the counter, sets `.Loop` (`From`, `Round`,
  `Outcome`), and jumps to the `goto` step. Execution then continues
  sequentially from there. Because execution is sequential, after a security
  rework the flow runs QA again before security runs again. For example, with
  `implement → qa → security` and both reviewers routing back to `implement`:
  QA rejects, implement reworks, QA passes, security rejects, implement reworks
  again, QA runs again, then security runs again.
- Step failure (harness error, timeout, cancellation, empty output, or invalid
  JSON output) never evaluates `route` entries. Without `on_failure` the run
  fails fast; with `on_failure` the effective failure policy may retry or jump
  to another step under its own bounds (see
  [Failure handling](#failure-handling-on_failure)). Cancellation never retries
  or jumps.

### Attempts, artifacts, `run.json`, report, and privacy

Every execution of a step is a separate attempt (1-based per step id) and is
recorded separately in order:

- Every attempt gets a separate `run.json` entry, so an interrupted or failed
  run can be resumed. Successful step outputs are always saved as
  `NN_<id>.output.txt` (attempt 1) or `NN_<id>.attempt-N.output.txt` (attempt
  N ≥ 2); failed attempts have no output file unless `-save-output` is enabled.
- With `-save-output`, attempt 1 also keeps `NN_<id>.prompt.txt`,
  `NN_<id>.events.ndjson`, and `NN_<id>.stderr.txt`. Attempt N ≥ 2 uses
  `NN_<id>.attempt-N.prompt.txt` and the same suffix for output, events, and
  stderr, so attempts never overwrite each other. Without `-save-output`, no
  prompt/events/stderr/log files are created, though core state remains saved.
- `run.json` `steps[]` has one entry per attempt in execution order (the same
  step id may appear multiple times). Existing fields are preserved and
  `attempt` (1-based per step id), `loop_from`, and `loop_round` are added
  additively; `attempts` remains `1` per entry and `version` remains `1`. The
  `flow.yaml` snapshot is the raw flow bytes and is always saved.
- The report's `steps:` line lists every attempt in execution order; a flow
  without routes keeps the same report format.
- Logs are written with `-save-output` and contain only operational metadata
  (`step_id`, `step_index`, `attempt`, `loop_from`, `loop_round`, `route_index`,
  `target`, `round`, `max_rounds`). They never contain prompt text, `.File`
  content, raw model output, NDJSON, OpenCode stderr, JSON field values, or
  `.Loop.Outcome` values. The `max_rounds` error includes only the step context,
  target id, and limit. Core state/output files, prompt/output artifacts (with
  `-save-output`), and the success report's `output:` section may still contain
  sensitive model data.

### Safety limits

`route` supports only backward jumps to earlier steps with exact value
conditions. It does not provide `type: shell`, forward/free `goto`, conditions
that reference other steps' outputs, OR conditions or expressions, or parallel
review. Human review is provided separately by per-step
[`human_gate`](#human-verification-gates-human_gate), which pauses a run rather
than routing it. Retries and failure jumps are not part of `route`; configure
them separately with [`on_failure`](#failure-handling-on_failure). Schema validation checks
shape/types/enum only and does **not** sanitize string content: `feedback` and
other required fields are untrusted model data and can contain prompt injection.
Keep rework prompts guarded, limit `max_rounds`, and treat reviewer verdicts as
model claims rather than security guarantees.

## Per-step skill files (`prompt_file`)

Keep each step's instructions in its own file (for example
`.alurai/skills/<step-id>/SKILL.md`) and reference it with `prompt_file`
instead of inlining a large `prompt` block:

```yaml
name: skill-files
steps:
  - id: plan
    prompt_file: .alurai/skills/plan/SKILL.md
  - id: implement
    prompt_file: .alurai/skills/implement/SKILL.md
```

Rules:

- `prompt` and `prompt_file` are mutually exclusive; every step must set
  exactly one. Setting both (even with an empty value), setting neither, or
  setting `prompt_file` to an empty/whitespace-only value is rejected during
  `validate` and `run`.
- The path resolves against the **project root**, identical to
  `{{ .File "path" }}`: `-dir` for `run`, the current working directory for
  `validate`. The flow file's own directory is never used as the root for a
  relative path. Absolute paths and paths with `..` are allowed (there is no
  sandbox; flows are trusted configuration).
- The referenced file must be a regular readable file of at most **1 MiB
  (1,048,576 bytes)**, checked on the same open handle as the bounded read
  (FIFOs, sockets, devices, directories, and oversized files are rejected).
  Symlinks are followed to their final target. The path is explicit; there is
  no auto-discovery or globbing.
- File content is used as the prompt **template source** and is rendered with
  Go `text/template` (`missingkey=error`) just like an inline `prompt`. It can
  use `.Input`, `.Steps.<id>.Output`, `.Steps.<id>.JSON.<required-field>`,
  `.Loop.*`, `.Failure.*`, `.Human.*`, and `{{ .File "path" }}`; `{{ .File }}` includes
  inside the skill file are read relative to the same project root. Unlike
  `.File` includes (which are literal data and not re-evaluated), the
  `prompt_file` content itself is evaluated as the template.
- `validate` loads and dry-run renders every `prompt_file` offline (using
  deterministic sample values and zero `.Loop`/`.Failure` contexts) before any
  run is created; a missing, unreadable, non-regular, oversized, or invalid
  template/file reference fails validation without calling a harness/model or
  writing `.alurai/runs/`.
- `run` reads the skill file again when each attempt starts (including retries
  and loop re-entries), so the latest valid file content is used. If the file is
  deleted, becomes non-regular/unreadable, grows over the limit, or becomes an
  invalid template before an attempt renders, that attempt fails before the
  harness is called. Prompt loading/rendering errors are **not retried** by
  `on_failure` (they are deterministic prompt errors), though a configured
  failure `goto` still applies after retries are exhausted; cancellation always
  wins.
- With `-save-output`, `NN_<id>.prompt.txt` (or the `.attempt-N` variant)
  contains the fully rendered prompt including skill template output. The
  `flow.yaml` snapshot stores the original `prompt_file` path, not the skill
  file bytes; skill files are not separately snapshotted, so keep them under
  version control and treat saved prompts as sensitive local data.
- These are Alurai **step prompt files**, not OpenCode-native skills. OpenCode
  native skills live in `.opencode/skills/<id>/SKILL.md` (or global
  `~/.config/opencode/skills/`) and are discovered/loaded by the harness/model
  via OpenCode's `skill` tool. `prompt_file` is deterministic prompt input
  owned by the flow.

## Failure handling (`on_failure`)

`on_failure` is optional at flow level (default policy for every step) and at
step level (replaces the flow-level policy entirely for that step). Omitting it
keeps the original fail-fast behavior: one attempt, no retry, abort on failure.
An empty step-level `on_failure: {}` explicitly replaces an inherited flow-level
policy with the default (one attempt, abort).

```yaml
version: 1
name: retry-and-recover
on_failure:
  retry:
    max_attempts: 3        # total attempts including the first; 1 disables retry
    delay: 2s              # wait before the first retry (default 0)
    backoff: exponential   # fixed (default) or exponential
    max_delay: 30s         # optional positive cap; must be >= delay when set
steps:
  - id: implement
    prompt: |
      {{- if .Failure.Step }}
      Recover after {{ .Failure.Step }} failed on failure round {{ .Failure.Round }}:
      {{ .Failure.Error }}
      {{- else }}
      Implement: {{ .Input }}
      {{- end }}
  - id: qa
    prompt: "Review: {{ .Steps.implement.Output }}"
    output:
      format: json
      schema:
        required: [verdict, feedback]
        properties:
          verdict:
            type: string
            enum: [pass, fail]
          feedback:
            type: string
    route:
      - when: { verdict: fail }
        goto: implement
        max_rounds: 2
    on_failure:
      retry:
        max_attempts: 2
        delay: 1s
      action: goto
      goto: implement
      max_rounds: 1
```

### `on_failure` fields and validation

`on_failure` is a mapping with only `retry`, `action`, `goto`, and `max_rounds`.
Unknown/duplicate YAML keys, wrong value types, and missing required fields are
rejected by `validate` and `run` with the field path and YAML line/column.

- `retry` (optional) is a mapping with `max_attempts` required (positive YAML
  integer; total attempts including the first, so `1` means no retry) and
  optional `delay` (Go duration string such as `"250ms"`, `"2s"`, `"1m"`;
  default `0s`; may be zero, not negative), `backoff` (`fixed` default or
  `exponential`), and `max_delay` (positive duration string; optional cap; must
  be greater than or equal to `delay` when present). Durations are strings, not
  bare numbers; arithmetic/overflow is capped. There is no jitter.
- `action` (optional) is `abort` (default) or `goto`.
- `goto` is required when `action: goto` and forbidden otherwise; it must be the
  id of an existing step other than the current step. Failure jumps may target
  an earlier or a later step (unlike `route`, which only allows earlier steps).
- `max_rounds` is required when `action: goto` and forbidden otherwise; it must
  be a positive YAML integer and bounds the number of failure jumps for that
  step.
- Flow-level `goto` inherits to every step without its own `on_failure`; the
  target step itself must define a step-level `on_failure`, otherwise validation
  rejects the inherited self-goto.
- All `on_failure` configuration (flow-level and step-level) is validated in a
  pre-pass before prompts are rendered and before any `prompt_file`/`.File` is
  read. Invalid configuration fails `validate` and `run` before a run is
  created, the harness is called, or `.alurai/runs/` is written.

### Retry execution semantics

- Each attempt is recorded separately in `run.json` and the report, with
  output files `NN_<id>.output.txt` for attempt 1 and
  `NN_<id>.attempt-N.output.txt` for later attempts (all four
  prompt/output/events/stderr artifacts per attempt require `-save-output`).
  `max_attempts` applies per step execution: re-entering a step via `route`, a
  failure `goto`, or resume starts a fresh retry budget.
- Each attempt gets its own per-step timeout (when `-timeout` is set) and fresh
  rendered prompt. A retry re-runs the whole step execution; Alurai never
  resumes partial model output. Side-effecting steps should be written
  idempotent or kept after validation.
- Retryable failures: harness/execution errors (provider error, non-zero exit,
  parse error), per-step timeout, empty agent output, and validated JSON output
  failures. Non-retryable: prompt loading/rendering errors (`prompt_file` or
  `.File` missing/invalid/template errors), run cancellation/context
  cancellation, artifact/store write errors, and configuration errors (the
  latter fail before a run). Cancellation always stops immediately, including
  while waiting between retries.
- Delay before retry number `k` (1-based) is `delay` for `fixed`, and
  `delay * 2^(k-1)` for `exponential`, capped by `max_delay` when set. A zero
  delay retries immediately. Waiting uses the run context and stops on
  cancellation.
- Intermediate failed attempts log `step failed; retrying` at WARN with safe
  error/metadata (`retry_attempt`, `next_retry_attempt`, `max_attempts`,
  `retry_in_ms`), never raw output/stderr/prompt content. If a retry succeeds the
  run continues successfully and no ERROR is logged; the `steps:` report line
  and `run.json` still show the failed attempts. Exhausted retries proceed to
  the configured action (abort or goto).

### Failure action and `.Failure` template context

- `action: abort` (default) finishes the run `failed` immediately after the last
  failed attempt: no following step runs, `failed_step` names the step, the
  deterministic failure report is printed, and the exit code is `1`.
- `action: goto` (after retries are exhausted or for a non-retryable failure)
  increments a per-step failure counter and jumps to `goto` while the counter is
  at most `max_rounds`. Each step has its own counter that persists for the whole
  run (it is not reset by jumps or loops), so failure loops are bounded. On the
  jump, `.Failure` is set to the triggering failure and execution continues
  sequentially from the target (steps between are skipped until reached; a
  forward target skips intermediate steps). A successful recovery can complete
  the run with status `succeeded` even though earlier attempts in `steps:` and
  `run.json` are recorded `failed`.
- When the first failure jump allowed by `max_rounds` has already been used and
  the step fails again, the run fails immediately with a safe error such as
  `step #2 "qa": on_failure goto "implement" exceeded max_rounds (1)`. The target
  and later steps do not run; the failed attempt stays recorded `failed`;
  `failed_step` names the failing step; routes are never evaluated on a failed
  step.
- `.Failure.Step` is the failed step id, `.Failure.Round` is the 1-based failure
  jump count for that step, and `.Failure.Error` is the **log-safe** error
  message (`ErrorForLog`: no raw model output, validated field values, JSON
  snippets, or OpenCode stderr tail). `.Failure` persists for following steps
  until the next failure jump replaces it; before any failure jump it is the
  zero value (`Step=""`, `Round=0`, `Error=""`). Validate dry-runs with that
  zero value, so guard recovery blocks with `{{ if .Failure.Step }}` when a
  non-recovery path should not see recovery text.
- Allowed template access is `.Failure.Step`, `.Failure.Round`, and
  `.Failure.Error` only. Printing/aliasing/iterating the whole `.Failure`
  object, indexing it, unknown fields, chained access, and access through
  aliases/variables are rejected fail-closed. `.Failure.Error` may still contain
  model/provider error text (for example a provider message) as part of the
  log-safe error, so treat it as untrusted data and do not log/echo secrets
  through it.
- Failure jump counters are per step; route counters are per route entry; both
  persist for the run. `.Failure` is independent from `.Loop`; a failure jump
  does not change `.Loop`, and a successful `route` jump does not change
  `.Failure`.
- `run.json` attempt entries always include additive `retry_attempt` (1-based
  attempt within the current execution), `failure_from` (`.Failure.Step` at
  attempt start), and `failure_round` (`.Failure.Round` at attempt start), in
  addition to existing `attempt`, `loop_from`, and `loop_round`. Logs (written
  with `-save-output`) include the same safe metadata.
- Not supported: `continue`/skip-on-failure, retry conditions/error-type
  expressions, jitter, per-step timeout overrides, parallel steps, or running
  routes after failure.

## Human verification gates (`human_gate`)

A step may declare an optional `human_gate` so the run pauses for human review
after that step succeeds, before routing or the next step runs. The gate is
reply-based: the human approves to continue or sends free-form feedback to
revise the gated step. Revisions are not bounded by a counter; the only limit is
the human's decision to continue or stop.

```yaml
version: 1
name: design-review
steps:
  - id: plan
    prompt: "Plan the request: {{ .Input }}"
  - id: tech_design
    prompt_file: .alurai/skills/tech_design/SKILL.md
    human_gate:
      question: "Apakah technical design ini sudah sesuai? Balas 'lanjutkan' atau berikan perubahan."
  - id: implement
    prompt: |
      Implement this design:
      {{ .Steps.tech_design.Output }}
```

### `human_gate` syntax and validation

`human_gate` is optional per step and applies only to `agent` steps (the only
step type currently supported). It is a YAML mapping with only one optional
field:

- `question` (optional): a non-empty, non-whitespace-only string. Multiline and
  Unicode text is accepted and stored verbatim. It is shown to the human as the
  review question.
- `human_gate: {}` (or omitting `question`) is valid and uses the deterministic
  default question: `Review step <id> output: reply to continue or provide changes.`
  (with `<id>` replaced by the step id).

Unknown fields (for example `max_revisions`), non-mapping values, duplicate
keys, and empty/whitespace/badly typed questions are rejected by both `validate`
and `run` with the step context, the YAML field path (for example
`human_gate.question`), and the YAML line/column. Like `output`, `route`, and
`on_failure`, `human_gate` is validated offline in a pre-pass before any prompt
is rendered and before any `prompt_file`/`.File` file is read, so invalid gate
configuration fails before a run is created, the harness is called, or
`.alurai/runs/` is written.

### Execution and `waiting_human`

- After a gated step succeeds and its `output` JSON (if declared) is validated,
  the engine stops **before** evaluating `route` and before calling the next
  step. The step attempt is recorded `succeeded`, its output and state are
  saved, the run lock is released, and the run status becomes `waiting_human`
  with `exit` code `0` (the default report is described in
  [Run flows from the terminal](03-running-terminal.md#example-final-reports)).
- `waiting_human` is not a failure and has no deadline: the Alurai process may
  exit, and the run can be resumed later with `alurai resume` (or in chat via
  `/run-flow --resume` / the `alurai_respond` tool). A step that fails, times
  out, produces empty output, or produces invalid JSON uses `on_failure` as
  usual; the gate is not evaluated for a failed attempt.
- State records the gate step id, question, current revision round, the child
  session id when reusable, and the pending `human_gate` cursor. `run.json`
  keeps all existing fields and adds `resume.human_gate` and `resume.human`
  (see [Artifacts and logs](06-artifacts-and-logs.md)).

### Responding: continue vs feedback

A `waiting_human` run requires exactly one action:

- **continue** (`alurai resume ... -continue`, `alurai_respond` action
  `continue`, or `/run-flow --resume` in chat): approves the reviewed output and
  continues from after the gate with the existing output. The gated step is not
  rerun. If the step also has `route`, routes are evaluated normally using the
  effective output (including `.JSON`); if a route later jumps back to the
  gated step, the gate applies again. `max_rounds` and other bounds still apply.
- **feedback** (`alurai resume ... -feedback "<text>"` or `alurai_respond`
  action `revise` with `feedback`): reruns only the gated step as the next
  attempt with the human's feedback, then returns the run to `waiting_human`
  with the gate question asked again.

Feedback revision rules:

- **Unlimited revisions.** There is no `max_revisions` setting. Each successful
  revision increments the gate revision round (`1`, `2`, `3`, ...); the initial
  gate is round `0`. Automatic loops (`route`/`on_failure`) stay bounded by
  their existing `max_rounds`/`retry.max_attempts` settings.
- **Attempt history is additive.** Each revision is a new step attempt with the
  next attempt number and separate `.attempt-N` artifacts; earlier attempts,
  outputs, and `run.json` entries are never overwritten.
- **Effective output changes only on success.** A successful revision replaces
  `.Steps.<id>.Output` and (when the step has an `output` contract) the
  validated `.Steps.<id>.JSON` used by later steps. If a revision fails
  (execution error, timeout, empty output, or invalid JSON schema), the failed
  attempt is recorded, the previous successful output remains effective, and
  the run stays `waiting_human` so you can send more feedback or continue.
  Revision failures never trigger automatic `on_failure` retries or `goto`
  jumps; one feedback action performs at most one revision attempt (plus the
  session fallback described below when the child session is unavailable).
- **Feedback is passed verbatim** as one argument (no shell expansion) and is
  limited to **1 MiB (1,048,576 bytes)**; empty/whitespace-only or oversized
  feedback is rejected as invalid usage without changing state. Cancellation
  during a revision records the failed attempt, keeps the previous output and
  `waiting_human` state, and releases the lock.

### Revision sessions: reuse vs fallback

- **Chat child-session mode (`-parent-session`, `/run-flow`, `alurai_respond`):**
  when the gate recorded a reusable child session id, the revision reuses that
  same session instead of creating a new subagent. The prompt is a short
  message containing the human's feedback and an explicit instruction to update
  the previous output and return only the complete revised output (not a diff
  or summary). The harness reads the message baseline before prompting, polls
  the same session, and takes only the new assistant turn's output and tool
  errors; previous turns are not mixed in. The same session id is kept for the
  next revision.
- **Fallback when the child session is unavailable:** if the session was
  deleted/gone or the API reports 404/410/session not found, the revision is
  not fatal. Alurai creates a new child session under the same parent chat and
  sends the re-rendered initial step prompt (current template data, including
  `.Human`) followed by a deterministic human-input block with the feedback and
  the same "return only the complete revised output" instruction. The new
  session id is stored for later revisions. Transient/network/500 errors are
  ordinary revision failures, not session-gone fallbacks.
- **Terminal mode (no child session):** revisions always start a new
  `opencode run` process with the re-rendered initial prompt plus the
  human-input block. A terminal run never reuses a child session.

### `.Human` template context

The `.Human` template context exposes the latest successful human revision:

| Field | Type | Value | Zero value |
|---|---|---|---|
| `.Human.Feedback` | string | Feedback from the most recent successful revision | `""` |
| `.Human.Round` | integer | 1-based successful revision round | `0` |
| `.Human.PreviousOutput` | string | Effective output of the gated step before that revision | `""` |

- `.Human` is the zero value during `validate` dry-runs and on the initial run
  (before any revision). It is filled when a revision attempt runs (including
  fallback prompt rendering) and persists for following steps until the next
  successful revision replaces it. Failed revisions do not change `.Human`.
- Access is fail-closed: only `.Human.Feedback`, `.Human.Round`, and
  `.Human.PreviousOutput` are allowed. Printing/aliasing/indexing/iterating the
  whole object, unknown fields, chains, `printf "%v" .Human`, `with`/`range`
  over `.Human`, and access through variables/aliases are rejected during
  `validate` and render.
- Guard rework-style branches that assume non-empty values so dry-run
  validation passes with the zero context, for example
  `{{- if .Human.Round }}...{{- end }}`.
- **Do not duplicate feedback in the gated step's own prompt template.**
  Fallback/terminal revisions always append the human-input block (feedback plus
  the full-output instruction) after the rendered initial prompt, and session
  reuse sends the short feedback prompt instead; feedback is delivered even if
  the template never mentions `.Human`. Echoing `.Human.Feedback` in the gated
  step template would include the feedback twice on fallback/terminal revisions.
  Use `.Human` for guards/conditions or in following steps instead.

### Interaction with `route`, `on_failure`, and limits

- A gated step may also have `route`; when it succeeds the gate pauses first,
  and routes are evaluated only after a `continue` action. Revision attempts do
  not evaluate `route` or `on_failure`; after a successful revision the run is
  `waiting_human` again, and the route is evaluated only when the human
  continues.
- If a failed gated step has `on_failure` retry/goto, those apply normally to
  the initial execution; a gate is never created for a failed attempt. After a
  gate exists, revision failures follow the revision rules above instead of
  `on_failure`.
- Human revisions are intentionally not auto-bounded; automatic model loops
  remain bounded. `waiting_human` has no timeout while waiting (the per-step
  `-timeout` applies only to the actual attempt, including a revision attempt).

## Including files in prompts (`.File`)

Use `{{ .File "path" }}` inside `steps[].prompt` to include an explicitly named
rule file (for example `docs/logging.md` or `docs/lint.md`) deterministically
in that step's prompt:

```yaml
name: implement-with-rules
steps:
  - id: implement
    type: agent
    prompt: |
      Follow these repository rules while implementing the request:

      {{ .File "docs/logging.md" }}
      {{ .File "docs/lint.md" }}

      Request:
      {{ .Input }}
```

Details:

- `.File` is only interpreted inside step prompt templates (`steps[].prompt` or
  the template loaded by `steps[].prompt_file`). Other fields (`name`, `id`,
  `agent`, `model`, etc.) are plain strings and are not templates.
- The argument must be a single non-empty string literal path, called directly
  as `{{ .File "path" }}`. Forms such as `{{ .File }}`, `{{ .File "" }}`,
  `{{ .File .Input }}`, `{{ .File.X }}`, `{{ .File "a" "b" }}`, or access
  through a variable/chain receiver such as `{{ $.File ... }}`,
  `{{ $d.File ... }}`, or `{{ (.).File ... }}` are rejected with a clear
  validation error.
- A prompt may include any number of `.File` actions, including the same file
  more than once; each occurrence is replaced at its exact position. The file
  for each occurrence is read while the step prompt is rendered.
- Relative paths resolve against the **project root**, never against the
  directory containing the flow YAML: `-dir` for `alurai run` (the current
  directory is not used when `-dir` is given), and the current working
  directory for `alurai validate`. Flow selection via `-flow`, a positional
  argument, or the default flow does not change this root.
- Absolute paths are used as-is. Paths containing `..` and paths outside the
  project are allowed; Alurai adds no sandbox or allowlist. Symlinks are
  followed to their final target, which must be a readable regular file.
- Each referenced file must exist, be a regular readable file, and be at most
  **1 MiB (1,048,576 bytes)** per file per reference. Files exactly at the limit
  are accepted; larger files, directories, FIFOs/devices/sockets, and unreadable
  files are rejected with an error naming the reference path and reason. There
  is no total prompt size limit across multiple files.
- File content is inserted **verbatim as literal data**: no trimming, no
  newline normalization, and no re-parsing. Template syntax inside the file,
  including `{{ .Input }}`, `{{ .Steps.<id>.Output }}`, `{{ .File "other.md" }}`,
  or a broken `{{`, stays literal text in the final prompt. A `.File` written
  inside a referenced file does not read another file. Use text files for rules.
  The main-prompt escape `{{ "{{" }}` keeps working as before; included file
  content needs no escaping because it is not evaluated. Standard whitespace
  trim markers (`-`) around the `.File` action trim only the surrounding prompt
  text, not the file content.
- There is **no auto-discovery**: Alurai never globs, scans `docs/*.md`, or
  implicitly includes repository files. Only paths written explicitly in the
  flow are read. Repository-wide rules that must always apply to every OpenCode
  session are still best configured through OpenCode's instructions mechanism
  (for example `AGENTS.md` / OpenCode instruction configuration) rather than
  relying on every flow step.
- The flow is trusted configuration: a referenced file is sent to the model
  through OpenCode and, with `-save-output`, stored in the rendered
  `NN_<id>.prompt.txt` artifact. Do not reference secrets or untrusted files,
  and treat `.alurai/runs/` as sensitive local data.

## Resuming a run (snapshots and re-reads)

Every run stores its core state (`flow.yaml` snapshot, `run.json`, successful
step outputs, lock) under `.alurai/runs/<run-id>/`, so `alurai resume` (or
`/run-flow --resume` in chat) can continue it after interruption, timeout,
failure, a human gate, or process death. Resume does not change the flow
language or `route`/`on_failure` semantics:

- `alurai resume` (CLI) / `/run-flow --resume` (chat) selects candidates
  deterministically: 0 resumable runs is an error, 1 is resumed automatically,
  and more than 1 prints safe candidate metadata and requires an explicit run
  ID. A `succeeded` run cannot be resumed; `waiting_human` runs are resumable;
  an active lock rejects resume, while a stale lock from a dead owner is cleared
  on Unix. A `waiting_human` run requires exactly one of `-continue` or
  `-feedback <text>` (chat `/run-flow --resume` passes `-continue`
  automatically; `alurai_respond` handles chat replies).
- Resume validates and runs the saved `flow.yaml` snapshot offline against the
  project root; edits to project flow files after the run started are ignored.
  `prompt_file`/skill files and `{{ .File "path" }}` files are read again when
  each new attempt renders, so changes to those files apply on resume (same
  1 MiB/regular-file limits; prompt/file/template errors are not retried).
- Already succeeded steps are not rerun. A failed or interrupted step runs again
  as a new attempt with the next attempt number and the same `run_id`; older
  attempts and output files remain recorded. Restored `.Steps.<id>.Output`,
  `.Steps.<id>.JSON`, `.Loop`, `.Failure`, `.Human`, and pending transitions
  (including `human_gate`) keep the next prompt identical to an uninterrupted
  run when referenced files are unchanged. For `waiting_human`, `continue`
  skips the gated step and evaluates pending routes/next steps with the existing
  output; `feedback` runs one revision attempt (unbounded rounds) with the
  reuse/fallback session rules above. A waiting run has no timeout; the lock is
  released while waiting and re-acquired for resume. Revision failures keep the
  previous effective output and `waiting_human` status.
- `route` counters per route entry and failure-jump counters per step are not
  reset by resume, so `max_rounds` bounds still apply and an exhausted limit
  fails safely again. The retry budget (`on_failure.retry.max_attempts`) is
  fresh for a step execution that starts after resume, while old attempts remain
  in `run.json` and the report. `on_failure` `abort`/`goto` continues to behave
  normally after resume.
- Core state and successful step output files are always saved and can contain
  your input, model output (including validated JSON values), and human-gate
  feedback/reviewed output; `-save-output` additionally saves prompts (including
  feedback blocks/`.Human` values), events, stderr, and logs for attempts. Treat
  `.alurai/runs/` as sensitive local data, exclude it from git, and do not share
  it. There is no encryption at rest and no automatic cleanup. A resumed run
  keeps its stored `-save-output` setting; the flag on resume only OR-enables it.
  Two runs in the same project that edit the same files at the same time are
  not coordinated (the lock is per run). Chat resume paths are
  `/run-flow --resume` and `/run-flow --resume=<run-id>` (a waiting run is
  continued automatically); plain chat text is not treated as a general resume
  command, though an active `waiting_human` reply is handled via hidden
  instruction + `alurai_respond` (best effort; CLI `alurai resume` is the
  deterministic fallback).

See [Run flows from the terminal](03-running-terminal.md#resuming-an-unfinished-run)
and [Artifacts and logs](06-artifacts-and-logs.md) for the full candidate,
layout, and privacy details.

## Validation rules

- YAML is decoded strictly: unknown fields are rejected; only one YAML document
  is allowed.
- `output` contracts, `route` configuration, `human_gate` mappings, and
  `on_failure` policies (format/schema subset/`required`/`enum`,
  `when`/`goto`/`max_rounds`, `human_gate.question`,
  `retry`/`max_attempts`/`delay`/`backoff`/`max_delay`,
  `action`/`goto`/`max_rounds`, duplicate YAML keys, unknown YAML fields, and
  field names) are validated with step context and YAML line/column locations.
  All of these configuration pre-passes run before prompts are rendered or any
  `prompt_file`/`.File` is read. Validation errors make both `validate` and
  `run` exit with code `1`; `run` fails before creating a run or calling the
  harness.
- `prompt` versus `prompt_file` is validated (exactly one, non-empty, no both).
- `validate` dry-run renders every step prompt (inline or loaded from
  `prompt_file`) with sample JSON values for required fields of previous steps
  and zero `.Loop`/`.Failure`/`.Human` contexts, and rejects invalid
  `.JSON`/`.Loop`/`.Failure`/`.Human` references (optional/undeclared fields,
  steps without contracts, self/forward references, whole-object access,
  aliasing, dynamic keys) as well as invalid `.File`/`prompt_file` uses, without
  calling OpenCode or a model and without creating run artifacts.
- `validate` reads and checks every file referenced by `.File` or `prompt_file`
  in every step, without calling OpenCode or a model and without creating run
  artifacts. It uses the current working directory as the project root for
  relative paths; `run` uses `-dir` and reads them again per attempt.
- `validate` does **not** check whether `agent`/`model` exist in OpenCode,
  whether retries will be needed, or permissions. Those are only discovered
  during `run`.
- If `agent`/`model` are omitted, OpenCode uses its configured default agent and
  model. Only set them when you know they exist in your OpenCode environment.

For where flow files are looked up (project flows, global flows) and how
`-flow` resolves names and paths, see [Flow resolution](05-flow-resolution.md).

## Next step

- [Run flows from the terminal](03-running-terminal.md)
- [Use Alurai in OpenCode chat](04-using-in-opencode.md)
