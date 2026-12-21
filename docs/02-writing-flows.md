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

## Prompt variables

Only these two data fields are available inside `prompt` templates. Templates
use Go's `text/template` with `missingkey=error`:

| Variable | Type | Value | When available |
|---|---|---|---|
| `{{ .Input }}` | string | The `-input` flag value in the terminal, or the input text from `/run-flow`. Empty string when omitted or when `/run-flow` is used without input. | Every step |
| `{{ .Steps.<id>.Output }}` | string | The assistant text output of an earlier step whose `id` is `<id>`. Replace `<id>` with that step's id (for example `{{ .Steps.plan.Output }}`). | Only steps after `<id>` |

- Forward references, self-references, or unknown ids are rejected during
  `validate` / render.
- `.Steps` is a map of previously completed steps; there are no other
  built-in variables (no environment variables, run metadata, or arbitrary
  fields). Standard Go `text/template` control syntax works.
- Literal `{{` must be escaped as `{{ "{{" }}`.

## Validation rules

- YAML is decoded strictly: unknown fields are rejected; only one YAML document
  is allowed.
- `validate` does **not** check whether `agent`/`model` exist in OpenCode, and
  does not check permissions. Those are only discovered during `run`.
- If `agent`/`model` are omitted, OpenCode uses its configured default agent and
  model. Only set them when you know they exist in your OpenCode environment.

For where flow files are looked up (project flows, global flows) and how
`-flow` resolves names and paths, see [Flow resolution](05-flow-resolution.md).

## Next step

- [Run flows from the terminal](03-running-terminal.md)
- [Use Alurai in OpenCode chat](04-using-in-opencode.md)
