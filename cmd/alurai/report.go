package main

import (
	"fmt"
	"strings"

	"alurai/internal/engine"
)

// formatRunReport builds the deterministic final report for stdout, for both
// successful and failed runs. When saved is false (no -save-output), the
// artifacts line says "not saved" instead of pointing to a nonexistent path.
func formatRunReport(res engine.RunResult, runErr error, artifactsDir string, saved bool) string {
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
	artifacts := "not saved"
	if saved {
		artifacts = strings.TrimRight(artifactsDir, "/") + "/"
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
		fmt.Fprintf(&b, "artifacts: %s\n", artifacts)
		return b.String()
	}

	fmt.Fprintf(&b, "artifacts: %s\n", artifacts)
	fmt.Fprintf(&b, "output:\n%s\n", strings.TrimRight(res.Output, "\r\n"))
	return b.String()
}

// singleLine flattens whitespace (including newlines) so the report error line
// stays a single deterministic line.
func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
