package main

import (
	"flag"
	"fmt"
	"io"
	"os"
)

func cmdValidate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: alurai validate [-flow string] [flow.yaml]")
		_, _ = fmt.Fprintln(stderr, "  -flow selects a flow file: a bare filename (e.g. bugfix.yaml) is searched in")
		_, _ = fmt.Fprintln(stderr, "  .alurai/flows then the global alurai/flows directory; a path is resolved relative to cwd")
		_, _ = fmt.Fprintln(stderr, "  (or absolute). A selected flow never falls back to the default flow.yaml.")
		_, _ = fmt.Fprintln(stderr, "  It cannot be combined with a positional flow.yaml argument.")
	}
	var flowFile string
	fs.StringVar(&flowFile, "flow", "", "flow filename (searched in project then global alurai/flows) or path relative to cwd/absolute; no default-flow fallback")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	rest := fs.Args()
	if len(rest) > 1 {
		_, _ = fmt.Fprintln(stderr, "error: too many arguments")
		fs.Usage()
		return 2
	}
	flowSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "flow" {
			flowSet = true
		}
	})
	if flowSet && len(rest) == 1 {
		_, _ = fmt.Fprintln(stderr, "error: -flow cannot be combined with a positional flow file argument")
		fs.Usage()
		return 2
	}
	if flowSet && flowFile == "" {
		_, _ = fmt.Fprintln(stderr, "error: -flow must not be empty")
		fs.Usage()
		return 2
	}

	cwd, err := os.Getwd()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: failed to get working directory: %v\n", err)
		return 1
	}
	var flowPath string
	if flowSet {
		flowPath, err = resolveFlagFlowPath(flowFile, cwd, globalFlowPath())
	} else {
		var explicit string
		if len(rest) == 1 {
			explicit = rest[0]
		}
		flowPath, err = resolveFlowPath(explicit, cwd, globalFlowPath())
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	f, err := loadValidatedFlow(flowPath, cwd)
	if err != nil {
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
