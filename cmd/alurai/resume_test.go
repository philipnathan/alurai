package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"alurai/internal/engine"
	"alurai/internal/flow"
	"alurai/internal/store/filerun"
)

const resumeCLIFlow = `version: 1
name: resume-cli
steps:
  - id: plan
    prompt: "Plan: {{ .Input }}"
  - id: implement
    prompt: "Implement: {{ .Steps.plan.Output }}"
  - id: review
    prompt: "Review: {{ .Steps.implement.Output }}"
`

type resumeCLIHarness struct {
	calls int
	fn    func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error)
}

func (h *resumeCLIHarness) Run(ctx context.Context, req engine.AgentRequest) (engine.AgentResult, error) {
	h.calls++
	if h.fn != nil {
		return h.fn(ctx, h.calls, req)
	}
	return engine.AgentResult{Output: "OK"}, nil
}

type createRunOptions struct {
	input       string
	parent      string
	save        bool
	timeout     time.Duration
	planOutput  string
	failMessage string
}

func createFailedCLIRun(t *testing.T, projectDir, yaml string, opts createRunOptions) string {
	t.Helper()
	if opts.planOutput == "" {
		opts.planOutput = "PLAN_OUTPUT"
	}
	if opts.failMessage == "" {
		opts.failMessage = "SENTINEL_HARNESS_DETAIL"
	}
	f, err := flow.Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("parse flow: %v", err)
	}
	store := filerun.New(projectDir)
	h := &resumeCLIHarness{fn: func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
		switch {
		case strings.HasPrefix(req.Prompt, "Plan:"):
			return engine.AgentResult{Output: opts.planOutput, SessionID: "ses_plan"}, nil
		case strings.HasPrefix(req.Prompt, "QA"):
			return engine.AgentResult{Output: `{"verdict":"pass"}`, SessionID: "ses_qa"}, nil
		default:
			return engine.AgentResult{ExitCode: 1}, errors.New(opts.failMessage)
		}
	}}
	runner, err := engine.NewRunner(h, store, nil)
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
	if err == nil || res.Status != engine.StatusFailed {
		t.Fatalf("createFailedCLIRun: status=%q err=%v, want failed", res.Status, err)
	}
	return res.RunID
}

func createSucceededCLIRun(t *testing.T, projectDir string) string {
	t.Helper()
	f, err := flow.Parse([]byte(resumeCLIFlow))
	if err != nil {
		t.Fatal(err)
	}
	h := &resumeCLIHarness{fn: func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
		return engine.AgentResult{Output: "OK", SessionID: "ses_ok"}, nil
	}}
	runner, _ := engine.NewRunner(h, filerun.New(projectDir), nil)
	res, err := runner.Run(context.Background(), f, engine.RunOptions{
		Dir: projectDir, Input: "done", FlowPath: filepath.Join(projectDir, ".alurai", "flow.yaml"),
	})
	if err != nil {
		t.Fatalf("createSucceededCLIRun: %v", err)
	}
	return res.RunID
}

func installFakeOpenCodePATH(t *testing.T, action string) (argvFile, countFile string) {
	t.Helper()
	binDir := t.TempDir()
	argvFile = filepath.Join(t.TempDir(), "opencode-argv")
	countFile = filepath.Join(t.TempDir(), "opencode-count")
	t.Setenv("OPENCODE_ARGV_FILE", argvFile)
	t.Setenv("OPENCODE_COUNT_FILE", countFile)
	script := "#!/bin/sh\n" +
		"line=\"\"\n" +
		"for a in \"$@\"; do line=\"$line[$a]\"; done\n" +
		"if [ -n \"$OPENCODE_ARGV_FILE\" ]; then printf '%s\\n' \"$line\" >> \"$OPENCODE_ARGV_FILE\"; fi\n" +
		"if [ -n \"$OPENCODE_COUNT_FILE\" ]; then printf 'x' >> \"$OPENCODE_COUNT_FILE\"; fi\n" +
		action + "\n"
	if err := os.WriteFile(filepath.Join(binDir, "opencode"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return argvFile, countFile
}

func fakeSuccessAction() string {
	return `cat <<'EOF'
{"type":"step_start","sessionID":"ses_resume"}
{"type":"text","sessionID":"ses_resume","part":{"type":"text","text":"RESUMED_OK"}}
{"type":"step_finish","sessionID":"ses_resume"}
EOF`
}

func fakeFailureAction() string {
	return `printf '%s\n' '{"type":"error","sessionID":"ses_fail","error":{"type":"provider.no-route","message":"Fake model"}}'
echo 'SENTINEL_STDERR_RESUME' >&2
exit 1`
}

func callCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func fileCount(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	return len(data)
}

func readRunMap(t *testing.T, projectDir, runID string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(projectDir, ".alurai", "runs", runID, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("run.json: %v", err)
	}
	return v
}

type checkJSON struct {
	Mode          string `json:"mode"`
	OK            bool   `json:"ok"`
	Reason        string `json:"reason"`
	SelectedRunID string `json:"selected_run_id"`
	Candidates    []struct {
		RunID           string `json:"run_id"`
		FlowName        string `json:"flow_name"`
		Status          string `json:"status"`
		LastStep        string `json:"last_step"`
		Progress        string `json:"progress"`
		UpdatedAt       string `json:"updated_at"`
		ParentSessionID string `json:"parent_session_id"`
	} `json:"candidates"`
}

func parseCheck(t *testing.T, stdout string) checkJSON {
	t.Helper()
	var c checkJSON
	if err := json.Unmarshal([]byte(stdout), &c); err != nil {
		t.Fatalf("check stdout is not JSON: %v\n%s", err, stdout)
	}
	return c
}

type fileSnapshot struct {
	mode    fs.FileMode
	modTime int64
	hash    string
}

func snapshotTree(t *testing.T, root string) map[string]fileSnapshot {
	t.Helper()
	out := map[string]fileSnapshot{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		snap := fileSnapshot{mode: info.Mode(), modTime: info.ModTime().UnixNano()}
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			snap.hash = hex.EncodeToString(sum[:])
		}
		rel, _ := filepath.Rel(root, path)
		out[rel] = snap
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestResumeFlagValidation(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, resumeCLIFlow)
	notDir := filepath.Join(t.TempDir(), "file.txt")
	if err := os.WriteFile(notDir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	missingDir := filepath.Join(t.TempDir(), "missing")
	cases := []struct {
		name     string
		args     []string
		wantPart string
	}{
		{"reject flow", []string{"resume", "-dir", projectDir, "-flow", "x"}, "-flow"},
		{"reject input", []string{"resume", "-dir", projectDir, "-input", "x"}, "-input"},
		{"unknown flag", []string{"resume", "-dir", projectDir, "--bogus"}, "bogus"},
		{"negative timeout", []string{"resume", "-dir", projectDir, "-timeout", "-1s"}, "-timeout"},
		{"invalid duration", []string{"resume", "-dir", projectDir, "-timeout", "ten"}, "timeout"},
		{"invalid log level", []string{"resume", "-dir", projectDir, "-log-level", "trace"}, "log level"},
		{"missing dir", []string{"resume", "-dir", missingDir}, "not found"},
		{"dir not directory", []string{"resume", "-dir", notDir}, "not a directory"},
		{"too many args", []string{"resume", "-dir", projectDir, "a", "b"}, "too many"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := callCLI(t, tc.args...)
			if code != 2 {
				t.Errorf("exit code = %d, want 2; stderr: %s", code, stderr)
			}
			if stdout != "" {
				t.Errorf("stdout must be empty, got %q", stdout)
			}
			if !strings.Contains(stderr, tc.wantPart) {
				t.Errorf("stderr %q missing %q", stderr, tc.wantPart)
			}
			assertNoRunsDir(t, projectDir)
		})
	}
}

func TestResumeNoCandidatesAndSucceededRejection(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, resumeCLIFlow)
	_, countFile := installFakeOpenCodePATH(t, fakeSuccessAction())

	code, stdout, stderr := callCLI(t, "resume", "-dir", projectDir)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "no resumable run") {
		t.Fatalf("no candidates exit/stdout/stderr = %d/%q/%q", code, stdout, stderr)
	}
	code, stdout, stderr = callCLI(t, "resume", "-check", "-dir", projectDir)
	if code != 1 || stderr != "" {
		t.Fatalf("check no candidates exit/stderr = %d/%q", code, stderr)
	}
	check := parseCheck(t, stdout)
	if check.Mode != "check" || check.OK || check.Reason != "no_resumable_run" || check.SelectedRunID != "" || len(check.Candidates) != 0 {
		t.Errorf("check output = %+v", check)
	}
	if fileCount(countFile) != 0 {
		t.Errorf("harness was spawned for check/empty project")
	}

	succeededID := createSucceededCLIRun(t, projectDir)
	runJSONPath := filepath.Join(projectDir, ".alurai", "runs", succeededID, "run.json")
	before, _ := os.ReadFile(runJSONPath)

	code, stdout, stderr = callCLI(t, "resume", "-check", "-dir", projectDir, succeededID)
	if code != 1 || stderr != "" {
		t.Fatalf("check succeeded exit/stderr = %d/%q", code, stderr)
	}
	check = parseCheck(t, stdout)
	if check.OK || check.Reason != "run_succeeded" || len(check.Candidates) != 1 || check.Candidates[0].RunID != succeededID {
		t.Errorf("check succeeded = %+v", check)
	}
	code, stdout, stderr = callCLI(t, "resume", "-dir", projectDir, succeededID)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "already succeeded") {
		t.Fatalf("resume succeeded exit/stdout/stderr = %d/%q/%q", code, stdout, stderr)
	}
	after, _ := os.ReadFile(runJSONPath)
	if string(before) != string(after) {
		t.Errorf("run.json changed on succeeded rejection")
	}
	if fileCount(countFile) != 0 {
		t.Errorf("harness spawned on rejected run")
	}
}

func TestResumeExplicitInvalidRunIDNeverAutoSelects(t *testing.T) {
	invalidIDs := []string{"", " ", "/abs", "a/b", "../evil", strings.Repeat("a", 129)}
	contexts := []struct {
		name       string
		candidates int
	}{
		{"zero candidates", 0},
		{"one candidate", 1},
		{"multiple candidates", 2},
	}
	for _, ctx := range contexts {
		t.Run(ctx.name, func(t *testing.T) {
			isolateGlobalConfig(t)
			projectDir, _ := setupProject(t, resumeCLIFlow)
			runIDs := make([]string, 0, ctx.candidates)
			for i := 0; i < ctx.candidates; i++ {
				runIDs = append(runIDs, createFailedCLIRun(t, projectDir, resumeCLIFlow, createRunOptions{
					input: fmt.Sprintf("SENTINEL_INPUT_%d", i),
				}))
			}
			_, countFile := installFakeOpenCodePATH(t, fakeSuccessAction())
			before := snapshotTree(t, projectDir)

			for _, id := range invalidIDs {
				code, stdout, stderr := callCLI(t, "resume", "-dir", projectDir, id)
				if code != 1 || stdout != "" || !strings.Contains(stderr, "invalid run id") {
					t.Errorf("resume run-id %q: exit/stdout/stderr = %d/%q/%q, want exit 1 invalid run id", id, code, stdout, stderr)
				}
				if strings.Contains(stderr, "SENTINEL") {
					t.Errorf("resume run-id %q leaked sentinel: %s", id, stderr)
				}
				code, stdout, stderr = callCLI(t, "resume", "-check", "-dir", projectDir, id)
				if code != 1 || stderr != "" {
					t.Errorf("check run-id %q: exit/stderr = %d/%q, want exit 1 with empty stderr", id, code, stderr)
				}
				check := parseCheck(t, stdout)
				if check.Mode != "check" || check.OK || check.Reason != "invalid_run_id" || check.SelectedRunID != "" || len(check.Candidates) != 0 {
					t.Errorf("check run-id %q output = %+v", id, check)
				}
				if strings.Contains(stdout, "SENTINEL") {
					t.Errorf("check run-id %q leaked sentinel: %s", id, stdout)
				}
			}
			if after := snapshotTree(t, projectDir); !reflect.DeepEqual(before, after) {
				t.Errorf("invalid run-id calls modified project files")
			}
			if fileCount(countFile) != 0 {
				t.Errorf("harness spawned for invalid run-id calls")
			}

			switch ctx.candidates {
			case 0:
				code, stdout, stderr := callCLI(t, "resume", "-dir", projectDir)
				if code != 1 || stdout != "" || !strings.Contains(stderr, "no resumable run") {
					t.Errorf("no-arg resume 0 candidates: exit/stdout/stderr = %d/%q/%q", code, stdout, stderr)
				}
				code, stdout, stderr = callCLI(t, "resume", "-check", "-dir", projectDir)
				if code != 1 || stderr != "" {
					t.Errorf("no-arg check 0 candidates: exit/stderr = %d/%q", code, stderr)
				}
				check := parseCheck(t, stdout)
				if check.OK || check.Reason != "no_resumable_run" {
					t.Errorf("no-arg check 0 candidates = %+v", check)
				}
			case 1:
				code, stdout, stderr := callCLI(t, "resume", "-check", "-dir", projectDir)
				if code != 0 || stderr != "" {
					t.Errorf("no-arg check 1 candidate: exit/stderr = %d/%q", code, stderr)
				}
				check := parseCheck(t, stdout)
				if !check.OK || check.SelectedRunID != runIDs[0] {
					t.Errorf("no-arg check 1 candidate = %+v", check)
				}
				code, stdout, stderr = callCLI(t, "resume", "-dir", projectDir)
				if code != 0 {
					t.Fatalf("no-arg resume 1 candidate exit=%d stdout=%s stderr=%s", code, stdout, stderr)
				}
				if got := extractRunID(t, stdout); got != runIDs[0] {
					t.Errorf("no-arg resume selected %q, want %q", got, runIDs[0])
				}
				if fileCount(countFile) == 0 {
					t.Errorf("no-arg resume 1 candidate spawned no harness")
				}
			default:
				code, stdout, stderr := callCLI(t, "resume", "-dir", projectDir)
				if code != 1 || !strings.Contains(stderr, "multiple resumable runs") {
					t.Errorf("no-arg resume >1 candidates: exit/stderr = %d/%q", code, stderr)
				}
				for _, id := range runIDs {
					if !strings.Contains(stdout, "run_id: "+id) {
						t.Errorf("no-arg multiple candidates list missing %q:\n%s", id, stdout)
					}
				}
				code, stdout, stderr = callCLI(t, "resume", "-check", "-dir", projectDir)
				if code != 1 || stderr != "" {
					t.Errorf("no-arg check >1 candidates: exit/stderr = %d/%q", code, stderr)
				}
				check := parseCheck(t, stdout)
				if check.OK || check.Reason != "multiple_candidates" || len(check.Candidates) != len(runIDs) {
					t.Errorf("no-arg check >1 candidates = %+v", check)
				}
				if fileCount(countFile) != 0 {
					t.Errorf("harness spawned for ambiguous no-arg resume")
				}
			}
		})
	}
}

func TestResumeSingleCandidateAutoAndCheckNoSideEffects(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, resumeCLIFlow)
	runID := createFailedCLIRun(t, projectDir, resumeCLIFlow, createRunOptions{input: "topic"})
	_, countFile := installFakeOpenCodePATH(t, fakeSuccessAction())

	before := snapshotTree(t, projectDir)
	code, stdout, stderr := callCLI(t, "resume", "-check", "-dir", projectDir)
	if code != 0 || stderr != "" {
		t.Fatalf("check single exit/stderr = %d/%q", code, stderr)
	}
	check := parseCheck(t, stdout)
	if !check.OK || check.SelectedRunID != runID || len(check.Candidates) != 1 ||
		check.Candidates[0].RunID != runID || check.Candidates[0].FlowName != "resume-cli" {
		t.Errorf("check single = %+v", check)
	}
	after := snapshotTree(t, projectDir)
	if !reflect.DeepEqual(before, after) {
		t.Errorf("check mode modified project files")
	}
	if fileCount(countFile) != 0 {
		t.Errorf("check mode spawned harness")
	}

	argvFile, resumeCountFile := installFakeOpenCodePATH(t, fakeSuccessAction())
	code, stdout, stderr = callCLI(t, "resume", "-dir", projectDir)
	if code != 0 {
		t.Fatalf("resume auto exit=%d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if got := extractRunID(t, stdout); got != runID {
		t.Errorf("resume run id = %q, want %q", got, runID)
	}
	runDir := filepath.Join(projectDir, ".alurai", "runs", runID)
	for _, want := range []string{
		"status: succeeded\n",
		"flow: resume-cli\n",
		"state: " + runDir + "/\n",
		"artifacts: core-only\n",
		"output:\nRESUMED_OK\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("report missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "not saved") {
		t.Errorf("report must not claim artifacts not saved:\n%s", stdout)
	}
	if !strings.Contains(stderr, "[2/3] implement ...\n") || !strings.Contains(stderr, "[3/3] review ...\n") ||
		strings.Contains(stderr, "[1/3] plan ...") {
		t.Errorf("resume progress stderr = %q", stderr)
	}
	if fileCount(resumeCountFile) != 2 {
		t.Errorf("resume harness calls = %d, want 2 (implement+review)", fileCount(resumeCountFile))
	}
	argv, _ := os.ReadFile(argvFile)
	if strings.Contains(string(argv), "Plan: topic") {
		t.Errorf("succeeded step was re-run:\n%s", argv)
	}
	if !strings.Contains(string(argv), "Implement: PLAN_OUTPUT") || !strings.Contains(string(argv), "Review: RESUMED_OK") {
		t.Errorf("resume prompts = %s", argv)
	}
	rf := readRunMap(t, projectDir, runID)
	if rf["status"] != "succeeded" || rf["resume_count"] != float64(1) {
		t.Errorf("run.json status/resume_count = %v/%v", rf["status"], rf["resume_count"])
	}
	steps := rf["steps"].([]any)
	if len(steps) != 4 {
		t.Errorf("run.json steps = %d, want 4", len(steps))
	}
	if _, err := os.Stat(filepath.Join(runDir, "02_implement.attempt-2.output.txt")); err != nil {
		t.Errorf("attempt 2 output file missing: %v", err)
	}
	for _, absent := range []string{"02_implement.attempt-2.prompt.txt", "02_implement.attempt-2.events.ndjson", "02_implement.attempt-2.stderr.txt", "alurai.log.jsonl"} {
		if _, err := os.Stat(filepath.Join(runDir, absent)); !os.IsNotExist(err) {
			t.Errorf("full artifact %s must not exist without -save-output: %v", absent, err)
		}
	}
}

func TestResumeMultipleCandidatesAndExplicitSelection(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, resumeCLIFlow)
	runA := createFailedCLIRun(t, projectDir, resumeCLIFlow, createRunOptions{input: "SENTINEL_INPUT_A"})
	runB := createFailedCLIRun(t, projectDir, resumeCLIFlow, createRunOptions{input: "SENTINEL_INPUT_B"})
	expectedOrder := []string{runA, runB}
	sort.Strings(expectedOrder)
	_, countFile := installFakeOpenCodePATH(t, fakeSuccessAction())

	code, stdout1, stderr1 := callCLI(t, "resume", "-dir", projectDir)
	if code != 1 {
		t.Fatalf("multiple exit=%d stdout=%s stderr=%s", code, stdout1, stderr1)
	}
	for _, id := range expectedOrder {
		if !strings.Contains(stdout1, "run_id: "+id) {
			t.Errorf("candidate list missing %q:\n%s", id, stdout1)
		}
	}
	for _, want := range []string{"flow: resume-cli", "status: failed", "last_step: implement", "progress: steps=2 next=implement", "updated_at:", "run-id"} {
		if !strings.Contains(stdout1, want) {
			t.Errorf("candidate list missing %q:\n%s", want, stdout1)
		}
	}
	if !strings.Contains(stderr1, "multiple resumable runs") {
		t.Errorf("stderr = %q", stderr1)
	}
	if strings.Contains(stdout1, "SENTINEL_INPUT") || strings.Contains(stdout1, "SENTINEL_HARNESS_DETAIL") || strings.Contains(stderr1, "SENTINEL") {
		t.Errorf("multiple candidate output leaked sensitive content:\nstdout:%s\nstderr:%s", stdout1, stderr1)
	}
	code2, stdout2, stderr2 := callCLI(t, "resume", "-dir", projectDir)
	if code2 != code || stdout2 != stdout1 || stderr2 != stderr1 {
		t.Errorf("multiple candidate output not deterministic")
	}
	if fileCount(countFile) != 0 {
		t.Errorf("harness spawned on ambiguous candidates")
	}
	if strings.Index(stdout1, "run_id: "+expectedOrder[0]) > strings.Index(stdout1, "run_id: "+expectedOrder[1]) {
		t.Errorf("candidates not sorted ascending by run_id:\n%s", stdout1)
	}

	code, stdout, stderr := callCLI(t, "resume", "-check", "-dir", projectDir)
	if code != 1 || stderr != "" {
		t.Fatalf("check multiple exit/stderr = %d/%q", code, stderr)
	}
	check := parseCheck(t, stdout)
	if check.OK || check.Reason != "multiple_candidates" || len(check.Candidates) != 2 {
		t.Errorf("check multiple = %+v", check)
	}
	if check.Candidates[0].RunID != expectedOrder[0] || check.Candidates[1].RunID != expectedOrder[1] {
		t.Errorf("check candidates order = %+v", check.Candidates)
	}
	if strings.Contains(stdout, "SENTINEL") {
		t.Errorf("check JSON leaked sentinel: %s", stdout)
	}

	explicitID := runA
	code, stdout, stderr = callCLI(t, "resume", "-check", "-dir", projectDir, explicitID)
	if code != 0 || stderr != "" {
		t.Fatalf("check explicit exit/stderr = %d/%q", code, stderr)
	}
	check = parseCheck(t, stdout)
	if !check.OK || check.SelectedRunID != explicitID || len(check.Candidates) != 1 || check.Candidates[0].RunID != explicitID {
		t.Errorf("check explicit = %+v", check)
	}

	code, stdout, stderr = callCLI(t, "resume", "-dir", projectDir, explicitID)
	if code != 0 {
		t.Fatalf("explicit resume exit=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	if got := extractRunID(t, stdout); got != explicitID {
		t.Errorf("explicit resume run id = %q, want %q", got, explicitID)
	}
	if readRunMap(t, projectDir, explicitID)["status"] != "succeeded" {
		t.Errorf("explicit run did not succeed")
	}
	if readRunMap(t, projectDir, runB)["status"] != "failed" {
		t.Errorf("other run must stay failed")
	}
	// Now a single candidate remains: auto selects runB.
	code, stdout, stderr = callCLI(t, "resume", "-check", "-dir", projectDir)
	if code != 0 || stderr != "" {
		t.Fatalf("check remaining single exit/stderr = %d/%q", code, stderr)
	}
	check = parseCheck(t, stdout)
	if !check.OK || check.SelectedRunID != runB {
		t.Errorf("remaining single check = %+v", check)
	}
}

func TestResumeParentSessionFilter(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, resumeCLIFlow)
	runA := createFailedCLIRun(t, projectDir, resumeCLIFlow, createRunOptions{input: "a", parent: "ses_a"})
	runB := createFailedCLIRun(t, projectDir, resumeCLIFlow, createRunOptions{input: "b", parent: "ses_b"})
	runNone := createFailedCLIRun(t, projectDir, resumeCLIFlow, createRunOptions{input: "c"})
	_, _ = runB, runNone

	code, stdout, stderr := callCLI(t, "resume", "-check", "-dir", projectDir, "-parent-session", "ses_a")
	if code != 0 || stderr != "" {
		t.Fatalf("filtered check exit/stderr = %d/%q", code, stderr)
	}
	check := parseCheck(t, stdout)
	if !check.OK || check.SelectedRunID != runA || len(check.Candidates) != 1 || check.Candidates[0].ParentSessionID != "ses_a" {
		t.Errorf("filtered check = %+v", check)
	}
	code, stdout, _ = callCLI(t, "resume", "-check", "-dir", projectDir, "-parent-session", "ses_missing")
	if code != 1 {
		t.Fatalf("check missing session exit=%d", code)
	}
	check = parseCheck(t, stdout)
	if check.OK || check.Reason != "no_resumable_run" {
		t.Errorf("missing session check = %+v", check)
	}
	code, stdout, _ = callCLI(t, "resume", "-check", "-dir", projectDir)
	if code != 1 {
		t.Fatalf("unfiltered check exit=%d", code)
	}
	check = parseCheck(t, stdout)
	if check.OK || check.Reason != "multiple_candidates" || len(check.Candidates) != 3 {
		t.Errorf("unfiltered check = %+v", check)
	}
	code, stdout, _ = callCLI(t, "resume", "-check", "-dir", projectDir, runB)
	if code != 0 {
		t.Fatalf("explicit check exit=%d", code)
	}
	check = parseCheck(t, stdout)
	if !check.OK || check.Candidates[0].ParentSessionID != "ses_b" {
		t.Errorf("explicit parent metadata = %+v", check)
	}
}

func TestResumeExplicitRejectionsActiveStaleLockAndCorruptState(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, resumeCLIFlow)
	otherProject, _ := setupProject(t, resumeCLIFlow)
	runID := createFailedCLIRun(t, projectDir, resumeCLIFlow, createRunOptions{input: "x"})
	runDir := filepath.Join(projectDir, ".alurai", "runs", runID)
	_, countFile := installFakeOpenCodePATH(t, fakeSuccessAction())

	code, stdout, stderr := callCLI(t, "resume", "-dir", projectDir, "missing-run")
	if code != 1 || stdout != "" || !strings.Contains(stderr, "not found in this project") {
		t.Errorf("missing explicit exit/stdout/stderr = %d/%q/%q", code, stdout, stderr)
	}
	code, stdout, stderr = callCLI(t, "resume", "-dir", projectDir, "../evil")
	if code != 1 || stdout != "" || !strings.Contains(stderr, "invalid run id") {
		t.Errorf("unsafe run id exit/stdout/stderr = %d/%q/%q", code, stdout, stderr)
	}
	code, stdout, stderr = callCLI(t, "resume", "-dir", otherProject, runID)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "not found") {
		t.Errorf("cross project exit/stdout/stderr = %d/%q/%q", code, stdout, stderr)
	}
	if fileCount(countFile) != 0 {
		t.Errorf("harness spawned on rejected explicit cases")
	}

	// Active lock (current test process PID) is rejected without changes.
	lockPath := filepath.Join(runDir, "lock")
	if err := os.WriteFile(lockPath, []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}
	runBefore, _ := os.ReadFile(filepath.Join(runDir, "run.json"))
	code, stdout, stderr = callCLI(t, "resume", "-dir", projectDir, runID)
	if code != 1 || stdout != "" || !strings.Contains(stderr, fmt.Sprintf("locked by process %d", os.Getpid())) {
		t.Errorf("active lock exit/stdout/stderr = %d/%q/%q", code, stdout, stderr)
	}
	runAfter, _ := os.ReadFile(filepath.Join(runDir, "run.json"))
	if string(runBefore) != string(runAfter) {
		t.Errorf("run.json changed on active lock")
	}
	lockAfter, _ := os.ReadFile(lockPath)
	if !strings.Contains(string(lockAfter), fmt.Sprintf("%d", os.Getpid())) {
		t.Errorf("active lock modified: %q", lockAfter)
	}
	if fileCount(countFile) != 0 {
		t.Errorf("harness spawned on active lock")
	}

	// Stale lock (dead PID) is cleaned and resume succeeds.
	if err := os.WriteFile(lockPath, []byte("999999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = callCLI(t, "resume", "-dir", projectDir, runID)
	if code != 0 {
		t.Fatalf("stale lock resume exit=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	lockContent, _ := os.ReadFile(lockPath)
	if len(lockContent) != 0 {
		t.Errorf("lock not released after resume: %q", lockContent)
	}

	corruptCases := []struct {
		name     string
		wantPart string
		breakRun func(t *testing.T, runDir string)
	}{
		{
			name: "missing run.json", wantPart: "run.json",
			breakRun: func(t *testing.T, runDir string) {
				if err := os.Remove(filepath.Join(runDir, "run.json")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "invalid run.json", wantPart: "invalid run.json",
			breakRun: func(t *testing.T, runDir string) {
				if err := os.WriteFile(filepath.Join(runDir, "run.json"), []byte("{oops"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "missing flow snapshot", wantPart: "flow snapshot",
			breakRun: func(t *testing.T, runDir string) {
				if err := os.Remove(filepath.Join(runDir, "flow.yaml")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "missing output", wantPart: "output file 01_plan.output.txt",
			breakRun: func(t *testing.T, runDir string) {
				if err := os.Remove(filepath.Join(runDir, "01_plan.output.txt")); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tc := range corruptCases {
		t.Run(tc.name, func(t *testing.T) {
			isolateGlobalConfig(t)
			proj, _ := setupProject(t, resumeCLIFlow)
			id := createFailedCLIRun(t, proj, resumeCLIFlow, createRunOptions{input: "x"})
			rd := filepath.Join(proj, ".alurai", "runs", id)
			tc.breakRun(t, rd)
			localCount := filepath.Join(t.TempDir(), "count")
			installFakeOpenCodePATH(t, "touch \""+localCount+"\"\n"+fakeSuccessAction())
			code, stdout, stderr := callCLI(t, "resume", "-dir", proj, id)
			if code != 1 || stdout != "" || !strings.Contains(stderr, tc.wantPart) {
				t.Errorf("corrupt resume exit/stdout/stderr = %d/%q/%q, want part %q", code, stdout, stderr, tc.wantPart)
			}
			if strings.Contains(stderr, "SENTINEL") {
				t.Errorf("corrupt error leaked sentinel: %s", stderr)
			}
			if _, err := os.Stat(localCount); !os.IsNotExist(err) {
				t.Errorf("harness spawned for corrupt state")
			}
		})
	}
}

func TestResumeAcceptsInterruptedStatusWithStaleLock(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, resumeCLIFlow)
	id := createFailedCLIRun(t, projectDir, resumeCLIFlow, createRunOptions{input: "x"})
	runDir := filepath.Join(projectDir, ".alurai", "runs", id)
	raw, err := os.ReadFile(filepath.Join(runDir, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]any
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	state["status"] = "interrupted"
	modified, _ := json.MarshalIndent(state, "", "  ")
	if err := os.WriteFile(filepath.Join(runDir, "run.json"), append(modified, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "lock"), []byte("999999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, countFile := installFakeOpenCodePATH(t, fakeSuccessAction())
	code, stdout, stderr := callCLI(t, "resume", "-dir", projectDir, id)
	if code != 0 {
		t.Fatalf("interrupted resume exit=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	rf := readRunMap(t, projectDir, id)
	if rf["status"] != "succeeded" || rf["resume_count"] != float64(1) {
		t.Errorf("interrupted resume run.json status/resume_count = %v/%v", rf["status"], rf["resume_count"])
	}
	if fileCount(countFile) == 0 {
		t.Errorf("interrupted resume did not spawn harness")
	}
}

func TestResumeSaveOutputCombinations(t *testing.T) {
	isolateGlobalConfig(t)
	_, _ = installFakeOpenCodePATH(t, fakeSuccessAction())

	t.Run("core-to-core stays core only", func(t *testing.T) {
		projectDir, _ := setupProject(t, resumeCLIFlow)
		id := createFailedCLIRun(t, projectDir, resumeCLIFlow, createRunOptions{input: "x", save: false})
		code, stdout, stderr := callCLI(t, "resume", "-dir", projectDir, id)
		if code != 0 {
			t.Fatalf("resume exit=%d stderr=%s", code, stderr)
		}
		runDir := filepath.Join(projectDir, ".alurai", "runs", id)
		if !strings.Contains(stdout, "artifacts: core-only\n") || !strings.Contains(stdout, "state: "+runDir+"/\n") {
			t.Errorf("report = %s", stdout)
		}
		for _, absent := range []string{"alurai.log.jsonl", "02_implement.attempt-2.prompt.txt", "02_implement.attempt-2.events.ndjson", "02_implement.attempt-2.stderr.txt"} {
			if _, err := os.Stat(filepath.Join(runDir, absent)); !os.IsNotExist(err) {
				t.Errorf("%s must not exist for core-only resume: %v", absent, err)
			}
		}
		if rf := readRunMap(t, projectDir, id); rf["save_output"] != false {
			t.Errorf("save_output = %v, want false", rf["save_output"])
		}
	})

	t.Run("resume enables full artifacts", func(t *testing.T) {
		projectDir, _ := setupProject(t, resumeCLIFlow)
		id := createFailedCLIRun(t, projectDir, resumeCLIFlow, createRunOptions{input: "x", save: false})
		code, stdout, stderr := callCLI(t, "resume", "-dir", projectDir, "-save-output", id)
		if code != 0 {
			t.Fatalf("resume exit=%d stderr=%s", code, stderr)
		}
		runDir := filepath.Join(projectDir, ".alurai", "runs", id)
		if !strings.Contains(stdout, "artifacts: "+runDir+"/\n") {
			t.Errorf("report = %s", stdout)
		}
		for _, want := range []string{
			"alurai.log.jsonl",
			"02_implement.attempt-2.prompt.txt", "02_implement.attempt-2.output.txt",
			"02_implement.attempt-2.events.ndjson", "02_implement.attempt-2.stderr.txt",
		} {
			if _, err := os.Stat(filepath.Join(runDir, want)); err != nil {
				t.Errorf("artifact %s missing: %v", want, err)
			}
		}
		// Old failed attempt was created without save-output; no prompt file.
		if _, err := os.Stat(filepath.Join(runDir, "02_implement.prompt.txt")); !os.IsNotExist(err) {
			t.Errorf("old attempt prompt should not exist: %v", err)
		}
		if rf := readRunMap(t, projectDir, id); rf["save_output"] != true {
			t.Errorf("save_output = %v, want true", rf["save_output"])
		}
	})

	t.Run("stored save-output preserved", func(t *testing.T) {
		projectDir, _ := setupProject(t, resumeCLIFlow)
		id := createFailedCLIRun(t, projectDir, resumeCLIFlow, createRunOptions{input: "x", save: true})
		runDir := filepath.Join(projectDir, ".alurai", "runs", id)
		if _, err := os.Stat(filepath.Join(runDir, "02_implement.prompt.txt")); err != nil {
			t.Fatalf("initial failed attempt prompt missing: %v", err)
		}
		code, stdout, stderr := callCLI(t, "resume", "-dir", projectDir, id)
		if code != 0 {
			t.Fatalf("resume exit=%d stderr=%s", code, stderr)
		}
		if !strings.Contains(stdout, "artifacts: "+runDir+"/\n") {
			t.Errorf("report = %s", stdout)
		}
		for _, want := range []string{
			"alurai.log.jsonl",
			"02_implement.attempt-2.prompt.txt", "02_implement.attempt-2.output.txt",
			"02_implement.attempt-2.events.ndjson", "02_implement.attempt-2.stderr.txt",
		} {
			if _, err := os.Stat(filepath.Join(runDir, want)); err != nil {
				t.Errorf("artifact %s missing: %v", want, err)
			}
		}
		if rf := readRunMap(t, projectDir, id); rf["save_output"] != true {
			t.Errorf("save_output = %v, want true", rf["save_output"])
		}
	})
}

func TestResumeTimeoutLogPrivacyAndParentMode(t *testing.T) {
	isolateGlobalConfig(t)

	t.Run("timeout override stored", func(t *testing.T) {
		_, _ = installFakeOpenCodePATH(t, fakeSuccessAction())
		projectDir, _ := setupProject(t, resumeCLIFlow)
		id := createFailedCLIRun(t, projectDir, resumeCLIFlow, createRunOptions{input: "x", timeout: 10 * time.Second})
		if got := readRunMap(t, projectDir, id)["timeout"]; got != "10s" {
			t.Fatalf("initial timeout = %v", got)
		}
		code, _, stderr := callCLI(t, "resume", "-dir", projectDir, "-timeout", "2s", id)
		if code != 0 {
			t.Fatalf("resume timeout exit=%d stderr=%s", code, stderr)
		}
		if got := readRunMap(t, projectDir, id)["timeout"]; got != "2s" {
			t.Errorf("override timeout = %v, want 2s", got)
		}
		id2 := createFailedCLIRun(t, projectDir, resumeCLIFlow, createRunOptions{input: "y", timeout: 10 * time.Second})
		code, _, stderr = callCLI(t, "resume", "-dir", projectDir, "-timeout", "0", id2)
		if code != 0 {
			t.Fatalf("resume zero timeout exit=%d stderr=%s", code, stderr)
		}
		if got := readRunMap(t, projectDir, id2)["timeout"]; got != "0s" {
			t.Errorf("zero override timeout = %v, want 0s", got)
		}
	})

	t.Run("debug log is metadata only", func(t *testing.T) {
		projectDir, _ := setupProject(t, resumeCLIFlow)
		id := createFailedCLIRun(t, projectDir, resumeCLIFlow, createRunOptions{
			input: "SENTINEL_INPUT_RESUME", planOutput: "SENTINEL_PLAN_OUTPUT_RESUME",
		})
		installFakeOpenCodePATH(t, `cat <<'EOF'
{"type":"step_start","sessionID":"ses_resume"}
{"type":"text","sessionID":"ses_resume","part":{"type":"text","text":"SENTINEL_RESUMED_OUTPUT"}}
{"type":"step_finish","sessionID":"ses_resume"}
EOF`)
		code, _, stderr := callCLI(t, "resume", "-dir", projectDir, "-log-level", "debug", "-save-output", id)
		if code != 0 {
			t.Fatalf("resume debug exit=%d stderr=%s", code, stderr)
		}
		logPath := filepath.Join(projectDir, ".alurai", "runs", id, "alurai.log.jsonl")
		raw, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Errorf("log line not JSON: %v (%q)", err, line)
			}
		}
		for _, sentinel := range []string{
			"SENTINEL_INPUT_RESUME", "SENTINEL_PLAN_OUTPUT_RESUME", "SENTINEL_RESUMED_OUTPUT",
			"SENTINEL_HARNESS_DETAIL", "Plan:", "Implement:", "Review:",
		} {
			if strings.Contains(string(raw), sentinel) {
				t.Errorf("log leaks %q:\n%s", sentinel, raw)
			}
		}
		if !strings.Contains(string(raw), "resume started") || !strings.Contains(string(raw), "resume finished") {
			t.Errorf("log missing resume metadata events:\n%s", raw)
		}
		if strings.Contains(stderr, "SENTINEL") {
			t.Errorf("stderr leaked sentinel: %s", stderr)
		}
	})

	t.Run("terminal mode and stored parent preserved", func(t *testing.T) {
		projectDir, _ := setupProject(t, resumeCLIFlow)
		id := createFailedCLIRun(t, projectDir, resumeCLIFlow, createRunOptions{input: "x", parent: "ses_stored"})
		argvFile, _ := installFakeOpenCodePATH(t, fakeSuccessAction())
		code, stdout, stderr := callCLI(t, "resume", "-dir", projectDir, id)
		if code != 0 {
			t.Fatalf("terminal resume exit=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		argv, _ := os.ReadFile(argvFile)
		if !strings.Contains(string(argv), "[run]") || strings.Contains(string(argv), "[api]") {
			t.Errorf("terminal resume argv = %s", argv)
		}
		rf := readRunMap(t, projectDir, id)
		if rf["parent_session_id"] != "ses_stored" {
			t.Errorf("stored parent_session_id = %v, want ses_stored", rf["parent_session_id"])
		}
	})

	t.Run("parent-session selects child mode without overwriting stored parent", func(t *testing.T) {
		projectDir, _ := setupProject(t, resumeCLIFlow)
		id := createFailedCLIRun(t, projectDir, resumeCLIFlow, createRunOptions{input: "x", parent: "ses_orig"})
		argvFile, _ := installFakeOpenCodePATH(t, `if [ "$1" = "api" ]; then echo 'api failed' >&2; exit 1; fi
`+fakeSuccessAction())
		code, stdout, _ := callCLI(t, "resume", "-dir", projectDir, "-parent-session", "ses_new", id)
		if code != 1 {
			t.Fatalf("child mode fake failure exit=%d stdout=%s", code, stdout)
		}
		argv, _ := os.ReadFile(argvFile)
		if !strings.Contains(string(argv), "[api]") || strings.Contains(string(argv), "[run]") {
			t.Errorf("child mode argv = %s, want api call", argv)
		}
		rf := readRunMap(t, projectDir, id)
		if rf["parent_session_id"] != "ses_orig" {
			t.Errorf("stored parent_session_id overwritten: %v", rf["parent_session_id"])
		}
	})
}

func TestResumeFailureReportDetailOnlyWhenLogExists(t *testing.T) {
	isolateGlobalConfig(t)
	_, _ = installFakeOpenCodePATH(t, fakeFailureAction())

	t.Run("core only failure has no detail line", func(t *testing.T) {
		projectDir, _ := setupProject(t, resumeCLIFlow)
		id := createFailedCLIRun(t, projectDir, resumeCLIFlow, createRunOptions{input: "x", save: false})
		code, stdout, stderr := callCLI(t, "resume", "-dir", projectDir, id)
		if code != 1 {
			t.Fatalf("resume failed exit=%d", code)
		}
		runDir := filepath.Join(projectDir, ".alurai", "runs", id)
		for _, want := range []string{
			"status: failed\n",
			"state: " + runDir + "/\n",
			"artifacts: core-only\n",
			"failed_step: implement\n",
		} {
			if !strings.Contains(stdout, want) {
				t.Errorf("failure report missing %q:\n%s", want, stdout)
			}
		}
		if strings.Contains(stderr, "detail:") {
			t.Errorf("detail line must only appear when log exists: %q", stderr)
		}
		if _, err := os.Stat(filepath.Join(runDir, "alurai.log.jsonl")); !os.IsNotExist(err) {
			t.Errorf("log file must not exist: %v", err)
		}
	})

	t.Run("save-output failure shows detail line", func(t *testing.T) {
		projectDir, _ := setupProject(t, resumeCLIFlow)
		id := createFailedCLIRun(t, projectDir, resumeCLIFlow, createRunOptions{input: "x", save: true})
		code, stdout, stderr := callCLI(t, "resume", "-dir", projectDir, id)
		if code != 1 {
			t.Fatalf("resume failed exit=%d", code)
		}
		runDir := filepath.Join(projectDir, ".alurai", "runs", id)
		logPath := filepath.Join(runDir, "alurai.log.jsonl")
		if _, err := os.Stat(logPath); err != nil {
			t.Fatalf("log missing: %v", err)
		}
		if !strings.Contains(stdout, "artifacts: "+runDir+"/\n") {
			t.Errorf("failure report = %s", stdout)
		}
		if !strings.Contains(stderr, "detail: "+logPath+"\n") {
			t.Errorf("stderr missing detail line: %q", stderr)
		}
	})
}

// unused import guard for sort/sha usage across test files.
var _ = sort.Strings
