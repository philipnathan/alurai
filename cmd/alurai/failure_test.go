package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const cliFailureFlow = `version: 1
name: cli-failure
on_failure:
  retry:
    max_attempts: 2
    delay: 0s
steps:
  - id: plan
    prompt_file: .alurai/skills/plan/SKILL.md
  - id: next
    prompt: "NEXT {{ .Steps.plan.Output }}"
`

func TestRunPromptFileAndRetryWithArtifacts(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, cliFailureFlow)
	writeIncludeFile(t, projectDir, ".alurai/skills/plan/SKILL.md", "SKILL_PROMPT {{ .Input }}")

	capture := filepath.Join(t.TempDir(), "captured-prompts.txt")
	countFile := filepath.Join(t.TempDir(), "plan-count")
	scriptBody := `marker="__COUNT__"
capture="__CAPTURE__"
for arg in "$@"; do prompt="$arg"; done
printf '%s\n---\n' "$prompt" >> "$capture"
case "$prompt" in
  SKILL_PROMPT\ topic*)
    n=0
    if [ -f "$marker" ]; then n=$(cat "$marker"); fi
    n=$((n + 1))
    printf '%s' "$n" > "$marker"
    if [ "$n" -eq 1 ]; then
      echo "TRANSIENT_SECRET_STDERR" >&2
      exit 1
    fi
    cat <<'EOF'
{"type":"step_start","sessionID":"ses_plan"}
{"type":"text","sessionID":"ses_plan","part":{"type":"text","text":"PLAN_OK"}}
{"type":"step_finish","sessionID":"ses_plan"}
EOF
    ;;
  NEXT\ PLAN_OK)
    cat <<'EOF'
{"type":"step_start","sessionID":"ses_next"}
{"type":"text","sessionID":"ses_next","part":{"type":"text","text":"ALL_DONE"}}
{"type":"step_finish","sessionID":"ses_next"}
EOF
    ;;
  *)
    echo "unexpected prompt: $prompt" >&2
    exit 1
    ;;
esac
`
	scriptBody = strings.ReplaceAll(scriptBody, "__COUNT__", countFile)
	scriptBody = strings.ReplaceAll(scriptBody, "__CAPTURE__", capture)
	script := writeFakeOpenCode(t, scriptBody)

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"run", "-dir", projectDir, "-bin", script, "-save-output", "-input", "topic",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	report := stdout.String()
	for _, part := range []string{
		"status: succeeded\n",
		"steps: plan=failed, plan=succeeded, next=succeeded\n",
		"output:\nALL_DONE\n",
	} {
		if !strings.Contains(report, part) {
			t.Errorf("report missing %q:\n%s", part, report)
		}
	}
	if strings.Contains(report, "TRANSIENT_SECRET_STDERR") {
		t.Errorf("report leaks stderr tail on retried attempt? report:\n%s", report)
	}

	prompts, err := os.ReadFile(capture)
	if err != nil {
		t.Fatalf("read captured prompts: %v", err)
	}
	if got := strings.Count(string(prompts), "SKILL_PROMPT topic\n---\n"); got != 2 {
		t.Errorf("skill prompt captured %d times, want 2:\n%s", got, prompts)
	}
	if !strings.Contains(string(prompts), "NEXT PLAN_OK\n---\n") {
		t.Errorf("second step did not receive prior output:\n%s", prompts)
	}

	runID := extractRunID(t, report)
	artifactsDir := filepath.Join(projectDir, ".alurai", "runs", runID)
	rf := readRunFile(t, artifactsDir)
	if rf.Status != "succeeded" || len(rf.Steps) != 3 {
		t.Fatalf("run.json status/steps = %q/%d: %+v", rf.Status, len(rf.Steps), rf.Steps)
	}
	if rf.Steps[0].Status != "failed" || rf.Steps[0].RetryAttempt != 1 || rf.Steps[0].Attempt != 1 {
		t.Errorf("attempt 1 record = %+v", rf.Steps[0])
	}
	if rf.Steps[1].Status != "succeeded" || rf.Steps[1].RetryAttempt != 2 || rf.Steps[1].Attempt != 2 {
		t.Errorf("attempt 2 record = %+v", rf.Steps[1])
	}
	if rf.Steps[2].Status != "succeeded" || rf.Steps[2].ID != "next" {
		t.Errorf("attempt 3 record = %+v", rf.Steps[2])
	}
	for _, name := range []string{
		"01_plan.prompt.txt", "01_plan.output.txt", "01_plan.events.ndjson", "01_plan.stderr.txt",
		"01_plan.attempt-2.prompt.txt", "01_plan.attempt-2.output.txt",
		"01_plan.attempt-2.events.ndjson", "01_plan.attempt-2.stderr.txt",
	} {
		if _, err := os.Stat(filepath.Join(artifactsDir, name)); err != nil {
			t.Errorf("artifact %s missing: %v", name, err)
		}
	}
	rendered, err := os.ReadFile(filepath.Join(artifactsDir, "01_plan.attempt-2.prompt.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(rendered) != "SKILL_PROMPT topic" {
		t.Errorf("attempt 2 prompt artifact = %q", rendered)
	}

	logs, rawLog := readJSONLog(t, filepath.Join(artifactsDir, "alurai.log.jsonl"))
	if len(logsWith(t, logs, "msg", "step failed; retrying")) != 1 {
		t.Errorf("retry warn missing in log:\n%s", rawLog)
	}
	for _, secret := range []string{"SKILL_PROMPT", "topic", "PLAN_OK", "ALL_DONE", "TRANSIENT_SECRET_STDERR"} {
		if strings.Contains(rawLog, secret) {
			t.Errorf("log leaks %q:\n%s", secret, rawLog)
		}
	}
}

func TestValidatePromptFileAndFailureConfigOffline(t *testing.T) {
	cases := []struct {
		name       string
		flow       string
		setup      func(t *testing.T, projectDir string)
		wantStderr []string
	}{
		{
			name: "missing prompt_file",
			flow: `name: missing-skill
steps:
  - id: plan
    prompt_file: .alurai/skills/plan/SKILL.md
`,
			wantStderr: []string{"flow.yaml", "failed to load prompt file", ".alurai/skills/plan/SKILL.md", "not found"},
		},
		{
			name: "invalid on_failure",
			flow: `name: bad-failure
on_failure:
  action: goto
steps:
  - id: plan
    prompt: "hello"
`,
			wantStderr: []string{"flow.yaml", "on_failure.goto", "required"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateGlobalConfig(t)
			projectDir, _ := setupProject(t, tc.flow)
			if tc.setup != nil {
				tc.setup(t, projectDir)
			}
			marker := installOpenCodeSentinel(t)
			t.Chdir(projectDir)

			var stdout, stderr bytes.Buffer
			code := run([]string{"validate"}, &stdout, &stderr)
			if code != 1 {
				t.Fatalf("exit code = %d, want 1; stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout must be empty, got %q", stdout.String())
			}
			for _, part := range tc.wantStderr {
				if !strings.Contains(stderr.String(), part) {
					t.Errorf("stderr %q does not contain %q", stderr.String(), part)
				}
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Errorf("validate invoked opencode: %v", err)
			}
			assertNoRunsDir(t, projectDir)
		})
	}
}
