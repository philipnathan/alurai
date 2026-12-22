package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestRunFlagValidation(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, cliFlowYAML)
	notDir := filepath.Join(t.TempDir(), "not-a-directory.txt")
	if err := os.WriteFile(notDir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	missingDir := filepath.Join(t.TempDir(), "missing")

	tests := []struct {
		name     string
		args     []string
		wantPart string
	}{
		{"invalid log-level", []string{"run", "-dir", projectDir, "-log-level", "trace"}, "log level"},
		{"empty log-level", []string{"run", "-dir", projectDir, "-log-level", ""}, "log level"},
		{"negative timeout", []string{"run", "-dir", projectDir, "-timeout", "-1s"}, "-timeout"},
		{"non-duration timeout", []string{"run", "-dir", projectDir, "-timeout", "ten"}, "timeout"},
		{"unknown harness", []string{"run", "-dir", projectDir, "-harness", "other"}, "harness"},
		{"empty bin", []string{"run", "-dir", projectDir, "-bin", ""}, "-bin"},
		{"missing dir", []string{"run", "-dir", missingDir}, "not found"},
		{"dir is not a directory", []string{"run", "-dir", notDir}, "not a directory"},
		{"unknown flag", []string{"run", "-dir", projectDir, "-missing"}, "missing"},
		{"non-bool save-output", []string{"run", "-dir", projectDir, "-save-output=maybe"}, "save-output"},
		{"too many arguments", []string{"run", "-dir", projectDir, "a.yaml", "b.yaml"}, "too many"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(tc.args, &stdout, &stderr)
			if code != 2 {
				t.Errorf("exit code = %d, want 2; stderr: %s", code, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout must be empty, got: %q", stdout.String())
			}
			if !strings.Contains(stderr.String(), tc.wantPart) {
				t.Errorf("stderr %q does not contain %q", stderr.String(), tc.wantPart)
			}
			assertNoRunsDir(t, projectDir)
		})
	}
}

func TestRunSuccessEndToEnd(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, flowBytes := setupProject(t, cliFlowYAML)
	script := writeFakeOpenCode(t, successScriptBody)

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"run",
		"-input", "test topic",
		"-dir", projectDir,
		"-bin", script,
		"-timeout", "10s",
		"-save-output",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}

	// Progress on stderr.
	if stderr.String() != "[1/2] plan ...\n[2/2] implement ...\n" {
		t.Errorf("stderr = %q", stderr.String())
	}

	// Deterministic report on stdout.
	runID := extractRunID(t, stdout.String())
	runIDPattern := regexp.MustCompile(`^\d{8}T\d{6}Z-[0-9a-f]{8}$`)
	if !runIDPattern.MatchString(runID) {
		t.Errorf("wrong run_id format: %q", runID)
	}
	artifactsDir := filepath.Join(projectDir, ".alurai", "runs", runID)
	wantReport := "status: succeeded\n" +
		"run_id: " + runID + "\n" +
		"flow: test-cli\n" +
		"steps: plan=succeeded, implement=succeeded\n" +
		"state: " + artifactsDir + "/\n" +
		"artifacts: " + artifactsDir + "/\n" +
		"output:\n" +
		"FAKE_RESULT\n"
	if stdout.String() != wantReport {
		t.Errorf("stdout report:\ngot:\n%s\nwant:\n%s", stdout.String(), wantReport)
	}

	// Artifacts.
	files := map[string]string{
		"01_plan.prompt.txt":         "Plan: test topic",
		"01_plan.output.txt":         "FAKE_RESULT",
		"01_plan.stderr.txt":         "",
		"02_implement.prompt.txt":    "Implementation: FAKE_RESULT",
		"02_implement.output.txt":    "FAKE_RESULT",
		"02_implement.stderr.txt":    "",
		"flow.yaml":                  string(flowBytes),
		"01_plan.events.ndjson":      "{\"type\":\"step_start\",\"sessionID\":\"ses_cli\"}\n{\"type\":\"text\",\"sessionID\":\"ses_cli\",\"part\":{\"type\":\"text\",\"text\":\"FAKE_RESULT\"}}\n{\"type\":\"step_finish\",\"sessionID\":\"ses_cli\"}\n",
		"02_implement.events.ndjson": "{\"type\":\"step_start\",\"sessionID\":\"ses_cli\"}\n{\"type\":\"text\",\"sessionID\":\"ses_cli\",\"part\":{\"type\":\"text\",\"text\":\"FAKE_RESULT\"}}\n{\"type\":\"step_finish\",\"sessionID\":\"ses_cli\"}\n",
	}
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(artifactsDir, name))
		if err != nil {
			t.Errorf("file %s is missing: %v", name, err)
			continue
		}
		if string(got) != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}

	// run.json.
	rf := readRunFile(t, artifactsDir)
	if rf.Version != 1 || rf.RunID != runID || rf.FlowName != "test-cli" {
		t.Errorf("run.json header = %+v", rf)
	}
	if rf.FlowPath != filepath.Join(projectDir, ".alurai", "flow.yaml") {
		t.Errorf("flow_path = %q", rf.FlowPath)
	}
	if rf.Input != "test topic" || rf.Status != "succeeded" || rf.Error != "" {
		t.Errorf("run.json input/status/error = %q/%q/%q", rf.Input, rf.Status, rf.Error)
	}
	for name, ts := range map[string]string{"started_at": rf.StartedAt, "finished_at": rf.FinishedAt} {
		if ts == "" || !strings.HasSuffix(ts, "Z") {
			t.Errorf("%s = %q, want RFC3339 UTC", name, ts)
		}
		if _, err := time.Parse(time.RFC3339, ts); err != nil {
			t.Errorf("%s is not RFC3339: %v", name, err)
		}
	}
	if len(rf.Steps) != 2 {
		t.Fatalf("len(steps) = %d, want 2", len(rf.Steps))
	}
	if rf.Steps[0].ID != "plan" || rf.Steps[0].Index != 1 || rf.Steps[0].Status != "succeeded" ||
		rf.Steps[0].Type != "agent" || rf.Steps[0].Attempts != 1 || rf.Steps[0].SessionID != "ses_cli" ||
		rf.Steps[0].ExitCode != 0 || rf.Steps[0].ToolErrors != 0 ||
		rf.Steps[0].PromptFile != "01_plan.prompt.txt" || rf.Steps[0].OutputFile != "01_plan.output.txt" ||
		rf.Steps[0].RawFile != "01_plan.events.ndjson" || rf.Steps[0].StderrFile != "01_plan.stderr.txt" ||
		rf.Steps[0].Error != "" {
		t.Errorf("step 0 run.json = %+v", rf.Steps[0])
	}
	if rf.Steps[1].ID != "implement" || rf.Steps[1].Index != 2 || rf.Steps[1].Status != "succeeded" ||
		rf.Steps[1].PromptFile != "02_implement.prompt.txt" || rf.Steps[1].OutputFile != "02_implement.output.txt" ||
		rf.Steps[1].RawFile != "02_implement.events.ndjson" || rf.Steps[1].StderrFile != "02_implement.stderr.txt" {
		t.Errorf("step 1 run.json = %+v", rf.Steps[1])
	}
	for i, step := range rf.Steps {
		if step.StartedAt == "" || step.FinishedAt == "" {
			t.Errorf("step %d timestamp is empty", i+1)
		}
		if _, err := time.Parse(time.RFC3339, step.StartedAt); err != nil {
			t.Errorf("step %d started_at is not RFC3339: %v", i+1, err)
		}
		if step.DurationMS < 0 {
			t.Errorf("step %d duration_ms is negative", i+1)
		}
	}

	// JSONL log.
	logPath := filepath.Join(artifactsDir, "alurai.log.jsonl")
	records, rawLog := readJSONLog(t, logPath)
	if len(records) == 0 {
		t.Fatal("log is empty")
	}
	wantMsgs := []string{"run started", "step started", "step finished", "run finished"}
	for _, msg := range wantMsgs {
		if len(logsWith(t, records, "msg", msg)) == 0 {
			t.Errorf("log has no msg %q", msg)
		}
	}
	components := map[any]bool{}
	for i, rec := range records {
		if rec["run_id"] != runID || rec["flow_name"] != "test-cli" {
			t.Errorf("log line %d fixed attributes incomplete: %v", i+1, rec)
		}
		if _, ok := rec["component"]; !ok {
			t.Errorf("log line %d has no component: %v", i+1, rec)
		}
		components[rec["component"]] = true
		ts, _ := rec["time"].(string)
		parsed, err := time.Parse(time.RFC3339, ts)
		if err != nil || !strings.HasSuffix(ts, "Z") {
			t.Errorf("log line %d time %q is not RFC3339 UTC", i+1, ts)
		} else if _, offset := parsed.Zone(); offset != 0 {
			t.Errorf("log line %d time is not UTC", i+1)
		}
		if rec["level"] == "DEBUG" {
			t.Errorf("info level must not write DEBUG: %v", rec)
		}
	}
	if !components["engine"] {
		t.Errorf("log has no engine component")
	}
	stepFinished := logsWith(t, records, "msg", "step finished")
	if len(stepFinished) != 2 {
		t.Fatalf("step finished count = %d, want 2", len(stepFinished))
	}
	for i, rec := range stepFinished {
		if rec["duration_ms"] == nil || rec["step_id"] != []string{"plan", "implement"}[i] {
			t.Errorf("step finished %d = %v", i+1, rec)
		}
	}
	// Prompt/input/output content and raw NDJSON must not appear in the log.
	for _, secret := range []string{"test topic", "FAKE_RESULT", "Plan:", "Implementation:", `"type":"text"`, `"sessionID"`} {
		if strings.Contains(rawLog, secret) {
			t.Errorf("log leaks %q:\n%s", secret, rawLog)
		}
	}
}

func TestRunDefaultDoesNotSaveArtifacts(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		isolateGlobalConfig(t)
		projectDir, _ := setupProject(t, cliFlowYAML)
		script := writeFakeOpenCode(t, successScriptBody)

		var stdout, stderr bytes.Buffer
		code := run([]string{
			"run",
			"-input", "test topic",
			"-dir", projectDir,
			"-bin", script,
			"-timeout", "10s",
		}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
		}
		if stderr.String() != "[1/2] plan ...\n[2/2] implement ...\n" {
			t.Errorf("stderr = %q", stderr.String())
		}
		runID := extractRunID(t, stdout.String())
		runDir := filepath.Join(projectDir, ".alurai", "runs", runID)
		wantReport := "status: succeeded\n" +
			"run_id: " + runID + "\n" +
			"flow: test-cli\n" +
			"steps: plan=succeeded, implement=succeeded\n" +
			"state: " + runDir + "/\n" +
			"artifacts: core-only\n" +
			"output:\n" +
			"FAKE_RESULT\n"
		if stdout.String() != wantReport {
			t.Errorf("stdout report:\ngot:\n%s\nwant:\n%s", stdout.String(), wantReport)
		}
		for _, name := range []string{"run.json", "flow.yaml", "lock", "01_plan.output.txt", "02_implement.output.txt"} {
			if _, err := os.Stat(filepath.Join(runDir, name)); err != nil {
				t.Errorf("core state file %s missing: %v", name, err)
			}
		}
		for _, name := range []string{"01_plan.prompt.txt", "01_plan.events.ndjson", "01_plan.stderr.txt", "alurai.log.jsonl"} {
			if _, err := os.Stat(filepath.Join(runDir, name)); !os.IsNotExist(err) {
				t.Errorf("full artifact %s must not exist without -save-output: %v", name, err)
			}
		}
	})

	t.Run("failure", func(t *testing.T) {
		isolateGlobalConfig(t)
		projectDir, _ := setupProject(t, cliFlowYAML)
		script := writeFakeOpenCode(t, failScriptBody)

		var stdout, stderr bytes.Buffer
		code := run([]string{
			"run",
			"-input", "test topic",
			"-dir", projectDir,
			"-bin", script,
			"-timeout", "10s",
		}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
		}
		runID := extractRunID(t, stdout.String())
		runDir := filepath.Join(projectDir, ".alurai", "runs", runID)
		if !strings.Contains(stdout.String(), "status: failed\n") ||
			!strings.Contains(stdout.String(), "artifacts: core-only\n") ||
			!strings.Contains(stdout.String(), "state: "+runDir+"/\n") ||
			!strings.Contains(stdout.String(), "steps: plan=failed\n") {
			t.Errorf("unexpected failure report:\n%s", stdout.String())
		}
		if !strings.Contains(stderr.String(), "[1/2] plan ...\n") {
			t.Errorf("stderr missing progress: %q", stderr.String())
		}
		if strings.Contains(stderr.String(), "detail:") {
			t.Errorf("stderr must not mention a log detail path when no log exists: %q", stderr.String())
		}
		for _, name := range []string{"run.json", "flow.yaml", "lock"} {
			if _, err := os.Stat(filepath.Join(runDir, name)); err != nil {
				t.Errorf("core state file %s missing: %v", name, err)
			}
		}
		for _, name := range []string{"01_plan.prompt.txt", "01_plan.events.ndjson", "01_plan.stderr.txt", "alurai.log.jsonl"} {
			if _, err := os.Stat(filepath.Join(runDir, name)); !os.IsNotExist(err) {
				t.Errorf("full artifact %s must not exist without -save-output: %v", name, err)
			}
		}
	})
}

func TestRunDebugLevelAddsDebugLogs(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, cliFlowYAML)
	script := writeFakeOpenCode(t, successScriptBody)

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"run",
		"-input", "debug secret topic",
		"-dir", projectDir,
		"-bin", script,
		"-log-level", "debug",
		"-save-output",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	runID := extractRunID(t, stdout.String())
	logPath := filepath.Join(projectDir, ".alurai", "runs", runID, "alurai.log.jsonl")
	records, rawLog := readJSONLog(t, logPath)
	debugs := logsWith(t, records, "level", "DEBUG")
	if len(debugs) == 0 {
		t.Fatalf("debug level must add DEBUG lines:\n%s", rawLog)
	}
	if len(logsWith(t, records, "msg", "opencode run args")) == 0 {
		t.Errorf("debug log has no adapter args:\n%s", rawLog)
	}
	if len(logsWith(t, records, "msg", "step artifacts written")) == 0 {
		t.Errorf("debug log has no artifact list:\n%s", rawLog)
	}
	for _, secret := range []string{"debug secret topic", "FAKE_RESULT", "Plan:", "Implementation:", `"type":"text"`} {
		if strings.Contains(rawLog, secret) {
			t.Errorf("debug log leaks %q:\n%s", secret, rawLog)
		}
	}
}

func TestRunFailureFailFastAndHint(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, cliFlowYAML)
	script := writeFakeOpenCode(t, failScriptBody)

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"run",
		"-input", "test topic",
		"-dir", projectDir,
		"-bin", script,
		"-timeout", "10s",
		"-save-output",
	}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}

	runID := extractRunID(t, stdout.String())
	artifactsDir := filepath.Join(projectDir, ".alurai", "runs", runID)
	logPath := filepath.Join(artifactsDir, "alurai.log.jsonl")
	wantReport := "status: failed\n" +
		"run_id: " + runID + "\n" +
		"flow: test-cli\n" +
		"steps: plan=failed\n" +
		"failed_step: plan\n" +
		"error: step #1 \"plan\": opencode exited with code 1: Fake model; stderr: secret stderr detail\n" +
		"state: " + artifactsDir + "/\n" +
		"artifacts: " + artifactsDir + "/\n"
	if stdout.String() != wantReport {
		t.Errorf("stdout report:\ngot:\n%s\nwant:\n%s", stdout.String(), wantReport)
	}

	// stderr: step 1 progress, WITHOUT step 2, plus the log detail hint.
	if !strings.Contains(stderr.String(), "[1/2] plan ...\n") {
		t.Errorf("stderr does not contain step 1 progress: %q", stderr.String())
	}
	if strings.Contains(stderr.String(), "[2/2]") {
		t.Errorf("fail-fast violated: step 2 appeared in progress: %q", stderr.String())
	}
	if !strings.Contains(stderr.String(), "detail: "+logPath+"\n") {
		t.Errorf("stderr does not contain the log detail hint: %q", stderr.String())
	}
	if strings.Contains(stderr.String(), "secret stderr detail") {
		t.Errorf("stderr must not contain opencode stderr content: %q", stderr.String())
	}
	if strings.Contains(stdout.String(), "output:") {
		t.Errorf("failure report must not contain output:\n%s", stdout.String())
	}

	// The failed step's artifacts are still written; step 2 does not exist.
	for _, name := range []string{"01_plan.prompt.txt", "01_plan.output.txt", "01_plan.events.ndjson", "01_plan.stderr.txt", "flow.yaml", "run.json", "alurai.log.jsonl"} {
		if _, err := os.Stat(filepath.Join(artifactsDir, name)); err != nil {
			t.Errorf("artifact %s is missing: %v", name, err)
		}
	}
	entries, err := os.ReadDir(artifactsDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "02_") {
			t.Errorf("step 2 artifact must not exist: %s", e.Name())
		}
	}
	prompt, _ := os.ReadFile(filepath.Join(artifactsDir, "01_plan.prompt.txt"))
	if string(prompt) != "Plan: test topic" {
		t.Errorf("step 1 prompt = %q", prompt)
	}
	stderrArt, _ := os.ReadFile(filepath.Join(artifactsDir, "01_plan.stderr.txt"))
	if !strings.Contains(string(stderrArt), "secret stderr detail") {
		t.Errorf("stderr.txt = %q", stderrArt)
	}
	events, _ := os.ReadFile(filepath.Join(artifactsDir, "01_plan.events.ndjson"))
	if !strings.Contains(string(events), `"message":"Fake model"`) {
		t.Errorf("events.ndjson = %q", events)
	}

	// run.json failed.
	rf := readRunFile(t, artifactsDir)
	if rf.Status != "failed" || rf.FinishedAt == "" {
		t.Errorf("run.json status/finished_at = %q/%q", rf.Status, rf.FinishedAt)
	}
	if !strings.Contains(rf.Error, `step #1 "plan"`) || !strings.Contains(rf.Error, "secret stderr detail") {
		t.Errorf("run.json error = %q", rf.Error)
	}
	if len(rf.Steps) != 1 {
		t.Fatalf("len(steps) = %d, want 1", len(rf.Steps))
	}
	s0 := rf.Steps[0]
	if s0.ID != "plan" || s0.Status != "failed" || s0.SessionID != "ses_fail" || s0.ExitCode != 1 {
		t.Errorf("failed step run.json = %+v", s0)
	}
	if !strings.Contains(s0.Error, "code 1") || s0.Error == "" {
		t.Errorf("step error run.json = %q", s0.Error)
	}

	// Log: valid JSONL, one ERROR, no stderr/prompt content.
	records, rawLog := readJSONLog(t, logPath)
	errs := logsWith(t, records, "level", "ERROR")
	if len(errs) != 1 {
		t.Fatalf("ERROR count = %d, want 1:\n%s", len(errs), rawLog)
	}
	errAttr, _ := errs[0]["error"].(string)
	if !strings.Contains(errAttr, `step #1 "plan"`) || !strings.Contains(errAttr, "code 1") {
		t.Errorf("ERROR error attr = %q", errAttr)
	}
	if errs[0]["step_id"] != "plan" {
		t.Errorf("ERROR step_id = %v", errs[0]["step_id"])
	}
	for _, secret := range []string{"secret stderr detail", "test topic", "Plan:"} {
		if strings.Contains(rawLog, secret) {
			t.Errorf("log leaks %q:\n%s", secret, rawLog)
		}
	}
	runFinished := logsWith(t, records, "msg", "run finished")
	if len(runFinished) != 1 || runFinished[0]["status"] != "failed" {
		t.Errorf("run finished = %v", runFinished)
	}
}

func TestRunPreRunErrorsProduceNoReport(t *testing.T) {
	invalidFlowYAML := `name: invalid-test
steps:
  - id: plan
    prompt: "Use {{ .Steps.review.Output }}"
  - id: review
    prompt: "Review"
`
	t.Run("invalid flow", func(t *testing.T) {
		isolateGlobalConfig(t)
		projectDir, _ := setupProject(t, invalidFlowYAML)
		var stdout, stderr bytes.Buffer
		code := run([]string{"run", "-dir", projectDir, "-bin", "opencode-not-used"}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		if stdout.Len() != 0 {
			t.Errorf("stdout must be empty before a run is created: %q", stdout.String())
		}
		for _, part := range []string{"error:", `step #1 "plan"`, "failed to render prompt"} {
			if !strings.Contains(stderr.String(), part) {
				t.Errorf("stderr %q does not contain %q", stderr.String(), part)
			}
		}
		assertNoRunsDir(t, projectDir)
	})

	t.Run("flow not found", func(t *testing.T) {
		isolateGlobalConfig(t)
		projectDir := t.TempDir()
		var stdout, stderr bytes.Buffer
		code := run([]string{"run", "-dir", projectDir, "-bin", "opencode-not-used"}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		if stdout.Len() != 0 {
			t.Errorf("stdout must be empty: %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "not found") || !strings.Contains(stderr.String(), ".alurai/flow.yaml") {
			t.Errorf("stderr = %q", stderr.String())
		}
		assertNoRunsDir(t, projectDir)
	})

	t.Run("explicit flow argument not found", func(t *testing.T) {
		isolateGlobalConfig(t)
		projectDir, _ := setupProject(t, cliFlowYAML)
		missing := filepath.Join(projectDir, "does-not-exist.yaml")
		var stdout, stderr bytes.Buffer
		code := run([]string{"run", "-dir", projectDir, "-bin", "opencode-not-used", missing}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		if stdout.Len() != 0 {
			t.Errorf("stdout must be empty: %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "not found") || !strings.Contains(stderr.String(), missing) {
			t.Errorf("stderr = %q", stderr.String())
		}
		assertNoRunsDir(t, projectDir)
	})
}

func TestRunExplicitFlowPathIsUsed(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir := t.TempDir()
	explicitFlow := filepath.Join(t.TempDir(), "other-flow.yaml")
	flowYAML := strings.Replace(cliFlowYAML, "name: test-cli", "name: explicit-test", 1)
	if err := os.WriteFile(explicitFlow, []byte(flowYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	script := writeFakeOpenCode(t, successScriptBody)

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"run",
		"-input", "x",
		"-dir", projectDir,
		"-bin", script,
		"-save-output",
		explicitFlow,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "flow: explicit-test\n") {
		t.Errorf("report does not use the explicit flow:\n%s", stdout.String())
	}
	runID := extractRunID(t, stdout.String())
	rf := readRunFile(t, filepath.Join(projectDir, ".alurai", "runs", runID))
	if rf.FlowPath != explicitFlow {
		t.Errorf("flow_path = %q, want %q", rf.FlowPath, explicitFlow)
	}
}

func TestRunReportWriteFailure(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, cliFlowYAML)
	script := writeFakeOpenCode(t, successScriptBody)
	writeErr := errors.New("stdout write failed")

	var stderr bytes.Buffer
	code := run([]string{
		"run",
		"-input", "x",
		"-dir", projectDir,
		"-bin", script,
	}, failingWriter{err: writeErr}, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "error: failed to write report: stdout write failed") {
		t.Errorf("stderr = %q, want report write error", stderr.String())
	}
}
