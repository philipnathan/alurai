package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alurai/internal/flow"
)

func writeEngineFile(t *testing.T, root, rel, content string) string {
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

func TestRunPromptFileIncludeAndLogPrivacy(t *testing.T) {
	root := t.TempDir()
	const rule = "SECRET_RULE_CONTENT {{ .Input }}"
	writeEngineFile(t, root, "docs/rules.md", rule)

	f := mustFlow(t, `name: include
steps:
  - id: plan
    prompt: |
      RULES:
      {{ .File "docs/rules.md" }}
      INPUT: {{ .Input }}
  - id: review
    prompt: |
      PLAN={{ .Steps.plan.Output }}|RULES={{ .File "docs/rules.md" }}
`)
	h := &fakeHarness{}
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		if len(h.calls) == 1 {
			return AgentResult{Output: "SECRET_OUTPUT_456", SessionID: "ses_1"}, nil
		}
		return AgentResult{Output: "DONE", SessionID: "ses_2"}, nil
	}
	store := &fakeStore{createdRunID: "run-include"}
	r := newRunner(t, h, store)

	res, err := r.Run(context.Background(), f, RunOptions{Dir: root, Input: "SECRET_INPUT_123", Timeout: time.Minute})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != StatusSucceeded {
		t.Fatalf("Status = %q", res.Status)
	}
	if len(h.calls) != 2 {
		t.Fatalf("harness call count = %d, want 2", len(h.calls))
	}
	wantPrompt1 := "RULES:\n" + rule + "\nINPUT: SECRET_INPUT_123\n"
	if h.calls[0].Prompt != wantPrompt1 {
		t.Errorf("prompt 1 = %q, want %q", h.calls[0].Prompt, wantPrompt1)
	}
	wantPrompt2 := "PLAN=SECRET_OUTPUT_456|RULES=" + rule + "\n"
	if h.calls[1].Prompt != wantPrompt2 {
		t.Errorf("prompt 2 = %q, want %q", h.calls[1].Prompt, wantPrompt2)
	}
	if string(store.artifacts[0].Prompt) != wantPrompt1 {
		t.Errorf("artifact prompt 1 = %q", store.artifacts[0].Prompt)
	}
	if string(store.artifacts[1].Prompt) != wantPrompt2 {
		t.Errorf("artifact prompt 2 = %q", store.artifacts[1].Prompt)
	}
	rawLog := store.logBuf.String()
	for _, secret := range []string{"SECRET_RULE_CONTENT", "SECRET_INPUT_123", "SECRET_OUTPUT_456", "{{ .Input }}", "RULES:", "PLAN="} {
		if strings.Contains(rawLog, secret) {
			t.Errorf("log leaks %q:\n%s", secret, rawLog)
		}
	}
}

func TestRunFileIncludeValidationFailureCreatesNoRun(t *testing.T) {
	root := t.TempDir()
	f := mustFlow(t, `name: missing
steps:
  - id: plan
    prompt: 'Use {{ .File "docs/missing.md" }}'
`)
	h := &fakeHarness{}
	store := &fakeStore{createdRunID: "run-must-not-exist"}
	r := newRunner(t, h, store)

	_, err := r.Run(context.Background(), f, RunOptions{Dir: root, Timeout: time.Minute})
	if err == nil {
		t.Fatal("expected validation error")
	}
	for _, part := range []string{"docs/missing.md", "not found"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not contain %q", err, part)
		}
	}
	if store.createCalls != 0 {
		t.Errorf("CreateRun called %d times, want 0", store.createCalls)
	}
	if len(h.calls) != 0 {
		t.Errorf("harness called %d times, want 0", len(h.calls))
	}
	if len(store.records) != 0 {
		t.Errorf("RecordStep called %d times, want 0", len(store.records))
	}
}

func TestRunRereadsFilePerStep(t *testing.T) {
	root := t.TempDir()
	path := writeEngineFile(t, root, "docs/rules.md", "V1")

	f := mustFlow(t, `name: reread
steps:
  - id: one
    prompt: 'R={{ .File "docs/rules.md" }}'
  - id: two
    prompt: 'R={{ .File "docs/rules.md" }}'
`)
	h := &fakeHarness{}
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		if len(h.calls) == 1 {
			if err := os.WriteFile(path, []byte("V2"), 0o644); err != nil {
				return AgentResult{}, err
			}
		}
		return AgentResult{Output: "OUT", SessionID: "ses"}, nil
	}
	store := &fakeStore{createdRunID: "run-reread"}
	r := newRunner(t, h, store)

	res, err := r.Run(context.Background(), f, RunOptions{Dir: root, Timeout: time.Minute})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != StatusSucceeded {
		t.Fatalf("Status = %q", res.Status)
	}
	if len(h.calls) != 2 {
		t.Fatalf("harness call count = %d, want 2", len(h.calls))
	}
	if h.calls[0].Prompt != "R=V1" {
		t.Errorf("step 1 prompt = %q, want R=V1", h.calls[0].Prompt)
	}
	if h.calls[1].Prompt != "R=V2" {
		t.Errorf("step 2 prompt = %q, want R=V2", h.calls[1].Prompt)
	}
}

func TestRunFileFailureAtRenderStepSkipsHarness(t *testing.T) {
	cases := []struct {
		name     string
		mutate   func(t *testing.T, path string)
		wantPart []string
	}{
		{
			name: "deleted",
			mutate: func(t *testing.T, path string) {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			},
			wantPart: []string{"docs/rules.md", "not found"},
		},
		{
			name: "oversized",
			mutate: func(t *testing.T, path string) {
				content := strings.Repeat("z", flow.MaxPromptFileBytes+1)
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			wantPart: []string{"docs/rules.md", "too large", "1048576"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := writeEngineFile(t, root, "docs/rules.md", "SECRET_RULE_CONTENT")
			f := mustFlow(t, `name: mutate
steps:
  - id: first
    prompt: "plain"
  - id: second
    prompt: 'R={{ .File "docs/rules.md" }}'
  - id: third
    prompt: "plain"
`)
			h := &fakeHarness{}
			h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
				tc.mutate(t, path)
				return AgentResult{Output: "OUT1", SessionID: "ses"}, nil
			}
			store := &fakeStore{createdRunID: "run-mutate"}
			r := newRunner(t, h, store)

			res, err := r.Run(context.Background(), f, RunOptions{Dir: root, Timeout: time.Minute, LogLevel: 0})
			if err == nil {
				t.Fatal("expected run failure")
			}
			for _, part := range append([]string{"second", "failed to render prompt"}, tc.wantPart...) {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q does not contain %q", err, part)
				}
			}
			if len(h.calls) != 1 {
				t.Errorf("harness call count = %d, want 1", len(h.calls))
			}
			if res.Status != StatusFailed || res.FailedStep != "second" {
				t.Errorf("result status/failed = %q/%q", res.Status, res.FailedStep)
			}
			if len(store.records) != 2 {
				t.Fatalf("recorded steps = %d, want 2", len(store.records))
			}
			if store.records[0].Status != StatusSucceeded || store.records[1].Status != StatusFailed {
				t.Errorf("recorded statuses = %q/%q", store.records[0].Status, store.records[1].Status)
			}
			rawLog := store.logBuf.String()
			if strings.Contains(rawLog, "SECRET_RULE_CONTENT") {
				t.Errorf("log leaks file content:\n%s", rawLog)
			}
		})
	}
}
