# Flow resolution

Alurai can keep multiple flows in one project and select one explicitly. Flows
live together in one place per scope (`flows/`), and the default flow is just
`flow.yaml` inside that folder:

```text
.alurai/
  flows/
    flow.yaml                 # default flow, used without a flag
    development.yaml
    bugfix.yaml
```

The same layout applies globally under
`~/.config/opencode/alurai/flows/` (or `$XDG_CONFIG_HOME/opencode/alurai/flows/`).

Save additional flows under `.alurai/flows/` (each with its own unique `name`)
and validate the selected one without calling a model:

```bash
alurai validate -flow .alurai/flows/development.yaml
alurai validate -flow development.yaml   # bare filename: project flows then global flows
# OK: "development", 3 steps
```

## How `-flow` resolves

`-flow` accepts either a **bare filename** or a **path**:

- **Bare filename** (no `/`, e.g. `ringkas-dokumen.yaml`) is searched in
  `<project>/.alurai/flows/` first, then the global alurai `flows/` directory.
  If not found, the error is concise and lists the searched paths as bullets
  plus available flow files.
- **A path** (containing `/`, `..`, or absolute) is resolved relative to the
  project root (`-dir` for `run`, or the current directory for `validate`) or
  used directly when absolute; it is tried exactly with no fallback.
- Flow selection does not change the project root for relative `prompt_file`
  or `{{ .File "path" }}` references inside steps: they resolve from `-dir` for
  `run` and the current working directory for `validate` (see
  [Write flows](02-writing-flows.md#per-step-skill-files-prompt_file)).

A selected flow never falls back to the default `flow.yaml`: if the chosen file
is missing, unreadable, not a regular file, or invalid, the command fails with
exit code `1` and an error naming the path (or searched candidates for a bare
filename). `-flow` cannot be combined with a positional `[flow.yaml]` argument
(exit code `2`), and if repeated, the last value wins.

## Resolution table

| Invocation | Flow file used |
|---|---|
| `alurai run ... -flow <name>` (bare filename) | searched in `<dir>/.alurai/flows/<name>` first, then the global alurai `flows/` directory; normalized to an absolute path; **no** fallback to the default `flow.yaml` |
| `alurai run ... -flow <path>` / `-flow=<path>` | that path, relative to `-dir` (project root) or absolute; normalized to an absolute path; tried exactly with no fallback |
| `alurai validate -flow <name>` (bare filename) | searched in `<cwd>/.alurai/flows/<name>` first, then the global alurai `flows/` directory; normalized to an absolute path |
| `alurai validate -flow <path>` / `-flow=<path>` | that path, relative to the current working directory or absolute; normalized to an absolute path; tried exactly with no fallback |
| `alurai run ... flow.yaml` (positional argument) | that argument path, relative to the shell cwd, kept as-is; `-dir` still controls OpenCode's cwd and the artifacts root |
| `alurai validate flow.yaml` (positional argument) | that argument path, relative to the shell cwd, kept as-is |
| `alurai run` without `-flow` or argument | `<dir>/.alurai/flows/flow.yaml`, then global flows fallback; `<dir>` is `-dir` (default `.`) |
| `alurai validate` without `-flow` or argument | `<cwd>/.alurai/flows/flow.yaml`, then global flows fallback |
| global flow locations | `$XDG_CONFIG_HOME/opencode/alurai/flows/flow.yaml` or `~/.config/opencode/alurai/flows/flow.yaml` |

## Usage notes

- **Positional vs flag.** The positional `[flow.yaml]` argument is relative to
  the shell cwd and kept as-is. The `-flow` flag accepts a bare filename
  (searched in project `.alurai/flows/` then global `flows/`) or a path relative
  to the project root (`-dir` for `run`, cwd for `validate`) or absolute,
  normalized to an absolute path.
  Passing both `-flow` and a positional flow file is invalid usage (exit code
  `2`); `-flow` with an empty value or missing value is also exit code `2`.
  If `-flow` is repeated, the last value wins. Flags must precede the optional
  positional argument (Go `flag` behavior). Both single-dash (`-flow`) and
  double-dash (`--flow`) forms work on the CLI; see
  [CLI reference](07-cli-reference.md#flag-syntax).
- **Failure does not fall back to the default flow.** When `-flow` is given and
  a bare filename is not found after both project and global stages, or a path
  does not exist, is a directory or other non-regular file, cannot be read, or
  fails validation, `run`/`validate` exit `1` with an error naming the resolved
  path/search candidates and cause (for a missing bare filename it also lists
  available flow files). The default `flow.yaml` is never used as a fallback,
  and no Alurai model call, step, or run folder is created.
- **Outside the project is allowed.** Absolute paths, paths with `..`, and
  symlinks to regular files are accepted; there is no sandbox. A selected file
  must be a regular readable file. Its bytes are always copied to the run
  snapshot `flow.yaml`, and `run.json.flow_path` (and log `flow_path`) records
  the resolved absolute path. The report still prints `flow: <name>` from the
  YAML; give each flow file a unique `name` and use `flow_path` / `flow.yaml`
  snapshot for audit. `alurai resume` uses that saved snapshot, not later edits
  to the project flow file.
- `validate` has no `-dir` flag; `-flow` and a positional file argument resolve
  relative to the current working directory. To validate a project flow from
  elsewhere, pass the file path:
  `alurai validate /path/to/project/.alurai/flows/flow.yaml` or
  `alurai validate -flow /path/to/project/.alurai/flows/bugfix.yaml`.
  Relative `{{ .File "path" }}` references in prompts still resolve against the
  current working directory (the project root for `validate`), not the flow
  file's directory; run `validate` from the project root or use absolute
  `.File` paths when a flow references project-relative files. `run -dir
  <project>` resolves relative `.File` paths against `-dir`.
- `validate` never calls OpenCode/LLM and never creates files under
  `.alurai/runs/`.

## Global flow fallback

Install a global flow when a project has no `.alurai/flows/flow.yaml`. Use
`~/.config/opencode/alurai/flows/flow.yaml` when `XDG_CONFIG_HOME` is unset:

```bash
mkdir -p ~/.config/opencode/alurai/flows
cp /path/to/project/.alurai/flows/flow.yaml ~/.config/opencode/alurai/flows/flow.yaml
alurai run -dir /path/to/project -input "shopping cart feature"
```

If `XDG_CONFIG_HOME` is set, use
`$XDG_CONFIG_HOME/opencode/alurai/flows/flow.yaml` instead:

```bash
mkdir -p "$XDG_CONFIG_HOME/opencode/alurai/flows"
cp /path/to/project/.alurai/flows/flow.yaml "$XDG_CONFIG_HOME/opencode/alurai/flows/flow.yaml"
alurai run -dir /path/to/project -input "shopping cart feature"
```
