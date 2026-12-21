package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"alurai/internal/flow"
)

func cmdValidate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: alurai validate [flow.yaml]")
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	rest := fs.Args()
	if len(rest) > 1 {
		_, _ = fmt.Fprintln(stderr, "error: too many arguments")
		fs.Usage()
		return 2
	}

	cwd, err := os.Getwd()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: failed to get working directory: %v\n", err)
		return 1
	}
	var explicit string
	if len(rest) == 1 {
		explicit = rest[0]
	}
	flowPath, err := resolveFlowPath(explicit, cwd, globalFlowPath())
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	f, err := flow.LoadFile(flowPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if err := flow.Validate(f); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	stepLabel := "steps"
	if len(f.Steps) == 1 {
		stepLabel = "step"
	}
	if _, err := fmt.Fprintf(stdout, "OK: %q, %d %s\n", f.Name, len(f.Steps), stepLabel); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: failed to write output: %v\n", err)
		return 1
	}
	return 0
}
