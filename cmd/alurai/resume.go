package main

import (
	"context"
	"encoding/json"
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

type resumeCheckCandidate struct {
	RunID           string `json:"run_id"`
	FlowName        string `json:"flow_name"`
	Status          string `json:"status"`
	LastStep        string `json:"last_step"`
	Progress        string `json:"progress"`
	UpdatedAt       string `json:"updated_at"`
	ParentSessionID string `json:"parent_session_id"`
}

type resumeCheckOutput struct {
	Mode          string                 `json:"mode"`
	OK            bool                   `json:"ok"`
	Reason        string                 `json:"reason"`
	SelectedRunID string                 `json:"selected_run_id"`
	Candidates    []resumeCheckCandidate `json:"candidates"`
}

func cmdResume(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("resume", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: alurai resume [-dir string] [-timeout duration] [-log-level string] [-save-output] [-parent-session string] [-check] [run-id]")
		_, _ = fmt.Fprintln(stderr, "  Continues an unfinished run from its saved state using the flow.yaml snapshot stored in the run directory.")
		_, _ = fmt.Fprintln(stderr, "  Without run-id: 0 resumable runs is an error, 1 is selected automatically, and more than 1 prints safe candidates and requires a run-id.")
	}

	var (
		dir           string
		timeout       time.Duration
		logLevel      string
		saveOutput    bool
		parentSession string
		check         bool
	)
	fs.StringVar(&dir, "dir", ".", "project root; must be a directory")
	fs.DurationVar(&timeout, "timeout", 0, "per-step timeout override for attempts after resume")
	fs.StringVar(&logLevel, "log-level", "info", "log level: debug|info|warn|error")
	fs.BoolVar(&saveOutput, "save-output", false, "also save full artifacts for attempts after resume")
	fs.StringVar(&parentSession, "parent-session", "", "OpenCode parent session ID for native child sessions on new attempts")
	fs.BoolVar(&check, "check", false, "run candidate pre-check only and print safe JSON")

	if err := fs.Parse(args); err != nil {
		return 2
	}
	rest := fs.Args()
	if len(rest) > 1 {
		_, _ = fmt.Fprintln(stderr, "error: too many arguments")
		fs.Usage()
		return 2
	}
	var runID *string
	if len(rest) == 1 {
		id := rest[0]
		runID = &id
	}

	timeoutSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "timeout" {
			timeoutSet = true
		}
	})
	if timeout < 0 {
		_, _ = fmt.Fprintf(stderr, "error: -timeout must not be negative (got %s)\n", timeout)
		return 2
	}
	level, err := logging.ParseLevel(logLevel)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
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

	store := filerun.New(dir)
	selection, selErr := engine.SelectResumable(store, dir, runID, parentSession)
	if check {
		out := resumeCheckOutput{
			Mode:          "check",
			OK:            false,
			Reason:        selection.Reason,
			SelectedRunID: selection.SelectedRunID,
			Candidates:    make([]resumeCheckCandidate, 0, len(selection.Candidates)),
		}
		if selErr != nil {
			out.Reason = "preflight_failed"
		} else {
			out.OK = selection.OK
			for _, c := range selection.Candidates {
				out.Candidates = append(out.Candidates, candidateFromSummary(c))
			}
		}
		data, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: failed to encode check result: %v\n", err)
			return 1
		}
		data = append(data, '\n')
		_, _ = stdout.Write(data)
		if out.OK {
			return 0
		}
		return 1
	}

	if selErr != nil {
		_, _ = fmt.Fprintf(stderr, "error: failed to select resumable run: %v\n", selErr)
		return 1
	}
	if !selection.OK {
		switch selection.Reason {
		case "multiple_candidates":
			printSafeCandidates(stdout, dir, selection.Candidates)
			_, _ = fmt.Fprintln(stderr, "error: multiple resumable runs found; pass a run-id")
			return 1
		case "no_resumable_run":
			_, _ = fmt.Fprintf(stderr, "error: no resumable run found in %q\n", dir)
			return 1
		default:
			msg := resumeReasonError(selection.Reason, runIDValue(runID))
			if selection.Detail != "" {
				msg += ": " + selection.Detail
			}
			_, _ = fmt.Fprintf(stderr, "error: %s\n", msg)
			return 1
		}
	}

	var timeoutOverride *time.Duration
	if timeoutSet {
		v := timeout
		timeoutOverride = &v
	}

	var adapter engine.Harness
	if parentSession != "" {
		childHarness := opencode.NewChildSessions("opencode", parentSession)
		if os.Getenv(opencode.ChildSessionEventsEnv) == "1" {
			childHarness.OnChildSession = func(sessionID string) {
				_, _ = fmt.Fprintf(stderr, "alurai-child-session: %s\n", sessionID)
			}
		}
		adapter = childHarness
	} else {
		adapter = opencode.New("opencode")
	}
	runner, err := engine.NewRunner(adapter, store, nil)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: failed to set up runner: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	opts := engine.ResumeOptions{
		RunID:            selection.SelectedRunID,
		Dir:              dir,
		LogLevel:         level,
		TimeoutOverride:  timeoutOverride,
		EnableSaveOutput: saveOutput,
		OnStepStart: func(index, total int, stepID string) {
			_, _ = fmt.Fprintf(stderr, "[%d/%d] %s ...\n", index, total, stepID)
		},
	}
	res, runErr := runner.Resume(ctx, opts)
	if res.RunID == "" {
		if runErr == nil {
			runErr = errors.New("resume produced no run id")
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

func runIDValue(runID *string) string {
	if runID == nil {
		return ""
	}
	return *runID
}

func candidateFromSummary(c engine.RunSummary) resumeCheckCandidate {
	return resumeCheckCandidate{
		RunID:           c.RunID,
		FlowName:        c.FlowName,
		Status:          string(c.Status),
		LastStep:        c.LastStep,
		Progress:        c.Progress,
		UpdatedAt:       c.UpdatedAt,
		ParentSessionID: c.ParentSessionID,
	}
}

func resumeReasonError(reason, runID string) string {
	switch reason {
	case "invalid_run_id":
		return "invalid run id syntax"
	case "run_not_found":
		return fmt.Sprintf("run %q not found in this project", runID)
	case "run_succeeded":
		return fmt.Sprintf("run %q has already succeeded; start a new run instead", runID)
	case "run_locked":
		return fmt.Sprintf("run %q is locked by an active process", runID)
	case "invalid_state":
		return fmt.Sprintf("run %q has invalid or unsupported resume state", runID)
	case "preflight_failed":
		return fmt.Sprintf("run %q failed resume preflight", runID)
	default:
		return "no resumable run found"
	}
}

func printSafeCandidates(w io.Writer, dir string, candidates []engine.RunSummary) {
	_, _ = fmt.Fprintf(w, "resumable runs in %s:\n", dir)
	for _, c := range candidates {
		_, _ = fmt.Fprintf(w, "- run_id: %s\n  flow: %s\n  status: %s\n  last_step: %s\n  progress: %s\n  updated_at: %s\n",
			c.RunID, c.FlowName, c.Status, c.LastStep, c.Progress, c.UpdatedAt)
	}
	_, _ = fmt.Fprintln(w, "Run `alurai resume <run-id>` to choose one explicitly.")
}
