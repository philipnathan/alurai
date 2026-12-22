package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunPromptFileRereadPerAttempt(t *testing.T) {
	root := t.TempDir()
	skill := filepath.Join(root, ".alurai", "skills", "plan", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skill, []byte("Attempt template {{ .Input }}"), 0o644); err != nil {
		t.Fatal(err)
	}

	f := mustFlow(t, `name: prompt-file-retry
on_failure:
  retry:
    max_attempts: 2
steps:
  - id: plan
    prompt_file: .alurai/skills/plan/SKILL.md
`)
	calls := 0
	h := &fakeHarness{}
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		calls++
		if calls == 1 {
			if err := os.WriteFile(skill, []byte("UPDATED template {{ .Input }}"), 0o644); err != nil {
				return AgentResult{}, err
			}
			return AgentResult{}, errors.New("temporary failure")
		}
		return AgentResult{Output: "OK", SessionID: "ses_ok"}, nil
	}
	store := &fakeStore{createdRunID: "run-prompt-file"}
	r := newRunner(t, h, store)
	res, err := r.Run(context.Background(), f, RunOptions{Dir: root, Input: "topic"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != StatusSucceeded || len(h.calls) != 2 {
		t.Fatalf("result=%+v calls=%d", res, len(h.calls))
	}
	if h.calls[0].Prompt != "Attempt template topic" {
		t.Errorf("first prompt = %q", h.calls[0].Prompt)
	}
	if h.calls[1].Prompt != "UPDATED template topic" {
		t.Errorf("second prompt = %q", h.calls[1].Prompt)
	}
	if string(store.artifacts[0].Prompt) != "Attempt template topic" ||
		string(store.artifacts[1].Prompt) != "UPDATED template topic" {
		t.Errorf("artifact prompts = %q / %q", store.artifacts[0].Prompt, store.artifacts[1].Prompt)
	}
	rawLog := store.logBuf.String()
	for _, secret := range []string{"Attempt template", "UPDATED template", "topic", "SKILL.md"} {
		if strings.Contains(rawLog, secret) {
			t.Errorf("log leaks %q:\n%s", secret, rawLog)
		}
	}
}

func TestRunPromptFileMissingAtRuntimeNotRetried(t *testing.T) {
	root := t.TempDir()
	skill := filepath.Join(root, ".alurai", "skills", "second", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skill, []byte("SECOND"), 0o644); err != nil {
		t.Fatal(err)
	}

	f := mustFlow(t, `name: prompt-file-missing
on_failure:
  retry:
    max_attempts: 3
steps:
  - id: first
    prompt: "FIRST"
  - id: second
    prompt_file: .alurai/skills/second/SKILL.md
`)
	h := &fakeHarness{fn: func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		return AgentResult{Output: "first ok"}, nil
	}}
	store := &fakeStore{createdRunID: "run-prompt-file-missing"}
	store.onCreate = func() {
		if err := os.Remove(skill); err != nil {
			t.Fatal(err)
		}
	}
	r := newRunner(t, h, store)
	res, err := r.Run(context.Background(), f, RunOptions{Dir: root})
	if err == nil {
		t.Fatal("expected runtime prompt_file load failure")
	}
	for _, part := range []string{`step #2 "second"`, "failed to load prompt file", ".alurai/skills/second/SKILL.md", "not found"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not contain %q", err.Error(), part)
		}
	}
	if len(h.calls) != 1 {
		t.Errorf("harness calls = %d, want 1", len(h.calls))
	}
	if res.Status != StatusFailed || res.FailedStep != "second" {
		t.Errorf("result = %+v", res)
	}
	if len(res.Steps) != 2 || res.Steps[1].Status != StatusFailed || res.Steps[1].RetryAttempt != 1 {
		t.Errorf("steps = %+v", res.Steps)
	}
	if got := len(parseLogRecords(t, store.logBuf.String())); got == 0 {
		t.Error("expected logs")
	}
}
