package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"alurai/internal/flow"
	"alurai/internal/logging"
)

// Runner executes a flow step by step deterministically with per-step
// timeouts, bounded failure handling (retry and on_failure goto), artifacts,
// resume state, and operational logging.
type Runner struct {
	harness   Harness
	store     RunStore
	executors map[string]StepExecutor
}

// NewRunner creates a Runner with an executor registry. The "agent" executor is
// always available; executors with unknown step types are rejected.
func NewRunner(harness Harness, store RunStore, executors map[string]StepExecutor) (*Runner, error) {
	if harness == nil {
		return nil, errors.New("harness must not be nil")
	}
	if store == nil {
		return nil, errors.New("store must not be nil")
	}

	registry := map[string]StepExecutor{
		"agent": &agentExecutor{},
	}
	keys := make([]string, 0, len(executors))
	for stepType := range executors {
		keys = append(keys, stepType)
	}
	slices.Sort(keys)
	for _, stepType := range keys {
		exec := executors[stepType]
		if stepType != "agent" {
			return nil, fmt.Errorf("%w: unknown executor for step type %q", ErrUnsupportedStepType, stepType)
		}
		if exec == nil {
			return nil, fmt.Errorf("executor for step type %q must not be nil", stepType)
		}
		registry[stepType] = exec
	}

	return &Runner{harness: harness, store: store, executors: registry}, nil
}

// Run executes all steps of the flow in order from a new run's initial cursor.
func (r *Runner) Run(ctx context.Context, f *flow.Flow, opts RunOptions) (RunResult, error) {
	var result RunResult
	if f == nil {
		return result, errors.New("flow is nil")
	}
	if opts.Timeout < 0 {
		return result, errors.New("step timeout must not be negative")
	}
	if err := flow.Validate(f, opts.Dir); err != nil {
		return result, err
	}
	result.FlowName = f.Name

	state := InitialResumeState(f)
	meta := RunMeta{
		FlowName:        f.Name,
		FlowPath:        opts.FlowPath,
		FlowYAML:        f.Raw,
		Input:           opts.Input,
		Timeout:         opts.Timeout,
		ParentSessionID: opts.ParentSessionID,
		SaveOutput:      opts.SaveOutput,
	}
	runID, err := r.store.CreateRun(meta, state)
	if err != nil {
		return result, fmt.Errorf("failed to create run: %w", err)
	}
	result.RunID = runID
	defer func() { _ = r.store.ReleaseRun(runID) }()

	logFile, err := r.store.OpenLog(runID)
	if err != nil {
		openErr := fmt.Errorf("failed to open log file for run %q: %w", runID, err)
		result.Status = StatusFailed
		if ferr := r.store.FinishRun(runID, StatusFailed, openErr.Error(), state); ferr != nil {
			return result, fmt.Errorf("%w; failed to update run.json: %w", openErr, ferr)
		}
		return result, openErr
	}
	defer func() {
		_ = logFile.Close()
	}()

	logger := logging.NewJSONLogger(logFile, opts.LogLevel,
		slog.String("run_id", runID),
		slog.String("flow_name", f.Name),
	)
	ctx = logging.WithLogger(ctx, logger)
	runLog := logger.With(slog.String("component", "engine"))
	runStarted := time.Now()
	result.SaveOutput = opts.SaveOutput

	runLog.Info("run started",
		slog.String("dir", opts.Dir),
		slog.String("flow_path", opts.FlowPath),
		slog.Int("steps", len(f.Steps)),
		slog.Int("input_bytes", len(opts.Input)),
		slog.Int64("timeout_ms", opts.Timeout.Milliseconds()),
	)
	runLog.Debug("run config resolved",
		slog.String("dir", opts.Dir),
		slog.String("flow_path", opts.FlowPath),
		slog.Int("steps", len(f.Steps)),
		slog.Int("input_bytes", len(opts.Input)),
		slog.Int64("timeout_ms", opts.Timeout.Milliseconds()),
		slog.String("log_level", opts.LogLevel.String()),
	)

	a := &activeRun{
		r:             r,
		f:             f,
		runID:         runID,
		dir:           opts.Dir,
		input:         opts.Input,
		timeout:       opts.Timeout,
		onStepStart:   opts.OnStepStart,
		runLog:        runLog,
		state:         state,
		outputs:       map[string]flow.StepOutput{},
		stepIndexByID: buildStepIndex(f),
		lastOutput:    "",
		startedAt:     runStarted,
		parentSession: opts.ParentSessionID,
		result: RunResult{
			RunID:      runID,
			FlowName:   f.Name,
			Status:     StatusRunning,
			SaveOutput: opts.SaveOutput,
		},
	}
	return a.execute(ctx)
}

type activeRun struct {
	r             *Runner
	f             *flow.Flow
	runID         string
	dir           string
	input         string
	timeout       time.Duration
	onStepStart   func(index, total int, stepID string)
	runLog        *slog.Logger
	state         ResumeState
	outputs       map[string]flow.StepOutput
	stepIndexByID map[string]int
	lastOutput    string
	startedAt     time.Time
	parentSession string
	humanAction   HumanAction
	feedback      string
	result        RunResult
}

func (a *activeRun) finishFailed(stepID string, runErr error) (RunResult, error) {
	a.result.Status = StatusFailed
	a.result.FailedStep = stepID
	if ferr := a.r.store.FinishRun(a.runID, StatusFailed, runErr.Error(), a.state); ferr != nil {
		finishErr := fmt.Errorf("failed to update run.json: %w", ferr)
		a.runLog.Error("run finish failed", slog.String("error", ErrorForLog(finishErr)))
		runErr = fmt.Errorf("%w; %w", runErr, finishErr)
	}
	a.runLog.Info("run finished",
		slog.String("status", string(StatusFailed)),
		slog.Int64("duration_ms", time.Since(a.startedAt).Milliseconds()),
		slog.Int("steps_total", len(a.f.Steps)),
		slog.Int("steps_recorded", len(a.result.Steps)),
		slog.String("failed_step", stepID),
	)
	return a.result, runErr
}

func (a *activeRun) finishSucceeded() (RunResult, error) {
	if ferr := a.r.store.FinishRun(a.runID, StatusSucceeded, "", a.state); ferr != nil {
		finishErr := fmt.Errorf("failed to update run.json: %w", ferr)
		runErr := fmt.Errorf("run %q completed but %w", a.runID, finishErr)
		a.runLog.Error("run finish failed", slog.String("error", ErrorForLog(runErr)))
		a.result.Status = StatusFailed
		a.runLog.Info("run finished",
			slog.String("status", string(StatusFailed)),
			slog.Int64("duration_ms", time.Since(a.startedAt).Milliseconds()),
			slog.Int("steps_total", len(a.f.Steps)),
			slog.Int("steps_recorded", len(a.result.Steps)),
		)
		return a.result, runErr
	}
	a.result.Status = StatusSucceeded
	a.result.Output = a.lastOutput
	a.runLog.Info("run finished",
		slog.String("status", string(StatusSucceeded)),
		slog.Int64("duration_ms", time.Since(a.startedAt).Milliseconds()),
		slog.Int("steps_total", len(a.f.Steps)),
		slog.Int("output_bytes", len(a.lastOutput)),
	)
	return a.result, nil
}

func (a *activeRun) execute(ctx context.Context) (RunResult, error) {
	for {
		next := a.state.Next
		switch next.Kind {
		case "complete":
			return a.finishSucceeded()
		case "route_limit":
			idx, ok := a.stepIndexByID[next.StepID]
			if !ok {
				return a.finishFailed("", fmt.Errorf("invalid resume state: unknown step %q", next.StepID))
			}
			routeErr := &stepError{
				index: idx + 1,
				id:    next.StepID,
				err:   fmt.Errorf("route to %q exceeded max_rounds (%d)", next.GotoID, next.MaxRounds),
			}
			a.runLog.Error("route limit exceeded", slog.String("error", ErrorForLog(routeErr)))
			return a.finishFailed(next.StepID, routeErr)
		case "failure_limit":
			idx, ok := a.stepIndexByID[next.StepID]
			if !ok {
				return a.finishFailed("", fmt.Errorf("invalid resume state: unknown step %q", next.StepID))
			}
			limitErr := &stepError{
				index: idx + 1,
				id:    next.StepID,
				err:   fmt.Errorf("on_failure goto %q exceeded max_rounds (%d)", next.GotoID, next.MaxRounds),
			}
			a.runLog.Error("step failed", slog.String("error", ErrorForLog(limitErr)))
			return a.finishFailed(next.StepID, limitErr)
		case "human_gate":
			if a.humanAction == HumanActionFeedback {
				return a.executeFeedbackRevision(ctx)
			}
			if a.humanAction != HumanActionContinue {
				return a.finishFailed("", fmt.Errorf("%w: human gate requires a continue or feedback action", ErrInvalidHumanAction))
			}
			if a.state.HumanGate == nil {
				return a.finishFailed("", errors.New("invalid resume state: human gate state is missing"))
			}
			gate := a.state.HumanGate
			idx, ok := a.stepIndexByID[gate.StepID]
			if !ok {
				return a.finishFailed("", fmt.Errorf("invalid resume state: unknown gate step %q", gate.StepID))
			}
			so, ok := a.outputs[gate.StepID]
			if !ok {
				return a.finishFailed("", fmt.Errorf("invalid resume state: missing output for gate step %q", gate.StepID))
			}
			a.humanAction = ""
			a.state.HumanGate = nil
			step := a.f.Steps[idx]
			gateLog := a.runLog.With(
				slog.String("step_id", step.ID),
				slog.Int("gate_round", gate.Round),
			)
			transition := a.transitionAfterSuccess(idx, step, so.JSON, gateLog)
			if transition.limitErr != nil {
				routeErr := &stepError{index: idx + 1, id: step.ID, err: transition.limitErr}
				if transition.routeLog != nil {
					transition.routeLog.Error("route limit exceeded", slog.String("error", ErrorForLog(routeErr)))
				}
				return a.finishFailed(step.ID, routeErr)
			}
			if transition.matched && transition.routeLog != nil {
				transition.routeLog.Info("route selected", slog.Int("round", a.state.Loop.Round))
			}
			gateLog.Info("gate continue")
			a.lastOutput = so.Output
			continue
		case "step":
		default:
			return a.finishFailed("", fmt.Errorf("invalid resume state: unknown next action %q", next.Kind))
		}

		i, ok := a.stepIndexByID[next.StepID]
		if !ok {
			return a.finishFailed("", fmt.Errorf("invalid resume state: unknown step %q", next.StepID))
		}
		policy := a.f.EffectiveOnFailure(i)
		retryAttempt := 1

		for {
			step := a.f.Steps[i]
			idx := i + 1
			prevState := cloneResumeState(a.state)
			a.state.Attempts[step.ID] = prevState.Attempts[step.ID] + 1
			attempt := a.state.Attempts[step.ID]
			loopAtStart := cloneLoopContext(a.state.Loop)
			failureAtStart := a.state.Failure

			stepLog := a.runLog.With(
				slog.String("step_id", step.ID),
				slog.Int("step_index", idx),
				slog.Int("attempt", attempt),
				slog.Int("retry_attempt", retryAttempt),
				slog.String("loop_from", loopAtStart.From),
				slog.Int("loop_round", loopAtStart.Round),
				slog.String("failure_from", failureAtStart.Step),
				slog.Int("failure_round", failureAtStart.Round),
				slog.String("step_type", step.Type),
				slog.String("agent", step.Agent),
				slog.String("model", step.Model),
			)

			stepLog.Info("step started")
			if a.onStepStart != nil {
				a.onStepStart(idx, len(a.f.Steps), step.ID)
			}

			stepStarted := time.Now()
			env := &StepEnv{
				Dir:     a.dir,
				Input:   a.input,
				Steps:   a.outputs,
				Loop:    loopAtStart,
				Failure: failureAtStart,
				Human:   a.state.Human,
				Harness: a.r.harness,
			}

			var res StepResult
			var execErr error
			if exec, ok := a.r.executors[step.Type]; !ok {
				execErr = fmt.Errorf("%w: %q", ErrUnsupportedStepType, step.Type)
			} else {
				var (
					stepCtx context.Context
					cancel  context.CancelFunc
				)
				if a.timeout > 0 {
					stepCtx, cancel = context.WithTimeout(ctx, a.timeout)
				} else {
					stepCtx, cancel = context.WithCancel(ctx)
				}
				res, execErr = exec.Execute(stepCtx, env, step)
				stepCtxErr := stepCtx.Err()
				cancel()
				execErr = normalizeStepError(ctx, stepCtxErr, execErr, a.timeout)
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
				RetryAttempt: retryAttempt,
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
				rec.Error = execErr.Error()
			}
			art := StepArtifacts{
				Prompt: []byte(res.Prompt),
				Output: []byte(res.Output),
				Events: res.Raw,
				Stderr: res.Stderr,
			}

			if execErr == nil {
				// Successful attempt: update outputs and compute route transition.
				a.outputs[step.ID] = flow.StepOutput{Output: res.Output, JSON: validatedJSON}
				a.state.LastOutputStep = step.ID
				_, outputFile, _, _ := ArtifactFilesForAttempt(idx, step.ID, attempt)
				sha, size := hashOutput(art.Output)
				ref := OutputRef{Attempt: attempt, File: outputFile, SHA256: sha, Size: size}
				if step.OutputSchema() != nil {
					ref.JSON = cloneJSONObject(validatedJSON)
				}
				a.state.StepOutputs[step.ID] = ref

				matchedRoute := -1
				var transitionErr error
				var routeLog *slog.Logger
				gate, hasGate := step.HumanGate()
				if hasGate {
					a.state.Next = NextAction{Kind: "human_gate", StepID: step.ID}
					a.state.HumanGate = &HumanGateState{
						StepID:    step.ID,
						Question:  gate.Question,
						Round:     a.state.Human.Round,
						SessionID: a.gateSessionID(res.SessionID),
					}
				} else {
					transition := a.transitionAfterSuccess(i, step, validatedJSON, stepLog)
					if transition.matched {
						matchedRoute = transition.routeIndex
					}
					routeLog = transition.routeLog
					transitionErr = transition.limitErr
				}

				recErr := a.r.store.RecordStep(a.runID, rec, art, a.state)
				if recErr != nil {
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
				promptFile, _, rawFile, stderrFile := ArtifactFilesForAttempt(idx, step.ID, attempt)
				stepLog.Debug("step artifacts written",
					slog.String("prompt_file", promptFile),
					slog.String("output_file", outputFile),
					slog.String("raw_file", rawFile),
					slog.String("stderr_file", stderrFile),
				)
				stepLog.Info("step finished",
					slog.String("status", string(rec.Status)),
					slog.Int64("duration_ms", rec.DurationMS),
					slog.String("session_id", rec.SessionID),
					slog.Int("exit_code", rec.ExitCode),
					slog.Int("tool_errors", rec.ToolErrors),
					slog.Int("output_bytes", len(res.Output)),
					slog.Int("prompt_bytes", len(res.Prompt)),
				)
				if res.ToolErrors > 0 {
					stepLog.Warn("tool errors detected", slog.Int("tool_errors", res.ToolErrors))
				}
				if transitionErr != nil {
					routeErr := &stepError{index: idx, id: step.ID, err: transitionErr}
					if routeLog != nil {
						routeLog.Error("route limit exceeded", slog.String("error", ErrorForLog(routeErr)))
					}
					return a.finishFailed(step.ID, routeErr)
				}
				if matchedRoute >= 0 && routeLog != nil {
					routeLog.Info("route selected", slog.Int("round", a.state.Loop.Round))
				}
				a.lastOutput = res.Output
				if hasGate {
					stepLog.Info("gate waiting",
						slog.String("gate_step", step.ID),
						slog.Int("gate_round", a.state.HumanGate.Round),
					)
					return a.finishWaitingHuman()
				}
				break
			}

			// Failed attempt: decide retry / cancel / on_failure transition and
			// persist both the step record and cursor atomically.
			canceled := ctx.Err() != nil || errors.Is(execErr, context.Canceled)
			retry := !canceled && isRetryableStepError(execErr) && retryAttempt < policy.Retry.MaxAttempts
			var failureTarget string
			var failureLimitErr error
			switch {
			case canceled || retry:
				a.state.Next = NextAction{Kind: "step", StepID: step.ID}
			case policy.Action == flow.FailureActionGoto:
				count := a.state.FailureCounters[step.ID]
				if count < policy.MaxRounds {
					count++
					a.state.FailureCounters[step.ID] = count
					a.state.Failure = flow.FailureContext{
						Step:  step.ID,
						Round: count,
						Error: ErrorForLog(execErr),
					}
					a.state.Next = NextAction{Kind: "step", StepID: policy.GotoID}
					failureTarget = policy.GotoID
				} else {
					a.state.Next = NextAction{Kind: "failure_limit", StepID: step.ID, GotoID: policy.GotoID, MaxRounds: policy.MaxRounds}
					failureLimitErr = fmt.Errorf("on_failure goto %q exceeded max_rounds (%d)", policy.GotoID, policy.MaxRounds)
				}
			default:
				a.state.Next = NextAction{Kind: "step", StepID: step.ID}
			}

			recErr := a.r.store.RecordStep(a.runID, rec, art, a.state)
			if recErr != nil {
				wrapped := fmt.Errorf("failed to record artifacts for step #%d %q: %w", idx, step.ID, recErr)
				a.result.Steps = append(a.result.Steps, rec)
				a.state = prevState
				stepErr := &stepError{index: idx, id: step.ID, err: fmt.Errorf("%w; %w", execErr, wrapped)}
				if errors.Is(ctx.Err(), context.Canceled) {
					stepLog.Warn("run cancelled")
				}
				stepLog.Error("step failed",
					slog.String("error", ErrorForLog(stepErr)),
					slog.Int64("duration_ms", rec.DurationMS),
					slog.String("session_id", rec.SessionID),
					slog.Int("exit_code", rec.ExitCode),
					slog.Int("tool_errors", rec.ToolErrors),
					slog.Int("output_bytes", len(res.Output)),
					slog.Int("prompt_bytes", len(res.Prompt)),
				)
				return a.finishFailed(step.ID, stepErr)
			}
			a.result.Steps = append(a.result.Steps, rec)
			promptFile, outputFile, rawFile, stderrFile := ArtifactFilesForAttempt(idx, step.ID, attempt)
			stepLog.Debug("step artifacts written",
				slog.String("prompt_file", promptFile),
				slog.String("output_file", outputFile),
				slog.String("raw_file", rawFile),
				slog.String("stderr_file", stderrFile),
			)
			stepLog.Info("step finished",
				slog.String("status", string(rec.Status)),
				slog.Int64("duration_ms", rec.DurationMS),
				slog.String("session_id", rec.SessionID),
				slog.Int("exit_code", rec.ExitCode),
				slog.Int("tool_errors", rec.ToolErrors),
				slog.Int("output_bytes", len(res.Output)),
				slog.Int("prompt_bytes", len(res.Prompt)),
			)
			if res.ToolErrors > 0 {
				stepLog.Warn("tool errors detected", slog.Int("tool_errors", res.ToolErrors))
			}
			if errors.Is(execErr, ErrEmptyOutput) {
				stepLog.Warn("empty agent output", slog.Int("output_bytes", len(res.Output)))
			}

			if canceled {
				stepErr := &stepError{index: idx, id: step.ID, err: execErr}
				if errors.Is(ctx.Err(), context.Canceled) {
					stepLog.Warn("run cancelled")
				}
				stepLog.Error("step failed",
					slog.String("error", ErrorForLog(stepErr)),
					slog.Int64("duration_ms", rec.DurationMS),
					slog.String("session_id", rec.SessionID),
					slog.Int("exit_code", rec.ExitCode),
					slog.Int("tool_errors", rec.ToolErrors),
					slog.Int("output_bytes", len(res.Output)),
					slog.Int("prompt_bytes", len(res.Prompt)),
				)
				return a.finishFailed(step.ID, stepErr)
			}
			if retry {
				delay := flow.RetryDelay(policy.Retry, retryAttempt)
				stepErr := &stepError{index: idx, id: step.ID, err: execErr}
				stepLog.Warn("step failed; retrying",
					slog.String("error", ErrorForLog(stepErr)),
					slog.Int("next_retry_attempt", retryAttempt+1),
					slog.Int("max_attempts", policy.Retry.MaxAttempts),
					slog.Int64("retry_in_ms", delay.Milliseconds()),
				)
				if delay > 0 {
					if werr := waitForRetry(ctx, delay); werr != nil {
						cancelErr := &stepError{
							index: idx,
							id:    step.ID,
							err:   fmt.Errorf("run canceled: %w", werr),
						}
						if errors.Is(ctx.Err(), context.Canceled) {
							stepLog.Warn("run cancelled")
						}
						stepLog.Error("step failed",
							slog.String("error", ErrorForLog(cancelErr)),
							slog.Int64("duration_ms", rec.DurationMS),
							slog.String("session_id", rec.SessionID),
							slog.Int("exit_code", rec.ExitCode),
							slog.Int("tool_errors", rec.ToolErrors),
							slog.Int("output_bytes", len(res.Output)),
							slog.Int("prompt_bytes", len(res.Prompt)),
						)
						return a.finishFailed(step.ID, cancelErr)
					}
				}
				retryAttempt++
				continue
			}

			stepErr := &stepError{index: idx, id: step.ID, err: execErr}
			if failureTarget != "" {
				failLog := stepLog.With(
					slog.String("failure_target", failureTarget),
					slog.Int("failure_round", a.state.FailureCounters[step.ID]),
					slog.Int("max_rounds", policy.MaxRounds),
				)
				failLog.Warn("step failed; routing on failure",
					slog.String("error", ErrorForLog(stepErr)),
				)
				failLog.Info("failure route selected")
				break
			}
			if failureLimitErr != nil {
				limitErr := &stepError{index: idx, id: step.ID, err: failureLimitErr}
				stepLog.Error("step failed",
					slog.String("error", ErrorForLog(limitErr)),
					slog.String("failure_target", policy.GotoID),
					slog.Int("failure_round", a.state.FailureCounters[step.ID]),
					slog.Int("max_rounds", policy.MaxRounds),
					slog.Int64("duration_ms", rec.DurationMS),
					slog.String("session_id", rec.SessionID),
					slog.Int("exit_code", rec.ExitCode),
					slog.Int("tool_errors", rec.ToolErrors),
					slog.Int("output_bytes", len(res.Output)),
					slog.Int("prompt_bytes", len(res.Prompt)),
				)
				return a.finishFailed(step.ID, limitErr)
			}
			stepLog.Error("step failed",
				slog.String("error", ErrorForLog(stepErr)),
				slog.Int64("duration_ms", rec.DurationMS),
				slog.String("session_id", rec.SessionID),
				slog.Int("exit_code", rec.ExitCode),
				slog.Int("tool_errors", rec.ToolErrors),
				slog.Int("output_bytes", len(res.Output)),
				slog.Int("prompt_bytes", len(res.Prompt)),
			)
			return a.finishFailed(step.ID, stepErr)
		}
	}
}

// cloneJSONObject returns a shallow copy of validated JSON fields so loop
// snapshots never share the map stored in stepOutputs.
func cloneJSONObject(src flow.JSONObject) flow.JSONObject {
	out := make(flow.JSONObject, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func cloneLoopContext(in flow.LoopContext) flow.LoopContext {
	return flow.LoopContext{
		From:    in.From,
		Round:   in.Round,
		Outcome: cloneJSONObject(in.Outcome),
	}
}

// waitForRetry waits for the retry delay or returns early when ctx is done.
func waitForRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// normalizeStepError maps the execution error + step context status to the
// right error class (timeout, cancellation, or the original error).
func normalizeStepError(parent context.Context, stepCtxErr, execErr error, timeout time.Duration) error {
	switch {
	case errors.Is(stepCtxErr, context.DeadlineExceeded):
		if execErr == nil {
			return fmt.Errorf("%w after %s", ErrTimeout, timeout)
		}
		if !errors.Is(execErr, ErrTimeout) {
			return fmt.Errorf("%w after %s: %w", ErrTimeout, timeout, execErr)
		}
		return execErr
	case errors.Is(parent.Err(), context.Canceled), errors.Is(stepCtxErr, context.Canceled):
		if execErr == nil {
			return fmt.Errorf("run canceled: %w", context.Canceled)
		}
		if errors.Is(execErr, context.Canceled) {
			return fmt.Errorf("run canceled: %w", execErr)
		}
		return fmt.Errorf("run canceled: %w: %w", context.Canceled, execErr)
	default:
		return execErr
	}
}
