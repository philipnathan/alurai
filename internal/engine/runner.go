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
// and operational logging.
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

// Run executes all steps of the flow in order.
//
// Flow validation happens before CreateRun. Each step attempt runs with its own
// timeout. Failures are handled by the effective on_failure policy: bounded
// retries first, then abort (default) or a bounded goto to another step.
// Successful steps evaluate their route rules in declaration order and may
// jump back to an earlier step. Every attempt (successful or failed) is
// recorded via RecordStep with its artifacts.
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

	runID, err := r.store.CreateRun(RunMeta{
		FlowName: f.Name,
		FlowPath: opts.FlowPath,
		FlowYAML: f.Raw,
		Input:    opts.Input,
	})
	if err != nil {
		return result, fmt.Errorf("failed to create run: %w", err)
	}
	result.RunID = runID

	logFile, err := r.store.OpenLog(runID)
	if err != nil {
		openErr := fmt.Errorf("failed to open log file for run %q: %w", runID, err)
		result.Status = StatusFailed
		if ferr := r.store.FinishRun(runID, StatusFailed, openErr.Error()); ferr != nil {
			return result, fmt.Errorf("%w; failed to update run.json: %w", openErr, ferr)
		}
		return result, openErr
	}
	defer func() {
		// The log is append-only; a close error cannot change the already
		// computed run result, so it is deliberately discarded.
		_ = logFile.Close()
	}()

	logger := logging.NewJSONLogger(logFile, opts.LogLevel,
		slog.String("run_id", runID),
		slog.String("flow_name", f.Name),
	)
	ctx = logging.WithLogger(ctx, logger)
	runLog := logger.With(slog.String("component", "engine"))
	runStarted := time.Now()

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

	stepOutputs := make(map[string]flow.StepOutput, len(f.Steps))
	var lastOutput string

	stepIndexByID := make(map[string]int, len(f.Steps))
	routeCounters := make([][]int, len(f.Steps))
	failureCounters := make([]int, len(f.Steps))
	for i := range f.Steps {
		stepIndexByID[f.Steps[i].ID] = i
		routeCounters[i] = make([]int, len(f.Steps[i].Routes()))
	}
	attempts := make(map[string]int, len(f.Steps))
	loop := flow.LoopContext{From: "", Round: 0, Outcome: flow.JSONObject{}}
	failureCtx := flow.FailureContext{}

	finishFailed := func(stepID string, runErr error, log *slog.Logger) (RunResult, error) {
		result.Status = StatusFailed
		result.FailedStep = stepID
		if ferr := r.store.FinishRun(runID, StatusFailed, runErr.Error()); ferr != nil {
			finishErr := fmt.Errorf("failed to update run.json: %w", ferr)
			log.Error("run finish failed", slog.String("error", ErrorForLog(finishErr)))
			runErr = fmt.Errorf("%w; %w", runErr, finishErr)
		}
		runLog.Info("run finished",
			slog.String("status", string(StatusFailed)),
			slog.Int64("duration_ms", time.Since(runStarted).Milliseconds()),
			slog.Int("steps_total", len(f.Steps)),
			slog.Int("steps_recorded", len(result.Steps)),
			slog.String("failed_step", stepID),
		)
		return result, runErr
	}

	for i := 0; i < len(f.Steps); {
		policy := f.EffectiveOnFailure(i)
		retryAttempt := 1

		for {
			step := f.Steps[i]
			idx := i + 1
			attempts[step.ID]++
			attempt := attempts[step.ID]
			loopAtStart := cloneLoopContext(loop)
			failureAtStart := failureCtx

			stepLog := runLog.With(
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
			if opts.OnStepStart != nil {
				opts.OnStepStart(idx, len(f.Steps), step.ID)
			}

			stepStarted := time.Now()
			env := &StepEnv{
				Dir:     opts.Dir,
				Input:   opts.Input,
				Steps:   stepOutputs,
				Loop:    loopAtStart,
				Failure: failureAtStart,
				Harness: r.harness,
			}

			var res StepResult
			var execErr error
			if exec, ok := r.executors[step.Type]; !ok {
				execErr = fmt.Errorf("%w: %q", ErrUnsupportedStepType, step.Type)
			} else {
				var (
					stepCtx context.Context
					cancel  context.CancelFunc
				)
				if opts.Timeout > 0 {
					stepCtx, cancel = context.WithTimeout(ctx, opts.Timeout)
				} else {
					stepCtx, cancel = context.WithCancel(ctx)
				}
				res, execErr = exec.Execute(stepCtx, env, step)
				stepCtxErr := stepCtx.Err()
				cancel()
				execErr = normalizeStepError(ctx, stepCtxErr, execErr, opts.Timeout)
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

			recErr := r.store.RecordStep(runID, rec, art)
			recordFailed := recErr != nil
			if recErr != nil {
				recErr = fmt.Errorf("failed to record artifacts for step #%d %q: %w", idx, step.ID, recErr)
				if execErr == nil {
					execErr = recErr
					rec.Status = StatusFailed
					rec.Error = recErr.Error()
				} else {
					execErr = fmt.Errorf("%w; %w", execErr, recErr)
				}
			} else {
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
			}

			if res.ToolErrors > 0 {
				stepLog.Warn("tool errors detected", slog.Int("tool_errors", res.ToolErrors))
			}
			if errors.Is(execErr, ErrEmptyOutput) {
				stepLog.Warn("empty agent output", slog.Int("output_bytes", len(res.Output)))
			}

			result.Steps = append(result.Steps, rec)

			if execErr != nil {
				if recordFailed {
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
					return finishFailed(step.ID, stepErr, stepLog)
				}

				// Parent cancellation or a context-canceled execution never
				// retries or routes on failure.
				if ctx.Err() != nil || errors.Is(execErr, context.Canceled) {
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
					return finishFailed(step.ID, stepErr, stepLog)
				}

				if isRetryableStepError(execErr) && retryAttempt < policy.Retry.MaxAttempts {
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
							return finishFailed(step.ID, cancelErr, stepLog)
						}
					}
					retryAttempt++
					continue
				}

				stepErr := &stepError{index: idx, id: step.ID, err: execErr}
				if policy.Action == flow.FailureActionGoto {
					count := failureCounters[i]
					if count < policy.MaxRounds {
						failureCounters[i] = count + 1
						failureCtx = flow.FailureContext{
							Step:  step.ID,
							Round: failureCounters[i],
							Error: ErrorForLog(execErr),
						}
						failLog := stepLog.With(
							slog.String("failure_target", policy.GotoID),
							slog.Int("failure_round", failureCounters[i]),
							slog.Int("max_rounds", policy.MaxRounds),
						)
						failLog.Warn("step failed; routing on failure",
							slog.String("error", ErrorForLog(stepErr)),
						)
						failLog.Info("failure route selected")
						i = stepIndexByID[policy.GotoID]
						break
					}
					limitErr := &stepError{
						index: idx,
						id:    step.ID,
						err:   fmt.Errorf("on_failure goto %q exceeded max_rounds (%d)", policy.GotoID, policy.MaxRounds),
					}
					stepLog.Error("step failed",
						slog.String("error", ErrorForLog(limitErr)),
						slog.String("failure_target", policy.GotoID),
						slog.Int("failure_round", count),
						slog.Int("max_rounds", policy.MaxRounds),
						slog.Int64("duration_ms", rec.DurationMS),
						slog.String("session_id", rec.SessionID),
						slog.Int("exit_code", rec.ExitCode),
						slog.Int("tool_errors", rec.ToolErrors),
						slog.Int("output_bytes", len(res.Output)),
						slog.Int("prompt_bytes", len(res.Prompt)),
					)
					return finishFailed(step.ID, limitErr, stepLog)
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
				return finishFailed(step.ID, stepErr, stepLog)
			}

			stepOutputs[step.ID] = flow.StepOutput{Output: res.Output, JSON: validatedJSON}
			lastOutput = res.Output

			// Evaluate routes in declaration order; the first matching entry
			// wins. Route evaluation happens only after a successful step with
			// validated JSON output.
			routes := step.Routes()
			matchedRoute := -1
			for ri := range routes {
				if routes[ri].Matches(validatedJSON) {
					matchedRoute = ri
					break
				}
			}
			if matchedRoute >= 0 {
				route := routes[matchedRoute]
				count := routeCounters[i][matchedRoute]
				routeLog := stepLog.With(
					slog.Int("route_index", matchedRoute+1),
					slog.String("target", route.Goto()),
					slog.Int("max_rounds", route.MaxRounds()),
				)
				if count >= route.MaxRounds() {
					routeLog = routeLog.With(slog.Int("round", count))
					routeErr := &stepError{
						index: idx,
						id:    step.ID,
						err:   fmt.Errorf("route to %q exceeded max_rounds (%d)", route.Goto(), route.MaxRounds()),
					}
					routeLog.Error("route limit exceeded", slog.String("error", ErrorForLog(routeErr)))
					return finishFailed(step.ID, routeErr, routeLog)
				}
				count++
				routeCounters[i][matchedRoute] = count
				loop = flow.LoopContext{
					From:    step.ID,
					Round:   count,
					Outcome: cloneJSONObject(validatedJSON),
				}
				routeLog.Info("route selected", slog.Int("round", count))
				i = stepIndexByID[route.Goto()]
				break
			}
			i++
			break
		}
	}

	if ferr := r.store.FinishRun(runID, StatusSucceeded, ""); ferr != nil {
		finishErr := fmt.Errorf("failed to update run.json: %w", ferr)
		runErr := fmt.Errorf("run %q completed but %w", runID, finishErr)
		runLog.Error("run finish failed", slog.String("error", ErrorForLog(runErr)))
		result.Status = StatusFailed
		runLog.Info("run finished",
			slog.String("status", string(StatusFailed)),
			slog.Int64("duration_ms", time.Since(runStarted).Milliseconds()),
			slog.Int("steps_total", len(f.Steps)),
			slog.Int("steps_recorded", len(result.Steps)),
		)
		return result, runErr
	}

	result.Status = StatusSucceeded
	result.Output = lastOutput
	runLog.Info("run finished",
		slog.String("status", string(StatusSucceeded)),
		slog.Int64("duration_ms", time.Since(runStarted).Milliseconds()),
		slog.Int("steps_total", len(f.Steps)),
		slog.Int("output_bytes", len(lastOutput)),
	)
	return result, nil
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
