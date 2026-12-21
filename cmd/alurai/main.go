// Command alurai runs Alurai YAML flows on top of OpenCode.
package main

import (
	"fmt"
	"io"
	"os"
)

const usageText = `Alurai — AI flows as code for OpenCode.

Usage:
  alurai validate [flow.yaml]
  alurai run [-input string] [-dir string] [-timeout duration] [-harness string] [-bin string] [-log-level string] [-parent-session string] [-save-output] [flow.yaml]
  alurai install-command [-dir string] [-global] [-force]

Commands:
  validate         validate a flow without calling a model
  run              run a flow synchronously and print a deterministic final report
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
	case "install-command":
		return cmdInstallCommand(args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command: %q\n\n%s", args[0], usageText)
		return 2
	}
}
