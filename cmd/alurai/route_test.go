package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const cliLoopFlow = `version: 1
name: loop-cli
steps:
  - id: implement
    prompt: "IMPL {{- if .Loop.From }} rework={{ .Loop.Round }} fb={{ .Loop.Outcome.feedback }}{{ else }} fresh {{ .Input }}{{ end }}"
  - id: qa
    prompt: "QA_PROMPT {{ .Steps.implement.Output }}"
    output:
      format: json
      schema:
        required: [verdict, feedback]
        properties:
          verdict:
            type: string
            enum: [pass, changes_requested]
          feedback:
            type: string
          note:
            type: string
    route:
      - when: { verdict: changes_requested }
        goto: implement
        max_rounds: 2
  - id: final
    prompt: "FINAL_PROMPT {{ .Steps.qa.JSON.verdict }}"
`

func cliLoopFakeScript(marker string, alwaysReject bool) string {
	qaBranch := `    count_file="$marker.qa_count"
    n=0
    if [ -f "$count_file" ]; then n=$(cat "$count_file"); fi
    n=$((n + 1))
    printf '%s' "$n" > "$count_file"
    if [ "$n" -eq 1 ]; then
cat <<'EOF'
{"type":"step_start","sessionID":"ses_qa1"}
{"type":"text","sessionID":"ses_qa1","part":{"type":"text","text":"{\"verdict\":\"changes_requested\",\"feedback\":\"SENTINEL_FEEDBACK_CLI\",\"note\":\"SENTINEL_NOTE_CLI\"}"}}
{"type":"step_finish","sessionID":"ses_qa1"}
EOF
    else
cat <<'EOF'
{"type":"step_start","sessionID":"ses_qa2"}
{"type":"text","sessionID":"ses_qa2","part":{"type":"text","text":"{\"verdict\":\"pass\",\"feedback\":\"ok\"}"}}
{"type":"step_finish","sessionID":"ses_qa2"}
EOF
    fi`
	if alwaysReject {
		qaBranch = `    count_file="$marker.qa_count"
    n=0
    if [ -f "$count_file" ]; then n=$(cat "$count_file"); fi
    n=$((n + 1))
    printf '%s' "$n" > "$count_file"
cat <<'EOF'
{"type":"step_start","sessionID":"ses_qa_reject"}
{"type":"text","sessionID":"ses_qa_reject","part":{"type":"text","text":"{\"verdict\":\"changes_requested\",\"feedback\":\"SENTINEL_FEEDBACK_CLI\",\"note\":\"SENTINEL_NOTE_CLI\"}"}}
{"type":"step_finish","sessionID":"ses_qa_reject"}
EOF`
	}
	script := `marker="__MARKER__"
prompt=""
for arg in "$@"; do prompt="$arg"; done
printf '%s\n---\n' "$prompt" >> "$marker"
case "$prompt" in
  IMPL*fresh*)
cat <<'EOF'
{"type":"step_start","sessionID":"ses_impl1"}
{"type":"text","sessionID":"ses_impl1","part":{"type":"text","text":"IMPLEMENT_FRESH"}}
{"type":"step_finish","sessionID":"ses_impl1"}
EOF
    ;;
  IMPL*rework*)
cat <<'EOF'
{"type":"step_start","sessionID":"ses_impl2"}
{"type":"text","sessionID":"ses_impl2","part":{"type":"text","text":"IMPLEMENT_REWORK"}}
{"type":"step_finish","sessionID":"ses_impl2"}
EOF
    ;;
  QA_PROMPT*)
__QA_BRANCH__
    ;;
  FINAL_PROMPT*)
cat <<'EOF'
{"type":"step_start","sessionID":"ses_final"}
{"type":"text","sessionID":"ses_final","part":{"type":"text","text":"FINAL_OK"}}
{"type":"step_finish","sessionID":"ses_final"}
EOF
    ;;
  *)
echo "unexpected prompt: $prompt" >&2
exit 1
    ;;
esac
`
	script = strings.ReplaceAll(script, "__MARKER__", marker)
	return strings.ReplaceAll(script, "__QA_BRANCH__", qaBranch)
}

func installFakeOpenCode(t *testing.T, body string) (binDir, marker string) {
	t.Helper()
	marker = filepath.Join(t.TempDir(), "called.txt")
	script := writeFakeOpenCode(t, "echo called >> \""+marker+"\"\n"+body)
	binDir = filepath.Dir(script)
	if err := os.Rename(script, filepath.Join(binDir, "opencode")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return binDir, marker
}

func TestValidateLoopFlowIsOffline(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, cliLoopFlow)
	_, marker := installFakeOpenCode(t, "exit 0\n")
	t.Chdir(projectDir)

	var stdout, stderr bytes.Buffer
	code := run([]string{"validate"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	if got, want := stdout.String(), "OK: \"loop-cli\", 3 steps\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr must be empty: %q", stderr.String())
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("validate invoked fake opencode: marker stat err = %v", err)
	}
	assertNoRunsDir(t, projectDir)
}

func TestValidateLoopFlowInvalidIsOfflineAndSafe(t *testing.T) {
	cases := []struct {
		name       string
		flow       string
		wantParts  []string
		forbidPart string
	}{
		{
			name: "invalid route goto",
			flow: `version: 1
name: bad-route
steps:
  - id: implement
    prompt: "IMPL"
  - id: qa
    prompt: "QA"
    output:
      format: json
      schema:
        required: [verdict, feedback]
        properties:
          verdict:
            type: string
            enum: [pass, changes_requested]
          feedback:
            type: string
    route:
      - when: { verdict: changes_requested }
        goto: missing
        max_rounds: 1
`,
			wantParts:  []string{`step #2 "qa"`, "route[0].goto", "unknown step", "line ", "column "},
			forbidPart: "SENTINEL_FEEDBACK_CLI",
		},
		{
			name: "unguarded loop access",
			flow: `version: 1
name: bad-loop
steps:
  - id: implement
    prompt: "Rework: {{ .Loop.Outcome.feedback }}"
  - id: qa
    prompt: "QA"
    output:
      format: json
      schema:
        required: [verdict, feedback]
        properties:
          verdict:
            type: string
            enum: [pass, changes_requested]
          feedback:
            type: string
    route:
      - when: { verdict: changes_requested }
        goto: implement
        max_rounds: 1
`,
			wantParts:  []string{`step #1 "implement"`, "failed to render prompt"},
			forbidPart: "SENTINEL_FEEDBACK_CLI",
		},
		{
			name: "route error precedes file read",
			flow: `version: 1
name: route-before-file
steps:
  - id: first
    prompt: 'Use {{ .File "missing-file.txt" }}'
  - id: qa
    prompt: "QA"
    output:
      format: json
      schema:
        required: [verdict]
        properties:
          verdict:
            type: string
    route:
      - when: { verdict: pass }
        goto: missing
        max_rounds: 1
`,
			wantParts:  []string{`step #2 "qa"`, "route[0].goto"},
			forbidPart: "missing-file.txt",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateGlobalConfig(t)
			projectDir, _ := setupProject(t, tc.flow)
			_, marker := installFakeOpenCode(t, "exit 1\n")
			t.Chdir(projectDir)

			var stdout, stderr bytes.Buffer
			code := run([]string{"validate"}, &stdout, &stderr)
			if code != 1 {
				t.Fatalf("exit code = %d, want 1; stderr: %s", code, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout must be empty, got %q", stdout.String())
			}
			for _, want := range tc.wantParts {
				if !strings.Contains(stderr.String(), want) {
					t.Errorf("stderr %q does not contain %q", stderr.String(), want)
				}
			}
			if tc.forbidPart != "" && strings.Contains(stderr.String(), tc.forbidPart) {
				t.Errorf("stderr leaks %q: %s", tc.forbidPart, stderr.String())
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Errorf("validate invoked fake opencode: marker stat err = %v", err)
			}
			assertNoRunsDir(t, projectDir)
		})
	}
}

func TestRunLoopSuccessEndToEnd(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, flowBytes := setupProject(t, cliLoopFlow)
	marker := filepath.Join(t.TempDir(), "prompts.txt")
	script := writeFakeOpenCode(t, cliLoopFakeScript(marker, false))

	var stdout, stderr bytes.Buffer
	code := run([]string{"run", "-input", "task", "-dir", projectDir, "-bin", script, "-save-output"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	runID := extractRunID(t, stdout.String())
	artifactsDir := filepath.Join(projectDir, ".alurai", "runs", runID)
	wantReport := "status: succeeded\n" +
		"run_id: " + runID + "\n" +
		"flow: loop-cli\n" +
		"steps: implement=succeeded, qa=succeeded, implement=succeeded, qa=succeeded, final=succeeded\n" +
		"state: " + artifactsDir + "/\n" +
		"artifacts: " + artifactsDir + "/\n" +
		"output:\n" +
		"FINAL_OK\n"
	if stdout.String() != wantReport {
		t.Errorf("report:\ngot:\n%s\nwant:\n%s", stdout.String(), wantReport)
	}
	if strings.Contains(stdout.String(), "SENTINEL_FEEDBACK_CLI") || strings.Contains(stdout.String(), "SENTINEL_NOTE_CLI") {
		t.Errorf("report leaks sentinel: %s", stdout.String())
	}
	wantStderr := "[1/3] implement ...\n[2/3] qa ...\n[1/3] implement ...\n[2/3] qa ...\n[3/3] final ...\n"
	if stderr.String() != wantStderr {
		t.Errorf("stderr = %q, want %q", stderr.String(), wantStderr)
	}
	if strings.Contains(stderr.String(), "SENTINEL") {
		t.Errorf("stderr leaks sentinel: %s", stderr.String())
	}

	// Per-attempt artifacts: attempt 1 uses the original names, attempt 2 uses
	// the attempt-2 suffix and neither overwrites the other.
	artifacts := map[string]string{
		"01_implement.prompt.txt":           "IMPL fresh task",
		"01_implement.output.txt":           "IMPLEMENT_FRESH",
		"02_qa.prompt.txt":                  "QA_PROMPT IMPLEMENT_FRESH",
		"02_qa.attempt-2.prompt.txt":        "QA_PROMPT IMPLEMENT_REWORK",
		"03_final.prompt.txt":               "FINAL_PROMPT pass",
		"03_final.output.txt":               "FINAL_OK",
		"01_implement.attempt-2.output.txt": "IMPLEMENT_REWORK",
	}
	for name, want := range artifacts {
		got, err := os.ReadFile(filepath.Join(artifactsDir, name))
		if err != nil {
			t.Errorf("artifact %s missing: %v", name, err)
			continue
		}
		if strings.TrimSpace(string(got)) != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	reworkPrompt, err := os.ReadFile(filepath.Join(artifactsDir, "01_implement.attempt-2.prompt.txt"))
	if err != nil {
		t.Fatalf("read rework prompt: %v", err)
	}
	if !strings.Contains(string(reworkPrompt), "rework=1") || !strings.Contains(string(reworkPrompt), "SENTINEL_FEEDBACK_CLI") {
		t.Errorf("rework prompt = %q, want loop context and feedback", reworkPrompt)
	}
	firstQAOutput, err := os.ReadFile(filepath.Join(artifactsDir, "02_qa.output.txt"))
	if err != nil {
		t.Fatalf("read first QA output: %v", err)
	}
	if !strings.Contains(string(firstQAOutput), "SENTINEL_FEEDBACK_CLI") {
		t.Errorf("QA output artifact = %q, want raw output preserved", firstQAOutput)
	}
	for _, name := range []string{
		"01_implement.attempt-3.prompt.txt",
		"02_qa.attempt-3.prompt.txt",
		"03_final.attempt-2.prompt.txt",
	} {
		if _, err := os.Stat(filepath.Join(artifactsDir, name)); !os.IsNotExist(err) {
			t.Errorf("unexpected artifact %s exists: %v", name, err)
		}
	}

	// run.json records one entry per attempt with additive loop metadata.
	rf := readRunFile(t, artifactsDir)
	if rf.Version != 1 || rf.Status != "succeeded" || rf.Error != "" {
		t.Errorf("run.json header = version %d status %q error %q", rf.Version, rf.Status, rf.Error)
	}
	wantSteps := []struct {
		id        string
		index     int
		attempt   int
		loopFrom  string
		loopRound int
		prompt    string
	}{
		{"implement", 1, 1, "", 0, "01_implement.prompt.txt"},
		{"qa", 2, 1, "", 0, "02_qa.prompt.txt"},
		{"implement", 1, 2, "qa", 1, "01_implement.attempt-2.prompt.txt"},
		{"qa", 2, 2, "qa", 1, "02_qa.attempt-2.prompt.txt"},
		{"final", 3, 1, "qa", 1, "03_final.prompt.txt"},
	}
	if len(rf.Steps) != len(wantSteps) {
		t.Fatalf("run.json steps = %d, want %d", len(rf.Steps), len(wantSteps))
	}
	for i, want := range wantSteps {
		got := rf.Steps[i]
		if got.ID != want.id || got.Index != want.index || got.Attempt != want.attempt ||
			got.LoopFrom != want.loopFrom || got.LoopRound != want.loopRound ||
			got.Attempts != 1 || got.PromptFile != want.prompt || got.Status != "succeeded" {
			t.Errorf("run.json step[%d] = %+v, want %+v", i, got, want)
		}
	}
	snapshot, err := os.ReadFile(filepath.Join(artifactsDir, "flow.yaml"))
	if err != nil {
		t.Fatalf("read flow.yaml snapshot: %v", err)
	}
	if string(snapshot) != string(flowBytes) {
		t.Errorf("flow.yaml snapshot is not the raw flow bytes")
	}

	// Log contains attempt/route metadata but no sentinel values.
	records, rawLog := readJSONLog(t, filepath.Join(artifactsDir, "alurai.log.jsonl"))
	if strings.Contains(rawLog, "SENTINEL_FEEDBACK_CLI") || strings.Contains(rawLog, "SENTINEL_NOTE_CLI") {
		t.Errorf("log leaks sentinel")
	}
	selected := logsWith(t, records, "msg", "route selected")
	if len(selected) != 1 {
		t.Fatalf("route selected logs = %d, want 1", len(selected))
	}
	sel := selected[0]
	if sel["step_id"] != "qa" || sel["step_index"] != float64(2) || sel["attempt"] != float64(1) ||
		sel["route_index"] != float64(1) || sel["target"] != "implement" || sel["round"] != float64(1) ||
		sel["max_rounds"] != float64(2) || sel["loop_from"] != "" || sel["loop_round"] != float64(0) {
		t.Errorf("route selected log = %v", sel)
	}
	finished := logsWith(t, records, "msg", "step finished")
	if len(finished) != 5 {
		t.Fatalf("step finished logs = %d, want 5", len(finished))
	}
	for i, rec := range finished {
		if _, ok := rec["attempt"]; !ok {
			t.Errorf("step finished[%d] missing attempt metadata: %v", i, rec)
		}
		if _, ok := rec["loop_from"]; !ok {
			t.Errorf("step finished[%d] missing loop_from metadata: %v", i, rec)
		}
		if _, ok := rec["loop_round"]; !ok {
			t.Errorf("step finished[%d] missing loop_round metadata: %v", i, rec)
		}
	}
	if finished[2]["attempt"] != float64(2) || finished[2]["loop_from"] != "qa" || finished[2]["loop_round"] != float64(1) {
		t.Errorf("rework step finished metadata = %v", finished[2])
	}

	// The harness received the rework prompt with the validated feedback.
	promptsData, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	if !strings.Contains(string(promptsData), "rework=1") || !strings.Contains(string(promptsData), "SENTINEL_FEEDBACK_CLI") {
		t.Errorf("fake harness prompts missing rework context/feedback: %s", promptsData)
	}
}

func TestRunLoopWithoutSaveOutputWritesNothing(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, cliLoopFlow)
	marker := filepath.Join(t.TempDir(), "prompts.txt")
	script := writeFakeOpenCode(t, cliLoopFakeScript(marker, false))

	var stdout, stderr bytes.Buffer
	code := run([]string{"run", "-input", "task", "-dir", projectDir, "-bin", script}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	runID := extractRunID(t, stdout.String())
	runDir := filepath.Join(projectDir, ".alurai", "runs", runID)
	wantReport := "status: succeeded\n" +
		"run_id: " + runID + "\n" +
		"flow: loop-cli\n" +
		"steps: implement=succeeded, qa=succeeded, implement=succeeded, qa=succeeded, final=succeeded\n" +
		"state: " + runDir + "/\n" +
		"artifacts: core-only\n" +
		"output:\n" +
		"FINAL_OK\n"
	if stdout.String() != wantReport {
		t.Errorf("report:\ngot:\n%s\nwant:\n%s", stdout.String(), wantReport)
	}
	if strings.Contains(stdout.String(), "SENTINEL") || strings.Contains(stderr.String(), "SENTINEL") {
		t.Errorf("report/stderr leaks sentinel")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("fake harness should have been called: %v", err)
	}
	for _, name := range []string{"run.json", "flow.yaml", "lock"} {
		if _, err := os.Stat(filepath.Join(runDir, name)); err != nil {
			t.Errorf("core state file %s missing: %v", name, err)
		}
	}
	for _, name := range []string{"alurai.log.jsonl", "01_implement.prompt.txt", "01_implement.events.ndjson", "01_implement.stderr.txt"} {
		if _, err := os.Stat(filepath.Join(runDir, name)); !os.IsNotExist(err) {
			t.Errorf("full artifact %s must not exist without -save-output: %v", name, err)
		}
	}
}

func TestRunLoopMaxRoundsFailureEndToEnd(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, flowBytes := setupProject(t, cliLoopFlow)
	marker := filepath.Join(t.TempDir(), "prompts.txt")
	script := writeFakeOpenCode(t, cliLoopFakeScript(marker, true))

	var stdout, stderr bytes.Buffer
	code := run([]string{"run", "-input", "task", "-dir", projectDir, "-bin", script, "-save-output"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	runID := extractRunID(t, stdout.String())
	artifactsDir := filepath.Join(projectDir, ".alurai", "runs", runID)
	const wantErr = `step #2 "qa": route to "implement" exceeded max_rounds (2)`
	wantReport := "status: failed\n" +
		"run_id: " + runID + "\n" +
		"flow: loop-cli\n" +
		"steps: implement=succeeded, qa=succeeded, implement=succeeded, qa=succeeded, implement=succeeded, qa=succeeded\n" +
		"failed_step: qa\n" +
		"error: " + wantErr + "\n" +
		"state: " + artifactsDir + "/\n" +
		"artifacts: " + artifactsDir + "/\n"
	if stdout.String() != wantReport {
		t.Errorf("report:\ngot:\n%s\nwant:\n%s", stdout.String(), wantReport)
	}
	if strings.Contains(stdout.String(), "SENTINEL_FEEDBACK_CLI") || strings.Contains(stdout.String(), "SENTINEL_NOTE_CLI") {
		t.Errorf("report leaks sentinel")
	}
	if strings.Contains(stderr.String(), "SENTINEL") {
		t.Errorf("stderr leaks sentinel: %s", stderr.String())
	}
	for _, want := range []string{"[1/3] implement ...", "[2/3] qa ...", "detail: " + filepath.Join(artifactsDir, "alurai.log.jsonl")} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr %q missing %q", stderr.String(), want)
		}
	}
	if got := strings.Count(stderr.String(), "[1/3] implement ..."); got != 3 {
		t.Errorf("implement progress count = %d, want 3", got)
	}
	if got := strings.Count(stderr.String(), "[2/3] qa ..."); got != 3 {
		t.Errorf("qa progress count = %d, want 3", got)
	}

	// Artifacts exist for every attempt up to the trigger; no fourth implement.
	for _, name := range []string{
		"01_implement.prompt.txt",
		"01_implement.attempt-2.prompt.txt",
		"01_implement.attempt-3.prompt.txt",
		"02_qa.prompt.txt",
		"02_qa.attempt-2.prompt.txt",
		"02_qa.attempt-3.output.txt",
	} {
		if _, err := os.Stat(filepath.Join(artifactsDir, name)); err != nil {
			t.Errorf("expected artifact %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(artifactsDir, "01_implement.attempt-4.prompt.txt")); !os.IsNotExist(err) {
		t.Errorf("implement attempt 4 must not be created after max_rounds failure")
	}
	lastQAOutput, err := os.ReadFile(filepath.Join(artifactsDir, "02_qa.attempt-3.output.txt"))
	if err != nil {
		t.Fatalf("read last QA output: %v", err)
	}
	if !strings.Contains(string(lastQAOutput), "SENTINEL_FEEDBACK_CLI") {
		t.Errorf("last QA artifact output = %q, want raw output preserved", lastQAOutput)
	}

	rf := readRunFile(t, artifactsDir)
	if rf.Status != "failed" || rf.Error != wantErr {
		t.Errorf("run.json status/error = %q/%q, want failed/%q", rf.Status, rf.Error, wantErr)
	}
	if strings.Contains(rf.Error, "SENTINEL") {
		t.Errorf("run.json error leaks sentinel: %q", rf.Error)
	}
	if len(rf.Steps) != 6 {
		t.Fatalf("run.json steps = %d, want 6", len(rf.Steps))
	}
	last := rf.Steps[5]
	if last.ID != "qa" || last.Status != "succeeded" || last.Attempt != 3 || last.Index != 2 {
		t.Errorf("last run.json step = %+v, want qa attempt 3 succeeded", last)
	}
	if rf.Steps[4].ID != "implement" || rf.Steps[4].Attempt != 3 || rf.Steps[4].LoopFrom != "qa" || rf.Steps[4].LoopRound != 2 {
		t.Errorf("last implement step = %+v, want attempt 3 loop qa/2", rf.Steps[4])
	}
	snapshot, err := os.ReadFile(filepath.Join(artifactsDir, "flow.yaml"))
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	if string(snapshot) != string(flowBytes) {
		t.Errorf("flow.yaml snapshot is not the raw flow bytes")
	}

	records, rawLog := readJSONLog(t, filepath.Join(artifactsDir, "alurai.log.jsonl"))
	if strings.Contains(rawLog, "SENTINEL_FEEDBACK_CLI") || strings.Contains(rawLog, "SENTINEL_NOTE_CLI") {
		t.Errorf("log leaks sentinel")
	}
	limits := logsWith(t, records, "msg", "route limit exceeded")
	if len(limits) != 1 {
		t.Fatalf("route limit logs = %d, want 1", len(limits))
	}
	lim := limits[0]
	if lim["level"] != "ERROR" || lim["step_id"] != "qa" || lim["step_index"] != float64(2) ||
		lim["attempt"] != float64(3) || lim["route_index"] != float64(1) || lim["target"] != "implement" ||
		lim["round"] != float64(2) || lim["max_rounds"] != float64(2) {
		t.Errorf("route limit log = %v", lim)
	}
	if len(logsWith(t, records, "msg", "route selected")) != 2 {
		t.Errorf("route selected logs = %d, want 2", len(logsWith(t, records, "msg", "route selected")))
	}
}

func TestRunInvalidLoopFlowRejectsBeforeSideEffects(t *testing.T) {
	isolateGlobalConfig(t)
	flow := `version: 1
name: route-before-file
steps:
  - id: first
    prompt: 'Use {{ .File "missing-file.txt" }}'
  - id: qa
    prompt: "QA"
    output:
      format: json
      schema:
        required: [verdict]
        properties:
          verdict:
            type: string
    route:
      - when: { verdict: pass }
        goto: missing
        max_rounds: 1
`
	projectDir, _ := setupProject(t, flow)
	marker := filepath.Join(t.TempDir(), "called.txt")
	script := writeFakeOpenCode(t, "echo called > \""+marker+"\"\nexit 1\n")

	var stdout, stderr bytes.Buffer
	code := run([]string{"run", "-input", "x", "-dir", projectDir, "-bin", script, "-save-output"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr: %s", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout must be empty, got %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "route[0].goto") {
		t.Errorf("stderr %q missing route configuration error", stderr.String())
	}
	if strings.Contains(stderr.String(), "missing-file.txt") {
		t.Errorf("route error must precede .File read: %s", stderr.String())
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("harness was called before preflight failure: %v", err)
	}
	assertNoRunsDir(t, projectDir)
}
