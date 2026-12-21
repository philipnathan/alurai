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

A complete flow using every field currently supported (`version`, `name`,
`steps`, `id`, `type`, `prompt`, optional `agent`, optional `model`) and both
prompt variables. A copy is in
[`examples/flow-complete.yaml`](../examples/flow-complete.yaml):

```yaml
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

      Return a short review with findings and a final verdict.
```

`agent` and `model` are optional and must exist in your OpenCode environment
(`opencode models`); omit them to use OpenCode's default agent and model.
`type: agent` is currently the only supported step type.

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

## Prompt variables and helpers

Inside `prompt` templates, Go's `text/template` with `missingkey=error` provides
two data fields and one explicit file helper:

| Variable | Type | Value | When available |
|---|---|---|---|
| `{{ .Input }}` | string | The `-input` flag value in the terminal, or the input text from `/run-flow`. Empty string when omitted or when `/run-flow` is used without input. | Every step |
| `{{ .Steps.<id>.Output }}` | string | The assistant text output of an earlier step whose `id` is `<id>`. Replace `<id>` with that step's id (for example `{{ .Steps.plan.Output }}`). | Only steps after `<id>` |
| `{{ .File "path" }}` | string | The literal content of the explicitly named file (see [Including files in prompts](#including-files-in-prompts-file)). | Every step |

- Forward references, self-references, or unknown ids are rejected during
  `validate` / render.
- `.Steps` is a map of previously completed steps; there are no other
  built-in variables (no environment variables, run metadata, or arbitrary
  fields). Standard Go `text/template` control syntax works.
- Literal `{{` in the flow prompt must be escaped as `{{ "{{" }}`.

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
