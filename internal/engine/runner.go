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

// Runner executes a flow step by step deterministically with fail-fast,
// per-step timeouts, artifacts, and operational logging.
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
// Order: validate the flow, CreateRun, OpenLog + JSONL logger in the context,
// then each step with its own timeout. A zero timeout disables the per-step
// deadline; cancellation still propagates from ctx. Every step (successful or
// failed) is recorded via RecordStep along with its artifacts; a failure stops
// the following steps and marks the run as failed.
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
	for i := range f.Steps {
		stepIndexByID[f.Steps[i].ID] = i
		routeCounters[i] = make([]int, len(f.Steps[i].Routes()))
	}
	attempts := make(map[string]int, len(f.Steps))
	loop := flow.LoopContext{From: "", Round: 0, Outcome: flow.JSONObject{}}

	for i := 0; i < len(f.Steps); {
		step := f.Steps[i]
		idx := i + 1
		attempts[step.ID]++
		attempt := attempts[step.ID]
		loopAtStart := cloneLoopContext(loop)

		stepLog := runLog.With(
			slog.String("step_id", step.ID),
			slog.Int("step_index", idx),
			slog.Int("attempt", attempt),
			slog.String("loop_from", loopAtStart.From),
			slog.Int("loop_round", loopAtStart.Round),
			slog.String("step_type", step.Type),
			slog.String("agent", step.Agent),
			slog.String("model", step.Model),
		)

		stepLog.Info("step started")
		if opts.OnStepStart != nil {
			opts.OnStepStart(idx, len(f.Steps), step.ID)
		}

		stepStarted := time.Now()
		env := &StepEnv{Dir: opts.Dir, Input: opts.Input, Steps: stepOutputs, Loop: loopAtStart, Harness: r.harness}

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
			Index:      idx,
			ID:         step.ID,
			Type:       step.Type,
			Status:     StatusSucceeded,
			Attempts:   1,
			Attempt:    attempt,
			LoopFrom:   loopAtStart.From,
			LoopRound:  loopAtStart.Round,
			Agent:      step.Agent,
			Model:      step.Model,
			SessionID:  res.SessionID,
			ExitCode:   res.ExitCode,
			ToolErrors: res.ToolErrors,
			StartedAt:  stepStarted.UTC(),
			FinishedAt: finishedAt.UTC(),
			DurationMS: finishedAt.Sub(stepStarted).Milliseconds(),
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

			result.Status = StatusFailed
			result.FailedStep = step.ID

			runErr := error(stepErr)
			if ferr := r.store.FinishRun(runID, StatusFailed, runErr.Error()); ferr != nil {
				finishErr := fmt.Errorf("failed to update run.json: %w", ferr)
				stepLog.Error("run finish failed", slog.String("error", finishErr.Error()))
				runErr = fmt.Errorf("%w; %w", runErr, finishErr)
			}
			runLog.Info("run finished",
				slog.String("status", string(StatusFailed)),
				slog.Int64("duration_ms", time.Since(runStarted).Milliseconds()),
				slog.Int("steps_total", len(f.Steps)),
				slog.Int("steps_recorded", len(result.Steps)),
				slog.String("failed_step", step.ID),
			)
			return result, runErr
		}

		stepOutputs[step.ID] = flow.StepOutput{Output: res.Output, JSON: validatedJSON}
		lastOutput = res.Output

		// Evaluate routes in declaration order; the first matching entry wins.
		// Route evaluation happens only after a successful step with validated
		// JSON output.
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
				result.Status = StatusFailed
				result.FailedStep = step.ID

				runErr := error(routeErr)
				if ferr := r.store.FinishRun(runID, StatusFailed, runErr.Error()); ferr != nil {
					finishErr := fmt.Errorf("failed to update run.json: %w", ferr)
					routeLog.Error("run finish failed", slog.String("error", finishErr.Error()))
					runErr = fmt.Errorf("%w; %w", runErr, finishErr)
				}
				runLog.Info("run finished",
					slog.String("status", string(StatusFailed)),
					slog.Int64("duration_ms", time.Since(runStarted).Milliseconds()),
					slog.Int("steps_total", len(f.Steps)),
					slog.Int("steps_recorded", len(result.Steps)),
					slog.String("failed_step", step.ID),
				)
				return result, runErr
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
			continue
		}
		i++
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
