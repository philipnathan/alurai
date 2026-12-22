package engine_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alurai/internal/engine"
	"alurai/internal/store/filerun"
)

const humanGateFlow = `version: 1
name: human-gate-flow
steps:
  - id: design
    prompt: "Design {{ .Input }}"
    output:
      format: json
      schema:
        required: [verdict, body]
        properties:
          verdict: {type: string}
          body: {type: string}
    human_gate: {}
  - id: implement
    prompt: "Implement body={{ .Steps.design.JSON.body }} human={{ .Human.Feedback }}/{{ .Human.Round }}/{{ .Human.PreviousOutput }}"
`

type hgChildHarness struct {
	calls     []engine.AgentRequest
	continues []engine.SessionContinueRequest
	runFn     func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error)
	contFn    func(ctx context.Context, call int, req engine.SessionContinueRequest) (engine.AgentResult, error)
}

func (h *hgChildHarness) Run(ctx context.Context, req engine.AgentRequest) (engine.AgentResult, error) {
	h.calls = append(h.calls, req)
	call := len(h.calls)
	if h.runFn != nil {
		return h.runFn(ctx, call, req)
	}
	return engine.AgentResult{Output: `{"verdict":"ok","body":"B0"}`, SessionID: "ses_design_1"}, nil
}

func (h *hgChildHarness) Continue(ctx context.Context, req engine.SessionContinueRequest) (engine.AgentResult, error) {
	h.continues = append(h.continues, req)
	call := len(h.continues)
	if h.contFn != nil {
		return h.contFn(ctx, call, req)
	}
	return engine.AgentResult{Output: `{"verdict":"ok","body":"B1"}`, SessionID: req.SessionID}, nil
}

type hgTerminalHarness struct {
	calls []engine.AgentRequest
	runFn func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error)
}

func (h *hgTerminalHarness) Run(ctx context.Context, req engine.AgentRequest) (engine.AgentResult, error) {
	h.calls = append(h.calls, req)
	call := len(h.calls)
	if h.runFn != nil {
		return h.runFn(ctx, call, req)
	}
	return engine.AgentResult{Output: `{"verdict":"ok","body":"B0"}`, SessionID: "ses_terminal"}, nil
}

func readRunStateFile(t *testing.T, dir, runID string) filerunStateView {
	t.Helper()
	raw := readRunJSON(t, dir, runID)
	view := filerunStateView{raw: raw}
	if resume, ok := raw["resume"].(map[string]any); ok {
		view.resume = resume
	}
	return view
}

type filerunStateView struct {
	raw    map[string]any
	resume map[string]any
}

func TestRunHumanGateStopsBeforeRouteAndNext(t *testing.T) {
	yaml := `version: 1
name: gate-stop
steps:
  - id: design
    prompt: "Design {{ .Input }}"
    output:
      format: json
      schema:
        required: [verdict, body]
        properties:
          verdict: {type: string}
          body: {type: string}
    human_gate:
      question: "Sudah sesuai? Balas lanjutkan."
  - id: implement
    prompt: "Implement {{ .Steps.design.Output }}"
`
	dir, f := setupEngineProject(t, yaml)
	store := filerun.New(dir)
	h := &hgTerminalHarness{}
	runner := newEngineRunner(t, h, store)
	res, err := runner.Run(context.Background(), f, engine.RunOptions{
		Dir: dir, Input: "feature", FlowPath: filepath.Join(dir, ".alurai", "flow.yaml"),
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != engine.StatusWaitingHuman || res.HumanGate == nil {
		t.Fatalf("result = %+v, want waiting_human with gate", res)
	}
	if len(h.calls) != 1 {
		t.Fatalf("harness calls = %d, want 1 (next step and route not evaluated)", len(h.calls))
	}
	if res.HumanGate.StepID != "design" || res.HumanGate.Question != "Sudah sesuai? Balas lanjutkan." || res.HumanGate.Round != 0 {
		t.Errorf("gate = %+v", res.HumanGate)
	}
	if res.HumanGate.Output != `{"verdict":"ok","body":"B0"}` {
		t.Errorf("gate output = %q", res.HumanGate.Output)
	}
	st := readRunStateFile(t, dir, res.RunID)
	if st.raw["status"] != "waiting_human" {
		t.Errorf("status = %v", st.raw["status"])
	}
	if st.raw["finished_at"] != "" {
		t.Errorf("finished_at = %v, want empty", st.raw["finished_at"])
	}
	if st.resume["human_gate"] == nil {
		t.Fatalf("resume.human_gate missing: %v", st.resume)
	}
	gate := st.resume["human_gate"].(map[string]any)
	if gate["step_id"] != "design" || gate["question"] != "Sudah sesuai? Balas lanjutkan." || gate["round"] != float64(0) || gate["session_id"] != "" {
		t.Errorf("resume.human_gate = %v", gate)
	}
	next := st.resume["next"].(map[string]any)
	if next["kind"] != "human_gate" || next["step_id"] != "design" {
		t.Errorf("resume.next = %v", next)
	}
	// Lock was released when waiting.
	if err := store.AcquireRun(res.RunID); err != nil {
		t.Errorf("AcquireRun after waiting failed: %v", err)
	}
	_ = store.ReleaseRun(res.RunID)
}

func TestRunGateNotEvaluatedOnFailureWithOnFailure(t *testing.T) {
	yaml := `version: 1
name: gate-failure
steps:
  - id: design
    prompt: "Design"
    human_gate: {}
    on_failure:
      retry:
        max_attempts: 2
      action: abort
  - id: implement
    prompt: "Implement"
`
	dir, f := setupEngineProject(t, yaml)
	store := filerun.New(dir)
	h := &hgTerminalHarness{}
	h.runFn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
		return engine.AgentResult{ExitCode: 1}, errors.New("boom")
	}
	runner := newEngineRunner(t, h, store)
	res, err := runner.Run(context.Background(), f, engine.RunOptions{
		Dir: dir, FlowPath: filepath.Join(dir, ".alurai", "flow.yaml"),
	})
	if err == nil || res.Status != engine.StatusFailed {
		t.Fatalf("result/err = %+v/%v, want failed", res, err)
	}
	if len(h.calls) != 2 {
		t.Errorf("harness calls = %d, want 2 retry attempts", len(h.calls))
	}
	st := readRunStateFile(t, dir, res.RunID)
	if st.resume["human_gate"] != nil {
		t.Errorf("failed step must not create human gate: %v", st.resume["human_gate"])
	}
	next := st.resume["next"].(map[string]any)
	if next["kind"] == "human_gate" {
		t.Errorf("next hint = %v", next)
	}
}

func TestRunContinueSkipsGateAndUsesExistingOutput(t *testing.T) {
	dir, f := setupEngineProject(t, humanGateFlow)
	store := filerun.New(dir)
	h := &hgChildHarness{}
	runner := newEngineRunner(t, h, store)
	runRes, err := runner.Run(context.Background(), f, engine.RunOptions{
		Dir: dir, Input: "feature", FlowPath: filepath.Join(dir, ".alurai", "flow.yaml"),
	})
	if err != nil || runRes.Status != engine.StatusWaitingHuman {
		t.Fatalf("initial run = %+v/%v", runRes, err)
	}
	res, err := runner.Resume(context.Background(), engine.ResumeOptions{
		RunID: runRes.RunID, Dir: dir, HumanAction: engine.HumanActionContinue,
	})
	if err != nil {
		t.Fatalf("Resume continue: %v", err)
	}
	if res.Status != engine.StatusSucceeded {
		t.Fatalf("status = %q, want succeeded", res.Status)
	}
	if len(h.calls) != 2 || len(h.continues) != 0 {
		t.Fatalf("calls=%d continues=%d, want 2 run calls (gate step not rerun) and 0 continue", len(h.calls), len(h.continues))
	}
	if h.calls[1].Prompt != "Implement body=B0 human=/0/" {
		t.Errorf("next step prompt = %q", h.calls[1].Prompt)
	}
	if res.HumanGate != nil {
		t.Errorf("succeeded result must not keep gate: %+v", res.HumanGate)
	}
	st := readRunStateFile(t, dir, runRes.RunID)
	if st.raw["status"] != "succeeded" {
		t.Errorf("run.json status = %v", st.raw["status"])
	}
	if st.resume["human_gate"] != nil {
		t.Errorf("run.json human_gate = %v, want null", st.resume["human_gate"])
	}
}

func TestRunContinueEvaluatesRouteAndRevisitsGate(t *testing.T) {
	yaml := `version: 1
name: gate-route
steps:
  - id: design
    prompt: "Design"
    output:
      format: json
      schema:
        required: [verdict]
        properties:
          verdict: {type: string}
    human_gate: {}
  - id: check
    prompt: "Check"
    output:
      format: json
      schema:
        required: [verdict]
        properties:
          verdict: {type: string}
    route:
      - when: {verdict: loop}
        goto: design
        max_rounds: 1
  - id: ship
    prompt: "Ship {{ .Steps.design.JSON.verdict }}"
`
	dir, f := setupEngineProject(t, yaml)
	store := filerun.New(dir)
	h := &hgTerminalHarness{}
	h.runFn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
		switch {
		case strings.HasPrefix(req.Prompt, "Design"):
			return engine.AgentResult{Output: `{"verdict":"d"}`, SessionID: "ses_d"}, nil
		case strings.HasPrefix(req.Prompt, "Check") && call == 2:
			return engine.AgentResult{Output: `{"verdict":"loop"}`, SessionID: "ses_c"}, nil
		case strings.HasPrefix(req.Prompt, "Check"):
			return engine.AgentResult{Output: `{"verdict":"done"}`, SessionID: "ses_c"}, nil
		default:
			return engine.AgentResult{Output: "SHIPPED", SessionID: "ses_s"}, nil
		}
	}
	runner := newEngineRunner(t, h, store)
	runRes, err := runner.Run(context.Background(), f, engine.RunOptions{
		Dir: dir, FlowPath: filepath.Join(dir, ".alurai", "flow.yaml"),
	})
	if err != nil || runRes.Status != engine.StatusWaitingHuman {
		t.Fatalf("initial = %+v/%v", runRes, err)
	}
	res, err := runner.Resume(context.Background(), engine.ResumeOptions{
		RunID: runRes.RunID, Dir: dir, HumanAction: engine.HumanActionContinue,
	})
	if err != nil {
		t.Fatalf("continue 1: %v", err)
	}
	// Continue runs check -> route loops back to design -> design gate waits again.
	if res.Status != engine.StatusWaitingHuman || res.HumanGate == nil || res.HumanGate.StepID != "design" {
		t.Fatalf("after route revisit = %+v, want waiting at design again", res)
	}
	if len(h.calls) != 3 {
		t.Fatalf("calls = %d, want design, check, design", len(h.calls))
	}
	res, err = runner.Resume(context.Background(), engine.ResumeOptions{
		RunID: runRes.RunID, Dir: dir, HumanAction: engine.HumanActionContinue,
	})
	if err != nil {
		t.Fatalf("continue 2: %v", err)
	}
	if res.Status != engine.StatusSucceeded {
		t.Fatalf("final status = %q, want succeeded", res.Status)
	}
	if len(h.calls) != 5 {
		t.Fatalf("calls = %d, want 5", len(h.calls))
	}
	if h.calls[4].Prompt != "Ship d" {
		t.Errorf("ship prompt = %q", h.calls[4].Prompt)
	}
}

func TestRunFeedbackNewAttemptUpdatesEffectiveOutputUnlimited(t *testing.T) {
	yaml := `version: 1
name: gate-feedback
steps:
  - id: design
    prompt: "Design {{ .Input }}"
    output:
      format: json
      schema:
        required: [verdict, body]
        properties:
          verdict: {type: string}
          body: {type: string}
    human_gate:
      question: "Review design?"
  - id: implement
    prompt: "Implement body={{ .Steps.design.JSON.body }} human={{ .Human.Feedback }}/{{ .Human.Round }}/{{ .Human.PreviousOutput }}"
`
	dir, f := setupEngineProject(t, yaml)
	store := filerun.New(dir)
	h := &hgChildHarness{}
	h.runFn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
		if strings.HasPrefix(req.Prompt, "Design") {
			return engine.AgentResult{Output: `{"verdict":"ok","body":"B0"}`, SessionID: "ses_design"}, nil
		}
		return engine.AgentResult{Output: "IMPL(" + req.Prompt + ")", SessionID: "ses_impl"}, nil
	}
	h.contFn = func(ctx context.Context, call int, req engine.SessionContinueRequest) (engine.AgentResult, error) {
		return engine.AgentResult{Output: fmt.Sprintf(`{"verdict":"ok","body":"B%d"}`, call), SessionID: req.SessionID}, nil
	}
	runner := newEngineRunner(t, h, store)
	runRes, err := runner.Run(context.Background(), f, engine.RunOptions{
		Dir: dir, Input: "feature", FlowPath: filepath.Join(dir, ".alurai", "flow.yaml"),
		SaveOutput: true, ParentSessionID: "ses_parent",
	})
	if err != nil || runRes.Status != engine.StatusWaitingHuman {
		t.Fatalf("initial = %+v/%v", runRes, err)
	}
	feedbacks := []string{"add validation AC", "make it shorter", "final polish ✅"}
	var last engine.RunResult
	for i, feedback := range feedbacks {
		res, err := runner.Resume(context.Background(), engine.ResumeOptions{
			RunID: runRes.RunID, Dir: dir, ParentSessionID: "ses_parent",
			HumanAction: engine.HumanActionFeedback, Feedback: feedback,
		})
		if err != nil {
			t.Fatalf("feedback %d: %v", i+1, err)
		}
		last = res
		if res.Status != engine.StatusWaitingHuman || res.HumanGate == nil {
			t.Fatalf("feedback %d result = %+v, want waiting_human", i+1, res)
		}
		if res.HumanGate.Round != i+1 {
			t.Errorf("feedback %d gate round = %d, want %d", i+1, res.HumanGate.Round, i+1)
		}
		wantBody := fmt.Sprintf("B%d", i+1)
		if res.HumanGate.Output != fmt.Sprintf(`{"verdict":"ok","body":"%s"}`, wantBody) {
			t.Errorf("feedback %d output = %q", i+1, res.HumanGate.Output)
		}
		st := readRunStateFile(t, dir, runRes.RunID)
		human := st.resume["human"].(map[string]any)
		if human["feedback"] != feedback || human["round"] != float64(i+1) {
			t.Errorf("feedback %d human state = %v", i+1, human)
		}
		prevWant := `{"verdict":"ok","body":"B0"}`
		if i > 0 {
			prevWant = fmt.Sprintf(`{"verdict":"ok","body":"B%d"}`, i)
		}
		if _, inline := human["previous_output"]; inline {
			t.Errorf("feedback %d run.json duplicates previous_output inline", i+1)
		}
		ref, ok := human["previous_output_ref"].(map[string]any)
		if !ok {
			t.Fatalf("feedback %d missing previous_output_ref: %v", i+1, human)
		}
		wantFile := "01_design.output.txt"
		if i+1 >= 2 {
			wantFile = fmt.Sprintf("01_design.attempt-%d.output.txt", i+1)
		}
		if ref["step_id"] != "design" || ref["attempt"] != float64(i+1) || ref["file"] != wantFile {
			t.Errorf("feedback %d previous_output_ref = %v, want attempt %d file %s", i+1, ref, i+1, wantFile)
		}
		wantSHA := sha256.Sum256([]byte(prevWant))
		if ref["sha256"] != fmt.Sprintf("%x", wantSHA) || ref["size"] != float64(len(prevWant)) {
			t.Errorf("feedback %d previous_output_ref hash/size = %v/%v, want %s/%d", i+1, ref["sha256"], ref["size"], fmt.Sprintf("%x", wantSHA), len(prevWant))
		}
		gate := st.resume["human_gate"].(map[string]any)
		if gate["round"] != float64(i+1) || gate["session_id"] != "ses_design" {
			t.Errorf("feedback %d gate = %v", i+1, gate)
		}
	}
	if len(h.continues) != 3 {
		t.Fatalf("continues = %d, want 3", len(h.continues))
	}
	for i, c := range h.continues {
		if c.SessionID != "ses_design" {
			t.Errorf("continue %d session = %q, want ses_design", i+1, c.SessionID)
		}
		if !strings.Contains(c.Prompt, feedbacks[i]) {
			t.Errorf("continue %d prompt missing feedback verbatim: %q", i+1, c.Prompt)
		}
		if !strings.Contains(c.Prompt, "ONLY the complete updated output") {
			t.Errorf("continue %d prompt missing complete-output instruction: %q", i+1, c.Prompt)
		}
		if strings.Contains(c.Prompt, "Design feature") {
			t.Errorf("continue %d prompt must not include initial prompt: %q", i+1, c.Prompt)
		}
	}
	// Old attempt artifacts remain and new attempts use suffixes.
	runPath := filepath.Join(dir, ".alurai", "runs", runRes.RunID)
	for _, name := range []string{
		"01_design.prompt.txt",
		"01_design.attempt-2.prompt.txt",
		"01_design.attempt-3.prompt.txt",
		"01_design.attempt-4.prompt.txt",
	} {
		if _, err := os.Stat(filepath.Join(runPath, name)); err != nil {
			t.Errorf("missing artifact %s: %v", name, err)
		}
	}
	oldPrompt, _ := os.ReadFile(filepath.Join(runPath, "01_design.prompt.txt"))
	if string(oldPrompt) != "Design feature" {
		t.Errorf("old attempt prompt overwritten: %q", oldPrompt)
	}
	// Attempt history has 4 design attempts (1 initial + 3 revisions).
	st := readRunStateFile(t, dir, runRes.RunID)
	steps := st.raw["steps"].([]any)
	designAttempts := 0
	for _, raw := range steps {
		rec := raw.(map[string]any)
		if rec["id"] == "design" {
			designAttempts++
			if rec["status"] != "succeeded" {
				t.Errorf("design record = %v", rec)
			}
		}
	}
	if designAttempts != 4 {
		t.Errorf("design attempts = %d, want 4", designAttempts)
	}
	// Continue uses the last revision output and persisted .Human.
	res, err := runner.Resume(context.Background(), engine.ResumeOptions{
		RunID: runRes.RunID, Dir: dir, ParentSessionID: "ses_parent",
		HumanAction: engine.HumanActionContinue,
	})
	if err != nil || res.Status != engine.StatusSucceeded {
		t.Fatalf("final continue = %+v/%v", res, err)
	}
	if len(h.calls) != 2 {
		t.Fatalf("run calls = %d, want 2 (design + implement)", len(h.calls))
	}
	wantPrompt := `Implement body=B3 human=final polish ✅/3/{"verdict":"ok","body":"B2"}`
	if h.calls[1].Prompt != wantPrompt {
		t.Errorf("implement prompt = %q, want %q", h.calls[1].Prompt, wantPrompt)
	}
	if last.Status != engine.StatusWaitingHuman {
		t.Errorf("last = %+v", last)
	}
}

func TestRunFeedbackFailuresKeepPreviousOutputAndWaiting(t *testing.T) {
	yaml := `version: 1
name: gate-revision-failure
steps:
  - id: plan
    prompt: "Plan"
  - id: design
    prompt: "Design"
    output:
      format: json
      schema:
        required: [verdict, body]
        properties:
          verdict: {type: string}
          body: {type: string}
    human_gate: {}
    on_failure:
      retry:
        max_attempts: 3
      action: goto
      goto: plan
      max_rounds: 2
  - id: implement
    prompt: "Implement {{ .Steps.design.JSON.body }}"
`
	cases := []struct {
		name    string
		contErr func(ctx context.Context) (engine.AgentResult, error)
		timeout time.Duration
	}{
		{name: "error", contErr: func(ctx context.Context) (engine.AgentResult, error) {
			return engine.AgentResult{ExitCode: 1}, errors.New("boom")
		}},
		{name: "json invalid", contErr: func(ctx context.Context) (engine.AgentResult, error) {
			return engine.AgentResult{Output: `{"verdict":123,"body":"bad"}`, SessionID: "ses_design"}, nil
		}},
		{name: "empty output", contErr: func(ctx context.Context) (engine.AgentResult, error) {
			return engine.AgentResult{Output: "   ", SessionID: "ses_design"}, nil
		}},
		{name: "timeout", timeout: 5 * time.Millisecond, contErr: func(ctx context.Context) (engine.AgentResult, error) {
			<-ctx.Done()
			return engine.AgentResult{}, ctx.Err()
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, f := setupEngineProject(t, yaml)
			store := filerun.New(dir)
			h := &hgChildHarness{}
			h.runFn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
				switch {
				case strings.HasPrefix(req.Prompt, "Plan"):
					return engine.AgentResult{Output: "PLAN", SessionID: "ses_plan"}, nil
				case strings.HasPrefix(req.Prompt, "Design"):
					return engine.AgentResult{Output: `{"verdict":"ok","body":"B0"}`, SessionID: "ses_design"}, nil
				default:
					return engine.AgentResult{Output: "IMPL", SessionID: "ses_impl"}, nil
				}
			}
			h.contFn = func(ctx context.Context, call int, req engine.SessionContinueRequest) (engine.AgentResult, error) {
				return tc.contErr(ctx)
			}
			runner := newEngineRunner(t, h, store)
			runRes, err := runner.Run(context.Background(), f, engine.RunOptions{
				Dir: dir, FlowPath: filepath.Join(dir, ".alurai", "flow.yaml"),
				SaveOutput: true, ParentSessionID: "ses_parent",
			})
			if err != nil || runRes.Status != engine.StatusWaitingHuman {
				t.Fatalf("initial = %+v/%v", runRes, err)
			}
			opts := engine.ResumeOptions{
				RunID: runRes.RunID, Dir: dir, ParentSessionID: "ses_parent",
				HumanAction: engine.HumanActionFeedback, Feedback: "revise please",
			}
			if tc.timeout > 0 {
				v := tc.timeout
				opts.TimeoutOverride = &v
			}
			res, err := runner.Resume(context.Background(), opts)
			if err != nil {
				t.Fatalf("revision failure must still be waiting (nil error), got %v", err)
			}
			if res.Status != engine.StatusWaitingHuman || res.HumanGate == nil {
				t.Fatalf("result = %+v, want waiting_human", res)
			}
			if res.HumanGate.Output != `{"verdict":"ok","body":"B0"}` {
				t.Errorf("effective output = %q, want previous B0", res.HumanGate.Output)
			}
			if res.HumanGate.Round != 0 {
				t.Errorf("gate round = %d, want 0", res.HumanGate.Round)
			}
			// Only one revision attempt; no automatic retry or on_failure goto.
			if len(h.continues) != 1 {
				t.Errorf("continues = %d, want 1", len(h.continues))
			}
			if len(h.calls) != 2 {
				t.Errorf("run calls = %d, want 2 (no retry/goto on revision failure)", len(h.calls))
			}
			st := readRunStateFile(t, dir, runRes.RunID)
			if st.raw["status"] != "waiting_human" {
				t.Errorf("run.json status = %v", st.raw["status"])
			}
			steps := st.raw["steps"].([]any)
			if len(steps) != 3 {
				t.Fatalf("step records = %d, want 3 (attempt failed recorded)", len(steps))
			}
			lastRec := steps[2].(map[string]any)
			if lastRec["id"] != "design" || lastRec["attempt"] != float64(2) || lastRec["status"] != "failed" {
				t.Errorf("revision record = %v", lastRec)
			}
			if st.resume["human_gate"] == nil {
				t.Errorf("gate state lost after failed revision")
			}
			// User can still continue with the previous effective output.
			res, err = runner.Resume(context.Background(), engine.ResumeOptions{
				RunID: runRes.RunID, Dir: dir, ParentSessionID: "ses_parent",
				HumanAction: engine.HumanActionContinue,
			})
			if err != nil || res.Status != engine.StatusSucceeded {
				t.Fatalf("continue after failure = %+v/%v", res, err)
			}
			if got := h.calls[len(h.calls)-1].Prompt; got != "Implement B0" {
				t.Errorf("implement prompt = %q, want previous B0", got)
			}
		})
	}
}

func TestRunFeedbackFallbackOnSessionUnavailableAndTerminal(t *testing.T) {
	t.Run("chat fallback unavailable stores new session", func(t *testing.T) {
		yaml := `version: 1
name: fallback-chat
steps:
  - id: design
    prompt: "Design {{ .Input }}"
    human_gate: {}
  - id: implement
    prompt: "Implement {{ .Steps.design.Output }}"
`
		dir, f := setupEngineProject(t, yaml)
		store := filerun.New(dir)
		h := &hgChildHarness{}
		h.runFn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
			if strings.HasPrefix(req.Prompt, "Design") {
				return engine.AgentResult{Output: "OUT0", SessionID: "ses_old"}, nil
			}
			return engine.AgentResult{Output: "IMPL", SessionID: "ses_impl"}, nil
		}
		fallbackUsed := false
		h.contFn = func(ctx context.Context, call int, req engine.SessionContinueRequest) (engine.AgentResult, error) {
			if !fallbackUsed {
				fallbackUsed = true
				return engine.AgentResult{}, fmt.Errorf("%w: gone", engine.ErrSessionUnavailable)
			}
			return engine.AgentResult{Output: "OUT2", SessionID: req.SessionID}, nil
		}
		h.runFn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
			if strings.HasPrefix(req.Prompt, "Design") {
				if call == 1 {
					return engine.AgentResult{Output: "OUT0", SessionID: "ses_old"}, nil
				}
				return engine.AgentResult{Output: "OUT1", SessionID: "ses_new"}, nil
			}
			return engine.AgentResult{Output: "IMPL", SessionID: "ses_impl"}, nil
		}
		runner := newEngineRunner(t, h, store)
		runRes, err := runner.Run(context.Background(), f, engine.RunOptions{
			Dir: dir, Input: "IN", FlowPath: filepath.Join(dir, ".alurai", "flow.yaml"), ParentSessionID: "ses_parent",
		})
		if err != nil || runRes.Status != engine.StatusWaitingHuman {
			t.Fatalf("initial = %+v/%v", runRes, err)
		}
		feedback := "SENTINEL_FEEDBACK_FALLBACK"
		res, err := runner.Resume(context.Background(), engine.ResumeOptions{
			RunID: runRes.RunID, Dir: dir, ParentSessionID: "ses_parent",
			HumanAction: engine.HumanActionFeedback, Feedback: feedback,
		})
		if err != nil || res.Status != engine.StatusWaitingHuman {
			t.Fatalf("fallback feedback = %+v/%v", res, err)
		}
		if res.HumanGate.Output != "OUT1" {
			t.Errorf("effective output = %q, want OUT1", res.HumanGate.Output)
		}
		if len(h.calls) != 2 {
			t.Fatalf("run calls = %d, want initial + fallback", len(h.calls))
		}
		fallbackPrompt := h.calls[1].Prompt
		if !strings.HasPrefix(fallbackPrompt, "Design IN\n\n") {
			t.Errorf("fallback prompt missing re-rendered initial prompt: %q", fallbackPrompt)
		}
		if strings.Count(fallbackPrompt, feedback) != 1 {
			t.Errorf("fallback prompt feedback count = %d, want 1:\n%s", strings.Count(fallbackPrompt, feedback), fallbackPrompt)
		}
		if !strings.Contains(fallbackPrompt, "ONLY the complete updated output") {
			t.Errorf("fallback prompt missing complete-output instruction: %q", fallbackPrompt)
		}
		st := readRunStateFile(t, dir, runRes.RunID)
		gate := st.resume["human_gate"].(map[string]any)
		if gate["session_id"] != "ses_new" {
			t.Errorf("gate session_id = %v, want ses_new", gate["session_id"])
		}
		// Next revision reuses the new session.
		res, err = runner.Resume(context.Background(), engine.ResumeOptions{
			RunID: runRes.RunID, Dir: dir, ParentSessionID: "ses_parent",
			HumanAction: engine.HumanActionFeedback, Feedback: "second",
		})
		if err != nil || res.Status != engine.StatusWaitingHuman {
			t.Fatalf("second feedback = %+v/%v", res, err)
		}
		if len(h.continues) != 2 || h.continues[1].SessionID != "ses_new" {
			t.Errorf("continues = %+v, want second on ses_new", h.continues)
		}
		if res.HumanGate.Output != "OUT2" {
			t.Errorf("second output = %q", res.HumanGate.Output)
		}
	})

	t.Run("terminal mode always fresh run with human block", func(t *testing.T) {
		yaml := `version: 1
name: fallback-terminal
steps:
  - id: design
    prompt: "Design {{ .Input }}"
    human_gate: {}
  - id: implement
    prompt: "Implement {{ .Steps.design.Output }}"
`
		dir, f := setupEngineProject(t, yaml)
		store := filerun.New(dir)
		h := &hgTerminalHarness{}
		h.runFn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
			if strings.HasPrefix(req.Prompt, "Design") {
				if call == 1 {
					return engine.AgentResult{Output: "T0", SessionID: "ses_t0"}, nil
				}
				return engine.AgentResult{Output: "T1", SessionID: "ses_t1"}, nil
			}
			return engine.AgentResult{Output: "IMPL", SessionID: "ses_impl"}, nil
		}
		runner := newEngineRunner(t, h, store)
		runRes, err := runner.Run(context.Background(), f, engine.RunOptions{
			Dir: dir, Input: "IN", FlowPath: filepath.Join(dir, ".alurai", "flow.yaml"),
		})
		if err != nil || runRes.Status != engine.StatusWaitingHuman {
			t.Fatalf("initial = %+v/%v", runRes, err)
		}
		st := readRunStateFile(t, dir, runRes.RunID)
		if st.resume["human_gate"].(map[string]any)["session_id"] != "" {
			t.Errorf("terminal gate must not store reusable session id")
		}
		res, err := runner.Resume(context.Background(), engine.ResumeOptions{
			RunID: runRes.RunID, Dir: dir, HumanAction: engine.HumanActionFeedback, Feedback: "terminal feedback",
		})
		if err != nil || res.Status != engine.StatusWaitingHuman {
			t.Fatalf("terminal feedback = %+v/%v", res, err)
		}
		if len(h.calls) != 2 {
			t.Fatalf("run calls = %d, want 2", len(h.calls))
		}
		prompt := h.calls[1].Prompt
		if !strings.HasPrefix(prompt, "Design IN\n\n") || !strings.Contains(prompt, "terminal feedback") {
			t.Errorf("terminal fallback prompt = %q", prompt)
		}
		if res.HumanGate.Output != "T1" {
			t.Errorf("output = %q, want T1", res.HumanGate.Output)
		}
		st = readRunStateFile(t, dir, runRes.RunID)
		if st.resume["human_gate"].(map[string]any)["session_id"] != "" {
			t.Errorf("terminal revision must not store session id")
		}
	})
}

func TestRunFeedbackFallbackUsesCurrentTemplateDataAndHumanContext(t *testing.T) {
	yaml := `version: 1
name: fallback-data
steps:
  - id: plan
    prompt: "Plan"
  - id: design
    prompt: 'Design {{ .Input }} plan={{ .Steps.plan.Output }} file={{ .File "note.txt" }} human={{ .Human.Feedback }}/{{ .Human.Round }}/{{ .Human.PreviousOutput }}'
    human_gate: {}
`
	dir, f := setupEngineProject(t, yaml)
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("FILE_V1"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := filerun.New(dir)
	h := &hgTerminalHarness{}
	h.runFn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
		if strings.HasPrefix(req.Prompt, "Plan") {
			return engine.AgentResult{Output: "P1", SessionID: "ses_p"}, nil
		}
		return engine.AgentResult{Output: fmt.Sprintf("D%d", call), SessionID: "ses_d"}, nil
	}
	runner := newEngineRunner(t, h, store)
	runRes, err := runner.Run(context.Background(), f, engine.RunOptions{
		Dir: dir, Input: "IN", FlowPath: filepath.Join(dir, ".alurai", "flow.yaml"),
	})
	if err != nil || runRes.Status != engine.StatusWaitingHuman {
		t.Fatalf("initial = %+v/%v", runRes, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("FILE_V2"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := runner.Resume(context.Background(), engine.ResumeOptions{
		RunID: runRes.RunID, Dir: dir, HumanAction: engine.HumanActionFeedback, Feedback: "F1",
	})
	if err != nil || res.Status != engine.StatusWaitingHuman {
		t.Fatalf("feedback = %+v/%v", res, err)
	}
	prompt := h.calls[len(h.calls)-1].Prompt
	wantPrefix := "Design IN plan=P1 file=FILE_V2 human=F1/1/D2\n\n"
	if !strings.HasPrefix(prompt, wantPrefix) {
		t.Errorf("fallback prompt = %q, want prefix %q", prompt, wantPrefix)
	}
}

func TestRunWaitingHumanStateInvariants(t *testing.T) {
	dir, f := setupEngineProject(t, humanGateFlow)
	store := filerun.New(dir)
	h := &hgTerminalHarness{}
	runner := newEngineRunner(t, h, store)
	runRes, err := runner.Run(context.Background(), f, engine.RunOptions{
		Dir: dir, Input: "feature", FlowPath: filepath.Join(dir, ".alurai", "flow.yaml"),
	})
	if err != nil || runRes.Status != engine.StatusWaitingHuman {
		t.Fatalf("initial = %+v/%v", runRes, err)
	}
	// Resume already-waiting without an action is rejected before harness call.
	if _, err := runner.Resume(context.Background(), engine.ResumeOptions{RunID: runRes.RunID, Dir: dir}); !errors.Is(err, engine.ErrInvalidHumanAction) {
		t.Fatalf("resume without action error = %v, want ErrInvalidHumanAction", err)
	}
	if _, err := runner.Resume(context.Background(), engine.ResumeOptions{
		RunID: runRes.RunID, Dir: dir, HumanAction: engine.HumanActionFeedback, Feedback: "  \n\t ",
	}); !errors.Is(err, engine.ErrInvalidHumanAction) {
		t.Fatalf("whitespace feedback error = %v, want ErrInvalidHumanAction", err)
	}
	if len(h.calls) != 1 {
		t.Errorf("invalid actions must not call harness: calls=%d", len(h.calls))
	}
	// Corrupt gate state (question mismatch) is rejected fail-closed.
	runJSONPath := filepath.Join(dir, ".alurai", "runs", runRes.RunID, "run.json")
	data, err := os.ReadFile(runJSONPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	resume := doc["resume"].(map[string]any)
	gate := resume["human_gate"].(map[string]any)
	gate["question"] = "tampered"
	tampered, _ := json.MarshalIndent(doc, "", "  ")
	if err := os.WriteFile(runJSONPath, append(tampered, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Resume(context.Background(), engine.ResumeOptions{
		RunID: runRes.RunID, Dir: dir, HumanAction: engine.HumanActionContinue,
	}); err == nil {
		t.Fatal("tampered gate question accepted")
	}
	// Duplicate/unlocked state remains unchanged for invalid session token too.
	gate["question"] = "Review step design output: reply to continue or provide changes."
	gate["session_id"] = "../escape"
	tampered, _ = json.MarshalIndent(doc, "", "  ")
	if err := os.WriteFile(runJSONPath, append(tampered, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Resume(context.Background(), engine.ResumeOptions{
		RunID: runRes.RunID, Dir: dir, HumanAction: engine.HumanActionContinue,
	}); err == nil {
		t.Fatal("unsafe session token accepted")
	}
	if len(h.calls) != 1 {
		t.Errorf("corrupt state must not call harness: calls=%d", len(h.calls))
	}
}

func TestRunResumeSelectsWaitingHumanAndScopesSession(t *testing.T) {
	dir, f := setupEngineProject(t, humanGateFlow)
	store := filerun.New(dir)
	makeWaiting := func(parent string) string {
		h := &hgTerminalHarness{}
		runner := newEngineRunner(t, h, store)
		res, err := runner.Run(context.Background(), f, engine.RunOptions{
			Dir: dir, Input: "feature", FlowPath: filepath.Join(dir, ".alurai", "flow.yaml"),
			ParentSessionID: parent,
		})
		if err != nil || res.Status != engine.StatusWaitingHuman {
			t.Fatalf("waiting run parent=%q: %+v/%v", parent, res, err)
		}
		return res.RunID
	}
	idA := makeWaiting("ses_A")
	idB := makeWaiting("ses_B")

	sel, err := engine.SelectResumable(store, dir, nil, "ses_A")
	if err != nil {
		t.Fatal(err)
	}
	if !sel.OK || sel.SelectedRunID != idA {
		t.Errorf("session-scoped selection = %+v, want %q", sel, idA)
	}
	sel, err = engine.SelectResumable(store, dir, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if sel.OK || sel.Reason != "multiple_candidates" || len(sel.Candidates) != 2 {
		t.Errorf("unscoped selection = %+v, want multiple candidates", sel)
	}
	if len(sel.Candidates) != 2 || sel.Candidates[0].RunID > sel.Candidates[1].RunID ||
		!(sel.Candidates[0].RunID == idA && sel.Candidates[1].RunID == idB) &&
			!(sel.Candidates[0].RunID == idB && sel.Candidates[1].RunID == idA) {
		t.Errorf("candidate order = %+v", sel.Candidates)
	}
	// Explicit selection of a waiting run succeeds.
	sel, err = engine.SelectResumable(store, dir, &idB, "ses_other")
	if err != nil {
		t.Fatal(err)
	}
	if !sel.OK || sel.SelectedRunID != idB {
		t.Errorf("explicit selection = %+v", sel)
	}
	// Locked waiting run is not a candidate.
	if err := store.AcquireRun(idA); err != nil {
		t.Fatal(err)
	}
	sel, err = engine.SelectResumable(store, dir, nil, "ses_A")
	if err != nil {
		t.Fatal(err)
	}
	if sel.OK || sel.Reason != "no_resumable_run" {
		t.Errorf("locked candidate selection = %+v, want none", sel)
	}
	_ = store.ReleaseRun(idA)
	// Succeeded runs are not resumable candidates.
	if _, err := newEngineRunner(t, &hgTerminalHarness{}, store).Resume(context.Background(), engine.ResumeOptions{
		RunID: idA, Dir: dir, HumanAction: engine.HumanActionContinue,
	}); err != nil {
		t.Fatalf("continue idA: %v", err)
	}
	sel, err = engine.SelectResumable(store, dir, &idA, "")
	if err != nil {
		t.Fatal(err)
	}
	if sel.OK || sel.Reason != "run_succeeded" {
		t.Errorf("succeeded explicit selection = %+v", sel)
	}
}

func TestRunOnFailureGotoIntoSucceededGate(t *testing.T) {
	yaml := `version: 1
name: goto-gate
steps:
  - id: plan
    prompt: "Plan"
    on_failure:
      action: goto
      goto: design
      max_rounds: 2
  - id: design
    prompt: "Design"
    human_gate: {}
  - id: ship
    prompt: "Ship"
`
	dir, f := setupEngineProject(t, yaml)
	store := filerun.New(dir)
	h := &hgTerminalHarness{}
	h.runFn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
		switch {
		case strings.HasPrefix(req.Prompt, "Plan"):
			return engine.AgentResult{ExitCode: 1}, errors.New("plan failed")
		case strings.HasPrefix(req.Prompt, "Design"):
			return engine.AgentResult{Output: "DESIGN_OUT", SessionID: "ses_d"}, nil
		default:
			return engine.AgentResult{Output: "SHIP_OUT", SessionID: "ses_s"}, nil
		}
	}
	runner := newEngineRunner(t, h, store)
	res, err := runner.Run(context.Background(), f, engine.RunOptions{
		Dir: dir, FlowPath: filepath.Join(dir, ".alurai", "flow.yaml"),
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != engine.StatusWaitingHuman || res.HumanGate == nil || res.HumanGate.StepID != "design" {
		t.Fatalf("result = %+v, want waiting at design", res)
	}
	if len(h.calls) != 2 {
		t.Errorf("calls = %d, want failed plan + gated design", len(h.calls))
	}
	st := readRunStateFile(t, dir, res.RunID)
	failure, _ := st.resume["failure"].(map[string]any)
	if failure["step"] != "plan" || failure["round"] != float64(1) {
		t.Errorf("failure context = %v", failure)
	}
}

func TestRunContinueRouteRevisitHonorsMaxRounds(t *testing.T) {
	yaml := `version: 1
name: gate-route-limit
steps:
  - id: design
    prompt: "Design"
    output:
      format: json
      schema:
        required: [verdict]
        properties:
          verdict: {type: string}
    human_gate: {}
  - id: check
    prompt: "Check"
    output:
      format: json
      schema:
        required: [verdict]
        properties:
          verdict: {type: string}
    route:
      - when: {verdict: loop}
        goto: design
        max_rounds: 1
`
	dir, f := setupEngineProject(t, yaml)
	store := filerun.New(dir)
	h := &hgTerminalHarness{}
	h.runFn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
		if strings.HasPrefix(req.Prompt, "Design") {
			return engine.AgentResult{Output: `{"verdict":"d"}`, SessionID: "ses_d"}, nil
		}
		return engine.AgentResult{Output: `{"verdict":"loop"}`, SessionID: "ses_c"}, nil
	}
	runner := newEngineRunner(t, h, store)
	runRes, err := runner.Run(context.Background(), f, engine.RunOptions{
		Dir: dir, FlowPath: filepath.Join(dir, ".alurai", "flow.yaml"),
	})
	if err != nil || runRes.Status != engine.StatusWaitingHuman {
		t.Fatalf("initial = %+v/%v", runRes, err)
	}
	// First continue routes back to design and waits at the gate again.
	if res, err := runner.Resume(context.Background(), engine.ResumeOptions{
		RunID: runRes.RunID, Dir: dir, HumanAction: engine.HumanActionContinue,
	}); err != nil || res.Status != engine.StatusWaitingHuman {
		t.Fatalf("continue 1 = %+v/%v", res, err)
	}
	// Second continue hits max_rounds deterministically instead of looping.
	res, err := runner.Resume(context.Background(), engine.ResumeOptions{
		RunID: runRes.RunID, Dir: dir, HumanAction: engine.HumanActionContinue,
	})
	if err == nil || res.Status != engine.StatusFailed {
		t.Fatalf("continue 2 = %+v/%v, want failed route limit", res, err)
	}
	if !strings.Contains(err.Error(), "max_rounds") || !strings.Contains(err.Error(), "route") {
		t.Errorf("route limit error = %v", err)
	}
}

func TestRunFeedbackCancelKeepsWaitingStateAndReleasesLock(t *testing.T) {
	yaml := `version: 1
name: cancel-feedback
steps:
  - id: design
    prompt: "Design"
    human_gate: {}
  - id: ship
    prompt: "Ship"
`
	dir, f := setupEngineProject(t, yaml)
	store := filerun.New(dir)
	h := &hgChildHarness{}
	h.runFn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
		return engine.AgentResult{Output: "D0", SessionID: "ses_d"}, nil
	}
	runner := newEngineRunner(t, h, store)
	runRes, err := runner.Run(context.Background(), f, engine.RunOptions{
		Dir: dir, FlowPath: filepath.Join(dir, ".alurai", "flow.yaml"), ParentSessionID: "ses_parent",
	})
	if err != nil || runRes.Status != engine.StatusWaitingHuman {
		t.Fatalf("initial = %+v/%v", runRes, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.contFn = func(ctx context.Context, call int, req engine.SessionContinueRequest) (engine.AgentResult, error) {
		cancel()
		<-ctx.Done()
		return engine.AgentResult{}, ctx.Err()
	}
	res, err := runner.Resume(ctx, engine.ResumeOptions{
		RunID: runRes.RunID, Dir: dir, ParentSessionID: "ses_parent",
		HumanAction: engine.HumanActionFeedback, Feedback: "cancel me",
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled feedback error = %v, want context.Canceled", err)
	}
	if res.Status != engine.StatusWaitingHuman {
		t.Errorf("result status after cancel = %q, want waiting_human state preserved", res.Status)
	}
	st := readRunStateFile(t, dir, runRes.RunID)
	if st.raw["status"] != "waiting_human" {
		t.Errorf("run.json status = %v, want waiting_human", st.raw["status"])
	}
	steps := st.raw["steps"].([]any)
	if len(steps) != 2 || steps[1].(map[string]any)["status"] != "failed" {
		t.Errorf("canceled attempt not recorded as failed: %v", steps)
	}
	if err := store.AcquireRun(runRes.RunID); err != nil {
		t.Errorf("lock not released after canceled feedback: %v", err)
	}
	_ = store.ReleaseRun(runRes.RunID)
}

func TestRunFeedbackLargePreviousOutputUsesReferenceAndRemainsResumable(t *testing.T) {
	yaml := `version: 1
name: large-previous-output
steps:
  - id: design
    prompt: "Design"
    human_gate: {}
  - id: implement
    prompt: "Implement {{ .Human.Feedback }}|{{ .Human.Round }}|{{ .Human.PreviousOutput }}"
`
	dir, f := setupEngineProject(t, yaml)
	store := filerun.New(dir)
	large := strings.Repeat("A", (16<<20)+4096)
	h := &hgChildHarness{}
	h.runFn = func(ctx context.Context, call int, req engine.AgentRequest) (engine.AgentResult, error) {
		if strings.HasPrefix(req.Prompt, "Implement ") {
			return engine.AgentResult{Output: "IMPL", SessionID: "ses_impl"}, nil
		}
		return engine.AgentResult{Output: large, SessionID: "ses_design"}, nil
	}
	h.contFn = func(ctx context.Context, call int, req engine.SessionContinueRequest) (engine.AgentResult, error) {
		return engine.AgentResult{Output: "REV1", SessionID: req.SessionID}, nil
	}
	runner := newEngineRunner(t, h, store)
	runRes, err := runner.Run(context.Background(), f, engine.RunOptions{
		Dir: dir, Input: "feature", FlowPath: filepath.Join(dir, ".alurai", "flow.yaml"),
		ParentSessionID: "ses_parent",
	})
	if err != nil || runRes.Status != engine.StatusWaitingHuman {
		t.Fatalf("initial = %+v/%v", runRes, err)
	}
	runJSON := filepath.Join(dir, ".alurai", "runs", runRes.RunID, "run.json")
	res, err := runner.Resume(context.Background(), engine.ResumeOptions{
		RunID: runRes.RunID, Dir: dir, ParentSessionID: "ses_parent",
		HumanAction: engine.HumanActionFeedback, Feedback: "F1",
	})
	if err != nil || res.Status != engine.StatusWaitingHuman {
		t.Fatalf("feedback = %+v/%v", res, err)
	}
	raw, err := os.ReadFile(runJSON)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) >= 16<<20 {
		t.Fatalf("run.json size = %d, want bounded below 16 MiB", len(raw))
	}
	if strings.Contains(string(raw), "AAAAAAAAAAAA") {
		t.Fatal("run.json embeds the previous output verbatim")
	}
	if _, err := store.LoadRun(runRes.RunID); err != nil {
		t.Fatalf("run.json unreadable after large revision: %v", err)
	}
	st := readRunStateFile(t, dir, runRes.RunID)
	human := st.resume["human"].(map[string]any)
	ref, ok := human["previous_output_ref"].(map[string]any)
	if !ok {
		t.Fatalf("missing previous_output_ref: %v", human)
	}
	if ref["step_id"] != "design" || ref["attempt"] != float64(1) || ref["file"] != "01_design.output.txt" {
		t.Errorf("previous_output_ref = %v", ref)
	}
	final, err := runner.Resume(context.Background(), engine.ResumeOptions{
		RunID: runRes.RunID, Dir: dir, ParentSessionID: "ses_parent",
		HumanAction: engine.HumanActionContinue,
	})
	if err != nil || final.Status != engine.StatusSucceeded {
		t.Fatalf("continue after large revision = %+v/%v", final, err)
	}
	if len(h.calls) != 2 {
		t.Fatalf("run calls = %d, want 2", len(h.calls))
	}
	wantPrompt := "Implement F1|1|" + large
	if h.calls[1].Prompt != wantPrompt {
		t.Errorf("implement prompt previous output mismatch: got %d bytes, want %d", len(h.calls[1].Prompt), len(wantPrompt))
	}
}

func TestRunFeedbackSizeLimitFailClosed(t *testing.T) {
	dir, f := setupEngineProject(t, humanGateFlow)
	store := filerun.New(dir)
	h := &hgTerminalHarness{}
	runner := newEngineRunner(t, h, store)
	runRes, err := runner.Run(context.Background(), f, engine.RunOptions{
		Dir: dir, Input: "feature", FlowPath: filepath.Join(dir, ".alurai", "flow.yaml"),
	})
	if err != nil || runRes.Status != engine.StatusWaitingHuman {
		t.Fatalf("initial = %+v/%v", runRes, err)
	}
	runJSON := filepath.Join(dir, ".alurai", "runs", runRes.RunID, "run.json")
	before, err := os.ReadFile(runJSON)
	if err != nil {
		t.Fatal(err)
	}
	oversized := strings.Repeat("x", engine.MaxFeedbackBytes+1)
	_, err = runner.Resume(context.Background(), engine.ResumeOptions{
		RunID: runRes.RunID, Dir: dir,
		HumanAction: engine.HumanActionFeedback, Feedback: oversized,
	})
	if !errors.Is(err, engine.ErrInvalidHumanAction) {
		t.Fatalf("oversized feedback error = %v, want ErrInvalidHumanAction", err)
	}
	if strings.Contains(err.Error(), "xxxx") {
		t.Fatalf("error leaks feedback content: %v", err)
	}
	if len(h.calls) != 1 {
		t.Errorf("harness calls = %d, want 1 (no revision attempt)", len(h.calls))
	}
	after, err := os.ReadFile(runJSON)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Error("rejected oversized feedback mutated run.json")
	}
}
