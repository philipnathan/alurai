# Install Alurai

In the examples below, `/path/to/alurai` is the folder where the Alurai
repository lives and `/path/to/project` is the root of your project. They are
example paths, not environment variables; replace them with your actual paths.

## Prerequisites

- **Go 1.27.4+** (see `go.mod`). The first build may download the Go dependency
  `gopkg.in/yaml.v3`, so it needs network access once (or a populated Go module
  cache).
- **OpenCode v2.6.5** on `PATH`, already authenticated with a usable model.
  Verify with:

  ```bash
  opencode --version
  opencode models | head
  ```

- `jq` is optional (only for the inspection examples in
  [Artifacts and logs](06-artifacts-and-logs.md)).

Alurai only makes the flow deterministic; it does not manage agents, models,
skills, MCP servers, tools, commands, permissions, accounts, or credentials.
Those are configured in and handled by OpenCode. `alurai install-command` only
writes the `alurai` OpenCode plugin, which registers the `/run-flow` command and
its `alurai_run` and `alurai_respond` tools in OpenCode's global or project
config. No separate agent or command markdown is installed.

## What goes where

| Piece | Where it goes | How often |
|---|---|---|
| `alurai` CLI binary | `/path/to/alurai/bin/alurai` (built below), on `PATH` or `ALURAI_BIN` | Once per machine |
| OpenCode `/run-flow` integration (optional) | global under `~/.config/opencode/plugins/`, or `<project>/.opencode/plugins/` (only `alurai.ts`) | Once per machine or per project |
| Flow definition | `<project>/.alurai/flows/flow.yaml` by default, or selected with `-flow` / `--flow` (see [Flow resolution](05-flow-resolution.md)) | Once per project |

Terminal mode needs only the `alurai` binary and a flow file. OpenCode chat
mode additionally installs the plugin described below.

## 1. Build and put the `alurai` CLI on `PATH` (once per machine)

```bash
cd /path/to/alurai
go build -o bin/alurai ./cmd/alurai
export PATH="/path/to/alurai/bin:$PATH"
```

Verify:

```bash
alurai
```

It should print usage (and exit with code `2`). Add the `export PATH=...` line
to your shell profile (for example `~/.zshrc`) so new terminals keep finding
`alurai`.

Notes:

- Alternative: `go install ./cmd/alurai` installs to `$(go env GOBIN)` if set,
  otherwise `$(go env GOPATH)/bin` (usually `~/go/bin`). Add that directory to
  `PATH` if needed, then verify with `command -v alurai`.
- For `/run-flow`, OpenCode's process must be able to find both `alurai` and
  `opencode`: start OpenCode from a shell where `command -v alurai` and
  `command -v opencode` succeed, or set
  `ALURAI_BIN=/absolute/path/to/alurai` before starting OpenCode. The plugin
  calls `opencode api` to create child sessions.
- **Development only:** `make build` is equivalent to the `go build` command
  above; see [Development and scope](09-development-and-scope.md) for the other
  `make` targets.

## 2. Optional: install the `/run-flow` plugin in OpenCode

Do this once per machine (global) or once per project (project-local):

```bash
# Global plugin in ~/.config/opencode/plugins/alurai.ts
alurai install-command -global

# Project-local plugin in <project>/.opencode/plugins/alurai.ts
cd /path/to/project
alurai install-command

# Project-local from anywhere
alurai install-command -dir /path/to/project

# Overwrite an existing plugin file and clean up old Alurai templates
alurai install-command -force
```

When `XDG_CONFIG_HOME` is set, the global path is
`$XDG_CONFIG_HOME/opencode/plugins/alurai.ts` instead. OpenCode discovers
project plugins under `.opencode/plugins/` and global plugins under
`~/.config/opencode/plugins/` (or `$XDG_CONFIG_HOME/opencode/plugins/`).

`alurai install-command` refuses to overwrite an existing plugin file; pass
`-force` to replace it. On upgrade it removes the obsolete
`commands/run-flow.md` and `agents/alurai-runner.md` files only when they still
match an old Alurai template (user-modified files are left in place with a
note).

**Reload OpenCode** (`opencode reload`, or `/reload`) from a shell where
`command -v alurai` and `command -v opencode` succeed, so it loads the plugin
and inherits `PATH` (or start it with `ALURAI_BIN=/absolute/path/to/alurai`).

> **Upgrading the plugin:** `--flow` and waiting-human chat handling live in
> the OpenCode plugin, not in OpenCode itself. Upgrade the `alurai` binary
> first, then reinstall the plugin with `alurai install-command -force` (or
> `-global -force`) and reload OpenCode. An older installed plugin treats
> `--flow ...` as literal input and runs the default flow; a new plugin talking
> to an old binary fails when `-flow` is passed or when a waiting-human run
> needs `resume -continue`/`-feedback`. Waiting-human chat replies also require
> the new `alurai_respond` tool from the reinstalled plugin.

See [Use Alurai in OpenCode chat](04-using-in-opencode.md) for `/run-flow`
usage and [CLI reference](07-cli-reference.md) for all `install-command` flags.

## Next step

Add a flow to your project and run it: continue with
[Write flows](02-writing-flows.md) and
[Run flows from the terminal](03-running-terminal.md), or go straight to
[Use Alurai in OpenCode chat](04-using-in-opencode.md) if you plan to use
`/run-flow`.
