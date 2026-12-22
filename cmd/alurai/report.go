package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"alurai/internal/engine"
)

// formatRunReport builds the deterministic final report for stdout, for both
// successful and failed runs. Core run state is always saved, so state always
// points at the run directory; artifacts shows the run path only when full
// artifacts (-save-output) are enabled, otherwise "core-only".
func formatRunReport(res engine.RunResult, runErr error, runDir string, saved bool) string {
	if runErr == nil && res.Status == engine.StatusWaitingHuman && res.HumanGate != nil {
		return formatWaitingHumanReport(res, runDir, saved)
	}
	failed := runErr != nil || res.Status == engine.StatusFailed
	status := string(engine.StatusSucceeded)
	if failed {
		status = string(engine.StatusFailed)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "status: %s\n", status)
	fmt.Fprintf(&b, "run_id: %s\n", res.RunID)
	fmt.Fprintf(&b, "flow: %s\n", res.FlowName)

	parts := make([]string, 0, len(res.Steps))
	for _, step := range res.Steps {
		parts = append(parts, fmt.Sprintf("%s=%s", step.ID, step.Status))
	}
	fmt.Fprintf(&b, "steps: %s\n", strings.Join(parts, ", "))

	runPath := strings.TrimRight(runDir, "/") + "/"
	artifacts := "core-only"
	if saved {
		artifacts = runPath
	}

	if failed {
		if res.FailedStep != "" {
			fmt.Fprintf(&b, "failed_step: %s\n", res.FailedStep)
		}
		errMsg := ""
		if runErr != nil {
			errMsg = singleLine(runErr.Error())
		}
		fmt.Fprintf(&b, "error: %s\n", errMsg)
		if runPath == "/" {
			// runDir was empty (unit tests may call without a run dir).
			fmt.Fprintf(&b, "artifacts: %s\n", artifacts)
			return b.String()
		}
		fmt.Fprintf(&b, "state: %s\n", runPath)
		fmt.Fprintf(&b, "artifacts: %s\n", artifacts)
		return b.String()
	}

	if runPath != "/" {
		fmt.Fprintf(&b, "state: %s\n", runPath)
	}
	fmt.Fprintf(&b, "artifacts: %s\n", artifacts)
	fmt.Fprintf(&b, "output:\n%s\n", strings.TrimRight(res.Output, "\r\n"))
	return b.String()
}

// formatWaitingHumanReport renders the canonical waiting_human report. It
// shows only the reviewed step output and safe gate metadata; prompt contents,
// .File contents, feedback, stderr, and raw errors are never included.
func formatWaitingHumanReport(res engine.RunResult, runDir string, saved bool) string {
	gate := res.HumanGate
	runPath := strings.TrimRight(runDir, "/") + "/"
	artifacts := "core-only"
	if saved {
		artifacts = runPath
	}
	questionJSON, err := json.Marshal(gate.Question)
	if err != nil {
		questionJSON = []byte(`""`)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "status: %s\n", string(engine.StatusWaitingHuman))
	fmt.Fprintf(&b, "run_id: %s\n", res.RunID)
	fmt.Fprintf(&b, "flow: %s\n", res.FlowName)
	parts := make([]string, 0, len(res.Steps))
	for _, step := range res.Steps {
		parts = append(parts, fmt.Sprintf("%s=%s", step.ID, step.Status))
	}
	fmt.Fprintf(&b, "steps: %s\n", strings.Join(parts, ", "))
	fmt.Fprintf(&b, "state: %s\n", runPath)
	fmt.Fprintf(&b, "artifacts: %s\n", artifacts)
	fmt.Fprintf(&b, "gate_step: %s\n", gate.StepID)
	fmt.Fprintf(&b, "gate_round: %d\n", gate.Round)
	fmt.Fprintf(&b, "gate_question: %s\n", questionJSON)
	fmt.Fprintf(&b, "output:\n%s\n", strings.TrimRight(gate.Output, "\r\n"))
	return b.String()
}

func runExitedOK(res engine.RunResult, runErr error) bool {
	if runErr != nil {
		return false
	}
	return res.Status == engine.StatusSucceeded || res.Status == engine.StatusWaitingHuman
}

// singleLine flattens whitespace (including newlines) so the report error line
// stays a single deterministic line.
func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
