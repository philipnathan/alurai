package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"alurai/internal/engine"
	"alurai/internal/flow"
	"alurai/internal/store/filerun"
)

const cliHumanGateFlow = `version: 1
name: cli-human-gate
steps:
  - id: design
    prompt: "Design {{ .Input }}"
    output:
      format: json
      schema:
        required: [verdict]
        properties:
          verdict: {type: string}
    human_gate:
      question: "Approve design?"
  - id: implement
    prompt: "Implement {{ .Steps.design.JSON.verdict }} human={{ .Human.Feedback }}/{{ .Human.Round }}/{{ .Human.PreviousOutput }}"
`

type waitingCLIHarness struct {
	designOutput string
	sessionID    string
}

func (h *waitingCLIHarness) Run(ctx context.Context, req engine.AgentRequest) (engine.AgentResult, error) {
	sid := h.sessionID
	if sid == "" {
		sid = "ses_child_1"
	}
	output := h.designOutput
	if output == "" {
		output = `{"verdict":"B0"}`
	}
	return engine.AgentResult{Output: output, SessionID: sid}, nil
}

func createWaitingCLIRun(t *testing.T, projectDir string, opts createRunOptions) string {
	t.Helper()
	f, err := flow.Parse([]byte(cliHumanGateFlow))
	if err != nil {
		t.Fatal(err)
	}
	h := &waitingCLIHarness{}
	runner, err := engine.NewRunner(h, filerun.New(projectDir), nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := runner.Run(context.Background(), f, engine.RunOptions{
		Dir:             projectDir,
		Input:           opts.input,
		Timeout:         opts.timeout,
		ParentSessionID: opts.parent,
		SaveOutput:      opts.save,
		FlowPath:        filepath.Join(projectDir, ".alurai", "flow.yaml"),
	})
	if err != nil || res.Status != engine.StatusWaitingHuman {
		t.Fatalf("createWaitingCLIRun status=%q err=%v", res.Status, err)
	}
	return res.RunID
}

func readRunJSONBytes(t *testing.T, projectDir, runID string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(projectDir, ".alurai", "runs", runID, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestResumeHumanFlagValidation(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, cliHumanGateFlow)
	waitingID := createWaitingCLIRun(t, projectDir, createRunOptions{input: "IN"})
	failedID := createFailedCLIRun(t, projectDir, cliHumanGateFlow, createRunOptions{})
	succeededID := createSucceededCLIRun(t, projectDir)

	waitingBefore := readRunJSONBytes(t, projectDir, waitingID)
	_, countFile := installFakeOpenCodePATH(t, fakeSuccessAction())

	oversizedFeedback := strings.Repeat("x", engine.MaxFeedbackBytes+1)
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"both", []string{"resume", "-dir", projectDir, waitingID, "-continue", "-feedback", "x"}, "cannot be combined"},
		{"neither waiting", []string{"resume", "-dir", projectDir, waitingID}, "waiting for human"},
		{"empty feedback", []string{"resume", "-dir", projectDir, waitingID, "-feedback", ""}, "must not be empty"},
		{"whitespace feedback", []string{"resume", "-dir", projectDir, waitingID, "-feedback", " \n\t "}, "must not be empty"},
		{"check continue", []string{"resume", "-check", "-dir", projectDir, "-continue"}, "-check"},
		{"check feedback", []string{"resume", "-check", "-dir", projectDir, "-feedback", "x"}, "-check"},
		{"continue non-waiting failed", []string{"resume", "-dir", projectDir, failedID, "-continue"}, "only valid for runs with status waiting_human"},
		{"feedback non-waiting failed", []string{"resume", "-dir", projectDir, failedID, "-feedback", "x"}, "only valid for runs with status waiting_human"},
		{"continue non-waiting succeeded", []string{"resume", "-dir", projectDir, succeededID, "-continue"}, "only valid for runs with status waiting_human"},
		{"feedback non-waiting succeeded", []string{"resume", "-dir", projectDir, succeededID, "-feedback", "x"}, "only valid for runs with status waiting_human"},
		{"oversized feedback", []string{"resume", "-dir", projectDir, waitingID, "-feedback", oversizedFeedback}, "exceeds"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := callCLI(t, tc.args...)
			if code != 2 {
				t.Errorf("exit code = %d, want 2 (stdout=%q stderr=%q)", code, stdout, stderr)
			}
			if stdout != "" {
				t.Errorf("stdout must be empty on usage error: %q", stdout)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Errorf("stderr = %q, want %q", stderr, tc.want)
			}
			if tc.name == "oversized feedback" && strings.Contains(stderr, "xxxx") {
				t.Error("stderr leaked feedback content")
			}
		})
	}
	if got := readRunJSONBytes(t, projectDir, waitingID); string(got) != string(waitingBefore) {
		t.Errorf("invalid flags modified waiting run.json")
	}
	if count := fileCount(countFile); count != 0 {
		t.Errorf("fake opencode spawned %d times on invalid flags, want 0", count)
	}
}

func TestResumeContinueReportAndExit(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, cliHumanGateFlow)
	waitingID := createWaitingCLIRun(t, projectDir, createRunOptions{input: "FEATURE"})
	argvFile, _ := installFakeOpenCodePATH(t, fakeSuccessAction())

	code, stdout, stderr := callCLI(t, "resume", "-dir", projectDir, waitingID, "-continue")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr=%q", code, stderr)
	}
	if !strings.HasPrefix(stdout, "status: succeeded\n") ||
		!strings.Contains(stdout, "run_id: "+waitingID+"\n") ||
		!strings.Contains(stdout, "steps: design=succeeded, implement=succeeded\n") ||
		!strings.Contains(stdout, "output:\nRESUMED_OK\n") {
		t.Errorf("report =\n%s", stdout)
	}
	if strings.Contains(stdout, "exit_code:") {
		t.Errorf("report must not include exit_code: 0:\n%s", stdout)
	}
	if !strings.Contains(stderr, "[2/2] implement ...") || strings.Contains(stderr, "SENTINEL_STDERR_RESUME") {
		t.Errorf("stderr = %q", stderr)
	}
	argv, _ := os.ReadFile(argvFile)
	if strings.Count(string(argv), "\n") != 1 || !strings.Contains(string(argv), "Implement B0 human=/0/") {
		t.Errorf("fake opencode argv = %q, want one implement call with design output", argv)
	}
	// No failed run state should be left over from the failed-step check.
	failedID := createFailedCLIRun(t, projectDir, cliHumanGateFlow, createRunOptions{})
	// Continue on a run that fails a real step keeps exit code 1.
	if err := os.RemoveAll(filepath.Join(projectDir, ".alurai", "runs", failedID)); err != nil {
		t.Fatal(err)
	}
	// Replace with a waiting run whose next step fails.
	waitingFailID := createWaitingCLIRun(t, projectDir, createRunOptions{input: "FAIL"})
	installFakeOpenCodePATH(t, fakeFailureAction())
	code, stdout, stderr = callCLI(t, "resume", "-dir", projectDir, waitingFailID, "-continue")
	if code != 1 {
		t.Errorf("failed continue exit = %d, want 1", code)
	}
	if !strings.HasPrefix(stdout, "status: failed\n") || !strings.Contains(stdout, "failed_step: implement") {
		t.Errorf("failure report =\n%s", stdout)
	}
	if strings.Contains(stderr, "SENTINEL_STDERR_RESUME") {
		t.Errorf("stderr sentinel leaked: %q", stderr)
	}
	logData, err := os.ReadFile(filepath.Join(projectDir, ".alurai", "runs", waitingFailID, "alurai.log.jsonl"))
	if err == nil && strings.Contains(string(logData), "SENTINEL_STDERR_RESUME") {
		t.Errorf("log leaked stderr sentinel: %s", logData)
	}
}

func TestResumeFeedbackWaitingReportArgvAndPrivacy(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, cliHumanGateFlow)
	waitingID := createWaitingCLIRun(t, projectDir, createRunOptions{input: "IN", save: false})
	argvFile, _ := installFakeOpenCodePATH(t, `cat <<'EOF'
{"type":"step_start","sessionID":"ses_resume"}
{"type":"text","sessionID":"ses_resume","part":{"type":"text","text":"{\"verdict\":\"REVISED\"}"}}
{"type":"step_finish","sessionID":"ses_resume"}
EOF`)
	feedback := "SENTINEL_FEEDBACK_CLI add validation\nUnicode ✅"

	code, stdout, stderr := callCLI(t, "resume", "-dir", projectDir, waitingID, "-feedback", feedback)
	if code != 0 {
		t.Fatalf("exit = %d, stderr=%q", code, stderr)
	}
	if !strings.HasPrefix(stdout, "status: waiting_human\n") {
		t.Fatalf("expected waiting_human report:\n%s", stdout)
	}
	for _, want := range []string{
		"run_id: " + waitingID,
		"flow: cli-human-gate",
		"steps: design=succeeded, design=succeeded",
		"state: " + filepath.Join(projectDir, ".alurai", "runs", waitingID) + "/",
		"artifacts: core-only",
		"gate_step: design",
		"gate_round: 1",
		`gate_question: "Approve design?"`,
		"output:\n" + `{"verdict":"REVISED"}` + "\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("waiting report missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, feedback) || strings.Contains(stdout, "SENTINEL_FEEDBACK_CLI") {
		t.Errorf("report leaked feedback:\n%s", stdout)
	}
	if strings.Contains(stderr, "SENTINEL_FEEDBACK_CLI") {
		t.Errorf("stderr leaked feedback: %q", stderr)
	}
	argv, err := os.ReadFile(argvFile)
	if err != nil {
		t.Fatal(err)
	}
	// Feedback is passed as one literal argv element (with a newline) to the
	// fallback fresh process together with the re-rendered initial prompt.
	if !strings.Contains(string(argv), feedback) {
		t.Errorf("argv did not receive feedback verbatim: %q", argv)
	}
	if !strings.Contains(string(argv), "Design IN") || !strings.Contains(string(argv), "ONLY the complete updated output") {
		t.Errorf("fallback prompt missing initial+human block: %q", argv)
	}
	if strings.Count(string(argv), feedback) != 1 {
		t.Errorf("feedback count in argv = %d, want 1: %q", strings.Count(string(argv), feedback), argv)
	}
	// Run state remains waiting_human with revision round 1.
	rf := readRunFile(t, filepath.Join(projectDir, ".alurai", "runs", waitingID))
	if rf.Status != "waiting_human" {
		t.Errorf("run.json status = %q", rf.Status)
	}
	if len(rf.Steps) != 2 || rf.Steps[1].Attempt != 2 {
		t.Errorf("run.json steps = %+v", rf.Steps)
	}
}

func TestResumeFeedbackFailureStaysWaitingAndSafe(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, cliHumanGateFlow)
	waitingID := createWaitingCLIRun(t, projectDir, createRunOptions{input: "IN", save: true})
	installFakeOpenCodePATH(t, fakeFailureAction())

	code, stdout, stderr := callCLI(t, "resume", "-dir", projectDir, waitingID, "-feedback", "SENTINEL_FEEDBACK_FAIL")
	if code != 0 {
		t.Fatalf("failed revision exit = %d, want 0 (waiting), stderr=%q", code, stderr)
	}
	if !strings.HasPrefix(stdout, "status: waiting_human\n") || !strings.Contains(stdout, "output:\n{\"verdict\":\"B0\"}\n") {
		t.Errorf("waiting report =\n%s", stdout)
	}
	if !strings.Contains(stdout, "gate_round: 0\n") {
		t.Errorf("failed revision must keep gate round 0:\n%s", stdout)
	}
	for _, stream := range []string{stdout, stderr} {
		if strings.Contains(stream, "SENTINEL_FEEDBACK_FAIL") || strings.Contains(stream, "SENTINEL_STDERR_RESUME") {
			t.Errorf("safe output leaked sentinel: %q", stream)
		}
	}
	logData, err := os.ReadFile(filepath.Join(projectDir, ".alurai", "runs", waitingID, "alurai.log.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(logData), "SENTINEL_FEEDBACK_FAIL") || strings.Contains(string(logData), "SENTINEL_STDERR_RESUME") {
		t.Errorf("log leaked sensitive data: %s", logData)
	}
	runPath := filepath.Join(projectDir, ".alurai", "runs", waitingID)
	attempt1, err := os.ReadFile(filepath.Join(runPath, "01_design.prompt.txt"))
	if err != nil || string(attempt1) != "Design IN" {
		t.Errorf("old attempt prompt = %q, err=%v", attempt1, err)
	}
	attempt2, err := os.ReadFile(filepath.Join(runPath, "01_design.attempt-2.prompt.txt"))
	if err != nil || !strings.Contains(string(attempt2), "SENTINEL_FEEDBACK_FAIL") {
		t.Errorf("revision attempt prompt missing feedback/not separate: %q, err=%v", attempt2, err)
	}
	info, err := os.Stat(filepath.Join(runPath, "01_design.attempt-2.prompt.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("attempt prompt perm = %o, want 600", info.Mode().Perm())
	}
}

func TestResumeWaitingCheckCandidatesLockAndReadOnly(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, cliHumanGateFlow)
	first := createWaitingCLIRun(t, projectDir, createRunOptions{input: "A", parent: "ses_A"})
	second := createWaitingCLIRun(t, projectDir, createRunOptions{input: "B", parent: "ses_B"})
	beforeFirst := readRunJSONBytes(t, projectDir, first)
	beforeSecond := readRunJSONBytes(t, projectDir, second)

	code, stdout, stderr := callCLI(t, "resume", "-check", "-dir", projectDir, "-parent-session", "ses_A")
	if code != 0 {
		t.Fatalf("check exit = %d stderr=%q", code, stderr)
	}
	var out resumeCheckOutput
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("check JSON: %v\n%s", err, stdout)
	}
	if !out.OK || out.SelectedRunID != first || len(out.Candidates) != 1 || out.Candidates[0].Status != "waiting_human" {
		t.Errorf("check = %+v", out)
	}

	code, stdout, _ = callCLI(t, "resume", "-check", "-dir", projectDir)
	if code != 1 {
		t.Fatalf("ambiguous check exit = %d, want 1", code)
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatal(err)
	}
	if out.OK || out.Reason != "multiple_candidates" || len(out.Candidates) != 2 {
		t.Errorf("ambiguous check = %+v", out)
	}
	if out.Candidates[0].RunID == out.Candidates[1].RunID ||
		!(out.Candidates[0].RunID == first && out.Candidates[1].RunID == second) &&
			!(out.Candidates[0].RunID == second && out.Candidates[1].RunID == first) ||
		out.Candidates[0].RunID > out.Candidates[1].RunID {
		t.Errorf("candidate order = %+v", out.Candidates)
	}
	if strings.Contains(stdout, "SENTINEL") || strings.Contains(stdout, "verdict") {
		t.Errorf("check output leaked sensitive state: %s", stdout)
	}

	// Lock active blocks check and resume without mutation.
	store := filerun.New(projectDir)
	if err := store.AcquireRun(first); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = callCLI(t, "resume", "-check", "-dir", projectDir, first)
	if code != 1 {
		t.Errorf("locked check exit = %d, want 1", code)
	}
	if !strings.Contains(stdout, `"reason": "run_locked"`) {
		t.Errorf("locked check JSON = %s", stdout)
	}
	_, countFile := installFakeOpenCodePATH(t, fakeSuccessAction())
	code, _, stderr = callCLI(t, "resume", "-dir", projectDir, first, "-continue")
	if code != 1 || !strings.Contains(stderr, "locked") {
		t.Errorf("locked resume = code %d stderr %q", code, stderr)
	}
	if fileCount(countFile) != 0 {
		t.Errorf("locked resume spawned harness")
	}
	if err := store.ReleaseRun(first); err != nil {
		t.Fatal(err)
	}
	if string(readRunJSONBytes(t, projectDir, first)) != string(beforeFirst) ||
		string(readRunJSONBytes(t, projectDir, second)) != string(beforeSecond) {
		t.Errorf("check/locked operations modified run.json")
	}
}

func TestRunWaitingHumanReportAndExit(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, cliHumanGateFlow)
	bin := writeFakeOpenCode(t, `cat <<'EOF'
{"type":"step_start","sessionID":"ses_design"}
{"type":"text","sessionID":"ses_design","part":{"type":"text","text":"{\"verdict\":\"B0\"}"}}
{"type":"step_finish","sessionID":"ses_design"}
EOF`)

	code, stdout, stderr := callCLI(t, "run", "-dir", projectDir, "-bin", bin, "-input", "X")
	if code != 0 {
		t.Fatalf("run exit = %d stderr=%q", code, stderr)
	}
	if !strings.Contains(stderr, "[1/2] design ...") {
		t.Errorf("progress stderr = %q", stderr)
	}
	if strings.Contains(stderr, "Design X") || strings.Contains(stderr, "SENTINEL") {
		t.Errorf("stderr leaked prompt/sensitive data: %q", stderr)
	}
	runID := extractRunID(t, stdout)
	for _, want := range []string{
		"status: waiting_human\n",
		"run_id: " + runID + "\n",
		"flow: cli-human-gate\n",
		"steps: design=succeeded\n",
		"state: " + filepath.Join(projectDir, ".alurai", "runs", runID) + "/\n",
		"artifacts: core-only\n",
		"gate_step: design\n",
		"gate_round: 0\n",
		`gate_question: "Approve design?"` + "\n",
		"output:\n" + `{"verdict":"B0"}` + "\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("waiting report missing %q:\n%s", want, stdout)
		}
	}
	for _, forbidden := range []string{"exit_code", "Design X", "PROMPT", "SENTINEL"} {
		if strings.Contains(stdout, forbidden) {
			t.Errorf("waiting report contains forbidden %q:\n%s", forbidden, stdout)
		}
	}
	// Deterministic for identical run input state.
	code2, stdout2, _ := callCLI(t, "run", "-dir", projectDir, "-bin", bin, "-input", "X")
	if code2 != 0 {
		t.Fatalf("second run exit = %d", code2)
	}
	if strings.ReplaceAll(stdout, runID, "RUN") != strings.ReplaceAll(stdout2, extractRunID(t, stdout2), "RUN") {
		t.Errorf("report not deterministic:\n%s\n---\n%s", stdout, stdout2)
	}
}

func TestWaitingHumanReportGolden(t *testing.T) {
	res := engine.RunResult{
		RunID:    "run-1",
		FlowName: "feature",
		Status:   engine.StatusWaitingHuman,
		Steps:    []engine.StepRecord{{ID: "design", Status: engine.StatusSucceeded}},
		HumanGate: &engine.HumanGateResult{
			StepID:   "design",
			Question: "Setuju?\nBaris kedua ✅",
			Round:    2,
			Output:   "# Output\nstatus: bukan-header\n",
		},
	}
	got := formatRunReport(res, nil, "/p/.alurai/runs/run-1", false)
	want := "status: waiting_human\n" +
		"run_id: run-1\n" +
		"flow: feature\n" +
		"steps: design=succeeded\n" +
		"state: /p/.alurai/runs/run-1/\n" +
		"artifacts: core-only\n" +
		"gate_step: design\n" +
		"gate_round: 2\n" +
		"gate_question: \"Setuju?\\nBaris kedua ✅\"\n" +
		"output:\n" +
		"# Output\nstatus: bukan-header\n"
	if got != want {
		t.Errorf("golden mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
	if strings.Contains(got, "exit_code: 0") || strings.Contains(got, "feedback") {
		t.Errorf("golden report leaked forbidden fields:\n%s", got)
	}
}

func TestResumeChildModeFeedbackUsesChildSession(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, cliHumanGateFlow)
	waitingID := createWaitingCLIRun(t, projectDir, createRunOptions{input: "IN", parent: "ses_parent"})

	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "opencode")
	logPath := filepath.Join(dir, "calls.log")
	afterPath := filepath.Join(dir, "after.json")
	sentPath := filepath.Join(dir, "sent")
	after := `[
  {"id":"old-1","type":"assistant","time":{"created":1},"content":[{"type":"text","text":"OLD_OUTPUT"}]},
  {"id":"new-1","type":"assistant","time":{"created":5},"content":[{"type":"text","text":"{\"verdict\":\"REVISED\"}"}]}
]`
	if err := os.WriteFile(afterPath, []byte(after), 0o644); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
printf '%s\n' "$*" >> "` + logPath + `"
method=""; path=""
for a in "$@"; do
  case "$a" in
    get|post|delete) method="$a" ;;
  esac
  case "$a" in
    /api/*) path="$a" ;;
  esac
done
case "$method $path" in
  "get /api/session/ses_child_1/message?order=asc&limit=200")
    if [ -f "` + sentPath + `" ]; then
      printf '{"data":'; cat "` + afterPath + `"; printf ',"cursor":{"next":null}}\n'
    else
      printf '%s' '{"data":[{"id":"old-1","type":"assistant","time":{"created":1},"content":[{"type":"text","text":"OLD_OUTPUT"}]}],"cursor":{"next":null}}'
      printf '\n'
    fi
    ;;
  "post /api/session/ses_child_1/prompt")
    : > "` + sentPath + `"
    printf '%s\n' '{"data":{}}'
    ;;
  "get /api/session/ses_child_1")
    printf '%s\n' '{"data":{"id":"ses_child_1","parentID":"ses_parent","outcome":"succeeded"}}'
    ;;
  *)
    printf 'unexpected call: %s %s\n' "$method" "$path" >&2
    exit 1
    ;;
esac
`
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	scriptPath = filepath.Join(binDir, "opencode")
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	code, stdout, stderr := callCLI(t, "resume", "-dir", projectDir, waitingID, "-parent-session", "ses_parent", "-feedback", "SENTINEL_CHILD_FEEDBACK")
	if code != 0 {
		t.Fatalf("child feedback exit = %d stderr=%q stdout=%s", code, stderr, stdout)
	}
	if !strings.HasPrefix(stdout, "status: waiting_human\n") || !strings.Contains(stdout, `{"verdict":"REVISED"}`) || !strings.Contains(stdout, "gate_round: 1\n") {
		t.Errorf("waiting report =\n%s", stdout)
	}
	calls, _ := os.ReadFile(logPath)
	if !strings.Contains(string(calls), "/api/session/ses_child_1/prompt") {
		t.Errorf("expected continue on existing session, calls=%s", calls)
	}
	if strings.Contains(string(calls), "/api/session\n") || strings.Contains(string(calls), "/api/session ") {
		t.Errorf("must not create a new session: %s", calls)
	}
	if strings.Contains(stderr, "SENTINEL_CHILD_FEEDBACK") {
		t.Errorf("stderr leaked feedback: %q", stderr)
	}
	rf := readRunFile(t, filepath.Join(projectDir, ".alurai", "runs", waitingID))
	if rf.Status != "waiting_human" {
		t.Errorf("status = %q", rf.Status)
	}
}

func TestResumeTimeoutFlagAndInvalidValues(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, cliHumanGateFlow)
	waitingID := createWaitingCLIRun(t, projectDir, createRunOptions{input: "IN"})
	_, countFile := installFakeOpenCodePATH(t, fakeSuccessAction())
	for _, args := range [][]string{
		{"resume", "-dir", projectDir, waitingID, "-timeout", "-1s", "-continue"},
		{"resume", "-dir", projectDir, waitingID, "-log-level", "trace", "-continue"},
	} {
		code, _, _ := callCLI(t, args...)
		if code != 2 {
			t.Errorf("args %v exit = %d, want 2", args, code)
		}
	}
	if fileCount(countFile) != 0 {
		t.Errorf("invalid flags spawned fake opencode")
	}
}

func TestWaitingHumanReportFailureWithError(t *testing.T) {
	res := engine.RunResult{
		RunID:    "run-1",
		FlowName: "feature",
		Status:   engine.StatusWaitingHuman,
		Steps:    []engine.StepRecord{{ID: "design", Status: engine.StatusSucceeded}},
	}
	got := formatRunReport(res, errors.New("run canceled"), "/p/.alurai/runs/run-1", false)
	if !strings.HasPrefix(got, "status: failed\n") || !strings.Contains(got, "error: run canceled\n") {
		t.Errorf("canceled waiting report =\n%s", got)
	}
}

func TestResumeFeedbackLeadingDashAndShellMetaLiteral(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, cliHumanGateFlow)
	waitingID := createWaitingCLIRun(t, projectDir, createRunOptions{input: "IN"})
	argvFile, _ := installFakeOpenCodePATH(t, `cat <<'EOF'
{"type":"step_start","sessionID":"ses_resume"}
{"type":"text","sessionID":"ses_resume","part":{"type":"text","text":"{\"verdict\":\"OK\"}"}}
{"type":"step_finish","sessionID":"ses_resume"}
EOF`)
	marker := filepath.Join(t.TempDir(), "must-not-exist")
	feedback := "-leading; $(touch " + marker + ") `echo hi` & \"quote\" 'single'"
	code, stdout, stderr := callCLI(t, "resume", "-dir", projectDir, "-feedback", feedback, waitingID)
	if code != 0 {
		t.Fatalf("exit = %d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if !strings.HasPrefix(stdout, "status: waiting_human\n") {
		t.Errorf("report =\n%s", stdout)
	}
	argv, err := os.ReadFile(argvFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(argv), feedback) {
		t.Errorf("feedback not passed as one literal argv element: %q", argv)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Errorf("shell metacharacters in feedback were executed")
	}
}

func TestResumeMultipleWaitingCandidatesGuidanceMentionsHumanActions(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, cliHumanGateFlow)
	first := createWaitingCLIRun(t, projectDir, createRunOptions{input: "A", parent: "ses_same"})
	second := createWaitingCLIRun(t, projectDir, createRunOptions{input: "B", parent: "ses_same"})
	_, countFile := installFakeOpenCodePATH(t, fakeSuccessAction())

	code, stdout, stderr := callCLI(t, "resume", "-dir", projectDir)
	if code != 1 {
		t.Fatalf("exit = %d stderr=%q stdout=%q", code, stderr, stdout)
	}
	for _, want := range []string{
		first,
		second,
		"choose one explicitly",
		"`-continue`",
		"`-feedback <text>`",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("candidate guidance missing %q:\n%s", want, stdout)
		}
	}
	if !strings.Contains(stderr, "multiple resumable runs") {
		t.Errorf("stderr = %q", stderr)
	}
	if fileCount(countFile) != 0 {
		t.Errorf("ambiguous waiting candidates spawned harness")
	}
}
