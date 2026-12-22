package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeIncludeFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func installOpenCodeSentinel(t *testing.T) (marker string) {
	t.Helper()
	dir := t.TempDir()
	marker = filepath.Join(dir, "opencode-called")
	script := "#!/bin/sh\necho called > " + marker + "\n"
	if err := os.WriteFile(filepath.Join(dir, "opencode"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return marker
}

func TestValidateWithFileIncludeSuccessUsesCwdRoot(t *testing.T) {
	isolateGlobalConfig(t)
	marker := installOpenCodeSentinel(t)
	projectDir := t.TempDir()
	writeIncludeFile(t, projectDir, "docs/rules.md", "RULE_OK")

	flowDir := t.TempDir()
	// A decoy next to the flow file must not be used for relative .File paths.
	writeIncludeFile(t, flowDir, "docs/rules.md", "FLOW_DIR_DECOY")
	flowPath := filepath.Join(flowDir, "include.yaml")
	flowYAML := `name: include-test
steps:
  - id: plan
    prompt: 'Rules: {{ .File "docs/rules.md" }}'
`
	if err := os.WriteFile(flowPath, []byte(flowYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Chdir(projectDir)
	var stdout, stderr bytes.Buffer
	code := run([]string{"validate", flowPath}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	if got, want := stdout.String(), "OK: \"include-test\", 1 step\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr must be empty: %q", stderr.String())
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("validate must not invoke opencode: %v", err)
	}
	assertNoRunsDir(t, projectDir)
}

func TestValidateWithFileIncludeFailureMatrix(t *testing.T) {
	flowFor := func(ref string) string {
		return `name: include-fail
steps:
  - id: plan
    prompt: "plain"
  - id: implement
    prompt: 'Rules: {{ .File "` + ref + `" }}'
`
	}
	writeFlow := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "flow.yaml"), []byte(flowFor("docs/target.md")), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	tests := []struct {
		name     string
		setup    func(t *testing.T, root string)
		wantPart []string
	}{
		{
			name: "missing",
			setup: func(t *testing.T, root string) {
				if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			wantPart: []string{"docs/target.md", "not found", `step #2 "implement"`},
		},
		{
			name: "directory",
			setup: func(t *testing.T, root string) {
				if err := os.MkdirAll(filepath.Join(root, "docs", "target.md"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			wantPart: []string{"docs/target.md", "directory", `step #2 "implement"`},
		},
		{
			name: "oversized",
			setup: func(t *testing.T, root string) {
				content := "TOPSECRET_FILE_BODY" + strings.Repeat("x", 1<<20)
				writeIncludeFile(t, root, "docs/target.md", content)
			},
			wantPart: []string{"docs/target.md", "too large", "1048576", `step #2 "implement"`},
		},
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		tests = append(tests, struct {
			name     string
			setup    func(t *testing.T, root string)
			wantPart []string
		}{
			name: "unreadable",
			setup: func(t *testing.T, root string) {
				path := writeIncludeFile(t, root, "docs/target.md", "UNREADABLE_SECRET_BODY")
				if err := os.Chmod(path, 0o000); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
			},
			wantPart: []string{"docs/target.md", "cannot be read", `step #2 "implement"`},
		})
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			isolateGlobalConfig(t)
			marker := installOpenCodeSentinel(t)
			root := writeFlow(t)
			if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
				t.Fatal(err)
			}
			tc.setup(t, root)
			t.Chdir(root)

			var stdout, stderr bytes.Buffer
			code := run([]string{"validate", filepath.Join(root, "flow.yaml")}, &stdout, &stderr)
			if code != 1 {
				t.Fatalf("exit code = %d, want 1; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout must be empty on validation failure: %q", stdout.String())
			}
			for _, part := range append([]string{"error:", "failed to render prompt"}, tc.wantPart...) {
				if !strings.Contains(stderr.String(), part) {
					t.Errorf("stderr %q does not contain %q", stderr.String(), part)
				}
			}
			for _, secret := range []string{"TOPSECRET_FILE_BODY", "UNREADABLE_SECRET_BODY"} {
				if strings.Contains(stderr.String(), secret) {
					t.Errorf("stderr leaks file content %q: %q", secret, stderr.String())
				}
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Errorf("validate must not invoke opencode: %v", err)
			}
			assertNoRunsDir(t, root)
		})
	}
}

func TestValidateWithInvalidFileForm(t *testing.T) {
	root := t.TempDir()
	writeIncludeFile(t, root, "x", "X")
	flowPath := filepath.Join(root, "flow.yaml")
	tests := []struct {
		name   string
		prompt string
	}{
		{"input argument", `{{ .File .Input }}`},
		{"dollar root literal after preload", `{{ .File "x" }}{{ $.File "x" }}`},
		{"dollar root input after preload", `{{ .File "x" }}{{ $.File .Input }}`},
		{"variable root literal after preload", `{{ .File "x" }}{{ $d := . }}{{ $d.File "x" }}`},
		{"variable root input after preload", `{{ .File "x" }}{{ $d := . }}{{ $d.File .Input }}`},
		{"chain root literal after preload", `{{ .File "x" }}{{ (.).File "x" }}`},
		{"chain root input after preload", `{{ .File "x" }}{{ (.).File .Input }}`},
		{"variable method value", `{{ $f := $.File }}{{ $f "x" }}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			isolateGlobalConfig(t)
			marker := installOpenCodeSentinel(t)
			if err := os.WriteFile(flowPath, []byte(`name: invalid-file
steps:
  - id: plan
    prompt: '`+tc.prompt+`'
`), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Chdir(root)
			var stdout, stderr bytes.Buffer
			code := run([]string{"validate", flowPath}, &stdout, &stderr)
			if code != 1 {
				t.Fatalf("exit code = %d, want 1; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout must be empty: %q", stdout.String())
			}
			for _, part := range []string{".File", `step #1 "plan"`, "failed to render prompt"} {
				if !strings.Contains(stderr.String(), part) {
					t.Errorf("stderr %q does not contain %q", stderr.String(), part)
				}
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Errorf("validate must not invoke opencode: %v", err)
			}
			assertNoRunsDir(t, root)
		})
	}
}

func TestRunFileInvalidReceiverFailsBeforeHarnessAndLeaksNoOutput(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir := t.TempDir()
	writeIncludeFile(t, projectDir, "x", "X")
	flowYAML := `name: invalid-receiver
steps:
  - id: plan
    prompt: "plan"
  - id: implement
    prompt: '{{ .File "x" }}{{ $.File .Steps.plan.Output }}'
`
	if err := os.MkdirAll(filepath.Join(projectDir, ".alurai", "flows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, ".alurai", "flows", "flow.yaml"), []byte(flowYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "opencode-called")
	t.Setenv("CALL_FILE", marker)
	script := writeFakeOpenCode(t, `#!/bin/sh
echo called >> "$CALL_FILE"
printf '%s\n' '{"type":"text","sessionID":"ses_cli","part":{"type":"text","text":"MODEL_OUTPUT_SENSITIVE_999"}}'
`)

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"run",
		"-dir", projectDir,
		"-bin", script,
		"-save-output",
	}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout must be empty before a run exists: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "invalid use of .File") {
		t.Errorf("stderr %q must explain invalid .File use", stderr.String())
	}
	for _, out := range []string{stdout.String(), stderr.String()} {
		if strings.Contains(out, "MODEL_OUTPUT_SENSITIVE_999") {
			t.Errorf("output leaks model output: %q", out)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("fake opencode must not be called for invalid .File form: %v", err)
	}
	assertNoRunsDir(t, projectDir)
}

func TestValidateRejectsDirFlag(t *testing.T) {
	isolateGlobalConfig(t)
	var stdout, stderr bytes.Buffer
	code := run([]string{"validate", "-dir", "."}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout must be empty: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "flag provided but not defined: -dir") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

const captureSuccessScript = `#!/bin/sh
for arg in "$@"; do last="$arg"; done
printf '%s' "$last" > "$CAPTURE_FILE"
cat <<'EOF'
{"type":"step_start","sessionID":"ses_cli"}
{"type":"text","sessionID":"ses_cli","part":{"type":"text","text":"FAKE_RESULT"}}
{"type":"step_finish","sessionID":"ses_cli"}
EOF
`

func TestRunFileIncludeUsesDirRootFromOtherCwd(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir := t.TempDir()
	writeIncludeFile(t, projectDir, "docs/rules.md", "RULE_FROM_PROJECT")
	callerDir := t.TempDir()
	writeIncludeFile(t, callerDir, "docs/rules.md", "RULE_DECOY_CWD")

	flowDir := t.TempDir()
	writeIncludeFile(t, flowDir, "docs/rules.md", "RULE_DECOY_FLOW_DIR")
	flowPath := filepath.Join(flowDir, "include.yaml")
	flowYAML := `name: include-run
steps:
  - id: implement
    prompt: 'RULES:{{ .File "docs/rules.md" }}|IN={{ .Input }}'
`
	if err := os.WriteFile(flowPath, []byte(flowYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	capture := filepath.Join(t.TempDir(), "capture.txt")
	t.Setenv("CAPTURE_FILE", capture)
	script := writeFakeOpenCode(t, captureSuccessScript)

	t.Chdir(callerDir)
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"run",
		"-dir", projectDir,
		"-bin", script,
		"-input", "hello",
		flowPath,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	data, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	want := "RULES:RULE_FROM_PROJECT|IN=hello"
	if string(data) != want {
		t.Errorf("captured prompt = %q, want %q", string(data), want)
	}
	if _, err := os.Stat(filepath.Join(projectDir, ".alurai", "runs")); err != nil {
		t.Errorf("core run state directory missing: %v", err)
	}
}

func TestRunFileIncludeSaveOutputAndLogPrivacy(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir := t.TempDir()
	const rule = "SECRET_RULE_CONTENT {{ .Input }}"
	writeIncludeFile(t, projectDir, "docs/rules.md", rule)
	flowYAML := `name: include-save
steps:
  - id: plan
    prompt: 'R={{ .File "docs/rules.md" }}|I={{ .Input }}'
  - id: implement
    prompt: 'P={{ .Steps.plan.Output }}|R={{ .File "docs/rules.md" }}'
`
	if err := os.MkdirAll(filepath.Join(projectDir, ".alurai"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, ".alurai", "flow.yaml"), []byte(flowYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	script := writeFakeOpenCode(t, `#!/bin/sh
printf '%s\n' '{"type":"step_start","sessionID":"ses_cli"}'
printf '%s\n' '{"type":"text","sessionID":"ses_cli","part":{"type":"text","text":"SECRET_OUTPUT_456"}}'
printf '%s\n' '{"type":"step_finish","sessionID":"ses_cli"}'
echo 'SECRET_STDERR_789' >&2
`)

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"run",
		"-dir", projectDir,
		"-bin", script,
		"-input", "SECRET_INPUT_123",
		"-log-level", "debug",
		"-save-output",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	runID := extractRunID(t, stdout.String())
	artifactsDir := filepath.Join(projectDir, ".alurai", "runs", runID)

	prompt1, err := os.ReadFile(filepath.Join(artifactsDir, "01_plan.prompt.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want1 := "R=" + rule + "|I=SECRET_INPUT_123"
	if string(prompt1) != want1 {
		t.Errorf("prompt 1 = %q, want %q", prompt1, want1)
	}
	prompt2, err := os.ReadFile(filepath.Join(artifactsDir, "02_implement.prompt.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want2 := "P=SECRET_OUTPUT_456|R=" + rule
	if string(prompt2) != want2 {
		t.Errorf("prompt 2 = %q, want %q", prompt2, want2)
	}

	snapshot, err := os.ReadFile(filepath.Join(artifactsDir, "flow.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(snapshot) != flowYAML {
		t.Errorf("flow.yaml snapshot changed:\n%s", snapshot)
	}
	if strings.Contains(string(snapshot), "SECRET_RULE_CONTENT") {
		t.Errorf("flow.yaml snapshot must keep the template, not file content")
	}

	_, rawLog := readJSONLog(t, filepath.Join(artifactsDir, "alurai.log.jsonl"))
	for _, secret := range []string{
		"SECRET_RULE_CONTENT",
		"SECRET_INPUT_123",
		"SECRET_OUTPUT_456",
		"SECRET_STDERR_789",
		"{{ .Input }}",
		"R=",
		"P=",
	} {
		if strings.Contains(rawLog, secret) {
			t.Errorf("log leaks %q:\n%s", secret, rawLog)
		}
	}
	runJSON, err := os.ReadFile(filepath.Join(artifactsDir, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"SECRET_RULE_CONTENT", "SECRET_OUTPUT_456", "SECRET_STDERR_789"} {
		if strings.Contains(string(runJSON), secret) {
			t.Errorf("run.json leaks %q:\n%s", secret, runJSON)
		}
	}

	// Without -save-output no run directory is created.
	projectDir2 := t.TempDir()
	writeIncludeFile(t, projectDir2, "docs/rules.md", rule)
	if err := os.MkdirAll(filepath.Join(projectDir2, ".alurai"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir2, ".alurai", "flow.yaml"), []byte(flowYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	code = run([]string{
		"run",
		"-dir", projectDir2,
		"-bin", script,
		"-input", "SECRET_INPUT_123",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code without -save-output = %d, want 0; stderr=%s", code, stderr.String())
	}
	runID2 := extractRunID(t, stdout.String())
	runDir2 := filepath.Join(projectDir2, ".alurai", "runs", runID2)
	if !strings.Contains(stdout.String(), "state: "+runDir2+"/\n") ||
		!strings.Contains(stdout.String(), "artifacts: core-only\n") {
		t.Errorf("report without -save-output:\n%s", stdout.String())
	}
	if _, err := os.Stat(filepath.Join(runDir2, "alurai.log.jsonl")); !os.IsNotExist(err) {
		t.Errorf("log must not exist without -save-output: %v", err)
	}
	if _, err := os.Stat(filepath.Join(runDir2, "01_plan.prompt.txt")); !os.IsNotExist(err) {
		t.Errorf("prompt artifact must not exist without -save-output: %v", err)
	}
}

const mutateScript = `#!/bin/sh
for arg in "$@"; do last="$arg"; done
printf 'CALL\n' >> "$CALL_FILE"
printf '%s\n---PROMPT---\n' "$last" >> "$CAPTURE_FILE"
if [ ! -f "$MUTATED_MARKER" ]; then
  touch "$MUTATED_MARKER"
  if [ "$MUTATE_MODE" = "change" ]; then
    printf '%s' "V2" > "$RULES_FILE"
  else
    rm -f "$RULES_FILE"
  fi
fi
cat <<'EOF'
{"type":"step_start","sessionID":"ses_cli"}
{"type":"text","sessionID":"ses_cli","part":{"type":"text","text":"FAKE_RESULT"}}
{"type":"step_finish","sessionID":"ses_cli"}
EOF
`

func setupMutateProject(t *testing.T, mode string) (projectDir, rulesPath, callFile, captureFile string) {
	t.Helper()
	projectDir = t.TempDir()
	rulesPath = writeIncludeFile(t, projectDir, "docs/rules.md", "V1")
	flowYAML := `name: mutate
steps:
  - id: first
    prompt: "first"
  - id: second
    prompt: 'R={{ .File "docs/rules.md" }}'
  - id: third
    prompt: "third"
`
	if err := os.MkdirAll(filepath.Join(projectDir, ".alurai"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, ".alurai", "flow.yaml"), []byte(flowYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	callFile = filepath.Join(t.TempDir(), "calls.txt")
	captureFile = filepath.Join(t.TempDir(), "captures.txt")
	t.Setenv("CALL_FILE", callFile)
	t.Setenv("CAPTURE_FILE", captureFile)
	t.Setenv("RULES_FILE", rulesPath)
	t.Setenv("MUTATED_MARKER", filepath.Join(t.TempDir(), "mutated"))
	t.Setenv("MUTATE_MODE", mode)
	return
}

func TestRunFileIncludeRereadsFileBeforeNextStep(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _, _, captureFile := setupMutateProject(t, "change")
	script := writeFakeOpenCode(t, mutateScript)

	var stdout, stderr bytes.Buffer
	code := run([]string{"run", "-dir", projectDir, "-bin", script, "-timeout", "10s"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	data, err := os.ReadFile(captureFile)
	if err != nil {
		t.Fatal(err)
	}
	captured := string(data)
	if !strings.HasPrefix(captured, "first\n") {
		t.Errorf("first prompt not captured correctly:\n%s", captured)
	}
	if !strings.Contains(captured, "R=V2\n") {
		t.Errorf("second step must use updated file content V2:\n%s", captured)
	}
	if strings.Contains(captured, "R=V1") {
		t.Errorf("second step must not use stale content V1:\n%s", captured)
	}
}

func TestRunFileIncludeFailureAtRenderSkipsRemainingSteps(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, rulesPath, callFile, _ := setupMutateProject(t, "delete")
	script := writeFakeOpenCode(t, mutateScript)

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"run",
		"-dir", projectDir,
		"-bin", script,
		"-save-output",
		"-timeout", "10s",
	}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	calls, err := os.ReadFile(callFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(calls), "CALL"); got != 1 {
		t.Errorf("fake opencode called %d times, want 1", got)
	}
	if !strings.Contains(stderr.String(), "[2/3] second ...\n") {
		t.Errorf("step 2 attempt should be reported before render fails: %q", stderr.String())
	}
	if strings.Contains(stderr.String(), "[3/3]") {
		t.Errorf("fail-fast violated: step 3 appeared in progress: %q", stderr.String())
	}
	if strings.Contains(stderr.String(), "SECRET") {
		t.Errorf("stderr leaks content: %q", stderr.String())
	}
	for _, part := range []string{"status: failed\n", "failed_step: second\n", "docs/rules.md", "not found"} {
		if !strings.Contains(stdout.String(), part) {
			t.Errorf("stdout report does not contain %q:\n%s", part, stdout.String())
		}
	}
	runID := extractRunID(t, stdout.String())
	artifactsDir := filepath.Join(projectDir, ".alurai", "runs", runID)
	rf := readRunFile(t, artifactsDir)
	if rf.Status != "failed" || len(rf.Steps) != 2 {
		t.Fatalf("run.json status/steps = %q/%d", rf.Status, len(rf.Steps))
	}
	if rf.Steps[1].ID != "second" || rf.Steps[1].Status != "failed" {
		t.Errorf("step 2 run.json = %+v", rf.Steps[1])
	}
	for _, part := range []string{"docs/rules.md", "not found"} {
		if !strings.Contains(rf.Error, part) {
			t.Errorf("run.json error %q does not contain %q", rf.Error, part)
		}
	}
	_, rawLog := readJSONLog(t, filepath.Join(artifactsDir, "alurai.log.jsonl"))
	if strings.Contains(rawLog, "{{ .File") || strings.Contains(rawLog, "R=V1") {
		t.Errorf("log leaks prompt content:\n%s", rawLog)
	}
	if _, err := os.Stat(rulesPath); !os.IsNotExist(err) {
		t.Errorf("test expected file to be deleted: %v", err)
	}
}

func TestRunFileIncludePreflightFailureCreatesNoRun(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projectDir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	flowYAML := `name: preflight
steps:
  - id: plan
    prompt: 'R={{ .File "docs/missing.md" }}'
`
	if err := os.MkdirAll(filepath.Join(projectDir, ".alurai"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, ".alurai", "flow.yaml"), []byte(flowYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	callFile := filepath.Join(t.TempDir(), "opencode-called")
	t.Setenv("CALL_FILE", callFile)
	script := writeFakeOpenCode(t, `#!/bin/sh
echo called >> "$CALL_FILE"
exit 0
`)

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"run",
		"-dir", projectDir,
		"-bin", script,
		"-save-output",
	}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout must be empty before a run exists: %q", stdout.String())
	}
	for _, part := range []string{"docs/missing.md", "not found", `step #1 "plan"`} {
		if !strings.Contains(stderr.String(), part) {
			t.Errorf("stderr %q does not contain %q", stderr.String(), part)
		}
	}
	if _, err := os.Stat(callFile); !os.IsNotExist(err) {
		t.Errorf("fake opencode must not be called: %v", err)
	}
	assertNoRunsDir(t, projectDir)
}
