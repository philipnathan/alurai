package engine_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alurai/internal/engine"
	"alurai/internal/flow"
	"alurai/internal/store/filerun"
)

type resumeHarness struct {
	calls []engine.AgentRequest
	fn    func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error)
}

func (h *resumeHarness) Run(ctx context.Context, req engine.AgentRequest) (engine.AgentResult, error) {
	h.calls = append(h.calls, req)
	call := len(h.calls)
	if h.fn != nil {
		return h.fn(ctx, call, req)
	}
	return engine.AgentResult{Output: fmt.Sprintf("OUT%d", call), SessionID: fmt.Sprintf("ses_%d", call)}, nil
}

func parseFlow(t *testing.T, yaml string) *flow.Flow {
	t.Helper()
	f, err := flow.Parse([]byte(yaml))
	if err != nil {
		t.Fatalf("parse flow: %v", err)
	}
	return f
}

func setupEngineProject(t *testing.T, yaml string) (string, *flow.Flow) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".alurai"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".alurai", "flow.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, parseFlow(t, yaml)
}

func newEngineRunner(t *testing.T, h engine.Harness, store engine.RunStore) *engine.Runner {
	t.Helper()
	r, err := engine.NewRunner(h, store, nil)
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	return r
}

func readRunJSON(t *testing.T, dir, runID string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, ".alurai", "runs", runID, "run.json"))
	if err != nil {
		t.Fatalf("read run.json: %v", err)
	}
	var v map[string]any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("unmarshal run.json: %v\n%s", err, data)
	}
	return v
}

const threeStepFlow = `version: 1
name: resume-three
steps:
  - id: plan
    prompt: "Plan: {{ .Input }}"
  - id: implement
    prompt: "Implement: {{ .Steps.plan.Output }}"
  - id: review
    prompt: "Review: {{ .Steps.implement.Output }}"
`

func TestResumeSkipsSucceededStepsAndRerunsFailedAsNewAttempt(t *testing.T) {
	dir, f := setupEngineProject(t, threeStepFlow)
	store := filerun.New(dir)
	h := &resumeHarness{}
	failImplement := true
	h.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
		switch {
		case strings.HasPrefix(req.Prompt, "Plan:"):
			return engine.AgentResult{Output: "PLAN_OUT", SessionID: "ses_plan"}, nil
		case strings.HasPrefix(req.Prompt, "Implement:") && failImplement:
			return engine.AgentResult{ExitCode: 1, SessionID: "ses_impl"}, errors.New("boom")
		case strings.HasPrefix(req.Prompt, "Implement:"):
			return engine.AgentResult{Output: "IMPL_OUT", SessionID: "ses_impl2"}, nil
		default:
			return engine.AgentResult{Output: "REVIEW_OUT", SessionID: "ses_rev"}, nil
		}
	}
	runner := newEngineRunner(t, h, store)
	res, err := runner.Run(context.Background(), f, engine.RunOptions{
		Dir: dir, Input: "topic", Timeout: time.Minute, FlowPath: filepath.Join(dir, ".alurai", "flow.yaml"), SaveOutput: true,
	})
	if err == nil || res.Status != engine.StatusFailed {
		t.Fatalf("initial Run status/err = %q/%v, want failed", res.Status, err)
	}
	runID := res.RunID
	if len(h.calls) != 2 {
		t.Fatalf("initial harness calls = %d, want 2", len(h.calls))
	}
	runPath := filepath.Join(dir, ".alurai", "runs", runID)
	oldAttemptPrompt, err := os.ReadFile(filepath.Join(runPath, "02_implement.prompt.txt"))
	if err != nil {
		t.Fatalf("read old attempt prompt: %v", err)
	}

	failImplement = false
	beforeResumeCalls := len(h.calls)
	res, err = runner.Resume(context.Background(), engine.ResumeOptions{RunID: runID, Dir: dir, LogLevel: 0})
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if res.Status != engine.StatusSucceeded || res.Output != "REVIEW_OUT" || res.RunID != runID {
		t.Fatalf("resumed result = %+v", res)
	}
	newCalls := h.calls[beforeResumeCalls:]
	if len(newCalls) != 2 {
		t.Fatalf("resume harness calls = %d, want 2 (no re-run of succeeded plan): %+v", len(newCalls), newCalls)
	}
	if newCalls[0].Prompt != "Implement: PLAN_OUT" {
		t.Errorf("resumed implement prompt = %q", newCalls[0].Prompt)
	}
	if newCalls[1].Prompt != "Review: IMPL_OUT" {
		t.Errorf("resumed review prompt = %q", newCalls[1].Prompt)
	}

	rf := readRunJSON(t, dir, runID)
	if rf["status"] != "succeeded" || rf["resume_count"] != float64(1) || rf["run_id"] != runID {
		t.Errorf("run.json status/run_id/resume_count = %v/%v/%v", rf["status"], rf["run_id"], rf["resume_count"])
	}
	steps, ok := rf["steps"].([]any)
	if !ok || len(steps) != 4 {
		t.Fatalf("run.json steps = %v, want 4 attempts", rf["steps"])
	}
	lastImpl := steps[2].(map[string]any)
	if lastImpl["id"] != "implement" || lastImpl["attempt"] != float64(2) || lastImpl["status"] != "succeeded" {
		t.Errorf("implement attempt 2 record = %v", lastImpl)
	}
	// Old attempt file retained; new attempt uses suffix.
	gotOld, _ := os.ReadFile(filepath.Join(runPath, "02_implement.prompt.txt"))
	if string(gotOld) != string(oldAttemptPrompt) {
		t.Errorf("old attempt prompt overwritten: %q vs %q", gotOld, oldAttemptPrompt)
	}
	newPrompt, err := os.ReadFile(filepath.Join(runPath, "02_implement.attempt-2.prompt.txt"))
	if err != nil || string(newPrompt) != "Implement: PLAN_OUT" {
		t.Errorf("attempt 2 prompt file = %q, %v", newPrompt, err)
	}
}

func TestResumeRestoresLoopAndJSONValuesForPromptParity(t *testing.T) {
	t.Run("loop context and pending route target", func(t *testing.T) {
		flowYAML := `version: 1
name: loop-parity
steps:
  - id: implement
    prompt: "{{ if .Loop.From }}REWORK loop={{ .Loop.From }}/{{ .Loop.Round }}{{ else }}INITIAL{{ end }}"
  - id: qa
    prompt: "QA {{ .Input }}"
    output:
      format: json
      schema:
        required: [verdict]
        properties:
          verdict: {type: string}
    route:
      - when: {verdict: pass}
        goto: implement
        max_rounds: 2
  - id: review
    prompt: "REVIEW {{ .Steps.implement.Output }}"
`
		controlPrompt := func() string {
			dir, f := setupEngineProject(t, flowYAML)
			store := filerun.New(dir)
			h := &resumeHarness{}
			qaCalls := 0
			h.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
				switch {
				case strings.HasPrefix(req.Prompt, "INITIAL"):
					return engine.AgentResult{Output: "INITIAL_OUT"}, nil
				case strings.HasPrefix(req.Prompt, "REWORK"):
					return engine.AgentResult{Output: "REWORK_OUT"}, nil
				case strings.HasPrefix(req.Prompt, "QA"):
					qaCalls++
					if qaCalls == 1 {
						return engine.AgentResult{Output: `{"verdict":"pass"}`}, nil
					}
					return engine.AgentResult{Output: `{"verdict":"done"}`}, nil
				default:
					return engine.AgentResult{Output: "REVIEWED"}, nil
				}
			}
			r := newEngineRunner(t, h, store)
			if _, err := r.Run(context.Background(), f, engine.RunOptions{Dir: dir, Input: "first", FlowPath: filepath.Join(dir, ".alurai", "flow.yaml")}); err != nil {
				t.Fatalf("control run: %v", err)
			}
			if len(h.calls) < 3 || !strings.HasPrefix(h.calls[2].Prompt, "REWORK") {
				t.Fatalf("control calls missing rework: %+v", h.calls)
			}
			return h.calls[2].Prompt
		}()

		dir, f := setupEngineProject(t, flowYAML)
		store := filerun.New(dir)
		ctx, cancel := context.WithCancel(context.Background())
		h := &resumeHarness{}
		h.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
			switch {
			case strings.HasPrefix(req.Prompt, "INITIAL"):
				return engine.AgentResult{Output: "INITIAL_OUT"}, nil
			case strings.HasPrefix(req.Prompt, "QA"):
				return engine.AgentResult{Output: `{"verdict":"pass"}`}, nil
			default:
				cancel()
				return engine.AgentResult{}, ctx.Err()
			}
		}
		r := newEngineRunner(t, h, store)
		res, err := r.Run(ctx, f, engine.RunOptions{Dir: dir, Input: "first", FlowPath: filepath.Join(dir, ".alurai", "flow.yaml")})
		if err == nil || res.Status != engine.StatusFailed {
			t.Fatalf("interrupted run status=%q err=%v", res.Status, err)
		}
		h2 := &resumeHarness{}
		h2.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
			switch {
			case strings.HasPrefix(req.Prompt, "REWORK"):
				return engine.AgentResult{Output: "REWORK_OUT"}, nil
			case strings.HasPrefix(req.Prompt, "QA"):
				return engine.AgentResult{Output: `{"verdict":"done"}`}, nil
			default:
				return engine.AgentResult{Output: "REVIEWED"}, nil
			}
		}
		r2 := newEngineRunner(t, h2, store)
		res2, err := r2.Resume(context.Background(), engine.ResumeOptions{RunID: res.RunID, Dir: dir})
		if err != nil || res2.Status != engine.StatusSucceeded {
			t.Fatalf("resume loop status=%q err=%v", res2.Status, err)
		}
		if len(h2.calls) != 3 {
			t.Fatalf("resume calls = %d, want 3 (rework, qa, review)", len(h2.calls))
		}
		if h2.calls[0].Prompt != controlPrompt {
			t.Errorf("resumed rework prompt = %q, want control %q", h2.calls[0].Prompt, controlPrompt)
		}
	})

	t.Run("validated JSON values restored exactly", func(t *testing.T) {
		flowYAML := `version: 1
name: json-parity
steps:
  - id: qa
    prompt: "QA"
    output:
      format: json
      schema:
        required: [verdict, score]
        properties:
          verdict: {type: string}
          score: {type: number}
  - id: review
    prompt: "REVIEW verdict={{ .Steps.qa.JSON.verdict }} score={{ .Steps.qa.JSON.score }}"
`
		const qaOutput = `{"verdict":"pass","score":12345678901234567890}`
		controlDir, controlFlow := setupEngineProject(t, flowYAML)
		controlHarness := &resumeHarness{}
		controlHarness.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
			if call == 1 {
				return engine.AgentResult{Output: qaOutput}, nil
			}
			return engine.AgentResult{Output: "REVIEWED"}, nil
		}
		controlRunner := newEngineRunner(t, controlHarness, filerun.New(controlDir))
		if _, err := controlRunner.Run(context.Background(), controlFlow, engine.RunOptions{Dir: controlDir, FlowPath: filepath.Join(controlDir, ".alurai", "flow.yaml")}); err != nil {
			t.Fatalf("control run: %v", err)
		}
		wantPrompt := controlHarness.calls[1].Prompt

		dir, f := setupEngineProject(t, flowYAML)
		store := filerun.New(dir)
		ctx, cancel := context.WithCancel(context.Background())
		h := &resumeHarness{}
		h.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
			if call == 1 {
				return engine.AgentResult{Output: qaOutput}, nil
			}
			cancel()
			return engine.AgentResult{}, ctx.Err()
		}
		r := newEngineRunner(t, h, store)
		res, err := r.Run(ctx, f, engine.RunOptions{Dir: dir, FlowPath: filepath.Join(dir, ".alurai", "flow.yaml")})
		if err == nil || res.Status != engine.StatusFailed {
			t.Fatalf("interrupted json run status=%q err=%v", res.Status, err)
		}
		raw, _ := os.ReadFile(filepath.Join(dir, ".alurai", "runs", res.RunID, "run.json"))
		if strings.Contains(string(raw), `"score": "12345678901234567890"`) ||
			!strings.Contains(string(raw), `"score": 12345678901234567890`) {
			t.Errorf("run.json did not preserve lexical JSON number: %s", raw)
		}
		h2 := &resumeHarness{}
		h2.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
			return engine.AgentResult{Output: "REVIEWED"}, nil
		}
		r2 := newEngineRunner(t, h2, store)
		res2, err := r2.Resume(context.Background(), engine.ResumeOptions{RunID: res.RunID, Dir: dir})
		if err != nil || res2.Status != engine.StatusSucceeded {
			t.Fatalf("json resume status=%q err=%v", res2.Status, err)
		}
		if len(h2.calls) != 1 || h2.calls[0].Prompt != wantPrompt {
			t.Errorf("resumed JSON prompt = %+v, want %q", h2.calls, wantPrompt)
		}
		if wantPrompt != "REVIEW verdict=pass score=12345678901234567890" {
			t.Errorf("control prompt = %q", wantPrompt)
		}
	})
}

func TestResumeRouteAndFailureCountersNotResetAndExhaustedLimits(t *testing.T) {
	t.Run("route max_rounds", func(t *testing.T) {
		flowYAML := `version: 1
name: route-counter
steps:
  - id: implement
    prompt: "IMPL"
  - id: qa
    prompt: "QA"
    output:
      format: json
      schema:
        required: [verdict]
        properties:
          verdict: {type: string}
    route:
      - when: {verdict: retry}
        goto: implement
        max_rounds: 2
`
		dir, f := setupEngineProject(t, flowYAML)
		store := filerun.New(dir)
		h := &resumeHarness{}
		h.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
			switch req.Prompt {
			case "IMPL":
				if call == 3 {
					return engine.AgentResult{}, errors.New("crash")
				}
				return engine.AgentResult{Output: "ok"}, nil
			case "QA":
				return engine.AgentResult{Output: `{"verdict":"retry"}`}, nil
			}
			return engine.AgentResult{Output: "ok"}, nil
		}
		r := newEngineRunner(t, h, store)
		res, err := r.Run(context.Background(), f, engine.RunOptions{Dir: dir, FlowPath: filepath.Join(dir, ".alurai", "flow.yaml")})
		if err == nil || res.Status != engine.StatusFailed {
			t.Fatalf("initial run status=%q err=%v", res.Status, err)
		}
		// plan: IMPL1, QA1(route round1), IMPL2, QA2? Call 3 is IMPL2 crash.
		// Resume: IMPL2 succeeds, QA2 routes round2, IMPL3 succeeds, QA3 hits limit.
		h2 := &resumeHarness{}
		h2.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
			if req.Prompt == "QA" {
				return engine.AgentResult{Output: `{"verdict":"retry"}`}, nil
			}
			return engine.AgentResult{Output: "ok"}, nil
		}
		r2 := newEngineRunner(t, h2, store)
		res2, err2 := r2.Resume(context.Background(), engine.ResumeOptions{RunID: res.RunID, Dir: dir})
		if err2 == nil || res2.Status != engine.StatusFailed {
			t.Fatalf("resume route limit status=%q err=%v", res2.Status, err2)
		}
		if !strings.Contains(err2.Error(), `route to "implement" exceeded max_rounds (2)`) {
			t.Errorf("route limit error = %v", err2)
		}
		if len(h2.calls) != 4 {
			t.Errorf("resume harness calls = %d, want 4 (IMPL, QA, IMPL, QA)", len(h2.calls))
		}
		// Resume again after limit is exhausted: zero harness calls.
		h3 := &resumeHarness{}
		r3 := newEngineRunner(t, h3, store)
		res3, err3 := r3.Resume(context.Background(), engine.ResumeOptions{RunID: res.RunID, Dir: dir})
		if err3 == nil || res3.Status != engine.StatusFailed || len(h3.calls) != 0 {
			t.Errorf("exhausted limit resume status=%q err=%v calls=%d", res3.Status, err3, len(h3.calls))
		}
	})

	t.Run("failure max_rounds and failure context", func(t *testing.T) {
		flowYAML := `version: 1
name: failure-counter
steps:
  - id: plan
    prompt: "PLAN failure={{ .Failure.Step }}/{{ .Failure.Round }}"
  - id: broken
    prompt: "BROKEN"
    on_failure:
      action: goto
      goto: plan
      max_rounds: 1
`
		dir, f := setupEngineProject(t, flowYAML)
		store := filerun.New(dir)
		planCalls := 0
		h := &resumeHarness{}
		h.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
			if req.Prompt == "BROKEN" {
				return engine.AgentResult{}, errors.New("broken")
			}
			planCalls++
			if planCalls == 2 {
				return engine.AgentResult{}, errors.New("plan crash")
			}
			return engine.AgentResult{Output: "ok"}, nil
		}
		r := newEngineRunner(t, h, store)
		res, err := r.Run(context.Background(), f, engine.RunOptions{Dir: dir, FlowPath: filepath.Join(dir, ".alurai", "flow.yaml")})
		if err == nil || res.Status != engine.StatusFailed {
			t.Fatalf("initial failure run status=%q err=%v", res.Status, err)
		}
		h2 := &resumeHarness{}
		h2.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
			if req.Prompt == "BROKEN" {
				return engine.AgentResult{}, errors.New("broken again")
			}
			return engine.AgentResult{Output: "ok"}, nil
		}
		r2 := newEngineRunner(t, h2, store)
		res2, err2 := r2.Resume(context.Background(), engine.ResumeOptions{RunID: res.RunID, Dir: dir})
		if err2 == nil || res2.Status != engine.StatusFailed {
			t.Fatalf("resume failure limit status=%q err=%v", res2.Status, err2)
		}
		if !strings.Contains(err2.Error(), `on_failure goto "plan" exceeded max_rounds (1)`) {
			t.Errorf("failure limit error = %v", err2)
		}
		if len(h2.calls) != 2 {
			t.Fatalf("resume calls = %d, want 2 (plan, broken)", len(h2.calls))
		}
		if !strings.Contains(h2.calls[0].Prompt, "PLAN failure=broken/1") {
			t.Errorf("restored failure context missing: %q", h2.calls[0].Prompt)
		}
		h3 := &resumeHarness{}
		r3 := newEngineRunner(t, h3, store)
		_, err3 := r3.Resume(context.Background(), engine.ResumeOptions{RunID: res.RunID, Dir: dir})
		if err3 == nil || len(h3.calls) != 0 {
			t.Errorf("failure limit re-resume err=%v calls=%d", err3, len(h3.calls))
		}
	})
}

func TestResumeRetryBudgetFresh(t *testing.T) {
	flowYAML := `version: 1
name: retry-fresh
on_failure:
  retry:
    max_attempts: 2
    delay: 0s
steps:
  - id: plan
    prompt: "PLAN"
`
	dir, f := setupEngineProject(t, flowYAML)
	store := filerun.New(dir)
	h := &resumeHarness{}
	h.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
		return engine.AgentResult{}, errors.New("fail")
	}
	r := newEngineRunner(t, h, store)
	res, err := r.Run(context.Background(), f, engine.RunOptions{Dir: dir, FlowPath: filepath.Join(dir, ".alurai", "flow.yaml")})
	if err == nil || res.Status != engine.StatusFailed || len(h.calls) != 2 {
		t.Fatalf("initial run status=%q err=%v calls=%d", res.Status, err, len(h.calls))
	}
	h2 := &resumeHarness{}
	resumeCalls := 0
	h2.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
		resumeCalls++
		if resumeCalls == 1 {
			return engine.AgentResult{}, errors.New("fail once")
		}
		return engine.AgentResult{Output: "OK"}, nil
	}
	r2 := newEngineRunner(t, h2, store)
	res2, err2 := r2.Resume(context.Background(), engine.ResumeOptions{RunID: res.RunID, Dir: dir})
	if err2 != nil || res2.Status != engine.StatusSucceeded || len(h2.calls) != 2 {
		t.Fatalf("resume retry fresh status=%q err=%v calls=%d", res2.Status, err2, len(h2.calls))
	}
	steps := readRunJSON(t, dir, res.RunID)["steps"].([]any)
	if len(steps) != 4 {
		t.Errorf("run.json steps = %d, want 4", len(steps))
	}
}

func TestResumeRejectsSucceededAndCorruptState(t *testing.T) {
	dir, f := setupEngineProject(t, threeStepFlow)
	store := filerun.New(dir)
	h := &resumeHarness{}
	r := newEngineRunner(t, h, store)
	res, err := r.Run(context.Background(), f, engine.RunOptions{Dir: dir, Input: "x", FlowPath: filepath.Join(dir, ".alurai", "flow.yaml")})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	runPath := filepath.Join(dir, ".alurai", "runs", res.RunID)
	before, _ := os.ReadFile(filepath.Join(runPath, "run.json"))
	h2 := &resumeHarness{}
	r2 := newEngineRunner(t, h2, store)
	if _, err := r2.Resume(context.Background(), engine.ResumeOptions{RunID: res.RunID, Dir: dir}); err == nil || !strings.Contains(err.Error(), "already succeeded") {
		t.Fatalf("resume succeeded run error = %v", err)
	}
	if len(h2.calls) != 0 {
		t.Errorf("harness called for succeeded run")
	}
	after, _ := os.ReadFile(filepath.Join(runPath, "run.json"))
	if string(before) != string(after) {
		t.Errorf("run.json changed on rejected resume")
	}

	// Partial run then corrupt/missing output scenarios.
	createFailed := func(t *testing.T) (string, string) {
		t.Helper()
		flowYAML := threeStepFlow
		d, ff := setupEngineProject(t, flowYAML)
		st := filerun.New(d)
		hh := &resumeHarness{}
		hh.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
			if call == 1 {
				return engine.AgentResult{Output: "PLAN_OUT"}, nil
			}
			return engine.AgentResult{}, errors.New("stop")
		}
		rr := newEngineRunner(t, hh, st)
		res, err := rr.Run(context.Background(), ff, engine.RunOptions{Dir: d, FlowPath: filepath.Join(d, ".alurai", "flow.yaml")})
		if err == nil {
			t.Fatal("expected failure")
		}
		return d, res.RunID
	}

	t.Run("missing output", func(t *testing.T) {
		d, id := createFailed(t)
		runPath := filepath.Join(d, ".alurai", "runs", id)
		if err := os.Remove(filepath.Join(runPath, "01_plan.output.txt")); err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadFile(filepath.Join(runPath, "run.json"))
		hh := &resumeHarness{}
		rr := newEngineRunner(t, hh, filerun.New(d))
		_, err := rr.Resume(context.Background(), engine.ResumeOptions{RunID: id, Dir: d})
		if err == nil || !strings.Contains(err.Error(), "output file 01_plan.output.txt") {
			t.Fatalf("missing output error = %v", err)
		}
		if len(hh.calls) != 0 {
			t.Errorf("harness called with missing output")
		}
		after, _ := os.ReadFile(filepath.Join(runPath, "run.json"))
		if string(before) != string(after) {
			t.Errorf("run.json changed on invalid output")
		}
	})

	t.Run("corrupt output checksum", func(t *testing.T) {
		d, id := createFailed(t)
		runPath := filepath.Join(d, ".alurai", "runs", id)
		if err := os.WriteFile(filepath.Join(runPath, "01_plan.output.txt"), []byte("TAMPERED"), 0o600); err != nil {
			t.Fatal(err)
		}
		hh := &resumeHarness{}
		rr := newEngineRunner(t, hh, filerun.New(d))
		_, err := rr.Resume(context.Background(), engine.ResumeOptions{RunID: id, Dir: d})
		if err == nil || !strings.Contains(err.Error(), "does not match recorded state") {
			t.Fatalf("checksum error = %v", err)
		}
		if len(hh.calls) != 0 {
			t.Errorf("harness called with corrupt output")
		}
	})

	t.Run("flow snapshot missing or invalid", func(t *testing.T) {
		d, id := createFailed(t)
		runPath := filepath.Join(d, ".alurai", "runs", id)
		snap := filepath.Join(runPath, "flow.yaml")
		if err := os.WriteFile(snap, []byte("not: [valid"), 0o600); err != nil {
			t.Fatal(err)
		}
		hh := &resumeHarness{}
		rr := newEngineRunner(t, hh, filerun.New(d))
		_, err := rr.Resume(context.Background(), engine.ResumeOptions{RunID: id, Dir: d})
		if err == nil || !strings.Contains(err.Error(), "flow snapshot") {
			t.Fatalf("invalid snapshot error = %v", err)
		}
		if len(hh.calls) != 0 {
			t.Errorf("harness called with invalid snapshot")
		}
		if err := os.Remove(snap); err != nil {
			t.Fatal(err)
		}
		_, err = rr.Resume(context.Background(), engine.ResumeOptions{RunID: id, Dir: d})
		if err == nil || !strings.Contains(err.Error(), "flow snapshot") {
			t.Fatalf("missing snapshot error = %v", err)
		}
	})

	t.Run("tampered state JSON", func(t *testing.T) {
		d, id := createFailed(t)
		runPath := filepath.Join(d, ".alurai", "runs", id)
		raw, _ := os.ReadFile(filepath.Join(runPath, "run.json"))
		var state map[string]any
		if err := json.Unmarshal(raw, &state); err != nil {
			t.Fatal(err)
		}
		resume := state["resume"].(map[string]any)
		next := resume["next"].(map[string]any)
		next["step_id"] = "unknown_step"
		modified, _ := json.MarshalIndent(state, "", "  ")
		if err := os.WriteFile(filepath.Join(runPath, "run.json"), append(modified, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		hh := &resumeHarness{}
		rr := newEngineRunner(t, hh, filerun.New(d))
		_, err := rr.Resume(context.Background(), engine.ResumeOptions{RunID: id, Dir: d})
		if err == nil || !strings.Contains(err.Error(), "invalid resume state") {
			t.Fatalf("tampered state error = %v", err)
		}
		if len(hh.calls) != 0 {
			t.Errorf("harness called with tampered state")
		}
	})

	t.Run("missing step output entry for succeeded step", func(t *testing.T) {
		d, id := createFailed(t)
		runPath := filepath.Join(d, ".alurai", "runs", id)
		raw, _ := os.ReadFile(filepath.Join(runPath, "run.json"))
		var state map[string]any
		if err := json.Unmarshal(raw, &state); err != nil {
			t.Fatal(err)
		}
		resume := state["resume"].(map[string]any)
		outputs := resume["step_outputs"].(map[string]any)
		delete(outputs, "plan")
		modified, _ := json.MarshalIndent(state, "", "  ")
		if err := os.WriteFile(filepath.Join(runPath, "run.json"), append(modified, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadFile(filepath.Join(runPath, "run.json"))
		hh := &resumeHarness{}
		rr := newEngineRunner(t, hh, filerun.New(d))
		_, err := rr.Resume(context.Background(), engine.ResumeOptions{RunID: id, Dir: d})
		if err == nil || !strings.Contains(err.Error(), "has a succeeded attempt but no recorded output") {
			t.Fatalf("missing step output error = %v", err)
		}
		if len(hh.calls) != 0 {
			t.Errorf("harness called with missing step output")
		}
		after, _ := os.ReadFile(filepath.Join(runPath, "run.json"))
		if string(before) != string(after) {
			t.Errorf("run.json changed on missing step output")
		}
	})

	t.Run("step output does not reference successful attempt", func(t *testing.T) {
		d, id := createFailed(t)
		runPath := filepath.Join(d, ".alurai", "runs", id)
		raw, _ := os.ReadFile(filepath.Join(runPath, "run.json"))
		var state map[string]any
		if err := json.Unmarshal(raw, &state); err != nil {
			t.Fatal(err)
		}
		steps := state["steps"].([]any)
		planStep := steps[0].(map[string]any)
		planStep["status"] = "failed"
		modified, _ := json.MarshalIndent(state, "", "  ")
		if err := os.WriteFile(filepath.Join(runPath, "run.json"), append(modified, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadFile(filepath.Join(runPath, "run.json"))
		hh := &resumeHarness{}
		rr := newEngineRunner(t, hh, filerun.New(d))
		_, err := rr.Resume(context.Background(), engine.ResumeOptions{RunID: id, Dir: d})
		if err == nil || !strings.Contains(err.Error(), "does not reference a successful attempt") {
			t.Fatalf("failed-attempt output error = %v", err)
		}
		if len(hh.calls) != 0 {
			t.Errorf("harness called with output pointing at failed attempt")
		}
		after, _ := os.ReadFile(filepath.Join(runPath, "run.json"))
		if string(before) != string(after) {
			t.Errorf("run.json changed on invalid output reference")
		}
	})
}

func TestResumeUsesFlowSnapshotAndRereadsPromptFiles(t *testing.T) {
	t.Run("snapshot flow", func(t *testing.T) {
		yamlV1 := `version: 1
name: snapshot
steps:
  - id: plan
    prompt: "PLAN V1"
  - id: review
    prompt: "REVIEW V1 {{ .Steps.plan.Output }}"
`
		dir, f := setupEngineProject(t, yamlV1)
		store := filerun.New(dir)
		h := &resumeHarness{}
		h.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
			if call == 1 {
				return engine.AgentResult{Output: "P1"}, nil
			}
			return engine.AgentResult{}, errors.New("fail review")
		}
		r := newEngineRunner(t, h, store)
		res, err := r.Run(context.Background(), f, engine.RunOptions{Dir: dir, FlowPath: filepath.Join(dir, ".alurai", "flow.yaml")})
		if err == nil {
			t.Fatal("expected failure")
		}
		// Change project flow to a different V2 flow.
		yamlV2 := `version: 1
name: snapshot-v2
steps:
  - id: plan
    prompt: "PLAN V2"
  - id: other
    prompt: "OTHER V2"
`
		if err := os.WriteFile(filepath.Join(dir, ".alurai", "flow.yaml"), []byte(yamlV2), 0o644); err != nil {
			t.Fatal(err)
		}
		h2 := &resumeHarness{}
		r2 := newEngineRunner(t, h2, store)
		res2, err2 := r2.Resume(context.Background(), engine.ResumeOptions{RunID: res.RunID, Dir: dir})
		if err2 != nil || res2.Status != engine.StatusSucceeded || res2.FlowName != "snapshot" {
			t.Fatalf("snapshot resume status=%q flow=%q err=%v", res2.Status, res2.FlowName, err2)
		}
		if len(h2.calls) != 1 || h2.calls[0].Prompt != "REVIEW V1 P1" {
			t.Errorf("snapshot prompt = %+v", h2.calls)
		}
	})

	t.Run("prompt_file and .File reread", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "docs", "skill.md"), []byte("SKILL V1 {{ .Input }}"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "docs", "rules.md"), []byte("RULE V1"), 0o644); err != nil {
			t.Fatal(err)
		}
		yaml := `version: 1
name: reread
steps:
  - id: plan
    prompt_file: docs/skill.md
  - id: review
    prompt: "REVIEW {{ .Steps.plan.Output }} {{ .File \"docs/rules.md\" }}"
`
		f := parseFlow(t, yaml)
		store := filerun.New(dir)
		h := &resumeHarness{}
		h.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
			if call == 1 {
				return engine.AgentResult{Output: "P1"}, nil
			}
			return engine.AgentResult{}, errors.New("review failed")
		}
		r := newEngineRunner(t, h, store)
		res, err := r.Run(context.Background(), f, engine.RunOptions{Dir: dir, FlowPath: filepath.Join(dir, "flow.yaml")})
		if err == nil {
			t.Fatal("expected failure")
		}
		if h.calls[0].Prompt != "SKILL V1 x" && !strings.HasPrefix(h.calls[0].Prompt, "SKILL V1") {
			t.Errorf("initial prompt = %q", h.calls[0].Prompt)
		}
		// Change the referenced .File before resume; review re-renders it fresh.
		if err := os.WriteFile(filepath.Join(dir, "docs", "rules.md"), []byte("RULE V2"), 0o644); err != nil {
			t.Fatal(err)
		}
		h2 := &resumeHarness{}
		r2 := newEngineRunner(t, h2, store)
		res2, err2 := r2.Resume(context.Background(), engine.ResumeOptions{RunID: res.RunID, Dir: dir})
		if err2 != nil || res2.Status != engine.StatusSucceeded {
			t.Fatalf("reread resume status=%q err=%v", res2.Status, err2)
		}
		if len(h2.calls) != 1 || h2.calls[0].Prompt != "REVIEW P1 RULE V2" {
			t.Errorf("reread prompt = %+v", h2.calls)
		}

		// prompt_file is reread for the failed step on resume.
		yaml2 := `version: 1
name: reread-skill
steps:
  - id: plan
    prompt_file: docs/skill.md
  - id: next
    prompt: "NEXT {{ .Steps.plan.Output }}"
`
		dir2 := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir2, "docs"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir2, "docs", "skill.md"), []byte("SKILL OLD"), 0o644); err != nil {
			t.Fatal(err)
		}
		f2 := parseFlow(t, yaml2)
		store2 := filerun.New(dir2)
		h3 := &resumeHarness{}
		h3.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
			return engine.AgentResult{}, errors.New("plan failed")
		}
		r3 := newEngineRunner(t, h3, store2)
		res3, _ := r3.Run(context.Background(), f2, engine.RunOptions{Dir: dir2, FlowPath: filepath.Join(dir2, "flow.yaml")})
		if err := os.WriteFile(filepath.Join(dir2, "docs", "skill.md"), []byte("SKILL NEW"), 0o644); err != nil {
			t.Fatal(err)
		}
		h4 := &resumeHarness{}
		r4 := newEngineRunner(t, h4, store2)
		res4, err4 := r4.Resume(context.Background(), engine.ResumeOptions{RunID: res3.RunID, Dir: dir2})
		if err4 != nil || res4.Status != engine.StatusSucceeded {
			t.Fatalf("prompt_file resume status=%q err=%v", res4.Status, err4)
		}
		if h4.calls[0].Prompt != "SKILL NEW" {
			t.Errorf("prompt_file reread prompt = %q", h4.calls[0].Prompt)
		}
	})
}

func TestResumeTimeoutOverrideAndCompleteCursorAndStaleLock(t *testing.T) {
	flowYAML := `version: 1
name: timeout-resume
steps:
  - id: plan
    prompt: "PLAN"
  - id: next
    prompt: "NEXT {{ .Steps.plan.Output }}"
`
	t.Run("timeout override stored", func(t *testing.T) {
		dir, f := setupEngineProject(t, flowYAML)
		store := filerun.New(dir)
		h := &resumeHarness{}
		h.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
			if call == 1 {
				return engine.AgentResult{Output: "P"}, nil
			}
			return engine.AgentResult{}, errors.New("fail")
		}
		r := newEngineRunner(t, h, store)
		res, _ := r.Run(context.Background(), f, engine.RunOptions{Dir: dir, Timeout: 5 * time.Second, FlowPath: filepath.Join(dir, ".alurai", "flow.yaml")})
		var sawDeadline time.Duration
		h2 := &resumeHarness{}
		h2.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
			if deadline, ok := ctx.Deadline(); ok {
				sawDeadline = time.Until(deadline)
			}
			return engine.AgentResult{Output: "DONE"}, nil
		}
		r2 := newEngineRunner(t, h2, store)
		override := 2 * time.Second
		res2, err := r2.Resume(context.Background(), engine.ResumeOptions{RunID: res.RunID, Dir: dir, TimeoutOverride: &override})
		if err != nil || res2.Status != engine.StatusSucceeded {
			t.Fatalf("timeout resume status=%q err=%v", res2.Status, err)
		}
		if sawDeadline <= 0 || sawDeadline > 2*time.Second {
			t.Errorf("override deadline remaining = %v, want <=2s", sawDeadline)
		}
		raw := readRunJSON(t, dir, res.RunID)
		if raw["timeout"] != "2s" {
			t.Errorf("stored timeout = %v, want 2s", raw["timeout"])
		}
	})

	t.Run("complete cursor finalizes without harness", func(t *testing.T) {
		dir, f := setupEngineProject(t, flowYAML)
		store := filerun.New(dir)
		state := engine.InitialResumeState(f)
		meta := engine.RunMeta{FlowName: f.Name, FlowPath: filepath.Join(dir, ".alurai", "flow.yaml"), FlowYAML: f.Raw, Input: "x"}
		runID, err := store.CreateRun(meta, state)
		if err != nil {
			t.Fatal(err)
		}
		state.Next = engine.NextAction{Kind: "complete"}
		state.Attempts["plan"] = 1
		state.LastOutputStep = "plan"
		output := []byte("CORE_OUTPUT")
		_, outFile, _, _ := engine.ArtifactFilesForAttempt(1, "plan", 1)
		sum := sha256.Sum256(output)
		state.StepOutputs["plan"] = engine.OutputRef{Attempt: 1, File: outFile, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(output))}
		rec := engine.StepRecord{
			Index: 1, ID: "plan", Type: "agent", Status: engine.StatusSucceeded, Attempts: 1, Attempt: 1,
			StartedAt: time.Now(), FinishedAt: time.Now(),
		}
		if err := store.RecordStep(runID, rec, engine.StepArtifacts{Output: output}, state); err != nil {
			t.Fatal(err)
		}
		if err := store.ReleaseRun(runID); err != nil {
			t.Fatal(err)
		}
		// Simulate stale lock left by a dead process.
		lockPath := filepath.Join(dir, ".alurai", "runs", runID, "lock")
		if err := os.WriteFile(lockPath, []byte("999999\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		h := &resumeHarness{}
		r := newEngineRunner(t, h, store)
		res, err := r.Resume(context.Background(), engine.ResumeOptions{RunID: runID, Dir: dir})
		if err != nil || res.Status != engine.StatusSucceeded || res.Output != "CORE_OUTPUT" {
			t.Fatalf("complete resume status=%q output=%q err=%v", res.Status, res.Output, err)
		}
		if len(h.calls) != 0 {
			t.Errorf("complete cursor called harness %d times", len(h.calls))
		}
		raw := readRunJSON(t, dir, runID)
		if raw["status"] != "succeeded" || raw["resume_count"] != float64(1) {
			t.Errorf("complete resume run.json status/resume_count = %v/%v", raw["status"], raw["resume_count"])
		}
	})
}

func TestResumeRejectsActiveLockWithoutModifyingState(t *testing.T) {
	flowYAML := `version: 1
name: lock-resume
steps:
  - id: plan
    prompt: "PLAN"
`
	dir, f := setupEngineProject(t, flowYAML)
	store := filerun.New(dir)
	h := &resumeHarness{}
	h.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
		return engine.AgentResult{}, errors.New("fail")
	}
	r := newEngineRunner(t, h, store)
	res, _ := r.Run(context.Background(), f, engine.RunOptions{Dir: dir, FlowPath: filepath.Join(dir, ".alurai", "flow.yaml")})
	runPath := filepath.Join(dir, ".alurai", "runs", res.RunID)
	before, _ := os.ReadFile(filepath.Join(runPath, "run.json"))
	// Active lock owned by the current test process.
	lockPath := filepath.Join(runPath, "lock")
	if err := os.WriteFile(lockPath, []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}
	h2 := &resumeHarness{}
	r2 := newEngineRunner(t, h2, store)
	_, err := r2.Resume(context.Background(), engine.ResumeOptions{RunID: res.RunID, Dir: dir})
	if err == nil || !strings.Contains(err.Error(), "locked by process") {
		t.Fatalf("active lock error = %v", err)
	}
	if len(h2.calls) != 0 {
		t.Errorf("harness called with active lock")
	}
	after, _ := os.ReadFile(filepath.Join(runPath, "run.json"))
	if string(before) != string(after) {
		t.Errorf("run.json changed on locked rejection")
	}
	lockContent, _ := os.ReadFile(lockPath)
	if !strings.Contains(string(lockContent), fmt.Sprintf("%d", os.Getpid())) {
		t.Errorf("active lock was modified: %q", lockContent)
	}
}

func TestResumeInterruptedStatusWithStaleLock(t *testing.T) {
	dir, f := setupEngineProject(t, threeStepFlow)
	store := filerun.New(dir)
	h := &resumeHarness{}
	h.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
		switch {
		case strings.HasPrefix(req.Prompt, "Plan:"):
			return engine.AgentResult{Output: "PLAN_OUT"}, nil
		case strings.HasPrefix(req.Prompt, "Implement:"):
			return engine.AgentResult{}, errors.New("interrupted mid-run")
		default:
			return engine.AgentResult{Output: "REVIEW_OUT"}, nil
		}
	}
	r := newEngineRunner(t, h, store)
	res, err := r.Run(context.Background(), f, engine.RunOptions{
		Dir: dir, Input: "topic", FlowPath: filepath.Join(dir, ".alurai", "flow.yaml"),
	})
	if err == nil || res.Status != engine.StatusFailed {
		t.Fatalf("initial run status=%q err=%v", res.Status, err)
	}
	runPath := filepath.Join(dir, ".alurai", "runs", res.RunID)
	raw, err := os.ReadFile(filepath.Join(runPath, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]any
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	state["status"] = "interrupted"
	modified, _ := json.MarshalIndent(state, "", "  ")
	if err := os.WriteFile(filepath.Join(runPath, "run.json"), append(modified, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runPath, "lock"), []byte("999999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h2 := &resumeHarness{}
	h2.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
		if strings.HasPrefix(req.Prompt, "Implement:") {
			return engine.AgentResult{Output: "IMPL_OUT"}, nil
		}
		return engine.AgentResult{Output: "REVIEW_OUT"}, nil
	}
	r2 := newEngineRunner(t, h2, store)
	res2, err2 := r2.Resume(context.Background(), engine.ResumeOptions{RunID: res.RunID, Dir: dir})
	if err2 != nil || res2.Status != engine.StatusSucceeded {
		t.Fatalf("interrupted resume status=%q err=%v", res2.Status, err2)
	}
	if len(h2.calls) != 2 {
		t.Fatalf("interrupted resume harness calls = %d, want 2 (implement, review)", len(h2.calls))
	}
	if h2.calls[0].Prompt != "Implement: PLAN_OUT" || h2.calls[1].Prompt != "Review: IMPL_OUT" {
		t.Errorf("interrupted resume prompts = %+v", h2.calls)
	}
	rf := readRunJSON(t, dir, res.RunID)
	if rf["status"] != "succeeded" || rf["resume_count"] != float64(1) {
		t.Errorf("interrupted resume run.json status/resume_count = %v/%v", rf["status"], rf["resume_count"])
	}
	if steps, ok := rf["steps"].([]any); !ok || len(steps) != 4 {
		t.Errorf("interrupted resume steps = %v, want 4", rf["steps"])
	}
}

func TestResumeRunningStateClearsPreviousErrorAndFinishedAt(t *testing.T) {
	dir, f := setupEngineProject(t, threeStepFlow)
	store := filerun.New(dir)
	h := &resumeHarness{}
	h.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
		if strings.HasPrefix(req.Prompt, "Plan:") {
			return engine.AgentResult{Output: "PLAN_OUT"}, nil
		}
		return engine.AgentResult{}, errors.New("boom")
	}
	r := newEngineRunner(t, h, store)
	res, err := r.Run(context.Background(), f, engine.RunOptions{
		Dir: dir, Input: "topic", FlowPath: filepath.Join(dir, ".alurai", "flow.yaml"),
	})
	if err == nil || res.Status != engine.StatusFailed {
		t.Fatalf("initial run status=%q err=%v", res.Status, err)
	}
	var during map[string]any
	h2 := &resumeHarness{}
	h2.fn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
		if call == 1 {
			during = readRunJSON(t, dir, res.RunID)
		}
		if strings.HasPrefix(req.Prompt, "Implement:") {
			return engine.AgentResult{Output: "IMPL_OUT"}, nil
		}
		return engine.AgentResult{Output: "REVIEW_OUT"}, nil
	}
	r2 := newEngineRunner(t, h2, store)
	res2, err2 := r2.Resume(context.Background(), engine.ResumeOptions{RunID: res.RunID, Dir: dir})
	if err2 != nil || res2.Status != engine.StatusSucceeded {
		t.Fatalf("resume status=%q err=%v", res2.Status, err2)
	}
	if during == nil {
		t.Fatal("harness did not observe run.json during resume")
	}
	if during["status"] != "running" || during["error"] != "" || during["finished_at"] != "" {
		t.Errorf("state during resume = status=%v error=%v finished_at=%v, want running/empty/empty",
			during["status"], during["error"], during["finished_at"])
	}
	final := readRunJSON(t, dir, res.RunID)
	if final["status"] != "succeeded" || final["error"] != "" || final["finished_at"] == "" {
		t.Errorf("final state = status=%v error=%v finished_at=%v",
			final["status"], final["error"], final["finished_at"])
	}
}
