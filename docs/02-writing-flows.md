# Write flows

A flow is one YAML file containing ordered agent steps. Save it in
`<project>/.alurai/flows/flow.yaml` for the default flow, or give another flow
file its own unique `name` and select it with `-flow` / `--flow` (see
[Flow resolution](05-flow-resolution.md)).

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

A complete flow using every currently supported field (`version`, `name`,
`steps`, `id`, `type`, `prompt`, optional `agent`, optional `model`, and
optional `output`) and every prompt variable. A copy is in
[`examples/flow-complete.yaml`](../examples/flow-complete.yaml):

```yaml
# Complete example of every flow field currently supported by Alurai.
# Remove `agent` / `model` to use OpenCode's default agent and model, or set
# them to values that exist in your OpenCode environment (see `opencode models`).
#
# Optional: include a repository rules file inside a prompt with:
#   prompt: |
#     Follow these rules:
#     {{ .File "docs/rules.md" }}
# Relative paths resolve from the project root (`-dir` for run, cwd for
# validate); the file must be a regular readable file of at most 1 MiB
# (1,048,576 bytes). Content is inserted literally and is not evaluated as a
# template. Only paths written explicitly in the flow are read; there is no
# auto-discovery. Rules that must always apply to every OpenCode session should
# still be configured through OpenCode's instructions mechanism.
#
# Optional: validate a step's final JSON answer with `output` and use the
# declared required fields in later prompts via `.Steps.<id>.JSON.<field>`.
# Alurai does not add JSON instructions to the prompt; write them here.
version: 1
name: plan-implement-review
steps:
  - id: plan
    type: agent
    prompt: |
      Draft a short numbered implementation plan for this request:
      {{ .Input }}

      Return only the plan.
  - id: implement
    type: agent
    agent: build
    model: opencode-go/deepseek-v4.1-flash
    prompt: |
      Implement the following plan in the current project:

      {{ .Steps.plan.Output }}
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
        type: object
        required: [verdict, feedback]
        properties:
          verdict:
            type: string
            enum: [pass, changes_requested]
          feedback:
            type: string
  - id: report
    type: agent
    prompt: |
      Summarize the review result for the original request:
      {{ .Input }}

      Verdict: {{ .Steps.review.JSON.verdict }}
      Feedback: {{ .Steps.review.JSON.feedback }}

      Return a concise summary for the user.
```

`agent` and `model` are optional and must exist in your OpenCode environment
(`opencode models`); omit them to use OpenCode's default agent and model.
`type: agent` is currently the only supported step type. `output` is optional;
see [Validated JSON output](#validated-json-output-output).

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
| `name` | yes | – | flow name; appears in the report and `run.json` |
| `steps` | yes | – | at least 1 step, executed in order |
| `steps[].id` | yes | – | unique, matches `^[a-z][a-z0-9_]*$`; used in template references |
| `steps[].type` | no | `agent` | MVP only supports `agent` |
| `steps[].prompt` | yes | – | prompt; supports templates |
| `steps[].agent` | no | OpenCode default | passthrough string to `--agent` |
| `steps[].model` | no | OpenCode default | `provider/model` format; see `opencode models` |
| `steps[].output` | no | – | validated JSON output contract (`format: json` + `schema`); see [Validated JSON output](#validated-json-output-output) |

## Prompt variables and helpers

Inside `prompt` templates, Go's `text/template` with `missingkey=error` provides
the following data fields and one explicit file helper:

| Variable | Type | Value | When available |
|---|---|---|---|
| `{{ .Input }}` | string | The `-input` flag value in the terminal, or the input text from `/run-flow`. Empty string when omitted or when `/run-flow` is used without input. | Every step |
| `{{ .Steps.<id>.Output }}` | string | The raw assistant text output of an earlier step whose `id` is `<id>`. Replace `<id>` with that step's id (for example `{{ .Steps.plan.Output }}`). | Only steps after `<id>` |
| `{{ .Steps.<id>.JSON.<field> }}` | string / bool / string-based number | A declared **required** field of a validated JSON output of an earlier step whose `id` is `<id>` and whose `output.format` is `json`. Use `{{ index .Steps.<id>.JSON "field-name" }}` for non-identifier field names. | Only steps after `<id>` with an `output` contract |
| `{{ .File "path" }}` | string | The literal content of the explicitly named file (see [Including files in prompts](#including-files-in-prompts-file)). | Every step |

- Forward references, self-references, or unknown ids are rejected during
  `validate` / render.
- `.Steps` is a map of previously completed steps; there are no other
  built-in variables (no environment variables, run metadata, or arbitrary
  fields). Standard Go `text/template` control syntax works, including existing
  `.Steps` forms such as `{{ $.Steps.plan.Output }}`,
  `{{ with .Steps.plan }}{{ .Output }}{{ end }}`,
  `{{ index .Steps "plan" }}`, `{{ len .Steps }}`, and `{{ range .Steps }}`.
  Contextual dot inside `with`/`range` works normally, for example
  `{{ with .Input }}{{ . }}{{ end }}`,
  `{{ with .File "notes.txt" }}{{ . }}{{ end }}`, or
  `{{ range .Steps }}{{ . }}{{ end }}`.
  Printing or passing the root template data (`{{ . }}` at top level or inside
  `if`, which does not rebind dot, `printf "%v" .`, aliasing the root) is
  rejected so validated JSON values and loaded `.File` contents are not dumped;
  formatting a whole step output or the `.Steps` map also redacts JSON fields.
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
bounds, or type coercion. Routing, loops/goto, retries, and `type: shell` are
not part of this feature.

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
- There is no extraction or repair of model output and no automatic retry. If
  the model can't follow the contract, the step fails.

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

- A JSON output that fails parsing or validation fails the step immediately
  (fail-fast): the following steps are not executed, the run ends `failed` with
  that `failed_step`, and `alurai run` exits with code `1`. There is no retry.
- With `-save-output`, the four step artifact files are still written for the
  failed step; `NN_<id>.output.txt` contains the raw invalid output for local
  diagnosis. Without `-save-output`, no artifacts or `.alurai/runs/` folder are
  created.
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
- Values substituted into later prompts, `-save-output` artifacts
  (`NN_<id>.prompt.txt`, `NN_<id>.output.txt`, events, stderr), and the
  successful report's `output:` section (which still shows the last step's
  output) can contain sensitive model data. In terminal mode the prompt is
  passed to `opencode` on its argv and may be visible in the process list.
  Treat `.alurai/runs/` as sensitive local data and keep `-save-output` off
  unless you need artifacts.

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

- `.File` is only interpreted inside `steps[].prompt`. Other fields (`name`,
  `id`, `agent`, `model`, etc.) are plain strings and are not templates.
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

## Validation rules

- YAML is decoded strictly: unknown fields are rejected; only one YAML document
  is allowed.
- `output` contracts (format, schema subset, `required`, `enum`, duplicate
  YAML keys, unknown YAML fields, and field names) are validated with step
  context and YAML line/column locations. Validation errors make both `validate`
  and `run` exit with code `1`; `run` fails before creating a run or calling the
  harness.
- `validate` dry-run renders every step prompt with sample JSON values for
  required fields of previous steps and rejects invalid `.JSON` references
  (optional/undeclared fields, steps without contracts, self/forward
  references, whole-object access, and dynamic keys) as well as invalid `.File`
  uses, without calling OpenCode or a model and without creating run artifacts.
- `validate` reads and checks every file referenced by `.File` in every step,
  without calling OpenCode or a model and without creating run artifacts. It
  uses the current working directory as the project root for relative paths.
- `validate` does **not** check whether `agent`/`model` exist in OpenCode, and
  does not check permissions. Those are only discovered during `run`.
- If `agent`/`model` are omitted, OpenCode uses its configured default agent and
  model. Only set them when you know they exist in your OpenCode environment.

For where flow files are looked up (project flows, global flows) and how
`-flow` resolves names and paths, see [Flow resolution](05-flow-resolution.md).

## Next step

- [Run flows from the terminal](03-running-terminal.md)
- [Use Alurai in OpenCode chat](04-using-in-opencode.md)
