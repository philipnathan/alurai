package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFileForTest(root, rel, content string) error {
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

func removeFileForTest(root, rel string) error {
	return os.Remove(filepath.Join(root, rel))
}

func TestRunRetryThenSucceed(t *testing.T) {
	f := mustFlow(t, `name: retry-ok
on_failure:
  retry:
    max_attempts: 3
    delay: 0s
    backoff: exponential
    max_delay: 1s
steps:
  - id: plan
    prompt: "PLAN {{ .Input }}"
  - id: review
    prompt: "REVIEW {{ .Steps.plan.Output }}"
`)
	h := &fakeHarness{}
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		switch len(h.calls) {
		case 1:
			return AgentResult{Output: "bad1", SessionID: "ses_p1", ExitCode: 1}, errors.New("boom-1")
		case 2:
			return AgentResult{Output: "bad2", SessionID: "ses_p2", ExitCode: 1}, errors.New("boom-2")
		case 3:
			return AgentResult{Output: "PLAN_OK", SessionID: "ses_p3"}, nil
		default:
			if !strings.Contains(req.Prompt, "REVIEW PLAN_OK") {
				return AgentResult{}, fmt.Errorf("unexpected review prompt: %q", req.Prompt)
			}
			return AgentResult{Output: "REVIEW_OK", SessionID: "ses_r"}, nil
		}
	}
	store := &fakeStore{createdRunID: "run-retry-ok"}
	r := newRunner(t, h, store)

	res, err := r.Run(context.Background(), f, RunOptions{Dir: "/project", Input: "topic"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != StatusSucceeded || res.Output != "REVIEW_OK" {
		t.Fatalf("result = %+v", res)
	}
	if len(h.calls) != 4 {
		t.Fatalf("harness calls = %d, want 4", len(h.calls))
	}
	if h.calls[0].Prompt != "PLAN topic" || h.calls[1].Prompt != "PLAN topic" || h.calls[2].Prompt != "PLAN topic" {
		t.Errorf("retry prompts = %q/%q/%q", h.calls[0].Prompt, h.calls[1].Prompt, h.calls[2].Prompt)
	}

	wantStatuses := []RunStatus{StatusFailed, StatusFailed, StatusSucceeded, StatusSucceeded}
	wantIDs := []string{"plan", "plan", "plan", "review"}
	wantAttempts := []int{1, 2, 3, 1}
	wantRetry := []int{1, 2, 3, 1}
	if len(res.Steps) != len(wantIDs) {
		t.Fatalf("steps recorded = %d, want %d", len(res.Steps), len(wantIDs))
	}
	for i, rec := range res.Steps {
		if rec.ID != wantIDs[i] || rec.Status != wantStatuses[i] ||
			rec.Attempt != wantAttempts[i] || rec.RetryAttempt != wantRetry[i] {
			t.Errorf("record[%d] = id=%q status=%q attempt=%d retry=%d, want %q %q %d %d",
				i, rec.ID, rec.Status, rec.Attempt, rec.RetryAttempt,
				wantIDs[i], wantStatuses[i], wantAttempts[i], wantRetry[i])
		}
	}
	if len(store.records) != 4 || len(store.artifacts) != 4 {
		t.Errorf("stored records/artifacts = %d/%d, want 4/4", len(store.records), len(store.artifacts))
	}
	if len(store.finishStatuses) != 1 || store.finishStatuses[0] != StatusSucceeded {
		t.Errorf("FinishRun statuses = %v", store.finishStatuses)
	}

	records := parseLogRecords(t, store.logBuf.String())
	retries := logsByMsg(records, "step failed; retrying")
	if len(retries) != 2 {
		t.Fatalf("retry warn count = %d, want 2\n%s", len(retries), store.logBuf.String())
	}
	for i, rec := range retries {
		if rec["level"] != "WARN" || rec["retry_attempt"] != float64(i+1) ||
			rec["next_retry_attempt"] != float64(i+2) || rec["max_attempts"] != float64(3) ||
			rec["retry_in_ms"] != float64(0) {
			t.Errorf("retry warn %d = %v", i, rec)
		}
	}
	if len(logsByLevel(records, "ERROR")) != 0 {
		t.Errorf("recovered retries must not log ERROR: %v", logsByLevel(records, "ERROR"))
	}
	// Intermediate failed attempts are recorded as failed step finishes.
	finished := logsByMsg(records, "step finished")
	if len(finished) != 4 || finished[0]["status"] != "failed" || finished[1]["status"] != "failed" || finished[2]["status"] != "succeeded" {
		t.Errorf("step finished logs = %v", finished)
	}
	if finished[2]["retry_attempt"] != float64(3) {
		t.Errorf("final plan retry_attempt = %v", finished[2]["retry_attempt"])
	}
}

func TestRunRetryExhaustedAborts(t *testing.T) {
	f := mustFlow(t, `name: retry-fail
on_failure:
  retry:
    max_attempts: 2
steps:
  - id: first
    prompt: "FIRST"
  - id: second
    prompt: "SECOND"
`)
	boom := errors.New("boom")
	h := &fakeHarness{fn: func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		return AgentResult{Output: "partial", ExitCode: 8}, boom
	}}
	store := &fakeStore{createdRunID: "run-retry-fail"}
	r := newRunner(t, h, store)

	res, err := r.Run(context.Background(), f, RunOptions{Dir: "/project"})
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, boom) {
		t.Errorf("error %v must wrap boom", err)
	}
	if len(h.calls) != 2 {
		t.Fatalf("harness calls = %d, want 2 (max_attempts)", len(h.calls))
	}
	if res.Status != StatusFailed || res.FailedStep != "first" {
		t.Errorf("result = %+v", res)
	}
	if len(res.Steps) != 2 || res.Steps[0].Status != StatusFailed || res.Steps[1].Status != StatusFailed {
		t.Errorf("steps = %+v", res.Steps)
	}
	if res.Steps[1].RetryAttempt != 2 || res.Steps[1].Attempt != 2 {
		t.Errorf("second attempt metadata = %+v", res.Steps[1])
	}
	if len(store.finishStatuses) != 1 || store.finishStatuses[0] != StatusFailed {
		t.Errorf("FinishRun statuses = %v", store.finishStatuses)
	}
	if !strings.Contains(store.finishErrors[0], `step #1 "first"`) {
		t.Errorf("FinishRun error = %q", store.finishErrors[0])
	}

	records := parseLogRecords(t, store.logBuf.String())
	if got := len(logsByMsg(records, "step failed; retrying")); got != 1 {
		t.Errorf("retry warns = %d, want 1", got)
	}
	errs := logsByLevel(records, "ERROR")
	if len(errs) != 1 || errs[0]["msg"] != "step failed" {
		t.Errorf("ERROR logs = %v, want one step failed", errs)
	}
}

func TestRunRetryDelayRespectsCancellation(t *testing.T) {
	f := mustFlow(t, `name: retry-delay
on_failure:
  retry:
    max_attempts: 3
    delay: 5s
steps:
  - id: first
    prompt: "FIRST"
`)
	h := &fakeHarness{fn: func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		return AgentResult{}, errors.New("transient")
	}}
	store := &fakeStore{createdRunID: "run-retry-delay"}
	r := newRunner(t, h, store)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	res, err := r.Run(ctx, f, RunOptions{Dir: "/project"})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected cancellation error")
	}
	if elapsed > time.Second {
		t.Errorf("cancellation during retry delay took %s, want a prompt return", elapsed)
	}
	if len(h.calls) != 1 {
		t.Errorf("harness calls = %d, want 1 (no retry after cancellation)", len(h.calls))
	}
	if !strings.Contains(err.Error(), "canceled") {
		t.Errorf("error = %q, want canceled", err)
	}
	if res.Status != StatusFailed || res.FailedStep != "first" {
		t.Errorf("result = %+v", res)
	}
	records := parseLogRecords(t, store.logBuf.String())
	if len(logsByMsg(records, "run cancelled")) != 1 {
		t.Errorf("run cancelled warn missing: %v", logsByMsg(records, "run cancelled"))
	}
	if len(logsByLevel(records, "ERROR")) != 1 {
		t.Errorf("ERROR logs = %v, want 1", logsByLevel(records, "ERROR"))
	}
}

func TestRunRetryHandlesEmptyAndInvalidJSONOutput(t *testing.T) {
	f := mustFlow(t, `name: retry-output
on_failure:
  retry:
    max_attempts: 3
steps:
  - id: qa
    prompt: "QA"
    output:
      format: json
      schema:
        required: [verdict, feedback]
        properties:
          verdict:
            type: string
            enum: [pass, fail]
          feedback:
            type: string
`)
	h := &fakeHarness{}
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		switch len(h.calls) {
		case 1:
			return AgentResult{Output: "   "}, nil
		case 2:
			return AgentResult{Output: `{"verdict":"pass"}`}, nil
		default:
			return AgentResult{Output: `{"verdict":"pass","feedback":"ok"}`, SessionID: "ses_ok"}, nil
		}
	}
	store := &fakeStore{createdRunID: "run-retry-output"}
	r := newRunner(t, h, store)
	res, err := r.Run(context.Background(), f, RunOptions{Dir: "/project"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != StatusSucceeded || len(h.calls) != 3 {
		t.Fatalf("result=%+v calls=%d", res, len(h.calls))
	}
	if len(res.Steps) != 3 {
		t.Fatalf("steps = %d, want 3", len(res.Steps))
	}
	if res.Steps[0].Status != StatusFailed || res.Steps[1].Status != StatusFailed || res.Steps[2].Status != StatusSucceeded {
		t.Errorf("statuses = %q/%q/%q", res.Steps[0].Status, res.Steps[1].Status, res.Steps[2].Status)
	}
	if string(store.artifacts[0].Output) != "   " || string(store.artifacts[1].Output) != `{"verdict":"pass"}` {
		t.Errorf("failed artifact outputs = %q/%q", store.artifacts[0].Output, store.artifacts[1].Output)
	}
	records := parseLogRecords(t, store.logBuf.String())
	if len(logsByLevel(records, "ERROR")) != 0 {
		t.Errorf("recovered output retries must not log ERROR")
	}
	// The failed JSON validation error must not leak raw field values to logs.
	if strings.Contains(store.logBuf.String(), `"verdict":"pass"`) {
		t.Errorf("log leaks raw JSON output:\n%s", store.logBuf.String())
	}
}

func TestRunRetryFreshTimeoutPerAttempt(t *testing.T) {
	f := mustFlow(t, `name: retry-timeout
on_failure:
  retry:
    max_attempts: 2
steps:
  - id: slow
    prompt: "SLOW"
`)
	h := &fakeHarness{}
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		if len(h.calls) == 1 {
			<-ctx.Done()
			return AgentResult{}, ctx.Err()
		}
		return AgentResult{Output: "OK"}, nil
	}
	store := &fakeStore{createdRunID: "run-retry-timeout"}
	r := newRunner(t, h, store)
	start := time.Now()
	res, err := r.Run(context.Background(), f, RunOptions{Dir: "/project", Timeout: 30 * time.Millisecond})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("retry timeout took %s", elapsed)
	}
	if res.Status != StatusSucceeded || len(h.calls) != 2 {
		t.Errorf("result=%+v calls=%d", res, len(h.calls))
	}
	if len(res.Steps) != 2 || res.Steps[0].Status != StatusFailed || !strings.Contains(res.Steps[0].Error, "step timeout exceeded") {
		t.Errorf("steps = %+v", res.Steps)
	}
}

type fakeLogError struct {
	full string
	safe string
}

func (e *fakeLogError) Error() string      { return e.full }
func (e *fakeLogError) LogMessage() string { return e.safe }

func TestRunOnFailureGotoRecoveryAndContext(t *testing.T) {
	f := mustFlow(t, `name: failure-goto
steps:
  - id: implement
    prompt: |
      {{- if .Failure.Step }}
      IMPL_RECOVER from={{ .Failure.Step }} round={{ .Failure.Round }} err={{ .Failure.Error }}
      {{- else }}
      IMPL_FRESH
      {{- end }}
  - id: qa
    prompt: "QA {{ .Steps.implement.Output }}"
    output:
      format: json
      schema:
        required: [verdict, feedback]
        properties:
          verdict:
            type: string
            enum: [pass, fail]
          feedback:
            type: string
    on_failure:
      action: goto
      goto: implement
      max_rounds: 2
`)
	failErr := &fakeLogError{full: "QA_FULL_SECRET_TAIL", safe: "provider temporarily unavailable"}
	h := &fakeHarness{}
	qaCalls := 0
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		switch {
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "IMPL_FRESH"):
			return AgentResult{Output: "IMPL_1", SessionID: "ses_i1"}, nil
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "IMPL_RECOVER"):
			if !strings.Contains(req.Prompt, "from=qa round=1 err=provider temporarily unavailable") {
				t.Errorf("recovery prompt = %q", req.Prompt)
			}
			return AgentResult{Output: "IMPL_2", SessionID: "ses_i2"}, nil
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "QA "):
			qaCalls++
			if qaCalls == 1 {
				return AgentResult{SessionID: "ses_q1", Stderr: []byte("QA_FULL_SECRET_TAIL")}, failErr
			}
			if !strings.Contains(req.Prompt, "QA IMPL_2") {
				t.Errorf("second QA prompt = %q", req.Prompt)
			}
			return AgentResult{Output: `{"verdict":"pass","feedback":"fixed"}`, SessionID: "ses_q2"}, nil
		default:
			return AgentResult{}, fmt.Errorf("unexpected prompt: %q", req.Prompt)
		}
	}
	store := &fakeStore{createdRunID: "run-failure-goto"}
	r := newRunner(t, h, store)

	res, err := r.Run(context.Background(), f, RunOptions{Dir: "/project"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != StatusSucceeded || res.Output != `{"verdict":"pass","feedback":"fixed"}` {
		t.Fatalf("result = %+v", res)
	}
	if len(h.calls) != 4 {
		t.Fatalf("harness calls = %d, want 4", len(h.calls))
	}

	wantIDs := []string{"implement", "qa", "implement", "qa"}
	wantStatuses := []RunStatus{StatusSucceeded, StatusFailed, StatusSucceeded, StatusSucceeded}
	wantAttempts := []int{1, 1, 2, 2}
	wantFailureFrom := []string{"", "", "qa", "qa"}
	wantFailureRound := []int{0, 0, 1, 1}
	if len(res.Steps) != len(wantIDs) {
		t.Fatalf("steps = %d, want %d", len(res.Steps), len(wantIDs))
	}
	for i, rec := range res.Steps {
		if rec.ID != wantIDs[i] || rec.Status != wantStatuses[i] || rec.Attempt != wantAttempts[i] ||
			rec.FailureFrom != wantFailureFrom[i] || rec.FailureRound != wantFailureRound[i] {
			t.Errorf("record[%d] = %+v", i, rec)
		}
	}
	if len(store.finishStatuses) != 1 || store.finishStatuses[0] != StatusSucceeded {
		t.Errorf("FinishRun statuses = %v", store.finishStatuses)
	}

	rawLog := store.logBuf.String()
	records := parseLogRecords(t, rawLog)
	selected := logsByMsg(records, "failure route selected")
	if len(selected) != 1 {
		t.Fatalf("failure route selected logs = %d, want 1\n%s", len(selected), rawLog)
	}
	sel := selected[0]
	if sel["step_id"] != "qa" || sel["failure_target"] != "implement" ||
		sel["failure_round"] != float64(1) || sel["max_rounds"] != float64(2) ||
		sel["failure_from"] != "" || sel["retry_attempt"] != float64(1) {
		t.Errorf("failure route log = %v", sel)
	}
	routing := logsByMsg(records, "step failed; routing on failure")
	if len(routing) != 1 || routing[0]["level"] != "WARN" {
		t.Errorf("routing warn = %v", routing)
	}
	if len(logsByLevel(records, "ERROR")) != 0 {
		t.Errorf("recovered failure goto must not log ERROR")
	}
	if strings.Contains(rawLog, "QA_FULL_SECRET_TAIL") {
		t.Errorf("log leaks full error detail:\n%s", rawLog)
	}
	// The recovered attempt record and next step see safe error only.
	if strings.Contains(h.calls[2].Prompt, "QA_FULL_SECRET_TAIL") {
		t.Errorf("recovery prompt leaks full error: %q", h.calls[2].Prompt)
	}
}

func TestRunOnFailureGotoLimitExceeded(t *testing.T) {
	f := mustFlow(t, `name: failure-limit
steps:
  - id: implement
    prompt: "IMPL {{ .Input }}"
  - id: qa
    prompt: "QA {{ .Steps.implement.Output }}"
    on_failure:
      action: goto
      goto: implement
      max_rounds: 2
`)
	qaCalls := 0
	h := &fakeHarness{}
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		if strings.HasPrefix(strings.TrimSpace(req.Prompt), "IMPL") {
			return AgentResult{Output: "IMPL_OK"}, nil
		}
		qaCalls++
		if qaCalls > 0 {
			return AgentResult{}, errors.New("qa broken")
		}
		return AgentResult{Output: "never"}, nil
	}
	store := &fakeStore{createdRunID: "run-failure-limit"}
	r := newRunner(t, h, store)

	res, err := r.Run(context.Background(), f, RunOptions{Dir: "/project"})
	if err == nil {
		t.Fatal("expected max_rounds error")
	}
	for _, part := range []string{`step #2 "qa"`, `on_failure goto "implement" exceeded max_rounds (2)`} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not contain %q", err.Error(), part)
		}
	}
	if res.Status != StatusFailed || res.FailedStep != "qa" {
		t.Errorf("result = %+v", res)
	}
	if len(h.calls) != 6 {
		t.Errorf("harness calls = %d, want 6 (3 implement + 3 qa)", len(h.calls))
	}
	if len(res.Steps) != 6 {
		t.Fatalf("steps = %d, want 6", len(res.Steps))
	}
	if got := []int{res.Steps[0].Attempt, res.Steps[2].Attempt, res.Steps[4].Attempt}; got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Errorf("implement attempts = %v, want 1,2,3", got)
	}
	if res.Steps[5].FailureRound != 2 || res.Steps[5].FailureFrom != "qa" {
		t.Errorf("last qa failure context = %+v", res.Steps[5])
	}
	if len(store.finishStatuses) != 1 || store.finishStatuses[0] != StatusFailed {
		t.Errorf("FinishRun statuses = %v", store.finishStatuses)
	}
	records := parseLogRecords(t, store.logBuf.String())
	if got := len(logsByMsg(records, "failure route selected")); got != 2 {
		t.Errorf("failure route selected count = %d, want 2", got)
	}
	errs := logsByLevel(records, "ERROR")
	if len(errs) != 1 || errs[0]["failure_target"] != "implement" ||
		errs[0]["failure_round"] != float64(2) || errs[0]["max_rounds"] != float64(2) {
		t.Errorf("ERROR logs = %v", errs)
	}
}

func TestRunOnFailureGotoForwardHandler(t *testing.T) {
	f := mustFlow(t, `name: failure-forward
steps:
  - id: first
    prompt: "FIRST"
    on_failure:
      action: goto
      goto: handler
      max_rounds: 1
  - id: skipped
    prompt: "SKIPPED"
  - id: handler
    prompt: "HANDLER {{ if .Failure.Step }}from={{ .Failure.Step }} round={{ .Failure.Round }} err={{ .Failure.Error }}{{ end }}"
`)
	h := &fakeHarness{fn: func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		if req.Prompt == "FIRST" {
			return AgentResult{}, errors.New("first failed")
		}
		return AgentResult{Output: "HANDLED"}, nil
	}}
	store := &fakeStore{createdRunID: "run-failure-forward"}
	r := newRunner(t, h, store)

	res, err := r.Run(context.Background(), f, RunOptions{Dir: "/project"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != StatusSucceeded || res.Output != "HANDLED" {
		t.Fatalf("result = %+v", res)
	}
	if len(h.calls) != 2 {
		t.Fatalf("harness calls = %d, want 2 (skipped must not run)", len(h.calls))
	}
	if !strings.Contains(h.calls[1].Prompt, "from=first round=1 err=first failed") {
		t.Errorf("handler prompt = %q", h.calls[1].Prompt)
	}
	if len(res.Steps) != 2 || res.Steps[0].ID != "first" || res.Steps[0].Status != StatusFailed ||
		res.Steps[1].ID != "handler" || res.Steps[1].Status != StatusSucceeded ||
		res.Steps[1].FailureFrom != "first" || res.Steps[1].FailureRound != 1 {
		t.Errorf("steps = %+v", res.Steps)
	}
}

func TestRunOnFailureStepPolicyReplacesFlowDefault(t *testing.T) {
	f := mustFlow(t, `name: override
on_failure:
  retry:
    max_attempts: 3
steps:
  - id: first
    prompt: "FIRST"
  - id: second
    prompt: "SECOND"
    on_failure: {}
`)
	callsFirst, callsSecond := 0, 0
	h := &fakeHarness{}
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		if req.Prompt == "FIRST" {
			callsFirst++
			if callsFirst < 2 {
				return AgentResult{}, errors.New("first transient")
			}
			return AgentResult{Output: "first ok"}, nil
		}
		callsSecond++
		return AgentResult{}, errors.New("second fails")
	}
	store := &fakeStore{createdRunID: "run-override"}
	r := newRunner(t, h, store)
	res, err := r.Run(context.Background(), f, RunOptions{Dir: "/project"})
	if err == nil {
		t.Fatal("expected second step failure")
	}
	if callsFirst != 2 || callsSecond != 1 {
		t.Errorf("calls first/second = %d/%d, want 2/1", callsFirst, callsSecond)
	}
	if res.Status != StatusFailed || res.FailedStep != "second" {
		t.Errorf("result = %+v", res)
	}
	if len(res.Steps) != 3 || res.Steps[0].Status != StatusFailed || res.Steps[1].Status != StatusSucceeded ||
		res.Steps[2].Status != StatusFailed || res.Steps[2].RetryAttempt != 1 {
		t.Errorf("steps = %+v", res.Steps)
	}
}

func TestRunPromptRenderErrorNotRetried(t *testing.T) {
	f := mustFlow(t, `name: prompt-error
on_failure:
  retry:
    max_attempts: 3
steps:
  - id: first
    prompt: "FIRST"
  - id: second
    prompt: 'R={{ .File "rules.md" }}'
`)
	root := t.TempDir()
	if err := writeFileForTest(root, "rules.md", "V1"); err != nil {
		t.Fatal(err)
	}
	h := &fakeHarness{}
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		if req.Prompt == "FIRST" {
			return AgentResult{Output: "one"}, nil
		}
		return AgentResult{Output: "two"}, nil
	}
	// Delete after validation inside first harness call? Easier: write flow
	// file with .File then delete after Validate occurs before CreateRun; the
	// engine validates before calling harness. Trigger deletion via fake store
	// CreateRun hook.
	store := &fakeStore{createdRunID: "run-prompt-error"}
	store.onCreate = func() {
		if err := removeFileForTest(root, "rules.md"); err != nil {
			t.Fatal(err)
		}
	}
	r := newRunner(t, h, store)
	res, err := r.Run(context.Background(), f, RunOptions{Dir: root})
	if err == nil {
		t.Fatal("expected prompt failure")
	}
	if !strings.Contains(err.Error(), "failed to render prompt") || !strings.Contains(err.Error(), "rules.md") {
		t.Errorf("error = %q", err)
	}
	if len(h.calls) != 1 {
		t.Errorf("harness calls = %d, want 1 (no retry for prompt error)", len(h.calls))
	}
	if len(res.Steps) != 2 || res.Steps[1].Status != StatusFailed {
		t.Errorf("steps = %+v", res.Steps)
	}
}
