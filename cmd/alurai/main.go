// Command alurai runs Alurai YAML flows on top of OpenCode.
package main

import (
	"fmt"
	"io"
	"os"
)

const usageText = `Alurai — AI flows as code for OpenCode.

Usage:
  alurai validate [-flow string] [flow.yaml]
  alurai run [-input string] [-dir string] [-timeout duration] [-harness string] [-bin string] [-log-level string] [-parent-session string] [-save-output] [-flow string] [flow.yaml]
  alurai resume [-dir string] [-timeout duration] [-log-level string] [-save-output] [-parent-session string] [-check] [-continue | -feedback string] [run-id]
  alurai install-command [-dir string] [-global] [-force]

Commands:
  validate         validate a flow without calling a model
  run              run a flow synchronously and print a deterministic final report
  resume           continue an unfinished run from its last saved state
  install-command  install the OpenCode plugin that registers /run-flow

Run flags:
  -input string      value for {{ .Input }} (default "")
  -dir string        project root; OpenCode runs here (default ".")
  -timeout duration  per-step timeout; 0 disables it (default 0 = no limit)
  -harness string    harness to use (default "opencode")
  -bin string        path/name of the OpenCode executable (default "opencode")
  -log-level string  operational log level: debug|info|warn|error (default "info")
  -parent-session string  OpenCode parent session ID; runs each step in a child session via opencode api (used by /run-flow)
  -save-output       save run artifacts and logs under .alurai/runs/<run-id>/ (default false)
  -flow string       select a flow file: a bare filename (e.g. bugfix.yaml) is searched in <dir>/.alurai/flows then the global alurai/flows directory; a path is resolved relative to -dir (or absolute). A selected flow never falls back to the default flow.yaml; cannot be combined with a positional [flow.yaml]

Resume flags:
  -dir string             project root; must be a directory (default ".")
  -timeout duration       per-step timeout override for attempts after resume (negative invalid)
  -log-level string       operational log level: debug|info|warn|error (default "info")
  -save-output            also save full artifacts for attempts after resume (stored setting is kept/OR-enabled)
  -parent-session string  OpenCode parent session ID for native child sessions on new attempts
  -check                  run only the candidate selection/pre-check and print safe JSON (no state changes)
  -continue               approve a waiting_human run and continue the flow
  -feedback string        revision feedback for a waiting_human run (non-empty; passed verbatim)

Validate flags:
  -flow string       select a flow file: a bare filename is searched in .alurai/flows then the global alurai/flows directory; a path is resolved relative to cwd (or absolute). A selected flow never falls back to the default flow.yaml; cannot be combined with a positional [flow.yaml]

Flow resolution:
  without -flow or [flow.yaml], Alurai uses <dir>/.alurai/flows/flow.yaml, then the global flows directory fallback.
  A positional [flow.yaml] is relative to the shell cwd.
  With -flow, a bare filename is searched in project flows then global flows; a path is tried exactly. Any failure is fatal and never falls back to the default flow.yaml.

Exit codes: 0 success, 1 validation/step/runtime failure, 2 invalid CLI usage.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is the testable CLI entry point: it returns an exit code instead of
// calling os.Exit.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usageText)
		return 2
	}

	switch args[0] {
	case "validate":
		return cmdValidate(args[1:], stdout, stderr)
	case "run":
		return cmdRun(args[1:], stdout, stderr)
	case "resume":
		return cmdResume(args[1:], stdout, stderr)
	case "install-command":
		return cmdInstallCommand(args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command: %q\n\n%s", args[0], usageText)
		return 2
	}
}
