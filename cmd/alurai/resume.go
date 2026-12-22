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
	"strings"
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
		_, _ = fmt.Fprintln(stderr, "Usage: alurai resume [-dir string] [-timeout duration] [-log-level string] [-save-output] [-parent-session string] [-check] [-continue | -feedback string] [run-id]")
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
		continueFlag  bool
		feedback      string
	)
	fs.StringVar(&dir, "dir", ".", "project root; must be a directory")
	fs.DurationVar(&timeout, "timeout", 0, "per-step timeout override for attempts after resume")
	fs.StringVar(&logLevel, "log-level", "info", "log level: debug|info|warn|error")
	fs.BoolVar(&saveOutput, "save-output", false, "also save full artifacts for attempts after resume")
	fs.StringVar(&parentSession, "parent-session", "", "OpenCode parent session ID for native child sessions on new attempts")
	fs.BoolVar(&check, "check", false, "run candidate pre-check only and print safe JSON")
	fs.BoolVar(&continueFlag, "continue", false, "approve a waiting_human run and continue the flow")
	fs.StringVar(&feedback, "feedback", "", "revision feedback for a waiting_human run")

	if err := fs.Parse(normalizeResumeArgs(args)); err != nil {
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
	continueSet := false
	feedbackSet := false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "timeout":
			timeoutSet = true
		case "continue":
			continueSet = true
		case "feedback":
			feedbackSet = true
		}
	})
	humanFlagGiven := continueSet || feedbackSet
	if continueFlag && feedbackSet {
		_, _ = fmt.Fprintln(stderr, "error: -continue and -feedback cannot be combined")
		return 2
	}
	if feedbackSet && strings.TrimSpace(feedback) == "" {
		_, _ = fmt.Fprintln(stderr, "error: -feedback must not be empty or whitespace-only")
		return 2
	}
	if check && humanFlagGiven {
		_, _ = fmt.Fprintln(stderr, "error: -check cannot be combined with -continue or -feedback")
		return 2
	}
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
	if runID != nil && humanFlagGiven {
		if explicit, loadErr := store.LoadRun(*runID); loadErr == nil && !waitingHumanSnapshot(explicit) {
			_, _ = fmt.Fprintf(stderr, "error: -continue and -feedback are only valid for runs with status waiting_human (run %q)\n", *runID)
			return 2
		}
	}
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

	selectedSnap, snapErr := store.LoadRun(selection.SelectedRunID)
	if snapErr != nil {
		_, _ = fmt.Fprintf(stderr, "error: failed to inspect selected run %q: %v\n", selection.SelectedRunID, snapErr)
		return 1
	}
	waiting := waitingHumanSnapshot(selectedSnap)
	if waiting {
		if !continueFlag && !feedbackSet {
			_, _ = fmt.Fprintf(stderr, "error: run %q is waiting for human review; pass exactly one of -continue or -feedback\n", selection.SelectedRunID)
			return 2
		}
	} else if humanFlagGiven {
		_, _ = fmt.Fprintf(stderr, "error: -continue and -feedback are only valid for runs with status waiting_human (run %q)\n", selection.SelectedRunID)
		return 2
	}
	var humanAction engine.HumanAction
	feedbackValue := ""
	if waiting {
		if continueFlag {
			humanAction = engine.HumanActionContinue
		} else {
			humanAction = engine.HumanActionFeedback
			feedbackValue = feedback
		}
	}

	var timeoutOverride *time.Duration
	if timeoutSet {
		v := timeout
		timeoutOverride = &v
	}

	var adapter engine.Harness
	if parentSession != "" {
		adapter = opencode.NewChildSessions("opencode", parentSession)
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
		ParentSessionID:  parentSession,
		HumanAction:      humanAction,
		Feedback:         feedbackValue,
		OnStepStart: func(index, total int, stepID string) {
			_, _ = fmt.Fprintf(stderr, "[%d/%d] %s ...\n", index, total, stepID)
		},
	}
	res, runErr := runner.Resume(ctx, opts)
	if errors.Is(runErr, engine.ErrInvalidHumanAction) {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", runErr)
		return 2
	}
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
	if runErr != nil || !runExitedOK(res, runErr) {
		logPath := filepath.Join(runDir, "alurai.log.jsonl")
		if info, err := os.Stat(logPath); err == nil && info.Mode().IsRegular() {
			_, _ = fmt.Fprintf(stderr, "detail: %s\n", logPath)
		}
		return 1
	}
	return 0
}

func waitingHumanSnapshot(snap engine.RunSnapshot) bool {
	return snap.Status == engine.StatusWaitingHuman || snap.Resume.Next.Kind == "human_gate"
}

// normalizeResumeArgs allows the run-id positional argument to appear before
// or between flags (for example `alurai resume <run-id> -continue -dir .`),
// while preserving Go flag parsing semantics for the flags themselves.
func normalizeResumeArgs(args []string) []string {
	valueFlags := map[string]bool{
		"dir": true, "timeout": true, "log-level": true, "parent-session": true, "feedback": true,
	}
	flagArgs := make([]string, 0, len(args))
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if a == "-" || !strings.HasPrefix(a, "-") {
			positional = append(positional, a)
			continue
		}
		flagArgs = append(flagArgs, a)
		trimmed := strings.TrimLeft(a, "-")
		name := trimmed
		if eq := strings.IndexByte(trimmed, '='); eq >= 0 {
			name = trimmed[:eq]
		} else if valueFlags[name] && i+1 < len(args) {
			i++
			flagArgs = append(flagArgs, args[i])
		}
	}
	return append(flagArgs, positional...)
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
	_, _ = fmt.Fprintln(w, "Run `alurai resume <run-id>` to choose one explicitly; add `-continue` or `-feedback <text>` when the run is waiting_human.")
}
