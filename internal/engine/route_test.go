package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

const qaRouteFlowYAML = `name: qa-loop
steps:
  - id: implement
    prompt: |
      {{- if .Loop.From }}
      REWORK from={{ .Loop.From }} round={{ .Loop.Round }} feedback={{ .Loop.Outcome.feedback }}
      {{- else }}
      FRESH {{ .Input }}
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
            enum: [pass, changes_requested]
          feedback:
            type: string
          note:
            type: string
    route:
      - when: { verdict: changes_requested }
        goto: implement
        max_rounds: 2
`

const qaSecurityRouteFlowYAML = `name: qa-security-loop
steps:
  - id: implement
    prompt: |
      {{- if eq .Loop.From "qa" }}
      QA_REWORK round={{ .Loop.Round }} feedback={{ .Loop.Outcome.feedback }}
      {{- else if eq .Loop.From "security" }}
      SEC_REWORK round={{ .Loop.Round }} feedback={{ .Loop.Outcome.feedback }}
      {{- else }}
      FRESH {{ .Input }}
      {{- end }}
    output:
      format: json
      schema:
        required: [summary]
        properties:
          summary:
            type: string
  - id: qa
    prompt: "QA latest={{ .Steps.implement.JSON.summary }} raw={{ .Steps.implement.Output }}"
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
        max_rounds: 3
  - id: security
    prompt: "SEC latest={{ .Steps.implement.JSON.summary }} raw={{ .Steps.implement.Output }}"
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
        max_rounds: 2
`

func TestRunRouteQAReworkThenPass(t *testing.T) {
	const (
		feedbackSentinel = "SENTINEL_FEEDBACK_QA_7a3c"
		noteSentinel     = "SENTINEL_NOTE_QA_4b2e"
	)
	f := mustFlow(t, qaRouteFlowYAML)
	h := &fakeHarness{}
	implCount, qaCount := 0, 0
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		switch {
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "FRESH"), strings.HasPrefix(strings.TrimSpace(req.Prompt), "REWORK"):
			implCount++
			return AgentResult{Output: fmt.Sprintf("IMPL_%d", implCount), SessionID: fmt.Sprintf("ses_impl_%d", implCount)}, nil
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "QA "):
			qaCount++
			if qaCount == 1 {
				return AgentResult{
					Output:    `{"verdict":"changes_requested","feedback":"` + feedbackSentinel + `","note":"` + noteSentinel + `"}`,
					SessionID: "ses_qa_1",
				}, nil
			}
			return AgentResult{Output: `{"verdict":"pass","feedback":"ok"}`, SessionID: "ses_qa_2"}, nil
		default:
			return AgentResult{}, fmt.Errorf("unexpected prompt: %q", req.Prompt)
		}
	}
	store := &fakeStore{createdRunID: "run-qa-loop"}
	r := newRunner(t, h, store)

	var progress []string
	res, err := r.Run(context.Background(), f, RunOptions{
		Dir:   "/project",
		Input: "build feature",
		OnStepStart: func(index, total int, stepID string) {
			progress = append(progress, fmt.Sprintf("[%d/%d] %s", index, total, stepID))
		},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != StatusSucceeded {
		t.Fatalf("status = %q, want succeeded", res.Status)
	}
	if res.Output != `{"verdict":"pass","feedback":"ok"}` {
		t.Errorf("final output = %q", res.Output)
	}
	if len(h.calls) != 4 {
		t.Fatalf("harness calls = %d, want 4", len(h.calls))
	}
	if !strings.Contains(h.calls[0].Prompt, "FRESH build feature") {
		t.Errorf("first implement prompt = %q", h.calls[0].Prompt)
	}
	if !strings.Contains(h.calls[2].Prompt, "REWORK from=qa round=1 feedback="+feedbackSentinel) {
		t.Errorf("rework prompt = %q", h.calls[2].Prompt)
	}
	if strings.Contains(h.calls[2].Prompt, noteSentinel) {
		t.Errorf("optional field leaked into rework prompt: %q", h.calls[2].Prompt)
	}
	if !strings.Contains(h.calls[3].Prompt, "QA IMPL_2") {
		t.Errorf("second QA prompt = %q, want latest implement output", h.calls[3].Prompt)
	}

	wantProgress := []string{"[1/2] implement", "[2/2] qa", "[1/2] implement", "[2/2] qa"}
	if strings.Join(progress, ",") != strings.Join(wantProgress, ",") {
		t.Errorf("progress = %v, want %v", progress, wantProgress)
	}

	wantIDs := []string{"implement", "qa", "implement", "qa"}
	wantAttempts := []int{1, 1, 2, 2}
	wantLoopFrom := []string{"", "", "qa", "qa"}
	wantLoopRound := []int{0, 0, 1, 1}
	if len(res.Steps) != len(wantIDs) {
		t.Fatalf("steps = %d, want %d", len(res.Steps), len(wantIDs))
	}
	for i, rec := range res.Steps {
		if rec.ID != wantIDs[i] || rec.Attempt != wantAttempts[i] || rec.Attempts != 1 || rec.LoopFrom != wantLoopFrom[i] || rec.LoopRound != wantLoopRound[i] {
			t.Errorf("record[%d] = id %q attempt %d attempts %d loop %q/%d, want %q %d 1 %q/%d",
				i, rec.ID, rec.Attempt, rec.Attempts, rec.LoopFrom, rec.LoopRound,
				wantIDs[i], wantAttempts[i], wantLoopFrom[i], wantLoopRound[i])
		}
		if rec.Status != StatusSucceeded {
			t.Errorf("record[%d] status = %q", i, rec.Status)
		}
	}
	if len(store.records) != len(res.Steps) {
		t.Errorf("stored records = %d, want %d", len(store.records), len(res.Steps))
	}
	if len(store.artifacts) != len(res.Steps) {
		t.Errorf("stored artifacts = %d, want %d", len(store.artifacts), len(res.Steps))
	}

	records := parseLogRecords(t, store.logBuf.String())
	selected := logsByMsg(records, "route selected")
	if len(selected) != 1 {
		t.Fatalf("route selected logs = %d, want 1", len(selected))
	}
	sel := selected[0]
	if sel["step_id"] != "qa" || sel["step_index"] != float64(2) || sel["attempt"] != float64(1) ||
		sel["route_index"] != float64(1) || sel["target"] != "implement" || sel["round"] != float64(1) ||
		sel["max_rounds"] != float64(2) || sel["loop_from"] != "" || sel["loop_round"] != float64(0) {
		t.Errorf("route selected log metadata = %v", sel)
	}
	if strings.Contains(store.logBuf.String(), feedbackSentinel) || strings.Contains(store.logBuf.String(), noteSentinel) {
		t.Errorf("log leaks feedback/note sentinel")
	}
}

func TestRunRouteQASecuritySequentialRework(t *testing.T) {
	f := mustFlow(t, qaSecurityRouteFlowYAML)
	h := &fakeHarness{}
	implCount, qaCount, secCount := 0, 0, 0
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		switch {
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "FRESH"), strings.HasPrefix(strings.TrimSpace(req.Prompt), "QA_REWORK"), strings.HasPrefix(strings.TrimSpace(req.Prompt), "SEC_REWORK"):
			implCount++
			return AgentResult{Output: fmt.Sprintf(`{"summary":"IMPL_%d"}`, implCount)}, nil
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "QA "):
			qaCount++
			if qaCount == 1 {
				return AgentResult{Output: `{"verdict":"changes_requested","feedback":"QA_FB_1"}`}, nil
			}
			return AgentResult{Output: `{"verdict":"pass","feedback":"ok"}`}, nil
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "SEC "):
			secCount++
			if secCount == 1 {
				return AgentResult{Output: `{"verdict":"changes_requested","feedback":"SEC_FB_1"}`}, nil
			}
			return AgentResult{Output: `{"verdict":"pass","feedback":"ok"}`}, nil
		default:
			return AgentResult{}, fmt.Errorf("unexpected prompt: %q", req.Prompt)
		}
	}
	store := &fakeStore{createdRunID: "run-qa-sec-loop"}
	r := newRunner(t, h, store)

	res, err := r.Run(context.Background(), f, RunOptions{Dir: "/project", Input: "build feature"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != StatusSucceeded {
		t.Fatalf("status = %q", res.Status)
	}
	if len(h.calls) != 8 {
		t.Fatalf("harness calls = %d, want 8", len(h.calls))
	}
	if implCount != 3 || qaCount != 3 || secCount != 2 {
		t.Errorf("counts impl=%d qa=%d sec=%d, want 3/3/2", implCount, qaCount, secCount)
	}
	if !strings.Contains(h.calls[2].Prompt, "QA_REWORK round=1 feedback=QA_FB_1") {
		t.Errorf("QA rework prompt = %q", h.calls[2].Prompt)
	}
	if !strings.Contains(h.calls[5].Prompt, "SEC_REWORK round=1 feedback=SEC_FB_1") {
		t.Errorf("security rework prompt = %q", h.calls[5].Prompt)
	}
	// After the security jump, execution continues sequentially: implement
	// (latest IMPL_3), then QA runs again, then security runs again.
	if !strings.Contains(h.calls[6].Prompt, "QA latest=IMPL_3") || !strings.Contains(h.calls[6].Prompt, `raw={"summary":"IMPL_3"}`) {
		t.Errorf("QA after security rework prompt = %q, want latest implement output/JSON", h.calls[6].Prompt)
	}
	if !strings.Contains(h.calls[7].Prompt, "SEC latest=IMPL_3") {
		t.Errorf("second security prompt = %q, want latest implement JSON", h.calls[7].Prompt)
	}

	wantIDs := []string{"implement", "qa", "implement", "qa", "security", "implement", "qa", "security"}
	wantAttempts := []int{1, 1, 2, 2, 1, 3, 3, 2}
	wantLoopFrom := []string{"", "", "qa", "qa", "qa", "security", "security", "security"}
	wantLoopRound := []int{0, 0, 1, 1, 1, 1, 1, 1}
	if len(res.Steps) != len(wantIDs) {
		t.Fatalf("steps = %d, want %d", len(res.Steps), len(wantIDs))
	}
	for i, rec := range res.Steps {
		if rec.ID != wantIDs[i] || rec.Attempt != wantAttempts[i] || rec.LoopFrom != wantLoopFrom[i] || rec.LoopRound != wantLoopRound[i] {
			t.Errorf("record[%d] = %q attempt %d loop %q/%d, want %q attempt %d loop %q/%d",
				i, rec.ID, rec.Attempt, rec.LoopFrom, rec.LoopRound,
				wantIDs[i], wantAttempts[i], wantLoopFrom[i], wantLoopRound[i])
		}
	}

	records := parseLogRecords(t, store.logBuf.String())
	selected := logsByMsg(records, "route selected")
	if len(selected) != 2 {
		t.Fatalf("route selected logs = %d, want 2", len(selected))
	}
	if selected[0]["step_id"] != "qa" || selected[0]["target"] != "implement" || selected[0]["round"] != float64(1) || selected[0]["max_rounds"] != float64(3) {
		t.Errorf("QA route log = %v", selected[0])
	}
	if selected[1]["step_id"] != "security" || selected[1]["step_index"] != float64(3) || selected[1]["target"] != "implement" || selected[1]["round"] != float64(1) || selected[1]["max_rounds"] != float64(2) {
		t.Errorf("security route log = %v", selected[1])
	}
}

func TestRunRouteMaxRoundsFailureIsSafe(t *testing.T) {
	const (
		feedbackSentinel = "SENTINEL_FEEDBACK_MAX_9d1f"
		rawSentinel      = "SENTINEL_RAW_MAX_3c2a"
		stderrSentinel   = "SENTINEL_STDERR_MAX_8b7e"
	)
	f := mustFlow(t, qaRouteFlowYAML)
	h := &fakeHarness{}
	implCount, qaCount := 0, 0
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		switch {
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "FRESH"), strings.HasPrefix(strings.TrimSpace(req.Prompt), "REWORK"):
			implCount++
			return AgentResult{Output: fmt.Sprintf("IMPL_%d", implCount)}, nil
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "QA "):
			qaCount++
			return AgentResult{
				Output: `{"verdict":"changes_requested","feedback":"` + feedbackSentinel + `"}`,
				Raw:    []byte(rawSentinel),
				Stderr: []byte(stderrSentinel),
			}, nil
		default:
			return AgentResult{}, fmt.Errorf("unexpected prompt: %q", req.Prompt)
		}
	}
	store := &fakeStore{createdRunID: "run-max-rounds"}
	r := newRunner(t, h, store)

	res, err := r.Run(context.Background(), f, RunOptions{Dir: "/project"})
	if err == nil {
		t.Fatal("expected max_rounds failure")
	}
	const wantErr = `step #2 "qa": route to "implement" exceeded max_rounds (2)`
	if err.Error() != wantErr {
		t.Errorf("error = %q, want %q", err.Error(), wantErr)
	}
	if res.Status != StatusFailed || res.FailedStep != "qa" {
		t.Errorf("status/failed_step = %q/%q, want failed/qa", res.Status, res.FailedStep)
	}
	// implement, qa, implement, qa, implement, qa -> fail before a 4th implement.
	if len(h.calls) != 6 || implCount != 3 || qaCount != 3 {
		t.Fatalf("calls=%d impl=%d qa=%d, want 6/3/3", len(h.calls), implCount, qaCount)
	}
	if len(res.Steps) != 6 {
		t.Fatalf("steps = %d, want 6", len(res.Steps))
	}
	last := res.Steps[len(res.Steps)-1]
	if last.ID != "qa" || last.Status != StatusSucceeded || last.Attempt != 3 {
		t.Errorf("trigger record = %+v, want qa attempt 3 succeeded", last)
	}
	if len(store.records) != 6 {
		t.Errorf("stored records = %d, want 6 (no record for route failure)", len(store.records))
	}
	if len(store.finishStatuses) != 1 || store.finishStatuses[0] != StatusFailed {
		t.Errorf("finish statuses = %v", store.finishStatuses)
	}
	if len(store.finishErrors) != 1 || store.finishErrors[0] != wantErr {
		t.Errorf("finish errors = %v", store.finishErrors)
	}

	records := parseLogRecords(t, store.logBuf.String())
	limitLogs := logsByMsg(records, "route limit exceeded")
	if len(limitLogs) != 1 {
		t.Fatalf("route limit logs = %d, want 1", len(limitLogs))
	}
	lim := limitLogs[0]
	if lim["level"] != "ERROR" || lim["step_id"] != "qa" || lim["step_index"] != float64(2) ||
		lim["attempt"] != float64(3) || lim["route_index"] != float64(1) || lim["target"] != "implement" ||
		lim["round"] != float64(2) || lim["max_rounds"] != float64(2) {
		t.Errorf("route limit log metadata = %v", lim)
	}
	if len(logsByMsg(records, "route selected")) != 2 {
		t.Errorf("route selected logs = %d, want 2", len(logsByMsg(records, "route selected")))
	}

	channels := map[string]string{
		"run error":     err.Error(),
		"finish error":  store.finishErrors[0],
		"log":           store.logBuf.String(),
		"record errors": fmt.Sprint(store.records),
	}
	for name, text := range channels {
		for _, sentinel := range []string{feedbackSentinel, rawSentinel, stderrSentinel} {
			if strings.Contains(text, sentinel) {
				t.Errorf("%s leaks %q: %s", name, sentinel, text)
			}
		}
	}
	// Artifacts remain the only channel with raw model data.
	lastArt := store.artifacts[len(store.artifacts)-1]
	if !strings.Contains(string(lastArt.Output), feedbackSentinel) {
		t.Errorf("artifact output = %q, want raw output preserved", lastArt.Output)
	}
	if string(lastArt.Stderr) != stderrSentinel {
		t.Errorf("artifact stderr = %q", lastArt.Stderr)
	}
}

func TestRunRouteNotEvaluatedOnStepFailure(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, h *fakeHarness) (RunOptions, context.Context, context.CancelFunc)
	}{
		{
			name: "harness error",
			setup: func(t *testing.T, h *fakeHarness) (RunOptions, context.Context, context.CancelFunc) {
				h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
					if strings.HasPrefix(strings.TrimSpace(req.Prompt), "QA ") {
						return AgentResult{Stderr: []byte("SENTINEL_STDERR_FAIL")}, errors.New("harness failed")
					}
					return AgentResult{Output: "IMPL_1"}, nil
				}
				return RunOptions{Dir: "/project"}, context.Background(), func() {}
			},
		},
		{
			name: "json invalid",
			setup: func(t *testing.T, h *fakeHarness) (RunOptions, context.Context, context.CancelFunc) {
				h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
					if strings.HasPrefix(strings.TrimSpace(req.Prompt), "QA ") {
						return AgentResult{Output: `{"verdict":`}, nil
					}
					return AgentResult{Output: "IMPL_1"}, nil
				}
				return RunOptions{Dir: "/project"}, context.Background(), func() {}
			},
		},
		{
			name: "empty output",
			setup: func(t *testing.T, h *fakeHarness) (RunOptions, context.Context, context.CancelFunc) {
				h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
					if strings.HasPrefix(strings.TrimSpace(req.Prompt), "QA ") {
						return AgentResult{Output: "   \n\t"}, nil
					}
					return AgentResult{Output: "IMPL_1"}, nil
				}
				return RunOptions{Dir: "/project"}, context.Background(), func() {}
			},
		},
		{
			name: "timeout",
			setup: func(t *testing.T, h *fakeHarness) (RunOptions, context.Context, context.CancelFunc) {
				h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
					if strings.HasPrefix(strings.TrimSpace(req.Prompt), "QA ") {
						<-ctx.Done()
						return AgentResult{}, ctx.Err()
					}
					return AgentResult{Output: "IMPL_1"}, nil
				}
				return RunOptions{Dir: "/project", Timeout: 20 * time.Millisecond}, context.Background(), func() {}
			},
		},
		{
			name: "cancel",
			setup: func(t *testing.T, h *fakeHarness) (RunOptions, context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(context.Background())
				h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
					if strings.HasPrefix(strings.TrimSpace(req.Prompt), "QA ") {
						cancel()
						return AgentResult{}, context.Canceled
					}
					return AgentResult{Output: "IMPL_1"}, nil
				}
				return RunOptions{Dir: "/project"}, ctx, cancel
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := mustFlow(t, qaRouteFlowYAML)
			h := &fakeHarness{}
			opts, ctx, cancel := tc.setup(t, h)
			defer cancel()
			store := &fakeStore{createdRunID: "run-no-route-" + strings.ReplaceAll(tc.name, " ", "-")}
			r := newRunner(t, h, store)

			res, err := r.Run(ctx, f, opts)
			if err == nil {
				t.Fatal("expected fail-fast error")
			}
			if res.Status != StatusFailed || res.FailedStep != "qa" {
				t.Errorf("status/failed_step = %q/%q, want failed/qa", res.Status, res.FailedStep)
			}
			if len(h.calls) != 2 {
				t.Errorf("harness calls = %d, want 2 (no route, no retry, no target)", len(h.calls))
			}
			for _, call := range h.calls {
				if strings.HasPrefix(call.Prompt, "REWORK") {
					t.Errorf("target implement was executed after failed route step: %q", call.Prompt)
				}
			}
			if len(res.Steps) != 2 || res.Steps[1].Status != StatusFailed || res.Steps[1].Attempt != 1 {
				t.Errorf("records = %+v", res.Steps)
			}
			records := parseLogRecords(t, store.logBuf.String())
			if len(logsByMsg(records, "route selected")) != 0 || len(logsByMsg(records, "route limit exceeded")) != 0 {
				t.Errorf("route must not be evaluated on step failure")
			}
			if strings.Contains(err.Error(), "SENTINEL_STDERR_FAIL") {
				t.Errorf("error leaks stderr sentinel: %v", err)
			}
			if len(store.finishStatuses) != 1 || store.finishStatuses[0] != StatusFailed {
				t.Errorf("finish statuses = %v", store.finishStatuses)
			}
		})
	}
}

const multiRouteFirstMatchYAML = `name: multi-first
steps:
  - id: a
    prompt: "A {{ .Input }}"
  - id: b
    prompt: "B {{ .Steps.a.Output }}"
  - id: review
    prompt: "R {{ .Steps.b.Output }}"
    output:
      format: json
      schema:
        required: [verdict, feedback]
        properties:
          verdict:
            type: string
            enum: [minor, major]
          feedback:
            type: string
    route:
      - when: { verdict: minor, feedback: both }
        goto: a
        max_rounds: 1
      - when: { verdict: minor }
        goto: b
        max_rounds: 2
`

func TestRunRouteFirstMatchAndLimitBeforeNextRoute(t *testing.T) {
	f := mustFlow(t, multiRouteFirstMatchYAML)
	h := &fakeHarness{}
	aCount, bCount, rCount := 0, 0, 0
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		switch {
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "A "):
			aCount++
			return AgentResult{Output: fmt.Sprintf("A_%d", aCount)}, nil
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "B "):
			bCount++
			return AgentResult{Output: fmt.Sprintf("B_%d", bCount)}, nil
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "R "):
			rCount++
			return AgentResult{Output: `{"verdict":"minor","feedback":"both"}`}, nil
		default:
			return AgentResult{}, fmt.Errorf("unexpected prompt: %q", req.Prompt)
		}
	}
	store := &fakeStore{createdRunID: "run-multi-first"}
	r := newRunner(t, h, store)
	res, err := r.Run(context.Background(), f, RunOptions{Dir: "/project", Input: "x"})
	if err == nil {
		t.Fatal("expected route limit failure")
	}
	const wantErr = `step #3 "review": route to "a" exceeded max_rounds (1)`
	if err.Error() != wantErr {
		t.Errorf("error = %q, want %q", err.Error(), wantErr)
	}
	if res.FailedStep != "review" || res.Status != StatusFailed {
		t.Errorf("status/failed_step = %q/%q", res.Status, res.FailedStep)
	}
	if aCount != 2 || bCount != 2 || rCount != 2 {
		t.Errorf("counts a=%d b=%d r=%d, want 2/2/2", aCount, bCount, rCount)
	}
	if len(res.Steps) != 6 {
		t.Errorf("steps = %d, want 6", len(res.Steps))
	}
	records := parseLogRecords(t, store.logBuf.String())
	selected := logsByMsg(records, "route selected")
	if len(selected) != 1 || selected[0]["route_index"] != float64(1) || selected[0]["target"] != "a" {
		t.Errorf("route selected logs = %v, want only route 1 -> a", selected)
	}
	limits := logsByMsg(records, "route limit exceeded")
	if len(limits) != 1 || limits[0]["route_index"] != float64(1) || limits[0]["target"] != "a" || limits[0]["max_rounds"] != float64(1) {
		t.Errorf("route limit logs = %v, want route 1 at limit", limits)
	}
	for _, rec := range records {
		if rec["route_index"] == float64(2) {
			t.Errorf("second route must not be evaluated once the first matching route is at its limit: %v", rec)
		}
	}
}

const multiRouteCountersYAML = `name: multi-counters
steps:
  - id: a
    prompt: "A {{ .Input }}"
  - id: b
    prompt: "B {{ .Steps.a.Output }}"
  - id: review
    prompt: "R {{ .Steps.b.Output }}"
    output:
      format: json
      schema:
        required: [verdict, feedback]
        properties:
          verdict:
            type: string
            enum: [minor, major]
          feedback:
            type: string
    route:
      - when: { verdict: minor }
        goto: a
        max_rounds: 1
      - when: { verdict: major }
        goto: b
        max_rounds: 2
`

func TestRunRouteCountersAreSeparatePerEntry(t *testing.T) {
	f := mustFlow(t, multiRouteCountersYAML)
	h := &fakeHarness{}
	aCount, bCount, rCount := 0, 0, 0
	verdicts := []string{"minor", "major", "major", "minor"}
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		switch {
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "A "):
			aCount++
			return AgentResult{Output: fmt.Sprintf("A_%d", aCount)}, nil
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "B "):
			bCount++
			return AgentResult{Output: fmt.Sprintf("B_%d", bCount)}, nil
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "R "):
			verdict := verdicts[rCount]
			rCount++
			return AgentResult{Output: fmt.Sprintf(`{"verdict":%q,"feedback":"f"}`, verdict)}, nil
		default:
			return AgentResult{}, fmt.Errorf("unexpected prompt: %q", req.Prompt)
		}
	}
	store := &fakeStore{createdRunID: "run-multi-counters"}
	r := newRunner(t, h, store)
	res, err := r.Run(context.Background(), f, RunOptions{Dir: "/project", Input: "x"})
	if err == nil {
		t.Fatal("expected route limit failure")
	}
	const wantErr = `step #3 "review": route to "a" exceeded max_rounds (1)`
	if err.Error() != wantErr {
		t.Errorf("error = %q, want %q", err.Error(), wantErr)
	}
	if aCount != 2 || bCount != 4 || rCount != 4 {
		t.Errorf("counts a=%d b=%d r=%d, want 2/4/4", aCount, bCount, rCount)
	}
	if len(res.Steps) != 10 {
		t.Errorf("steps = %d, want 10", len(res.Steps))
	}
	records := parseLogRecords(t, store.logBuf.String())
	selected := logsByMsg(records, "route selected")
	if len(selected) != 3 {
		t.Fatalf("route selected logs = %d, want 3", len(selected))
	}
	type key struct {
		routeIndex int
		round      int
		target     string
	}
	var got []key
	for _, rec := range selected {
		got = append(got, key{
			routeIndex: int(rec["route_index"].(float64)),
			round:      int(rec["round"].(float64)),
			target:     rec["target"].(string),
		})
	}
	want := []key{{1, 1, "a"}, {2, 1, "b"}, {2, 2, "b"}}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("route selected[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

const loopLifecycleYAML = `name: loop-lifecycle
steps:
  - id: implement
    prompt: |
      {{- if .Loop.From }}
      REWORK from={{ .Loop.From }} round={{ .Loop.Round }} fb={{ .Loop.Outcome.feedback }}
      {{- else }}
      FRESH loop={{ .Loop.From }}:{{ .Loop.Round }}
      {{- end }}
  - id: review
    prompt: "REVIEW loop={{ .Loop.From }}:{{ .Loop.Round }}"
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
    prompt: "FINAL loop={{ .Loop.From }}:{{ .Loop.Round }} fb={{ if .Loop.From }}{{ .Loop.Outcome.feedback }}{{ end }}"
`

func TestRunLoopLifecycleAndPersistence(t *testing.T) {
	const (
		feedback = "FB_LOOP_1"
		note     = "SENTINEL_NOTE_LIFECYCLE"
	)
	f := mustFlow(t, loopLifecycleYAML)
	h := &fakeHarness{}
	implCount, reviewCount := 0, 0
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		switch {
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "FRESH"), strings.HasPrefix(strings.TrimSpace(req.Prompt), "REWORK"):
			implCount++
			return AgentResult{Output: fmt.Sprintf("IMPL_%d", implCount)}, nil
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "REVIEW "):
			reviewCount++
			if reviewCount == 1 {
				return AgentResult{Output: `{"verdict":"changes_requested","feedback":"` + feedback + `","note":"` + note + `"}`}, nil
			}
			return AgentResult{Output: `{"verdict":"pass","feedback":"ok"}`}, nil
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "FINAL "):
			return AgentResult{Output: "done"}, nil
		default:
			return AgentResult{}, fmt.Errorf("unexpected prompt: %q", req.Prompt)
		}
	}
	store := &fakeStore{createdRunID: "run-lifecycle"}
	r := newRunner(t, h, store)
	res, err := r.Run(context.Background(), f, RunOptions{Dir: "/project"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(h.calls) != 5 {
		t.Fatalf("harness calls = %d, want 5", len(h.calls))
	}
	if !strings.Contains(h.calls[0].Prompt, "FRESH loop=:0") {
		t.Errorf("initial implement prompt = %q", h.calls[0].Prompt)
	}
	if !strings.Contains(h.calls[1].Prompt, "REVIEW loop=:0") {
		t.Errorf("initial review prompt = %q", h.calls[1].Prompt)
	}
	if !strings.Contains(h.calls[2].Prompt, "REWORK from=review round=1 fb="+feedback) {
		t.Errorf("rework implement prompt = %q", h.calls[2].Prompt)
	}
	if !strings.Contains(h.calls[3].Prompt, "REVIEW loop=review:1") {
		t.Errorf("second review prompt = %q", h.calls[3].Prompt)
	}
	if !strings.Contains(h.calls[4].Prompt, "FINAL loop=review:1 fb="+feedback) {
		t.Errorf("final prompt = %q, want loop persisted", h.calls[4].Prompt)
	}
	for i, call := range h.calls {
		if strings.Contains(call.Prompt, note) {
			t.Errorf("call %d prompt leaks optional field note: %q", i, call.Prompt)
		}
	}
	wantLoopFrom := []string{"", "", "review", "review", "review"}
	wantLoopRound := []int{0, 0, 1, 1, 1}
	for i, rec := range res.Steps {
		if rec.LoopFrom != wantLoopFrom[i] || rec.LoopRound != wantLoopRound[i] {
			t.Errorf("record[%d] loop = %q/%d, want %q/%d", i, rec.LoopFrom, rec.LoopRound, wantLoopFrom[i], wantLoopRound[i])
		}
	}
	if res.Status != StatusSucceeded || res.Output != "done" {
		t.Errorf("result = %+v", res)
	}
}

func TestRunRoutePreflightRejectsInvalidConfigBeforeCreateRun(t *testing.T) {
	cases := []struct {
		name     string
		yaml     string
		wantPart string
	}{
		{
			name: "route without json output",
			yaml: `name: route-no-output
steps:
  - id: implement
    prompt: "IMPL"
  - id: qa
    prompt: "QA"
    route:
      - when: { verdict: pass }
        goto: implement
        max_rounds: 1
`,
			wantPart: "route requires an output contract",
		},
		{
			name: "route goto unknown",
			yaml: `name: route-bad-goto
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
          verdict:
            type: string
    route:
      - when: { verdict: pass }
        goto: missing
        max_rounds: 1
`,
			wantPart: "route[0].goto",
		},
		{
			name: "route invalid before .File read",
			yaml: `name: route-before-file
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
			wantPart: "route[0].goto",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := mustFlow(t, tc.yaml)
			h := &fakeHarness{}
			store := &fakeStore{createdRunID: "should-not-exist"}
			r := newRunner(t, h, store)
			_, err := r.Run(context.Background(), f, RunOptions{Dir: "/project"})
			if err == nil {
				t.Fatal("expected preflight error")
			}
			if !strings.Contains(err.Error(), tc.wantPart) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.wantPart)
			}
			if tc.name == "route invalid before .File read" && strings.Contains(err.Error(), "missing-file.txt") {
				t.Errorf("route error must precede .File read: %v", err)
			}
			if len(h.calls) != 0 {
				t.Errorf("harness calls = %d, want 0", len(h.calls))
			}
			if store.createCalls != 0 {
				t.Errorf("CreateRun calls = %d, want 0", store.createCalls)
			}
			if len(store.finishStatuses) != 0 {
				t.Errorf("FinishRun called on preflight failure: %v", store.finishStatuses)
			}
		})
	}
}

func TestRunRouteNumericExactFromValidatedJSON(t *testing.T) {
	yaml := `name: numeric-route
steps:
  - id: implement
    prompt: "IMPL {{ if .Loop.From }}{{ .Loop.Outcome.feedback }}{{ end }}"
  - id: qa
    prompt: "QA {{ .Steps.implement.Output }}"
    output:
      format: json
      schema:
        required: [verdict, feedback, count, big]
        properties:
          verdict:
            type: string
            enum: [pass, changes_requested]
          feedback:
            type: string
          count:
            type: number
          big:
            type: integer
    route:
      - when: { verdict: changes_requested, count: 1, big: 9007199254740992 }
        goto: implement
        max_rounds: 1
`
	f := mustFlow(t, yaml)
	h := &fakeHarness{}
	implCount, qaCount := 0, 0
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		switch {
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "IMPL"):
			implCount++
			return AgentResult{Output: fmt.Sprintf("I%d", implCount)}, nil
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "QA "):
			qaCount++
			if qaCount == 1 {
				return AgentResult{Output: `{"verdict":"changes_requested","feedback":"fb1","count":1.0,"big":9007199254740992}`}, nil
			}
			// big differs by 1 beyond float64 precision: exact comparison must
			// not match the route even though count is mathematically 1.
			return AgentResult{Output: `{"verdict":"changes_requested","feedback":"fb2","count":1e0,"big":9007199254740993}`}, nil
		default:
			return AgentResult{}, fmt.Errorf("unexpected prompt: %q", req.Prompt)
		}
	}
	store := &fakeStore{createdRunID: "run-numeric-route"}
	r := newRunner(t, h, store)
	res, err := r.Run(context.Background(), f, RunOptions{Dir: "/project"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != StatusSucceeded {
		t.Errorf("status = %q, want succeeded", res.Status)
	}
	if implCount != 2 || qaCount != 2 {
		t.Errorf("counts impl=%d qa=%d, want 2/2", implCount, qaCount)
	}
	records := parseLogRecords(t, store.logBuf.String())
	if got := len(logsByMsg(records, "route selected")); got != 1 {
		t.Errorf("route selected logs = %d, want 1", got)
	}
}

func TestRunLoopOutcomeMissingFieldFailsSafely(t *testing.T) {
	const noteSentinel = "SENTINEL_NOTE_OPTIONAL_5e2f"
	yaml := `name: loop-required-only
steps:
  - id: implement
    prompt: "IMPL {{ if .Loop.From }}{{ .Loop.Outcome.feedback }}{{ end }}"
  - id: review
    prompt: "REVIEW"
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
    prompt: "FINAL {{ if .Loop.From }}{{ .Loop.Outcome.note }}{{ end }}"
`
	f := mustFlow(t, yaml)
	h := &fakeHarness{}
	implCount, reviewCount := 0, 0
	h.fn = func(ctx context.Context, req AgentRequest) (AgentResult, error) {
		switch {
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "IMPL"):
			implCount++
			return AgentResult{Output: fmt.Sprintf("I%d", implCount)}, nil
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "REVIEW"):
			reviewCount++
			if reviewCount == 1 {
				return AgentResult{Output: `{"verdict":"changes_requested","feedback":"fb","note":"` + noteSentinel + `"}`}, nil
			}
			return AgentResult{Output: `{"verdict":"pass","feedback":"ok"}`}, nil
		case strings.HasPrefix(strings.TrimSpace(req.Prompt), "FINAL"):
			t.Errorf("final step must not reach harness when template render fails")
			return AgentResult{Output: "done"}, nil
		default:
			return AgentResult{}, fmt.Errorf("unexpected prompt: %q", req.Prompt)
		}
	}
	store := &fakeStore{createdRunID: "run-required-only"}
	r := newRunner(t, h, store)
	res, err := r.Run(context.Background(), f, RunOptions{Dir: "/project"})
	if err == nil {
		t.Fatal("expected missing optional Outcome field to fail safely")
	}
	if res.Status != StatusFailed || res.FailedStep != "final" {
		t.Errorf("status/failed_step = %q/%q, want failed/final", res.Status, res.FailedStep)
	}
	if len(h.calls) != 4 {
		t.Errorf("harness calls = %d, want 4 (final render failed before harness)", len(h.calls))
	}
	for name, text := range map[string]string{
		"error":        err.Error(),
		"finish error": store.finishErrors[len(store.finishErrors)-1],
		"log":          store.logBuf.String(),
	} {
		if strings.Contains(text, noteSentinel) {
			t.Errorf("%s leaks optional field sentinel: %s", name, text)
		}
	}
}
