package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"alurai/internal/flow"
)

const threeStepFlowYAML = `name: ecommerce-feature
steps:
  - id: plan
    prompt: "Plan for: {{ .Input }}"
  - id: implement
    type: agent
    agent: build
    model: opencode-go/deepseek-v4.1-flash
    prompt: "Implement from: {{ .Steps.plan.Output }}"
  - id: review
    prompt: "Review from: {{ .Steps.implement.Output }}"
`

func mustFlow(t *testing.T, yaml string) *flow.Flow {
	t.Helper()
	f, err := flow.Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("Parse flow: %v", err)
	}
	return f
}

type fakeHarness struct {
	calls []AgentRequest
	fn    func(ctx context.Context, req AgentRequest) (AgentResult, error)
}

func (f *fakeHarness) Run(ctx context.Context, req AgentRequest) (AgentResult, error) {
	f.calls = append(f.calls, req)
	if f.fn != nil {
		return f.fn(ctx, req)
	}
	return AgentResult{Output: "default-output"}, nil
}

type bufWriteCloser struct {
	w      io.Writer
	closed *bool
}

func (b *bufWriteCloser) Write(p []byte) (int, error) { return b.w.Write(p) }
func (b *bufWriteCloser) Close() error {
	*b.closed = true
	return nil
}

type fakeStore struct {
	logBuf         bytes.Buffer
	logClosed      bool
	meta           RunMeta
	createdRunID   string
	createCalls    int
	openLogCalls   int
	records        []StepRecord
	artifacts      []StepArtifacts
	finishStatuses []RunStatus
	finishErrors   []string
	state          ResumeState

	createErr   error
	onCreate    func()
	openLogErr  error
	recordErr   error
	recordErrAt int
	finishErr   error
}

func (s *fakeStore) CreateRun(meta RunMeta, state ResumeState) (string, error) {
	s.createCalls++
	if s.createErr != nil {
		return "", s.createErr
	}
	s.meta = meta
	s.state = state
	if s.createdRunID == "" {
		s.createdRunID = "run-1"
	}
	if s.onCreate != nil {
		s.onCreate()
	}
	return s.createdRunID, nil
}

func (s *fakeStore) OpenLog(runID string) (io.WriteCloser, error) {
	s.openLogCalls++
	if s.openLogErr != nil {
		return nil, s.openLogErr
	}
	return &bufWriteCloser{w: &s.logBuf, closed: &s.logClosed}, nil
}

func (s *fakeStore) RecordStep(runID string, rec StepRecord, art StepArtifacts, state ResumeState) error {
	if s.recordErr != nil && rec.Index == s.recordErrAt {
		return s.recordErr
	}
	s.records = append(s.records, rec)
	s.artifacts = append(s.artifacts, art)
	s.state = state
	return nil
}

func (s *fakeStore) FinishRun(runID string, status RunStatus, errMsg string, state ResumeState) error {
	if s.finishErr != nil {
		return s.finishErr
	}
	s.finishStatuses = append(s.finishStatuses, status)
	s.finishErrors = append(s.finishErrors, errMsg)
	s.state = state
	return nil
}

func (s *fakeStore) LoadRun(string) (RunSnapshot, error) {
	return RunSnapshot{}, errors.New("fakeStore LoadRun not implemented")
}

func (s *fakeStore) LoadFlowSnapshot(string) ([]byte, error) {
	return s.meta.FlowYAML, nil
}

func (s *fakeStore) ReadOutput(string, OutputRef) ([]byte, error) {
	return nil, errors.New("fakeStore ReadOutput not implemented")
}

func (s *fakeStore) AcquireRun(string) error         { return nil }
func (s *fakeStore) ReleaseRun(string) error         { return nil }
func (s *fakeStore) ListRuns() ([]RunSummary, error) { return nil, nil }

func (s *fakeStore) SaveState(runID string, state ResumeState, saveOutput *bool, timeout *time.Duration, status RunStatus) error {
	s.state = state
	return nil
}

func parseLogRecords(t *testing.T, data string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for i, line := range strings.Split(data, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line %d is not valid JSON: %v\n%s", i+1, err, line)
		}
		out = append(out, rec)
	}
	return out
}

func logsByMsg(records []map[string]any, msg string) []map[string]any {
	var out []map[string]any
	for _, rec := range records {
		if rec["msg"] == msg {
			out = append(out, rec)
		}
	}
	return out
}

func logsByLevel(records []map[string]any, level string) []map[string]any {
	var out []map[string]any
	for _, rec := range records {
		if rec["level"] == level {
			out = append(out, rec)
		}
	}
	return out
}

func newRunner(t *testing.T, h Harness, s RunStore) *Runner {
	t.Helper()
	r, err := NewRunner(h, s, nil)
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	return r
}

func TestRunThreeStepsAndPassesOutputs(t *testing.T) {
	f := mustFlow(t, threeStepFlowYAML)
	h := &fakeHarness{}
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		n := len(h.calls)
		return AgentResult{
			Output:    fmt.Sprintf("OUT%d", n),
			SessionID: fmt.Sprintf("ses_%d", n),
			Raw:       []byte(fmt.Sprintf("raw-%d", n)),
			Stderr:    []byte(fmt.Sprintf("stderr-%d", n)),
			ExitCode:  0,
		}, nil
	}
	store := &fakeStore{createdRunID: "run-abc"}
	r := newRunner(t, h, store)

	var progress []string
	opts := RunOptions{
		Dir:      "/project",
		Input:    "secret topic",
		Timeout:  time.Minute,
		FlowPath: ".alurai/flow.yaml",
		OnStepStart: func(index, total int, stepID string) {
			progress = append(progress, fmt.Sprintf("[%d/%d] %s", index, total, stepID))
		},
	}

	res, err := r.Run(context.Background(), f, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(h.calls) != 3 {
		t.Fatalf("harness call count = %d, want 3", len(h.calls))
	}
	wantPrompts := []string{
		"Plan for: secret topic",
		"Implement from: OUT1",
		"Review from: OUT2",
	}
	for i, want := range wantPrompts {
		if h.calls[i].Prompt != want {
			t.Errorf("call %d prompt = %q, want %q", i+1, h.calls[i].Prompt, want)
		}
		if h.calls[i].Dir != "/project" {
			t.Errorf("call %d Dir = %q, want /project", i+1, h.calls[i].Dir)
		}
	}
	if h.calls[0].Agent != "" || h.calls[0].Model != "" {
		t.Errorf("step without agent/model must not set them: %+v", h.calls[0])
	}
	if h.calls[1].Agent != "build" || h.calls[1].Model != "opencode-go/deepseek-v4.1-flash" {
		t.Errorf("step 2 agent/model not passed through: %+v", h.calls[1])
	}
	if h.calls[2].Agent != "" || h.calls[2].Model != "" {
		t.Errorf("step 3 without agent/model: %+v", h.calls[2])
	}

	if res.RunID != "run-abc" {
		t.Errorf("RunID = %q", res.RunID)
	}
	if res.FlowName != "ecommerce-feature" {
		t.Errorf("FlowName = %q", res.FlowName)
	}
	if res.Status != StatusSucceeded {
		t.Errorf("Status = %q, want succeeded", res.Status)
	}
	if res.Output != "OUT3" {
		t.Errorf("Output = %q, want OUT3", res.Output)
	}
	if res.FailedStep != "" {
		t.Errorf("FailedStep = %q, want empty", res.FailedStep)
	}
	if len(res.Steps) != 3 {
		t.Fatalf("len(Steps) = %d, want 3", len(res.Steps))
	}
	for i, step := range res.Steps {
		if step.Index != i+1 || step.Status != StatusSucceeded || step.Attempts != 1 {
			t.Errorf("step %d mismatch: %+v", i+1, step)
		}
		if step.ID != []string{"plan", "implement", "review"}[i] {
			t.Errorf("step %d ID = %q", i+1, step.ID)
		}
		if step.Type != "agent" {
			t.Errorf("step %d Type = %q", i+1, step.Type)
		}
		if step.SessionID != fmt.Sprintf("ses_%d", i+1) {
			t.Errorf("step %d SessionID = %q", i+1, step.SessionID)
		}
		if step.StartedAt.IsZero() || step.FinishedAt.IsZero() {
			t.Errorf("step %d timestamp is zero", i+1)
		}
		if step.DurationMS < 0 {
			t.Errorf("step %d DurationMS is negative: %d", i+1, step.DurationMS)
		}
	}
	if res.Steps[1].Agent != "build" || res.Steps[1].Model != "opencode-go/deepseek-v4.1-flash" {
		t.Errorf("StepRecord agent/model not filled: %+v", res.Steps[1])
	}

	// The store receives meta + flow snapshot.
	if store.meta.FlowName != "ecommerce-feature" || store.meta.FlowPath != ".alurai/flow.yaml" {
		t.Errorf("meta = %+v", store.meta)
	}
	if store.meta.Input != "secret topic" {
		t.Errorf("meta.Input = %q", store.meta.Input)
	}
	if string(store.meta.FlowYAML) != threeStepFlowYAML {
		t.Errorf("meta.FlowYAML is not the original snapshot: %q", store.meta.FlowYAML)
	}
	if len(store.records) != 3 || len(store.artifacts) != 3 {
		t.Fatalf("records/artifacts = %d/%d, want 3/3", len(store.records), len(store.artifacts))
	}
	if string(store.artifacts[0].Prompt) != "Plan for: secret topic" {
		t.Errorf("artifact prompt 1 = %q", store.artifacts[0].Prompt)
	}
	if string(store.artifacts[0].Output) != "OUT1" {
		t.Errorf("artifact output 1 = %q", store.artifacts[0].Output)
	}
	if string(store.artifacts[0].Events) != "raw-1" || string(store.artifacts[0].Stderr) != "stderr-1" {
		t.Errorf("artifact raw/stderr 1 = %q/%q", store.artifacts[0].Events, store.artifacts[0].Stderr)
	}
	if string(store.artifacts[1].Prompt) != "Implement from: OUT1" {
		t.Errorf("artifact prompt 2 = %q", store.artifacts[1].Prompt)
	}
	if string(store.artifacts[2].Prompt) != "Review from: OUT2" {
		t.Errorf("artifact prompt 3 = %q", store.artifacts[2].Prompt)
	}
	if len(store.finishStatuses) != 1 || store.finishStatuses[0] != StatusSucceeded {
		t.Errorf("FinishRun statuses = %v, want [succeeded]", store.finishStatuses)
	}
	if store.finishErrors[0] != "" {
		t.Errorf("FinishRun error = %q, want empty", store.finishErrors[0])
	}
	if !store.logClosed {
		t.Error("log file was not closed after Run")
	}

	wantProgress := []string{"[1/3] plan", "[2/3] implement", "[3/3] review"}
	if strings.Join(progress, ",") != strings.Join(wantProgress, ",") {
		t.Errorf("progress = %v, want %v", progress, wantProgress)
	}

	// Log: required events and attributes.
	rawLog := store.logBuf.String()
	records := parseLogRecords(t, rawLog)
	for _, msg := range []string{"run started", "step started", "step finished", "run finished"} {
		if len(logsByMsg(records, msg)) == 0 {
			t.Errorf("log has no %q event:\n%s", msg, rawLog)
		}
	}
	if got := len(logsByMsg(records, "step started")); got != 3 {
		t.Errorf("step started count = %d, want 3", got)
	}
	if got := len(logsByMsg(records, "step finished")); got != 3 {
		t.Errorf("step finished count = %d, want 3", got)
	}
	if got := len(logsByLevel(records, "ERROR")); got != 0 {
		t.Errorf("successful run must not have ERROR logs, got %d", got)
	}
	if got := len(logsByLevel(records, "DEBUG")); got != 0 {
		t.Errorf("Info level must not have DEBUG logs, got %d", got)
	}
	for i, rec := range records {
		if rec["component"] != "engine" {
			t.Errorf("line %d component = %v", i+1, rec["component"])
		}
		if rec["run_id"] != "run-abc" || rec["flow_name"] != "ecommerce-feature" {
			t.Errorf("line %d fixed attributes incomplete: %v", i+1, rec)
		}
	}
	started := logsByMsg(records, "run started")[0]
	if started["steps"] != float64(3) || started["dir"] != "/project" || started["flow_path"] != ".alurai/flow.yaml" {
		t.Errorf("run started attrs = %v", started)
	}
	stepFinished := logsByMsg(records, "step finished")
	for i, rec := range stepFinished {
		for _, key := range []string{"step_id", "step_index", "step_type", "agent", "model", "duration_ms", "session_id", "exit_code", "tool_errors", "output_bytes", "prompt_bytes"} {
			if _, ok := rec[key]; !ok {
				t.Errorf("step finished %d has no %q field: %v", i+1, key, rec)
			}
		}
		if rec["step_id"] != []string{"plan", "implement", "review"}[i] {
			t.Errorf("step finished %d step_id = %v", i+1, rec["step_id"])
		}
		if rec["step_index"] != float64(i+1) {
			t.Errorf("step finished %d step_index = %v", i+1, rec["step_index"])
		}
		if rec["session_id"] != fmt.Sprintf("ses_%d", i+1) {
			t.Errorf("step finished %d session_id = %v", i+1, rec["session_id"])
		}
	}
	finished := logsByMsg(records, "run finished")[0]
	if finished["status"] != "succeeded" || finished["output_bytes"] != float64(len("OUT3")) {
		t.Errorf("run finished attrs = %v", finished)
	}
	if _, ok := finished["duration_ms"]; !ok {
		t.Errorf("run finished without duration_ms: %v", finished)
	}

	// Prompt, input, and output content must not appear in logs.
	for _, secret := range []string{"secret topic", "Plan for", "Implement from", "Review from", "OUT1", "OUT2", "OUT3"} {
		if strings.Contains(rawLog, secret) {
			t.Errorf("log leaks %q:\n%s", secret, rawLog)
		}
	}
}

func TestRunLogLevelsAndNoSecrets(t *testing.T) {
	yaml := `name: secret
steps:
  - id: plan
    prompt: "SECRET_TEMPLATE {{ .Input }}"
`
	f := mustFlow(t, yaml)
	input := "SECRET_INPUT_123"
	output := "SECRET_OUTPUT_456"
	renderPrompt := "SECRET_TEMPLATE SECRET_INPUT_123"
	secrets := []string{
		"SECRET_INPUT_123",
		"SECRET_OUTPUT_456",
		"SECRET_TEMPLATE",
		"SECRET_STDERR_789",
		`{"type":"text","text":"SECRET_OUTPUT_456"}`,
	}

	newHarness := func() *fakeHarness {
		return &fakeHarness{fn: func(ctx context.Context, req AgentRequest) (AgentResult, error) {
			return AgentResult{
				Output:    output,
				SessionID: "ses_log",
				Raw:       []byte(`{"type":"text","text":"SECRET_OUTPUT_456"}`),
				Stderr:    []byte("SECRET_STDERR_789"),
				ExitCode:  0,
			}, nil
		}}
	}

	t.Run("info", func(t *testing.T) {
		store := &fakeStore{createdRunID: "run-info"}
		r := newRunner(t, newHarness(), store)
		res, err := r.Run(context.Background(), f, RunOptions{Dir: ".", Input: input, Timeout: time.Second, LogLevel: slog.LevelInfo})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if res.Output != output {
			t.Errorf("Output = %q", res.Output)
		}
		rawLog := store.logBuf.String()
		records := parseLogRecords(t, rawLog)
		if got := len(logsByLevel(records, "DEBUG")); got != 0 {
			t.Errorf("Info level must not write DEBUG, got %d:\n%s", got, rawLog)
		}
		sf := logsByMsg(records, "step finished")[0]
		if sf["prompt_bytes"] != float64(len(renderPrompt)) {
			t.Errorf("prompt_bytes = %v, want %d", sf["prompt_bytes"], len(renderPrompt))
		}
		if sf["output_bytes"] != float64(len(output)) {
			t.Errorf("output_bytes = %v, want %d", sf["output_bytes"], len(output))
		}
		if sf["exit_code"] != float64(0) || sf["tool_errors"] != float64(0) {
			t.Errorf("exit_code/tool_errors = %v/%v", sf["exit_code"], sf["tool_errors"])
		}
		if len(logsByLevel(records, "WARN")) != 0 {
			t.Errorf("a successful step without tool errors must not log WARN: %v", logsByLevel(records, "WARN"))
		}
		for _, rec := range records {
			ts, _ := rec["time"].(string)
			parsed, err := time.Parse(time.RFC3339, ts)
			if err != nil {
				t.Errorf("time %q is not RFC3339: %v", ts, err)
				continue
			}
			if !strings.HasSuffix(ts, "Z") {
				t.Errorf("time %q is not UTC", ts)
			}
			if _, offset := parsed.Zone(); offset != 0 {
				t.Errorf("time %q offset is not 0", ts)
			}
		}
		for _, secret := range secrets {
			if strings.Contains(rawLog, secret) {
				t.Errorf("INFO log leaks %q:\n%s", secret, rawLog)
			}
		}
	})

	t.Run("debug adds DEBUG lines without secrets", func(t *testing.T) {
		store := &fakeStore{createdRunID: "run-debug"}
		r := newRunner(t, newHarness(), store)
		if _, err := r.Run(context.Background(), f, RunOptions{Dir: ".", Input: input, Timeout: time.Second, LogLevel: slog.LevelDebug, FlowPath: "flow.yaml"}); err != nil {
			t.Fatalf("Run: %v", err)
		}
		rawLog := store.logBuf.String()
		records := parseLogRecords(t, rawLog)
		debugs := logsByLevel(records, "DEBUG")
		if len(debugs) == 0 {
			t.Fatalf("Debug level must write DEBUG lines:\n%s", rawLog)
		}
		cfg := logsByMsg(records, "run config resolved")
		if len(cfg) == 0 {
			t.Errorf("missing DEBUG run config resolved:\n%s", rawLog)
		} else if cfg[0]["log_level"] != "DEBUG" || cfg[0]["flow_path"] != "flow.yaml" {
			t.Errorf("run config resolved attrs = %v", cfg[0])
		}
		files := logsByMsg(records, "step artifacts written")
		if len(files) == 0 {
			t.Errorf("missing DEBUG step artifacts written:\n%s", rawLog)
		} else if files[0]["prompt_file"] != "01_plan.prompt.txt" ||
			files[0]["output_file"] != "01_plan.output.txt" ||
			files[0]["raw_file"] != "01_plan.events.ndjson" ||
			files[0]["stderr_file"] != "01_plan.stderr.txt" {
			t.Errorf("artifact file names in log are wrong: %v", files[0])
		}
		for _, secret := range secrets {
			if strings.Contains(rawLog, secret) {
				t.Errorf("DEBUG log leaks %q:\n%s", secret, rawLog)
			}
		}
	})

	t.Run("warn hides info", func(t *testing.T) {
		store := &fakeStore{createdRunID: "run-warn"}
		r := newRunner(t, newHarness(), store)
		if _, err := r.Run(context.Background(), f, RunOptions{Dir: ".", Input: input, Timeout: time.Second, LogLevel: slog.LevelWarn}); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if store.logBuf.Len() != 0 {
			t.Errorf("Warn level on a successful run without warnings must not write logs: %q", store.logBuf.String())
		}
	})
}

func TestRunFailFast(t *testing.T) {
	f := mustFlow(t, threeStepFlowYAML)
	harnessErr := errors.New("model error")
	h := &fakeHarness{}
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		if len(h.calls) == 2 {
			return AgentResult{
				Output:     "partial",
				SessionID:  "ses_2",
				Raw:        []byte(`{"type":"error"}`),
				Stderr:     []byte("stderr-2"),
				ExitCode:   1,
				ToolErrors: 1,
			}, harnessErr
		}
		return AgentResult{Output: "OUT1", SessionID: "ses_1"}, nil
	}
	store := &fakeStore{createdRunID: "run-fail"}
	r := newRunner(t, h, store)

	res, err := r.Run(context.Background(), f, RunOptions{Dir: ".", Input: "topic", Timeout: time.Minute})
	if err == nil {
		t.Fatal("Run must return an error")
	}
	if !errors.Is(err, harnessErr) {
		t.Errorf("error %v must wrap the harness error", err)
	}
	for _, part := range []string{`step #2 "implement"`, "model error"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not contain %q", err.Error(), part)
		}
	}

	if len(h.calls) != 2 {
		t.Fatalf("harness called %d times, want 2 (step 3 must not be called)", len(h.calls))
	}
	if res.Status != StatusFailed {
		t.Errorf("Status = %q, want failed", res.Status)
	}
	if res.FailedStep != "implement" {
		t.Errorf("FailedStep = %q, want implement", res.FailedStep)
	}
	if res.Output != "" {
		t.Errorf("Output = %q, want empty on failure", res.Output)
	}
	if len(res.Steps) != 2 {
		t.Fatalf("len(Steps) = %d, want 2", len(res.Steps))
	}
	if res.Steps[0].Status != StatusSucceeded {
		t.Errorf("step 1 status = %q", res.Steps[0].Status)
	}
	failed := res.Steps[1]
	if failed.Status != StatusFailed || failed.ID != "implement" || failed.Error != "model error" {
		t.Errorf("step 2 record = %+v", failed)
	}
	if failed.SessionID != "ses_2" || failed.ExitCode != 1 || failed.ToolErrors != 1 {
		t.Errorf("step 2 did not keep the partial harness result: %+v", failed)
	}

	if len(store.records) != 2 || len(store.artifacts) != 2 {
		t.Fatalf("records/artifacts = %d/%d, want 2/2", len(store.records), len(store.artifacts))
	}
	if store.records[1].Status != StatusFailed || store.records[1].Error != "model error" {
		t.Errorf("failed step record = %+v", store.records[1])
	}
	art := store.artifacts[1]
	if string(art.Prompt) != "Implement from: OUT1" {
		t.Errorf("step 2 artifact prompt = %q", art.Prompt)
	}
	if string(art.Output) != "partial" {
		t.Errorf("step 2 artifact output = %q", art.Output)
	}
	if string(art.Events) != `{"type":"error"}` {
		t.Errorf("step 2 artifact events = %q", art.Events)
	}
	if string(art.Stderr) != "stderr-2" {
		t.Errorf("step 2 artifact stderr = %q", art.Stderr)
	}

	if len(store.finishStatuses) != 1 || store.finishStatuses[0] != StatusFailed {
		t.Fatalf("FinishRun statuses = %v, want [failed]", store.finishStatuses)
	}
	if !strings.Contains(store.finishErrors[0], `step #2 "implement"`) {
		t.Errorf("FinishRun error = %q", store.finishErrors[0])
	}
	if !store.logClosed {
		t.Error("log file was not closed")
	}

	rawLog := store.logBuf.String()
	records := parseLogRecords(t, rawLog)
	errs := logsByLevel(records, "ERROR")
	if len(errs) != 1 {
		t.Fatalf("ERROR count = %d, want exactly 1:\n%s", len(errs), rawLog)
	}
	if errs[0]["msg"] != "step failed" {
		t.Errorf("ERROR msg = %v", errs[0]["msg"])
	}
	errText, _ := errs[0]["error"].(string)
	if !strings.Contains(errText, `step #2 "implement"`) || !strings.Contains(errText, "model error") {
		t.Errorf("ERROR error attr = %q", errText)
	}
	if errs[0]["step_id"] != "implement" || errs[0]["step_index"] != float64(2) {
		t.Errorf("ERROR step attrs = %v", errs[0])
	}
	if got := len(logsByMsg(records, "step started")); got != 2 {
		t.Errorf("step started count = %d, want 2", got)
	}
	if got := len(logsByMsg(records, "step finished")); got != 2 {
		t.Errorf("step finished count = %d, want 2", got)
	}
	warns := logsByMsg(records, "tool errors detected")
	if len(warns) != 1 || warns[0]["tool_errors"] != float64(1) {
		t.Errorf("WARN tool errors detected = %v", warns)
	}
	rf := logsByMsg(records, "run finished")
	if len(rf) != 1 || rf[0]["status"] != "failed" || rf[0]["failed_step"] != "implement" {
		t.Errorf("run finished = %v", rf)
	}
	if rf[0]["level"] != "INFO" {
		t.Errorf("run finished level = %v, want INFO", rf[0]["level"])
	}
}

func TestRunTimeout(t *testing.T) {
	yaml := `name: timeout
steps:
  - id: plan
    prompt: "Plan: {{ .Input }}"
  - id: implement
    prompt: "Implement: {{ .Steps.plan.Output }}"
  - id: review
    prompt: "Review"
`
	f := mustFlow(t, yaml)
	h := &fakeHarness{}
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		if len(h.calls) == 1 {
			return AgentResult{Output: "OUT1"}, nil
		}
		<-ctx.Done()
		return AgentResult{SessionID: "ses_timeout"}, ctx.Err()
	}
	store := &fakeStore{createdRunID: "run-timeout"}
	r := newRunner(t, h, store)

	start := time.Now()
	res, err := r.Run(context.Background(), f, RunOptions{Dir: ".", Input: "x", Timeout: 25 * time.Millisecond})
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("timeout must return an error")
	}
	if !errors.Is(err, ErrTimeout) {
		t.Errorf("error %v must wrap ErrTimeout", err)
	}
	if !strings.Contains(err.Error(), `step #2 "implement"`) {
		t.Errorf("error %q does not mention the step", err)
	}
	if elapsed > 2*time.Second {
		t.Errorf("timeout took too long: %s", elapsed)
	}
	if len(h.calls) != 2 {
		t.Errorf("harness called %d times, want 2", len(h.calls))
	}
	if res.Status != StatusFailed || res.FailedStep != "implement" {
		t.Errorf("result = %+v", res)
	}
	if len(res.Steps) != 2 || res.Steps[0].Status != StatusSucceeded || res.Steps[1].Status != StatusFailed {
		t.Errorf("steps = %+v", res.Steps)
	}
	if res.Steps[1].SessionID != "ses_timeout" {
		t.Errorf("failed step SessionID = %q", res.Steps[1].SessionID)
	}
	if len(store.finishStatuses) != 1 || store.finishStatuses[0] != StatusFailed {
		t.Errorf("FinishRun statuses = %v", store.finishStatuses)
	}
	records := parseLogRecords(t, store.logBuf.String())
	if len(logsByLevel(records, "ERROR")) != 1 {
		t.Errorf("timeout must produce exactly one ERROR")
	}
	if len(logsByMsg(records, "run cancelled")) != 0 {
		t.Errorf("a timeout is not a run cancellation; WARN run cancelled must not appear")
	}
}

func TestRunDeadlineExceededEvenIfExecutorReturnsSuccess(t *testing.T) {
	f := mustFlow(t, `name: slow
steps:
  - id: plan
    prompt: hello
`)
	h := &fakeHarness{fn: func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		<-ctx.Done()
		return AgentResult{Output: "still succeeds"}, nil
	}}
	store := &fakeStore{}
	r := newRunner(t, h, store)

	res, err := r.Run(context.Background(), f, RunOptions{Timeout: 10 * time.Millisecond})
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("error = %v, want ErrTimeout", err)
	}
	if res.Status != StatusFailed || res.FailedStep != "plan" {
		t.Errorf("result = %+v", res)
	}
}

func TestRunEmptyOutput(t *testing.T) {
	f := mustFlow(t, threeStepFlowYAML)
	h := &fakeHarness{}
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		if len(h.calls) == 2 {
			return AgentResult{Output: "   \n", SessionID: "ses_empty"}, nil
		}
		return AgentResult{Output: "OUT1"}, nil
	}
	store := &fakeStore{createdRunID: "run-empty"}
	r := newRunner(t, h, store)

	res, err := r.Run(context.Background(), f, RunOptions{Dir: ".", Input: "topic", Timeout: time.Second})
	if err == nil {
		t.Fatal("empty output must return an error")
	}
	if !errors.Is(err, ErrEmptyOutput) {
		t.Errorf("error %v must wrap ErrEmptyOutput", err)
	}
	if !strings.Contains(err.Error(), `step #2 "implement"`) || !strings.Contains(err.Error(), "empty agent output") {
		t.Errorf("error = %q", err)
	}
	if len(h.calls) != 2 {
		t.Errorf("harness called %d times, want 2 (fail-fast)", len(h.calls))
	}
	if res.Status != StatusFailed || res.FailedStep != "implement" {
		t.Errorf("result = %+v", res)
	}
	if len(res.Steps) != 2 || res.Steps[1].Status != StatusFailed || res.Steps[1].Error != "empty agent output" {
		t.Errorf("steps = %+v", res.Steps)
	}
	if len(store.records) != 2 || store.records[1].Status != StatusFailed {
		t.Errorf("records = %+v", store.records)
	}
	if string(store.artifacts[1].Output) != "   \n" {
		t.Errorf("failed step artifact output = %q", store.artifacts[1].Output)
	}
	if len(store.finishStatuses) != 1 || store.finishStatuses[0] != StatusFailed {
		t.Errorf("FinishRun statuses = %v", store.finishStatuses)
	}
	if !strings.Contains(store.finishErrors[0], "empty agent output") {
		t.Errorf("FinishRun error = %q", store.finishErrors[0])
	}

	records := parseLogRecords(t, store.logBuf.String())
	warns := logsByMsg(records, "empty agent output")
	if len(warns) != 1 || warns[0]["level"] != "WARN" {
		t.Errorf("WARN empty agent output = %v", warns)
	}
	if len(logsByLevel(records, "ERROR")) != 1 {
		t.Errorf("ERROR count = %d, want 1", len(logsByLevel(records, "ERROR")))
	}
}

func TestRunCanceledContext(t *testing.T) {
	f := mustFlow(t, threeStepFlowYAML)
	h := &fakeHarness{fn: func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		<-ctx.Done()
		return AgentResult{}, ctx.Err()
	}}
	store := &fakeStore{createdRunID: "run-cancel"}
	r := newRunner(t, h, store)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	res, err := r.Run(ctx, f, RunOptions{Dir: ".", Input: "x", Timeout: time.Minute})
	if err == nil {
		t.Fatal("a canceled context must return an error")
	}
	if errors.Is(err, ErrTimeout) {
		t.Errorf("cancellation must not be treated as a timeout: %v", err)
	}
	if !strings.Contains(err.Error(), `step #1 "plan"`) || !strings.Contains(err.Error(), "canceled") {
		t.Errorf("error = %q", err)
	}
	if len(h.calls) != 1 {
		t.Errorf("harness called %d times, want 1", len(h.calls))
	}
	if res.Status != StatusFailed || res.FailedStep != "plan" {
		t.Errorf("result = %+v", res)
	}
	if len(store.finishStatuses) != 1 || store.finishStatuses[0] != StatusFailed {
		t.Errorf("FinishRun statuses = %v", store.finishStatuses)
	}
	records := parseLogRecords(t, store.logBuf.String())
	if len(logsByMsg(records, "run cancelled")) != 1 {
		t.Errorf("WARN run cancelled did not appear: %v", logsByMsg(records, "run cancelled"))
	}
	if len(logsByLevel(records, "ERROR")) != 1 {
		t.Errorf("ERROR count = %d, want 1", len(logsByLevel(records, "ERROR")))
	}
}

func TestRunUnsupportedStepTypeStopsBeforeCreateRun(t *testing.T) {
	f := mustFlow(t, `name: shell
steps:
  - id: plan
    type: shell
    prompt: "echo hello"
`)
	h := &fakeHarness{}
	store := &fakeStore{}
	r := newRunner(t, h, store)

	res, err := r.Run(context.Background(), f, RunOptions{Timeout: time.Second})
	if err == nil {
		t.Fatal("an unsupported step type must return an error")
	}
	if !errors.Is(err, ErrUnsupportedStepType) {
		t.Errorf("error %v must wrap ErrUnsupportedStepType", err)
	}
	if !strings.Contains(err.Error(), `step #1 "plan"`) {
		t.Errorf("error = %q", err)
	}
	if store.createCalls != 0 || len(h.calls) != 0 {
		t.Errorf("CreateRun/harness must not be called: %d/%d", store.createCalls, len(h.calls))
	}
	if res.RunID != "" || res.Status != "" {
		t.Errorf("result = %+v", res)
	}
}

func TestNewRunnerValidation(t *testing.T) {
	h := &fakeHarness{}
	s := &fakeStore{}

	if _, err := NewRunner(nil, s, nil); err == nil {
		t.Error("nil harness must return an error")
	}
	if _, err := NewRunner(h, nil, nil); err == nil {
		t.Error("nil store must return an error")
	}
	_, err := NewRunner(h, s, map[string]StepExecutor{"shell": &agentExecutor{}})
	if err == nil || !errors.Is(err, ErrUnsupportedStepType) {
		t.Errorf("unknown executor must return ErrUnsupportedStepType, got: %v", err)
	}
	if _, err := NewRunner(h, s, map[string]StepExecutor{"agent": nil}); err == nil {
		t.Error("nil executor must return an error")
	}
	// Unsupported types are reported in deterministic sorted order.
	_, err = NewRunner(h, s, map[string]StepExecutor{
		"zeta":  &agentExecutor{},
		"alpha": &agentExecutor{},
	})
	if err == nil || !strings.Contains(err.Error(), `"alpha"`) {
		t.Errorf("error = %v, want the error to report the first sorted type \"alpha\"", err)
	}
	r, err := NewRunner(h, s, nil)
	if err != nil {
		t.Fatalf("NewRunner default: %v", err)
	}
	if r.executors["agent"] == nil {
		t.Error("agent executor is not registered")
	}
}

func TestRunInvalidFlowAndOptions(t *testing.T) {
	h := &fakeHarness{}
	store := &fakeStore{createdRunID: "run-x"}
	r := newRunner(t, h, store)

	if _, err := r.Run(context.Background(), nil, RunOptions{Timeout: time.Second}); err == nil {
		t.Error("nil flow must return an error")
	}
	if _, err := r.Run(context.Background(), &flow.Flow{Name: "x"}, RunOptions{Timeout: time.Second}); err == nil {
		t.Error("flow without steps must return an error")
	}

	f := mustFlow(t, `name: x
steps:
  - id: plan
    prompt: hello
`)
	if _, err := r.Run(context.Background(), f, RunOptions{Timeout: -time.Second}); err == nil {
		t.Error("negative timeout must return an error")
	}
	if store.createCalls != 0 || len(h.calls) != 0 {
		t.Errorf("pre-run errors must not create a run: create=%d harness=%d", store.createCalls, len(h.calls))
	}
}

func TestRunZeroTimeoutDisablesDeadline(t *testing.T) {
	f := mustFlow(t, `name: no-timeout
steps:
  - id: plan
    prompt: hello
`)
	h := &fakeHarness{fn: func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		select {
		case <-time.After(20 * time.Millisecond):
			return AgentResult{Output: "ok"}, nil
		case <-ctx.Done():
			return AgentResult{}, ctx.Err()
		}
	}}
	store := &fakeStore{createdRunID: "run-no-timeout"}
	r := newRunner(t, h, store)

	res, err := r.Run(context.Background(), f, RunOptions{Timeout: 0})
	if err != nil {
		t.Fatalf("run with timeout 0: %v", err)
	}
	if res.Status != StatusSucceeded || res.Output != "ok" {
		t.Errorf("result = %+v, want succeeded with output %q", res, "ok")
	}
}

func TestRunStoreErrors(t *testing.T) {
	oneStep := mustFlow(t, `name: one
steps:
  - id: plan
    prompt: "Plan: {{ .Input }}"
`)
	twoSteps := mustFlow(t, `name: two
steps:
  - id: plan
    prompt: "Plan: {{ .Input }}"
  - id: review
    prompt: "Review: {{ .Steps.plan.Output }}"
`)

	t.Run("CreateRun fails", func(t *testing.T) {
		createErr := errors.New("disk full")
		store := &fakeStore{createErr: createErr}
		h := &fakeHarness{}
		r := newRunner(t, h, store)

		res, err := r.Run(context.Background(), oneStep, RunOptions{Timeout: time.Second})
		if !errors.Is(err, createErr) {
			t.Fatalf("error = %v, want createErr wrapped", err)
		}
		if len(h.calls) != 0 || store.openLogCalls != 0 {
			t.Errorf("harness/OpenLog must not be called")
		}
		if res.RunID != "" || res.Status != "" {
			t.Errorf("result = %+v", res)
		}
	})

	t.Run("OpenLog fails", func(t *testing.T) {
		openErr := errors.New("permission denied")
		store := &fakeStore{createdRunID: "run-1", openLogErr: openErr}
		h := &fakeHarness{}
		r := newRunner(t, h, store)

		res, err := r.Run(context.Background(), oneStep, RunOptions{Timeout: time.Second})
		if !errors.Is(err, openErr) {
			t.Fatalf("error = %v, want openErr wrapped", err)
		}
		if !strings.Contains(err.Error(), "failed to open log file") {
			t.Errorf("error = %q", err)
		}
		if len(h.calls) != 0 {
			t.Errorf("harness must not be called when the log cannot be opened")
		}
		if res.RunID != "run-1" || res.Status != StatusFailed {
			t.Errorf("result = %+v", res)
		}
		if len(store.finishStatuses) != 1 || store.finishStatuses[0] != StatusFailed {
			t.Errorf("FinishRun statuses = %v, want [failed]", store.finishStatuses)
		}
		if !strings.Contains(store.finishErrors[0], "failed to open log file") {
			t.Errorf("FinishRun error = %q", store.finishErrors[0])
		}
	})

	t.Run("RecordStep fails after executor succeeds", func(t *testing.T) {
		recordErr := errors.New("disk full")
		store := &fakeStore{createdRunID: "run-rec", recordErr: recordErr, recordErrAt: 1}
		h := &fakeHarness{fn: func(ctx context.Context, req AgentRequest) (AgentResult, error) {
			return AgentResult{Output: "OUT"}, nil
		}}
		r := newRunner(t, h, store)

		res, err := r.Run(context.Background(), twoSteps, RunOptions{Timeout: time.Second})
		if err == nil {
			t.Fatal("RecordStep failure must fail the run")
		}
		if !errors.Is(err, recordErr) {
			t.Errorf("error %v must wrap recordErr", err)
		}
		for _, part := range []string{`step #1 "plan"`, "failed to record artifacts for step #1"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("error %q does not contain %q", err.Error(), part)
			}
		}
		if len(h.calls) != 1 {
			t.Errorf("harness called %d times, want 1 (fail-fast)", len(h.calls))
		}
		if res.Status != StatusFailed || res.FailedStep != "plan" {
			t.Errorf("result = %+v", res)
		}
		if len(res.Steps) != 1 || res.Steps[0].Status != StatusFailed || !strings.Contains(res.Steps[0].Error, "failed to record") {
			t.Errorf("Steps = %+v", res.Steps)
		}
		if len(store.finishStatuses) != 1 || store.finishStatuses[0] != StatusFailed {
			t.Errorf("FinishRun statuses = %v", store.finishStatuses)
		}
		if !strings.Contains(store.finishErrors[0], "failed to record") {
			t.Errorf("FinishRun error = %q", store.finishErrors[0])
		}
		records := parseLogRecords(t, store.logBuf.String())
		if len(logsByLevel(records, "ERROR")) != 1 {
			t.Errorf("ERROR count = %d, want 1", len(logsByLevel(records, "ERROR")))
		}
		if len(logsByMsg(records, "step finished")) != 0 {
			t.Errorf("step finished must not be logged when artifact writing fails")
		}
	})

	t.Run("RecordStep fails when executor also fails", func(t *testing.T) {
		recordErr := errors.New("disk full")
		harnessErr := errors.New("harness failed")
		store := &fakeStore{createdRunID: "run-rec2", recordErr: recordErr, recordErrAt: 1}
		h := &fakeHarness{fn: func(ctx context.Context, req AgentRequest) (AgentResult, error) {
			return AgentResult{}, harnessErr
		}}
		r := newRunner(t, h, store)

		res, err := r.Run(context.Background(), oneStep, RunOptions{Timeout: time.Second})
		if err == nil {
			t.Fatal("must return an error")
		}
		if !errors.Is(err, harnessErr) {
			t.Errorf("error %v must still wrap the harness error", err)
		}
		if !errors.Is(err, recordErr) {
			t.Errorf("error %v must also wrap the record error", err)
		}
		for _, part := range []string{"harness failed", "failed to record artifacts for step #1"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("error %q does not contain %q", err.Error(), part)
			}
		}
		if res.Status != StatusFailed || res.FailedStep != "plan" {
			t.Errorf("result = %+v", res)
		}
		records := parseLogRecords(t, store.logBuf.String())
		if len(logsByLevel(records, "ERROR")) != 1 {
			t.Errorf("ERROR count = %d, want 1", len(logsByLevel(records, "ERROR")))
		}
	})

	t.Run("FinishRun fails on success", func(t *testing.T) {
		finishErr := errors.New("write failed")
		store := &fakeStore{createdRunID: "run-fin", finishErr: finishErr}
		h := &fakeHarness{fn: func(ctx context.Context, req AgentRequest) (AgentResult, error) {
			return AgentResult{Output: "OUT"}, nil
		}}
		r := newRunner(t, h, store)

		res, err := r.Run(context.Background(), oneStep, RunOptions{Timeout: time.Second})
		if err == nil {
			t.Fatal("FinishRun failure must fail the run")
		}
		if !errors.Is(err, finishErr) {
			t.Errorf("error %v must wrap finishErr", err)
		}
		if res.Status != StatusFailed || res.FailedStep != "" {
			t.Errorf("result = %+v", res)
		}
		if res.Output != "" {
			t.Errorf("Output = %q, want empty on failure", res.Output)
		}
		if len(res.Steps) != 1 || res.Steps[0].Status != StatusSucceeded {
			t.Errorf("Steps = %+v", res.Steps)
		}
		records := parseLogRecords(t, store.logBuf.String())
		errs := logsByLevel(records, "ERROR")
		if len(errs) != 1 || errs[0]["msg"] != "run finish failed" {
			t.Errorf("ERROR = %v", errs)
		}
		rf := logsByMsg(records, "run finished")
		if len(rf) != 1 || rf[0]["status"] != "failed" {
			t.Errorf("run finished = %v", rf)
		}
	})

	t.Run("FinishRun fails while a step fails", func(t *testing.T) {
		harnessErr := errors.New("harness failed")
		finishErr := errors.New("write failed")
		store := &fakeStore{createdRunID: "run-fin2", finishErr: finishErr}
		h := &fakeHarness{fn: func(ctx context.Context, req AgentRequest) (AgentResult, error) {
			return AgentResult{}, harnessErr
		}}
		r := newRunner(t, h, store)

		res, err := r.Run(context.Background(), oneStep, RunOptions{Timeout: time.Second})
		if !errors.Is(err, harnessErr) {
			t.Fatalf("error %v must wrap harnessErr", err)
		}
		if !errors.Is(err, finishErr) {
			t.Errorf("error %v must also wrap finishErr", err)
		}
		if !strings.Contains(err.Error(), "failed to update run.json") {
			t.Errorf("error = %q", err)
		}
		if res.Status != StatusFailed || res.FailedStep != "plan" {
			t.Errorf("result = %+v", res)
		}
		records := parseLogRecords(t, store.logBuf.String())
		if len(logsByLevel(records, "ERROR")) != 2 {
			t.Errorf("ERROR count = %d, want 2 (step failed + run finish failed)", len(logsByLevel(records, "ERROR")))
		}
	})
}
