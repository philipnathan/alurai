package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const cliFlowYAML = `version: 1
name: test-cli
steps:
  - id: plan
    prompt: "Plan: {{ .Input }}"
  - id: implement
    prompt: "Implementation: {{ .Steps.plan.Output }}"
`

const successScriptBody = `cat <<'EOF'
{"type":"step_start","sessionID":"ses_cli"}
{"type":"text","sessionID":"ses_cli","part":{"type":"text","text":"FAKE_RESULT"}}
{"type":"step_finish","sessionID":"ses_cli"}
EOF
`

const failScriptBody = `cat <<'EOF'
{"type":"step_start","sessionID":"ses_fail"}
{"type":"error","sessionID":"ses_fail","error":{"type":"provider.no-route","message":"Fake model"}}
EOF
echo "secret stderr detail" >&2
exit 1
`

type runFileJSON struct {
	Version    int            `json:"version"`
	RunID      string         `json:"run_id"`
	FlowName   string         `json:"flow_name"`
	FlowPath   string         `json:"flow_path"`
	Input      string         `json:"input"`
	Status     string         `json:"status"`
	StartedAt  string         `json:"started_at"`
	FinishedAt string         `json:"finished_at"`
	Error      string         `json:"error"`
	Steps      []stepFileJSON `json:"steps"`
}

type stepFileJSON struct {
	Index        int    `json:"index"`
	ID           string `json:"id"`
	Type         string `json:"type"`
	Status       string `json:"status"`
	Attempts     int    `json:"attempts"`
	Attempt      int    `json:"attempt"`
	RetryAttempt int    `json:"retry_attempt"`
	LoopFrom     string `json:"loop_from"`
	LoopRound    int    `json:"loop_round"`
	FailureFrom  string `json:"failure_from"`
	FailureRound int    `json:"failure_round"`
	Agent        string `json:"agent"`
	Model        string `json:"model"`
	SessionID    string `json:"session_id"`
	ExitCode     int    `json:"exit_code"`
	ToolErrors   int    `json:"tool_errors"`
	PromptFile   string `json:"prompt_file"`
	OutputFile   string `json:"output_file"`
	RawFile      string `json:"raw_file"`
	StderrFile   string `json:"stderr_file"`
	StartedAt    string `json:"started_at"`
	FinishedAt   string `json:"finished_at"`
	DurationMS   int64  `json:"duration_ms"`
	Error        string `json:"error"`
}

type failingWriter struct {
	err error
}

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

// isolateGlobalConfig prevents tests from reading the user's global flow.
func isolateGlobalConfig(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
}

func setupProject(t *testing.T, flowYAML string) (projectDir string, flowBytes []byte) {
	t.Helper()
	projectDir = t.TempDir()
	aluraiDir := filepath.Join(projectDir, ".alurai")
	if err := os.MkdirAll(aluraiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	flowBytes = []byte(flowYAML)
	if err := os.WriteFile(filepath.Join(aluraiDir, "flow.yaml"), flowBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	return projectDir, flowBytes
}

func writeFakeOpenCode(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-opencode")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatalf("write fake opencode: %v", err)
	}
	return path
}

func readRunFile(t *testing.T, artifactsDir string) runFileJSON {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(artifactsDir, "run.json"))
	if err != nil {
		t.Fatalf("read run.json: %v", err)
	}
	var rf runFileJSON
	if err := json.Unmarshal(data, &rf); err != nil {
		t.Fatalf("run.json is not valid JSON: %v\n%s", err, data)
	}
	return rf
}

func readJSONLog(t *testing.T, logPath string) ([]map[string]any, string) {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	raw := string(data)
	var records []map[string]any
	for i, line := range strings.Split(raw, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line %d is not valid JSON: %v (%q)", i+1, err, line)
		}
		records = append(records, rec)
	}
	return records, raw
}

func extractRunID(t *testing.T, report string) string {
	t.Helper()
	for _, line := range strings.Split(report, "\n") {
		if strings.HasPrefix(line, "run_id: ") {
			return strings.TrimPrefix(line, "run_id: ")
		}
	}
	t.Fatalf("run_id not found in report:\n%s", report)
	return ""
}

func logsWith(t *testing.T, records []map[string]any, key string, value any) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, rec := range records {
		if rec[key] == value {
			out = append(out, rec)
		}
	}
	return out
}

func assertNoRunsDir(t *testing.T, projectDir string) {
	t.Helper()
	runsDir := filepath.Join(projectDir, ".alurai", "runs")
	if _, err := os.Stat(runsDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("runs directory must not be created, but stat: %v", err)
	}
}
