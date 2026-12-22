package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"alurai/internal/flow"
)

type routeTransition struct {
	matched    bool
	routeIndex int
	target     string
	maxRounds  int
	routeLog   *slog.Logger
	limitErr   error
}

// transitionAfterSuccess computes the next cursor (route or next step or
// complete) for a successfully completed step using its validated JSON output.
func (a *activeRun) transitionAfterSuccess(i int, step flow.Step, validatedJSON flow.JSONObject, stepLog *slog.Logger) routeTransition {
	routes := step.Routes()
	matchedRoute := -1
	for ri := range routes {
		if routes[ri].Matches(validatedJSON) {
			matchedRoute = ri
			break
		}
	}
	if matchedRoute < 0 {
		if i+1 < len(a.f.Steps) {
			a.state.Next = NextAction{Kind: "step", StepID: a.f.Steps[i+1].ID}
		} else {
			a.state.Next = NextAction{Kind: "complete"}
		}
		return routeTransition{}
	}

	route := routes[matchedRoute]
	counters := a.state.RouteCounters[step.ID]
	if len(counters) != len(routes) {
		counters = make([]int, len(routes))
	}
	count := counters[matchedRoute]
	routeLog := stepLog.With(
		slog.Int("route_index", matchedRoute+1),
		slog.String("target", route.Goto()),
		slog.Int("max_rounds", route.MaxRounds()),
	)
	tr := routeTransition{
		matched:    true,
		routeIndex: matchedRoute,
		target:     route.Goto(),
		maxRounds:  route.MaxRounds(),
		routeLog:   routeLog,
	}
	if count >= route.MaxRounds() {
		routeLog = routeLog.With(slog.Int("round", count))
		a.state.Next = NextAction{Kind: "route_limit", StepID: step.ID, GotoID: route.Goto(), MaxRounds: route.MaxRounds()}
		tr.routeLog = routeLog
		tr.limitErr = fmt.Errorf("route to %q exceeded max_rounds (%d)", route.Goto(), route.MaxRounds())
		return tr
	}
	count++
	counters[matchedRoute] = count
	a.state.RouteCounters[step.ID] = counters
	a.state.Loop = flow.LoopContext{
		From:    step.ID,
		Round:   count,
		Outcome: cloneJSONObject(validatedJSON),
	}
	a.state.Next = NextAction{Kind: "step", StepID: route.Goto()}
	return tr
}

// gateSessionID returns a reusable child session token only in child-session
// mode. Terminal runs never store a reusable session id.
func (a *activeRun) gateSessionID(sessionID string) string {
	if a.parentSession == "" || !validSessionToken(sessionID) {
		return ""
	}
	return sessionID
}

// finishWaitingHuman persists the waiting_human status (releasing the lock),
// and builds the safe waiting report summary.
func (a *activeRun) finishWaitingHuman() (RunResult, error) {
	if ferr := a.r.store.FinishRun(a.runID, StatusWaitingHuman, "", a.state); ferr != nil {
		finishErr := fmt.Errorf("failed to update run.json: %w", ferr)
		a.runLog.Error("run finish failed", slog.String("error", ErrorForLog(finishErr)))
		a.result.Status = StatusFailed
		return a.result, finishErr
	}
	a.result.Status = StatusWaitingHuman
	a.result.HumanGate = nil
	if hg := a.state.HumanGate; hg != nil {
		output := ""
		if so, ok := a.outputs[hg.StepID]; ok {
			output = so.Output
		}
		a.result.HumanGate = &HumanGateResult{
			StepID:   hg.StepID,
			Question: hg.Question,
			Round:    hg.Round,
			Output:   output,
		}
		a.runLog.Info("run waiting for human",
			slog.String("status", string(StatusWaitingHuman)),
			slog.String("gate_step", hg.StepID),
			slog.Int("gate_round", hg.Round),
			slog.Int64("duration_ms", time.Since(a.startedAt).Milliseconds()),
			slog.Int("steps_recorded", len(a.result.Steps)),
		)
	}
	return a.result, nil
}

func buildReuseFeedbackPrompt(stepID, feedback string) string {
	return fmt.Sprintf(
		"Revise the previous output for step %q based on this feedback from the user:\n\n%s\n\nUpdate the previous output to apply this feedback and return ONLY the complete updated output for the step (not a diff, summary, or explanation).",
		stepID, feedback,
	)
}

func buildHumanFeedbackBlock(stepID, feedback string) string {
	return fmt.Sprintf(
		"User feedback for step %q:\n%s\n\nApply this feedback to your previous output for the step and return ONLY the complete updated output for the step (not a diff, summary, or explanation).",
		stepID, feedback,
	)
}

// runWithStepTimeout runs one harness call under the per-attempt timeout and
// normalizes timeout/cancellation errors.
func runWithStepTimeout(ctx context.Context, timeout time.Duration, fn func(context.Context) (AgentResult, error)) (AgentResult, error) {
	var (
		stepCtx context.Context
		cancel  context.CancelFunc
	)
	if timeout > 0 {
		stepCtx, cancel = context.WithTimeout(ctx, timeout)
	} else {
		stepCtx, cancel = context.WithCancel(ctx)
	}
	ar, err := fn(stepCtx)
	stepCtxErr := stepCtx.Err()
	cancel()
	return ar, normalizeStepError(ctx, stepCtxErr, err, timeout)
}

func (a *activeRun) renderRevisionFallbackPrompt(step flow.Step, human flow.HumanContext) (string, error) {
	tmpl, err := step.PromptTemplate(a.dir)
	if err != nil {
		return "", &PromptError{Err: fmt.Errorf("failed to load prompt file: %w", err)}
	}
	data := flow.NewTemplateDataWithHumanContext(a.dir, a.input, a.outputs, a.state.Loop, a.state.Failure, human)
	prompt, err := flow.Render(tmpl, data)
	if err != nil {
		return "", &PromptError{Err: fmt.Errorf("failed to render prompt: %w", err)}
	}
	return prompt + "\n\n" + buildHumanFeedbackBlock(step.ID, human.Feedback), nil
}

// executeFeedbackRevision runs exactly one revision attempt for the gated step
// (reusing the child session when possible, otherwise falling back to a fresh
// run with the re-rendered initial prompt plus human input), records the
// attempt, and returns the run to waiting_human. A failed revision keeps the
// previous effective output and never triggers automatic retries or goto.
func (a *activeRun) executeFeedbackRevision(ctx context.Context) (RunResult, error) {
	gate := a.state.HumanGate
	if gate == nil {
		return a.finishFailed("", errors.New("invalid resume state: human gate state is missing"))
	}
	i, ok := a.stepIndexByID[gate.StepID]
	if !ok {
		return a.finishFailed("", fmt.Errorf("invalid resume state: unknown gate step %q", gate.StepID))
	}
	step := a.f.Steps[i]
	idx := i + 1
	prev, ok := a.outputs[step.ID]
	if !ok {
		return a.finishFailed("", fmt.Errorf("invalid resume state: missing output for gate step %q", step.ID))
	}
	feedback := a.feedback
	a.humanAction = ""
	a.feedback = ""

	prevState := cloneResumeState(a.state)
	prevOutput := prev
	prevRef, hasPrevRef := a.state.StepOutputs[step.ID]
	a.state.Attempts[step.ID] = prevState.Attempts[step.ID] + 1
	attempt := a.state.Attempts[step.ID]
	loopAtStart := cloneLoopContext(a.state.Loop)
	failureAtStart := a.state.Failure

	candidateHuman := flow.HumanContext{
		Feedback:       feedback,
		Round:          gate.Round + 1,
		PreviousOutput: prev.Output,
	}

	stepLog := a.runLog.With(
		slog.String("step_id", step.ID),
		slog.Int("step_index", idx),
		slog.Int("attempt", attempt),
		slog.Int("revision_round", candidateHuman.Round),
		slog.String("step_type", step.Type),
		slog.String("agent", step.Agent),
		slog.String("model", step.Model),
	)
	a.runLog.Info("feedback revision",
		slog.String("step_id", step.ID),
		slog.Int("round", candidateHuman.Round),
		slog.Int("feedback_bytes", len(feedback)),
		slog.Int("previous_output_bytes", len(prev.Output)),
	)
	if a.onStepStart != nil {
		a.onStepStart(idx, len(a.f.Steps), step.ID)
	}

	stepStarted := time.Now()
	var res StepResult
	var execErr error
	reusedSession := false

	if a.parentSession != "" && gate.SessionID != "" && validSessionToken(gate.SessionID) {
		if continuer, ok := a.r.harness.(SessionContinuer); ok {
			prompt := buildReuseFeedbackPrompt(step.ID, feedback)
			res.Prompt = prompt
			ar, cerr := runWithStepTimeout(ctx, a.timeout, func(stepCtx context.Context) (AgentResult, error) {
				return continuer.Continue(stepCtx, SessionContinueRequest{
					Dir:       a.dir,
					SessionID: gate.SessionID,
					Prompt:    prompt,
					Agent:     step.Agent,
					Model:     step.Model,
					Title:     "Alurai: " + step.ID,
				})
			})
			res.Output = ar.Output
			res.SessionID = ar.SessionID
			res.Raw = ar.Raw
			res.Stderr = ar.Stderr
			res.ExitCode = ar.ExitCode
			res.ToolErrors = ar.ToolErrors
			execErr = cerr
			if errors.Is(execErr, ErrSessionUnavailable) {
				execErr = nil
				reusedSession = false
				stepLog.Warn("child session unavailable; falling back to a new session")
			} else if execErr == nil {
				reusedSession = true
			}
		}
	}
	if !reusedSession && execErr == nil {
		fallbackPrompt, perr := a.renderRevisionFallbackPrompt(step, candidateHuman)
		if perr != nil {
			execErr = perr
		} else {
			res.Prompt = fallbackPrompt
			ar, rerr := runWithStepTimeout(ctx, a.timeout, func(stepCtx context.Context) (AgentResult, error) {
				return a.r.harness.Run(stepCtx, AgentRequest{
					Dir:    a.dir,
					Prompt: fallbackPrompt,
					Agent:  step.Agent,
					Model:  step.Model,
					Title:  "Alurai: " + step.ID,
				})
			})
			res.Output = ar.Output
			res.SessionID = ar.SessionID
			res.Raw = ar.Raw
			res.Stderr = ar.Stderr
			res.ExitCode = ar.ExitCode
			res.ToolErrors = ar.ToolErrors
			execErr = rerr
		}
	}

	var validatedJSON flow.JSONObject
	if execErr == nil {
		if schema := step.OutputSchema(); schema != nil {
			values, verr := schema.Validate(res.Output)
			if verr != nil {
				execErr = verr
			} else {
				validatedJSON = flow.JSONObject(values)
				if validatedJSON == nil {
					validatedJSON = flow.JSONObject{}
				}
			}
		} else if strings.TrimSpace(res.Output) == "" {
			execErr = ErrEmptyOutput
		}
	}
	finishedAt := time.Now()

	rec := StepRecord{
		Index:        idx,
		ID:           step.ID,
		Type:         step.Type,
		Status:       StatusSucceeded,
		Attempts:     1,
		Attempt:      attempt,
		RetryAttempt: 1,
		LoopFrom:     loopAtStart.From,
		LoopRound:    loopAtStart.Round,
		FailureFrom:  failureAtStart.Step,
		FailureRound: failureAtStart.Round,
		Agent:        step.Agent,
		Model:        step.Model,
		SessionID:    res.SessionID,
		ExitCode:     res.ExitCode,
		ToolErrors:   res.ToolErrors,
		StartedAt:    stepStarted.UTC(),
		FinishedAt:   finishedAt.UTC(),
		DurationMS:   finishedAt.Sub(stepStarted).Milliseconds(),
	}
	if execErr != nil {
		rec.Status = StatusFailed
		rec.Error = ErrorForLog(execErr)
	}
	art := StepArtifacts{
		Prompt: []byte(res.Prompt),
		Output: []byte(res.Output),
		Events: res.Raw,
		Stderr: res.Stderr,
	}

	if execErr == nil {
		a.outputs[step.ID] = flow.StepOutput{Output: res.Output, JSON: validatedJSON}
		a.state.LastOutputStep = step.ID
		_, outputFile, _, _ := ArtifactFilesForAttempt(idx, step.ID, attempt)
		sha, size := hashOutput([]byte(res.Output))
		ref := OutputRef{Attempt: attempt, File: outputFile, SHA256: sha, Size: size}
		if step.OutputSchema() != nil {
			ref.JSON = cloneJSONObject(validatedJSON)
		}
		a.state.StepOutputs[step.ID] = ref
		a.state.Human = candidateHuman
		if hasPrevRef {
			a.state.HumanPreviousOutput = &PreviousOutputRef{
				StepID:  step.ID,
				Attempt: prevRef.Attempt,
				File:    prevRef.File,
				SHA256:  prevRef.SHA256,
				Size:    prevRef.Size,
			}
		} else {
			a.state.HumanPreviousOutput = nil
		}
		sessionForGate := ""
		if reusedSession {
			sessionForGate = gate.SessionID
		} else {
			sessionForGate = a.gateSessionID(res.SessionID)
		}
		a.state.HumanGate = &HumanGateState{
			StepID:    step.ID,
			Question:  gate.Question,
			Round:     candidateHuman.Round,
			SessionID: sessionForGate,
		}
		a.state.Next = NextAction{Kind: "human_gate", StepID: step.ID}
	} else {
		// Keep the previous effective output and gate state intact.
		a.outputs[step.ID] = prevOutput
	}

	if recErr := a.r.store.RecordStep(a.runID, rec, art, a.state); recErr != nil {
		wrapped := fmt.Errorf("failed to record artifacts for step #%d %q: %w", idx, step.ID, recErr)
		rec.Status = StatusFailed
		rec.Error = wrapped.Error()
		a.result.Steps = append(a.result.Steps, rec)
		a.state = prevState
		stepErr := &stepError{index: idx, id: step.ID, err: wrapped}
		stepLog.Error("step failed", slog.String("error", ErrorForLog(stepErr)))
		return a.finishFailed(step.ID, stepErr)
	}
	a.result.Steps = append(a.result.Steps, rec)
	stepLog.Info("step finished",
		slog.String("status", string(rec.Status)),
		slog.Int64("duration_ms", rec.DurationMS),
		slog.String("session_id", rec.SessionID),
		slog.Int("exit_code", rec.ExitCode),
		slog.Int("tool_errors", rec.ToolErrors),
		slog.Int("output_bytes", len(res.Output)),
		slog.Int("prompt_bytes", len(res.Prompt)),
	)
	if execErr != nil {
		stepLog.Warn("feedback revision failed", slog.String("error", ErrorForLog(execErr)))
	}

	canceled := ctx.Err() != nil || errors.Is(execErr, context.Canceled)
	resFinish, ferr := a.finishWaitingHuman()
	if ferr != nil {
		return resFinish, ferr
	}
	if canceled {
		cancelErr := fmt.Errorf("run canceled: %w", context.Canceled)
		if ctx.Err() != nil {
			cancelErr = fmt.Errorf("run canceled: %w", ctx.Err())
		}
		stepLog.Warn("run cancelled")
		return resFinish, cancelErr
	}
	return resFinish, nil
}
