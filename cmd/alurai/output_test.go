package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const cliOutputValidFlow = `version: 1
name: json-cli
steps:
  - id: qa
    prompt: "QA_PROMPT {{ .Input }}"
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
  - id: next
    prompt: "NEXT_PROMPT verdict={{ .Steps.qa.JSON.verdict }} feedback={{ .Steps.qa.JSON.feedback }}"
`

const cliOutputInvalidFlow = `version: 1
name: json-cli-invalid
steps:
  - id: plan
    prompt: "PLAN_PROMPT"
  - id: qa
    prompt: "QA_BAD_PROMPT"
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
  - id: review
    prompt: "REVIEW_PROMPT {{ .Steps.qa.Output }}"
`

func outputFakeScript(marker string) string {
	return strings.ReplaceAll(`marker="__MARKER__"
prompt=""
for arg in "$@"; do prompt="$arg"; done
printf '%s\n' "$prompt" >> "$marker"
case "$prompt" in
  QA_PROMPT*)
cat <<'EOF'
{"type":"step_start","sessionID":"ses_cli"}
{"type":"text","sessionID":"ses_cli","part":{"type":"text","text":"{\"verdict\":\"pass\",\"feedback\":\"looks good\",\"note\":\"not-exposed\"}"}}
{"type":"step_finish","sessionID":"ses_cli"}
EOF
    ;;
  PLAN_PROMPT*)
cat <<'EOF'
{"type":"step_start","sessionID":"ses_cli"}
{"type":"text","sessionID":"ses_cli","part":{"type":"text","text":"PLAN_OK"}}
{"type":"step_finish","sessionID":"ses_cli"}
EOF
    ;;
  QA_BAD_PROMPT*)
cat <<'EOF'
{"type":"step_start","sessionID":"ses_cli"}
{"type":"text","sessionID":"ses_cli","part":{"type":"text","text":"{\"verdict\":\"pass\",\"feedback\":\"SENTINEL_VALUE_9f3c7a\",\"x_sentinel_unknown_field_4b2e\":\"SENTINEL_SNIPPET_7d1a\"}"}}
{"type":"step_finish","sessionID":"ses_cli"}
EOF
    ;;
  *)
cat <<'EOF'
{"type":"step_start","sessionID":"ses_cli"}
{"type":"text","sessionID":"ses_cli","part":{"type":"text","text":"FINAL_OUTPUT"}}
{"type":"step_finish","sessionID":"ses_cli"}
EOF
    ;;
esac
`, "__MARKER__", marker)
}

func TestValidateWithValidatedOutputIsOffline(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, cliOutputValidFlow)
	marker := filepath.Join(t.TempDir(), "called.txt")
	script := writeFakeOpenCode(t, outputFakeScript(marker))
	binDir := filepath.Dir(script)
	if err := os.Rename(script, filepath.Join(binDir, "opencode")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Chdir(projectDir)

	var stdout, stderr bytes.Buffer
	code := run([]string{"validate"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	if got, want := stdout.String(), "OK: \"json-cli\", 2 steps\n"; got != want {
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

func TestValidateLegacyContextualDotTemplates(t *testing.T) {
	isolateGlobalConfig(t)
	flowYAML := `version: 1
name: legacy-context-dot
steps:
  - id: plan
    prompt: "PLAN"
  - id: next
    prompt: "{{ with .Input }}{{ . }}{{ end }} {{ with .File \"note.txt\" }}{{ . }}{{ end }} {{ with .Steps }}{{ (index . \"plan\").Output }}{{ end }} {{ range .Steps }}{{ . }}{{ end }}"
`
	projectDir, _ := setupProject(t, flowYAML)
	if err := os.WriteFile(filepath.Join(projectDir, "note.txt"), []byte("NOTE_BODY"), 0o600); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "called.txt")
	script := writeFakeOpenCode(t, outputFakeScript(marker))
	binDir := filepath.Dir(script)
	if err := os.Rename(script, filepath.Join(binDir, "opencode")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Chdir(projectDir)

	var stdout, stderr bytes.Buffer
	code := run([]string{"validate"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	if got, want := stdout.String(), "OK: \"legacy-context-dot\", 2 steps\n"; got != want {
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

func TestValidateRejectsInvalidOutputConfigAndTemplate(t *testing.T) {
	cases := []struct {
		name     string
		flow     string
		wantPart []string
	}{
		{
			name: "invalid output format",
			flow: `version: 1
name: bad-config
steps:
  - id: qa
    prompt: "QA codex"
    output:
      format: xml
      schema:
        properties:
          verdict:
            type: string
`,
			wantPart: []string{`step #1 "qa"`, "output.format", `expected "json"`, "line ", "column "},
		},
		{
			name: "invalid output schema enum on number",
			flow: `version: 1
name: bad-schema
steps:
  - id: qa
    prompt: "QA"
    output:
      format: json
      schema:
        required: [count]
        properties:
          count:
            type: number
            enum: [1]
`,
			wantPart: []string{`step #1 "qa"`, "output.schema.properties.count.enum", "only supported for type"},
		},
		{
			name: "template references optional field",
			flow: `version: 1
name: bad-template
steps:
  - id: qa
    prompt: "QA"
    output:
      format: json
      schema:
        required: [verdict]
        properties:
          verdict:
            type: string
          note:
            type: string
  - id: next
    prompt: "{{ .Steps.qa.JSON.note }}"
`,
			wantPart: []string{`step #2 "next"`, ".JSON", "note"},
		},
		{
			name: "template references JSON on step without contract",
			flow: `version: 1
name: no-contract
steps:
  - id: plain
    prompt: "Plain"
  - id: next
    prompt: "{{ .Steps.plain.JSON.verdict }}"
`,
			wantPart: []string{`step #2 "next"`, ".JSON", "no output contract"},
		},
		{
			name: "template renders whole JSON object",
			flow: `version: 1
name: whole-object
steps:
  - id: qa
    prompt: "QA"
    output:
      format: json
      schema:
        required: [verdict]
        properties:
          verdict:
            type: string
  - id: next
    prompt: "{{ printf \"%v\" .Steps.qa.JSON }}"
`,
			wantPart: []string{`step #2 "next"`, "invalid use of .JSON"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateGlobalConfig(t)
			projectDir, _ := setupProject(t, tc.flow)
			marker := filepath.Join(t.TempDir(), "called.txt")
			script := writeFakeOpenCode(t, outputFakeScript(marker))
			// Put the script first in PATH under the name opencode so any
			// accidental model call would execute it and create the marker.
			binDir := filepath.Dir(script)
			if err := os.Rename(script, filepath.Join(binDir, "opencode")); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Chdir(projectDir)

			var stdout, stderr bytes.Buffer
			code := run([]string{"validate"}, &stdout, &stderr)
			if code != 1 {
				t.Fatalf("exit code = %d, want 1; stderr: %s", code, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout must be empty, got %q", stdout.String())
			}
			for _, want := range tc.wantPart {
				if !strings.Contains(stderr.String(), want) {
					t.Errorf("stderr %q does not contain %q", stderr.String(), want)
				}
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Errorf("validate invoked opencode: marker stat err = %v", err)
			}
			assertNoRunsDir(t, projectDir)
		})
	}
}

func TestRunValidatedJSONOutputEndToEnd(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, flowBytes := setupProject(t, cliOutputValidFlow)
	marker := filepath.Join(t.TempDir(), "called.txt")
	script := writeFakeOpenCode(t, outputFakeScript(marker))

	var stdout, stderr bytes.Buffer
	code := run([]string{"run", "-input", "test input", "-dir", projectDir, "-bin", script}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	runID := extractRunID(t, stdout.String())
	runDir := filepath.Join(projectDir, ".alurai", "runs", runID)
	wantReport := "status: succeeded\n" +
		"run_id: " + runID + "\n" +
		"flow: json-cli\n" +
		"steps: qa=succeeded, next=succeeded\n" +
		"state: " + runDir + "/\n" +
		"artifacts: core-only\n" +
		"output:\n" +
		"FINAL_OUTPUT\n"
	if stdout.String() != wantReport {
		t.Errorf("report:\ngot:\n%s\nwant:\n%s", stdout.String(), wantReport)
	}
	if stderr.String() != "[1/2] qa ...\n[2/2] next ...\n" {
		t.Errorf("stderr = %q", stderr.String())
	}
	for _, name := range []string{"run.json", "flow.yaml", "lock", "01_qa.output.txt", "02_next.output.txt"} {
		if _, err := os.Stat(filepath.Join(runDir, name)); err != nil {
			t.Errorf("core state file %s missing: %v", name, err)
		}
	}
	for _, name := range []string{"alurai.log.jsonl", "01_qa.prompt.txt", "01_qa.events.ndjson", "01_qa.stderr.txt"} {
		if _, err := os.Stat(filepath.Join(runDir, name)); !os.IsNotExist(err) {
			t.Errorf("full artifact %s must not exist without -save-output: %v", name, err)
		}
	}

	promptsData, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	lines := strings.Split(strings.TrimRight(string(promptsData), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("harness calls = %d, want 2: %q", len(lines), string(promptsData))
	}
	if want := "QA_PROMPT test input"; lines[0] != want {
		t.Errorf("step 1 prompt = %q, want %q", lines[0], want)
	}
	if want := "NEXT_PROMPT verdict=pass feedback=looks good"; lines[1] != want {
		t.Errorf("step 2 prompt = %q, want %q", lines[1], want)
	}
	if strings.Contains(string(promptsData), "not-exposed") {
		t.Errorf("optional field leaked into prompt: %q", string(promptsData))
	}

	// Save-output variant: success report, artifacts written, logs/run.json
	// free of model values.
	stdout.Reset()
	stderr.Reset()
	marker2 := filepath.Join(t.TempDir(), "called2.txt")
	script2 := writeFakeOpenCode(t, outputFakeScript(marker2))
	code = run([]string{"run", "-input", "test input", "-dir", projectDir, "-bin", script2, "-save-output"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("save-output exit code = %d; stderr: %s", code, stderr.String())
	}
	runID = extractRunID(t, stdout.String())
	artifactsDir := filepath.Join(projectDir, ".alurai", "runs", runID)
	for _, name := range []string{
		"flow.yaml", "run.json", "alurai.log.jsonl",
		"01_qa.prompt.txt", "01_qa.output.txt", "01_qa.events.ndjson", "01_qa.stderr.txt",
		"02_next.prompt.txt", "02_next.output.txt", "02_next.events.ndjson", "02_next.stderr.txt",
	} {
		if _, err := os.Stat(filepath.Join(artifactsDir, name)); err != nil {
			t.Errorf("artifact %s missing: %v", name, err)
		}
	}
	flowSnap, err := os.ReadFile(filepath.Join(artifactsDir, "flow.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(flowSnap) != string(flowBytes) {
		t.Errorf("flow snapshot changed")
	}
	qaOut, err := os.ReadFile(filepath.Join(artifactsDir, "01_qa.output.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(qaOut) != `{"verdict":"pass","feedback":"looks good","note":"not-exposed"}` {
		t.Errorf("qa output artifact = %q", qaOut)
	}
	nextPrompt, err := os.ReadFile(filepath.Join(artifactsDir, "02_next.prompt.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(nextPrompt) != "NEXT_PROMPT verdict=pass feedback=looks good" {
		t.Errorf("next prompt artifact = %q", nextPrompt)
	}
	runJSON, err := os.ReadFile(filepath.Join(artifactsDir, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(runJSON), "not-exposed") {
		t.Errorf("run.json must not contain undeclared optional JSON field: %s", runJSON)
	}
	if !strings.Contains(string(runJSON), `"feedback": "looks good"`) && !strings.Contains(string(runJSON), `"feedback":"looks good"`) {
		t.Errorf("run.json resume state should persist validated JSON values: %s", runJSON)
	}
	logData, err := os.ReadFile(filepath.Join(artifactsDir, "alurai.log.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(logData), "looks good") || strings.Contains(string(logData), "not-exposed") {
		t.Errorf("log leaks model values: %s", logData)
	}
}

func TestRunInvalidJSONOutputFailFastAndPrivate(t *testing.T) {
	const (
		valueSentinel   = "SENTINEL_VALUE_9f3c7a"
		foreignSentinel = "x_sentinel_unknown_field_4b2e"
		snippetSentinel = "SENTINEL_SNIPPET_7d1a"
	)
	checkSafe := func(t *testing.T, label, text string) {
		t.Helper()
		for _, sentinel := range []string{valueSentinel, foreignSentinel, snippetSentinel} {
			if strings.Contains(text, sentinel) {
				t.Errorf("%s leaks %q: %s", label, sentinel, text)
			}
		}
	}

	t.Run("without save-output", func(t *testing.T) {
		isolateGlobalConfig(t)
		projectDir, _ := setupProject(t, cliOutputInvalidFlow)
		marker := filepath.Join(t.TempDir(), "called.txt")
		script := writeFakeOpenCode(t, outputFakeScript(marker))

		var stdout, stderr bytes.Buffer
		code := run([]string{"run", "-dir", projectDir, "-bin", script}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		runID := extractRunID(t, stdout.String())
		runDir := filepath.Join(projectDir, ".alurai", "runs", runID)
		if _, err := os.Stat(filepath.Join(runDir, "run.json")); err != nil {
			t.Errorf("core run.json missing: %v", err)
		}
		report := stdout.String()
		for _, want := range []string{
			"status: failed\n",
			"flow: json-cli-invalid\n",
			"steps: plan=succeeded, qa=failed\n",
			"failed_step: qa\n",
			"state: " + runDir + "/\n",
			"artifacts: core-only\n",
			`error: step #2 "qa": invalid JSON output at root: JSON object contains a field not declared by the output schema`,
		} {
			if !strings.Contains(report, want) {
				t.Errorf("report %q does not contain %q", report, want)
			}
		}
		checkSafe(t, "stdout report", report)
		checkSafe(t, "stderr", stderr.String())

		prompts, err := os.ReadFile(marker)
		if err != nil {
			t.Fatalf("read marker: %v", err)
		}
		if strings.Contains(string(prompts), "REVIEW_PROMPT") {
			t.Errorf("step 3 must not be called: %q", prompts)
		}
		if got := strings.Count(string(prompts), "PLAN_PROMPT"); got != 1 {
			t.Errorf("step 1 call count = %d, want 1", got)
		}
		if got := strings.Count(string(prompts), "QA_BAD_PROMPT"); got != 1 {
			t.Errorf("step 2 call count = %d, want 1 (no retry)", got)
		}
	})

	t.Run("with -save-output", func(t *testing.T) {
		isolateGlobalConfig(t)
		projectDir, flowBytes := setupProject(t, cliOutputInvalidFlow)
		marker := filepath.Join(t.TempDir(), "called.txt")
		script := writeFakeOpenCode(t, outputFakeScript(marker))

		var stdout, stderr bytes.Buffer
		code := run([]string{"run", "-dir", projectDir, "-bin", script, "-save-output"}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		report := stdout.String()
		runID := extractRunID(t, report)
		artifactsDir := filepath.Join(projectDir, ".alurai", "runs", runID)
		if !strings.Contains(report, "artifacts: "+artifactsDir+"/\n") {
			t.Errorf("report lacks artifacts dir: %q", report)
		}
		if !strings.Contains(stderr.String(), "detail: "+filepath.Join(artifactsDir, "alurai.log.jsonl")) {
			t.Errorf("stderr lacks detail line: %q", stderr.String())
		}
		checkSafe(t, "stdout report", report)
		checkSafe(t, "stderr", stderr.String())

		// Four artifact files for each attempted step still exist; failed step's
		// output.txt contains the raw invalid output.
		for _, name := range []string{
			"flow.yaml", "run.json", "alurai.log.jsonl",
			"01_plan.prompt.txt", "01_plan.output.txt", "01_plan.events.ndjson", "01_plan.stderr.txt",
			"02_qa.prompt.txt", "02_qa.output.txt", "02_qa.events.ndjson", "02_qa.stderr.txt",
		} {
			if _, err := os.Stat(filepath.Join(artifactsDir, name)); err != nil {
				t.Errorf("artifact %s missing: %v", name, err)
			}
		}
		if _, err := os.Stat(filepath.Join(artifactsDir, "03_review.output.txt")); !os.IsNotExist(err) {
			t.Errorf("step 3 artifact must not exist: %v", err)
		}
		rawOut, err := os.ReadFile(filepath.Join(artifactsDir, "02_qa.output.txt"))
		if err != nil {
			t.Fatal(err)
		}
		for _, sentinel := range []string{valueSentinel, foreignSentinel, snippetSentinel} {
			if !strings.Contains(string(rawOut), sentinel) {
				t.Errorf("raw output artifact must keep raw invalid output (missing %q): %q", sentinel, rawOut)
			}
		}
		flowSnap, err := os.ReadFile(filepath.Join(artifactsDir, "flow.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if string(flowSnap) != string(flowBytes) {
			t.Errorf("flow snapshot changed")
		}

		rf := readRunFile(t, artifactsDir)
		if rf.Status != "failed" || len(rf.Steps) != 2 {
			t.Errorf("run.json status/steps = %q/%d", rf.Status, len(rf.Steps))
		}
		if rf.Steps[1].ID != "qa" || rf.Steps[1].Status != "failed" {
			t.Errorf("step 2 record = %+v", rf.Steps[1])
		}
		if !strings.Contains(rf.Error, `step #2 "qa": invalid JSON output`) {
			t.Errorf("run.json error = %q", rf.Error)
		}
		checkSafe(t, "run.json", string(mustReadFile(t, filepath.Join(artifactsDir, "run.json"))))
		checkSafe(t, "run.json error", rf.Error)
		checkSafe(t, "run.json step error", rf.Steps[1].Error)

		_, rawLog := readJSONLog(t, filepath.Join(artifactsDir, "alurai.log.jsonl"))
		checkSafe(t, "log", rawLog)
	})
}

func TestRunTemplateErrorDoesNotLeakModelValues(t *testing.T) {
	const (
		stringSentinel = "SENTINEL_RANGE_VALUE_42"
		numberSentinel = "987654321098765432109876543210"
	)
	flowYAML := `version: 1
name: template-error-private
steps:
  - id: qa
    prompt: "QA_PROMPT"
    output:
      format: json
      schema:
        required: [ok, feedback, count]
        properties:
          ok:
            type: boolean
          feedback:
            type: string
          count:
            type: integer
  - id: next
    prompt: "{{ if .Steps.qa.JSON.ok }}{{ range .Steps.qa.JSON.feedback }}x{{ else }}safe{{ end }}{{ end }}"
  - id: after
    prompt: "AFTER_PROMPT"
`
	scriptBody := strings.ReplaceAll(`marker="__MARKER__"
prompt=""
for arg in "$@"; do prompt="$arg"; done
printf '%s\n' "$prompt" >> "$marker"
case "$prompt" in
  QA_PROMPT*)
cat <<'EOF'
{"type":"step_start","sessionID":"ses_qa"}
{"type":"text","sessionID":"ses_qa","part":{"type":"text","text":"{\"ok\":true,\"feedback\":\"SENTINEL_RANGE_VALUE_42\",\"count\":987654321098765432109876543210}"}}
{"type":"step_finish","sessionID":"ses_qa"}
EOF
    ;;
  *)
cat <<'EOF'
{"type":"step_start","sessionID":"ses_x"}
{"type":"text","sessionID":"ses_x","part":{"type":"text","text":"UNEXPECTED"}}
{"type":"step_finish","sessionID":"ses_x"}
EOF
    ;;
esac
`, "__MARKER__", "")

	t.Run("without save-output", func(t *testing.T) {
		isolateGlobalConfig(t)
		projectDir, _ := setupProject(t, flowYAML)
		marker := filepath.Join(t.TempDir(), "called.txt")
		scriptBody := strings.ReplaceAll(scriptBody, `marker=""`, `marker="`+marker+`"`)
		script := writeFakeOpenCode(t, scriptBody)

		var stdout, stderr bytes.Buffer
		code := run([]string{"run", "-dir", projectDir, "-bin", script}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
		}
		for _, sentinel := range []string{stringSentinel, numberSentinel} {
			if strings.Contains(stdout.String(), sentinel) {
				t.Errorf("report leaks %q", sentinel)
			}
			if strings.Contains(stderr.String(), sentinel) {
				t.Errorf("stderr leaks %q", sentinel)
			}
		}
		report := stdout.String()
		for _, want := range []string{
			"status: failed\n",
			"failed_step: next\n",
			`error: step #2 "next": failed to render prompt:`,
		} {
			if !strings.Contains(report, want) {
				t.Errorf("report %q does not contain %q", report, want)
			}
		}
		if _, err := os.Stat(filepath.Join(projectDir, ".alurai", "runs")); err != nil {
			t.Errorf("core run state directory missing: %v", err)
		}
		prompts, err := os.ReadFile(marker)
		if err != nil {
			t.Fatalf("read marker: %v", err)
		}
		if strings.Contains(string(prompts), "AFTER_PROMPT") {
			t.Errorf("step 3 must not be called: %q", prompts)
		}
		if got := strings.Count(string(prompts), "QA_PROMPT"); got != 1 {
			t.Errorf("step 1 call count = %d, want 1", got)
		}
	})

	t.Run("with -save-output", func(t *testing.T) {
		isolateGlobalConfig(t)
		projectDir, _ := setupProject(t, flowYAML)
		marker := filepath.Join(t.TempDir(), "called.txt")
		scriptBody := strings.ReplaceAll(scriptBody, `marker=""`, `marker="`+marker+`"`)
		script := writeFakeOpenCode(t, scriptBody)

		var stdout, stderr bytes.Buffer
		code := run([]string{"run", "-dir", projectDir, "-bin", script, "-save-output"}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1; stderr: %s", code, stderr.String())
		}
		report := stdout.String()
		runID := extractRunID(t, report)
		artifactsDir := filepath.Join(projectDir, ".alurai", "runs", runID)
		for _, sentinel := range []string{stringSentinel, numberSentinel} {
			for label, text := range map[string]string{
				"report": report,
				"stderr": stderr.String(),
				"log":    string(mustReadFile(t, filepath.Join(artifactsDir, "alurai.log.jsonl"))),
			} {
				if strings.Contains(text, sentinel) {
					t.Errorf("%s leaks %q: %s", label, sentinel, text)
				}
			}
		}
		runStateData := string(mustReadFile(t, filepath.Join(artifactsDir, "run.json")))
		if !strings.Contains(runStateData, stringSentinel) || !strings.Contains(runStateData, numberSentinel) {
			t.Errorf("run.json resume state should preserve validated JSON values exactly")
		}
		qaOut := string(mustReadFile(t, filepath.Join(artifactsDir, "01_qa.output.txt")))
		if !strings.Contains(qaOut, stringSentinel) || !strings.Contains(qaOut, numberSentinel) {
			t.Errorf("01_qa.output.txt = %q, want raw model output preserved", qaOut)
		}
	})
}

func TestRunInvalidOutputConfigFailsBeforeRunAndHarness(t *testing.T) {
	isolateGlobalConfig(t)
	flowYAML := `version: 1
name: bad-config-run
steps:
  - id: qa
    prompt: "QA"
    output:
      format: yaml
      schema:
        properties:
          verdict:
            type: string
`
	projectDir, _ := setupProject(t, flowYAML)
	marker := filepath.Join(t.TempDir(), "called.txt")
	script := writeFakeOpenCode(t, outputFakeScript(marker))

	var stdout, stderr bytes.Buffer
	code := run([]string{"run", "-dir", projectDir, "-bin", script}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr: %s", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout must be empty on preflight failure, got %q", stdout.String())
	}
	for _, want := range []string{`step #1 "qa"`, "output.format", `expected "json"`, "line ", "column "} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr %q does not contain %q", stderr.String(), want)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("harness was called despite invalid config: marker stat err = %v", err)
	}
	assertNoRunsDir(t, projectDir)
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}
