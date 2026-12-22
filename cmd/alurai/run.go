package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"alurai/internal/engine"
	"alurai/internal/harness/opencode"
	"alurai/internal/logging"
	"alurai/internal/store/filerun"
)

func cmdRun(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: alurai run [-input string] [-dir string] [-timeout duration] [-harness string] [-bin string] [-log-level string] [-parent-session string] [-save-output] [-flow string] [flow.yaml]")
		_, _ = fmt.Fprintln(stderr, "  -flow selects a flow file: a bare filename (e.g. bugfix.yaml) is searched in")
		_, _ = fmt.Fprintln(stderr, "  <dir>/.alurai/flows then the global alurai/flows directory; a path is resolved relative to")
		_, _ = fmt.Fprintln(stderr, "  -dir (or absolute). A selected flow never falls back to the default flow.yaml.")
		_, _ = fmt.Fprintln(stderr, "  It cannot be combined with a positional flow.yaml argument. Positional paths stay relative to the shell cwd.")
	}

	var (
		input         string
		dir           string
		timeout       time.Duration
		harness       string
		bin           string
		logLevel      string
		parentSession string
		saveOutput    bool
		flowFile      string
	)
	fs.StringVar(&input, "input", "", "value for {{ .Input }}")
	fs.StringVar(&dir, "dir", ".", "project root; OpenCode runs here")
	fs.DurationVar(&timeout, "timeout", 0, "per-step timeout (0 disables the timeout)")
	fs.StringVar(&harness, "harness", "opencode", "harness to use")
	fs.StringVar(&bin, "bin", "opencode", "path/name of the OpenCode executable")
	fs.StringVar(&logLevel, "log-level", "info", "log level: debug|info|warn|error")
	fs.StringVar(&parentSession, "parent-session", "", "OpenCode parent session ID for native child sessions")
	fs.BoolVar(&saveOutput, "save-output", false, "save run artifacts and logs under .alurai/runs/<run-id>/")
	fs.StringVar(&flowFile, "flow", "", "flow filename (searched in project then global alurai/flows) or path relative to -dir/absolute; no default-flow fallback")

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

	// Flag validation: every violation is invalid CLI usage (exit 2).
	level, err := logging.ParseLevel(logLevel)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	if timeout < 0 {
		_, _ = fmt.Fprintf(stderr, "error: -timeout must not be negative (got %s)\n", timeout)
		return 2
	}
	if harness != "opencode" {
		_, _ = fmt.Fprintf(stderr, "error: harness %q is not supported yet (only \"opencode\")\n", harness)
		return 2
	}
	if bin == "" {
		_, _ = fmt.Fprintln(stderr, "error: -bin must not be empty")
		return 2
	}
	info, err := os.Stat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			_, _ = fmt.Fprintf(stderr, "error: -dir directory %q not found\n", dir)
		} else {
			_, _ = fmt.Fprintf(stderr, "error: -dir directory %q cannot be accessed: %v\n", dir, err)
		}
		return 2
	}
	if !info.IsDir() {
		_, _ = fmt.Fprintf(stderr, "error: -dir %q is not a directory\n", dir)
		return 2
	}

	// Resolve and validate the flow before creating the run (no artifacts/log yet).
	var flowPath string
	if flowSet {
		flowPath, err = resolveFlagFlowPath(flowFile, dir, globalFlowPath())
	} else {
		var explicit string
		if len(rest) == 1 {
			explicit = rest[0]
		}
		flowPath, err = resolveFlowPath(explicit, dir, globalFlowPath())
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	fl, err := loadValidatedFlow(flowPath, dir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	var adapter engine.Harness
	if parentSession != "" {
		childHarness := opencode.NewChildSessions(bin, parentSession)
		if os.Getenv(opencode.ChildSessionEventsEnv) == "1" {
			childHarness.OnChildSession = func(sessionID string) {
				_, _ = fmt.Fprintf(stderr, "alurai-child-session: %s\n", sessionID)
			}
		}
		adapter = childHarness
	} else {
		adapter = opencode.New(bin)
	}
	store := filerun.New(dir)
	runner, err := engine.NewRunner(adapter, store, nil)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: failed to set up runner: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	opts := engine.RunOptions{
		Dir:             dir,
		Input:           input,
		Timeout:         timeout,
		LogLevel:        level,
		FlowPath:        flowPath,
		ParentSessionID: parentSession,
		SaveOutput:      saveOutput,
		OnStepStart: func(index, total int, stepID string) {
			_, _ = fmt.Fprintf(stderr, "[%d/%d] %s ...\n", index, total, stepID)
		},
	}

	res, runErr := runner.Run(ctx, fl, opts)
	if res.RunID == "" {
		// Failed before a run was created: print the error to stderr, no report.
		if runErr == nil {
			runErr = errors.New("run produced no run id")
		}
		_, _ = fmt.Fprintf(stderr, "error: %v\n", runErr)
		return 1
	}

	runDir := filepath.Join(dir, ".alurai", "runs", res.RunID)
	if _, err := fmt.Fprint(stdout, formatRunReport(res, runErr, runDir, res.SaveOutput)); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: failed to write report: %v\n", err)
		return 1
	}
	if runErr != nil || res.Status != engine.StatusSucceeded {
		logPath := filepath.Join(runDir, "alurai.log.jsonl")
		if info, err := os.Stat(logPath); err == nil && info.Mode().IsRegular() {
			_, _ = fmt.Fprintf(stderr, "detail: %s\n", logPath)
		}
		return 1
	}
	return 0
}
