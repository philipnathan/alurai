package main

import (
	"errors"
	"strings"
	"testing"

	"alurai/internal/engine"
)

func TestFormatRunReport(t *testing.T) {
	stepsOK := []engine.StepRecord{
		{ID: "plan", Status: engine.StatusSucceeded},
		{ID: "implement", Status: engine.StatusSucceeded},
	}
	stepsFailed := []engine.StepRecord{
		{ID: "plan", Status: engine.StatusSucceeded},
		{ID: "implement", Status: engine.StatusFailed},
	}

	t.Run("success", func(t *testing.T) {
		res := engine.RunResult{
			RunID:    "20261220T123045Z-a1b2c3d4",
			FlowName: "ecommerce-feature",
			Status:   engine.StatusSucceeded,
			Steps:    stepsOK,
			Output:   "final output",
		}
		got := formatRunReport(res, nil, "/project/.alurai/runs/20261220T123045Z-a1b2c3d4", true)
		want := "status: succeeded\n" +
			"run_id: 20261220T123045Z-a1b2c3d4\n" +
			"flow: ecommerce-feature\n" +
			"steps: plan=succeeded, implement=succeeded\n" +
			"state: /project/.alurai/runs/20261220T123045Z-a1b2c3d4/\n" +
			"artifacts: /project/.alurai/runs/20261220T123045Z-a1b2c3d4/\n" +
			"output:\n" +
			"final output\n"
		if got != want {
			t.Errorf("success report:\ngot:\n%s\nwant:\n%s", got, want)
		}
	})

	t.Run("failure", func(t *testing.T) {
		res := engine.RunResult{
			RunID:      "20261220T123045Z-a1b2c3d4",
			FlowName:   "ecommerce-feature",
			Status:     engine.StatusFailed,
			Steps:      stepsFailed,
			FailedStep: "implement",
		}
		runErr := errors.New(`step #2 "implement": opencode exited with code 1`)
		got := formatRunReport(res, runErr, ".alurai/runs/20261220T123045Z-a1b2c3d4", true)
		want := "status: failed\n" +
			"run_id: 20261220T123045Z-a1b2c3d4\n" +
			"flow: ecommerce-feature\n" +
			"steps: plan=succeeded, implement=failed\n" +
			"failed_step: implement\n" +
			"error: step #2 \"implement\": opencode exited with code 1\n" +
			"state: .alurai/runs/20261220T123045Z-a1b2c3d4/\n" +
			"artifacts: .alurai/runs/20261220T123045Z-a1b2c3d4/\n"
		if got != want {
			t.Errorf("failure report:\ngot:\n%s\nwant:\n%s", got, want)
		}
		if strings.Contains(got, "output:") {
			t.Errorf("failure report must not contain output:\n%s", got)
		}
	})

	t.Run("failure without failed_step and multi-line error", func(t *testing.T) {
		res := engine.RunResult{
			RunID:    "run-x",
			FlowName: "feature",
			Status:   engine.StatusFailed,
			Steps:    stepsOK,
		}
		runErr := errors.New("line one\n  line   two")
		got := formatRunReport(res, runErr, "/tmp/run-x", true)
		if strings.Contains(got, "failed_step:") {
			t.Errorf("failed_step must not appear when empty:\n%s", got)
		}
		if !strings.Contains(got, "error: line one line two\n") {
			t.Errorf("error was not flattened to one line:\n%s", got)
		}
		if !strings.Contains(got, "status: failed\n") {
			t.Errorf("status must be failed:\n%s", got)
		}
	})

	t.Run("output with trailing newline", func(t *testing.T) {
		res := engine.RunResult{
			RunID:    "run-y",
			FlowName: "feature",
			Status:   engine.StatusSucceeded,
			Steps:    []engine.StepRecord{{ID: "plan", Status: engine.StatusSucceeded}},
			Output:   "line\n",
		}
		got := formatRunReport(res, nil, "/tmp/run-y", true)
		if !strings.HasSuffix(got, "output:\nline\n") || strings.HasSuffix(got, "line\n\n") {
			t.Errorf("report suffix = %q", got)
		}
	})

	t.Run("error present even when status is empty", func(t *testing.T) {
		res := engine.RunResult{RunID: "run-z", FlowName: "feature"}
		got := formatRunReport(res, errors.New("failed"), "/tmp/run-z", true)
		if !strings.HasPrefix(got, "status: failed\n") {
			t.Errorf("status must be failed when an error is present:\n%s", got)
		}
		if !strings.Contains(got, "error: failed\n") {
			t.Errorf("error is missing:\n%s", got)
		}
	})

	t.Run("success without saving", func(t *testing.T) {
		res := engine.RunResult{
			RunID:    "20261220T123045Z-a1b2c3d4",
			FlowName: "ecommerce-feature",
			Status:   engine.StatusSucceeded,
			Steps:    stepsOK,
			Output:   "final output",
		}
		got := formatRunReport(res, nil, ".alurai/runs/20261220T123045Z-a1b2c3d4", false)
		want := "status: succeeded\n" +
			"run_id: 20261220T123045Z-a1b2c3d4\n" +
			"flow: ecommerce-feature\n" +
			"steps: plan=succeeded, implement=succeeded\n" +
			"state: .alurai/runs/20261220T123045Z-a1b2c3d4/\n" +
			"artifacts: core-only\n" +
			"output:\n" +
			"final output\n"
		if got != want {
			t.Errorf("core-only success report:\ngot:\n%s\nwant:\n%s", got, want)
		}
		if strings.Contains(got, "not saved") {
			t.Errorf("core-only report must not claim nothing was saved:\n%s", got)
		}
	})

	t.Run("failure without saving", func(t *testing.T) {
		res := engine.RunResult{
			RunID:      "20261220T123045Z-a1b2c3d4",
			FlowName:   "ecommerce-feature",
			Status:     engine.StatusFailed,
			Steps:      stepsFailed,
			FailedStep: "implement",
		}
		got := formatRunReport(res, errors.New(`step #2 "implement": failed`), ".alurai/runs/20261220T123045Z-a1b2c3d4", false)
		want := "status: failed\n" +
			"run_id: 20261220T123045Z-a1b2c3d4\n" +
			"flow: ecommerce-feature\n" +
			"steps: plan=succeeded, implement=failed\n" +
			"failed_step: implement\n" +
			"error: step #2 \"implement\": failed\n" +
			"state: .alurai/runs/20261220T123045Z-a1b2c3d4/\n" +
			"artifacts: core-only\n"
		if got != want {
			t.Errorf("core-only failure report:\ngot:\n%s\nwant:\n%s", got, want)
		}
	})
}
