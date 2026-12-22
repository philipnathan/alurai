package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"regexp"
	"strings"
	"time"

	"alurai/internal/flow"
	"alurai/internal/logging"
)

var runIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// ValidRunID reports whether runID is a safe single-component run identifier.
func ValidRunID(runID string) bool {
	return runIDPattern.MatchString(runID)
}

// validSessionToken reports whether id is safe to persist and use in session
// URLs: non-empty, bounded, without whitespace/control characters, path
// separators, or "..".
func validSessionToken(id string) bool {
	if id == "" || len(id) > 256 || id == "." || id == ".." || strings.Contains(id, "..") {
		return false
	}
	for _, r := range id {
		if r <= 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == '/' || r == '\\' ||
			r == '\u2028' || r == '\u2029' {
			return false
		}
		if (r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069') {
			return false
		}
	}
	return true
}

func validateHumanAction(state ResumeState, action HumanAction, feedback string) error {
	waiting := state.Next.Kind == "human_gate"
	switch action {
	case "":
		if waiting {
			return fmt.Errorf("%w: run is waiting_human; pass continue or feedback", ErrInvalidHumanAction)
		}
		if feedback != "" {
			return fmt.Errorf("%w: feedback requires the feedback action", ErrInvalidHumanAction)
		}
		return nil
	case HumanActionContinue:
		if !waiting {
			return fmt.Errorf("%w: continue is only valid for a waiting_human run", ErrInvalidHumanAction)
		}
		if feedback != "" {
			return fmt.Errorf("%w: continue does not accept feedback", ErrInvalidHumanAction)
		}
		return nil
	case HumanActionFeedback:
		if !waiting {
			return fmt.Errorf("%w: feedback is only valid for a waiting_human run", ErrInvalidHumanAction)
		}
		if strings.TrimSpace(feedback) == "" {
			return fmt.Errorf("%w: feedback must not be empty or whitespace-only", ErrInvalidHumanAction)
		}
		if len(feedback) > MaxFeedbackBytes {
			return fmt.Errorf("%w: feedback exceeds %d bytes", ErrInvalidHumanAction, MaxFeedbackBytes)
		}
		return nil
	default:
		return fmt.Errorf("%w: unknown action %q", ErrInvalidHumanAction, action)
	}
}

// SelectionResult is the deterministic outcome of the 0/1/>1 candidate rule.
type SelectionResult struct {
	OK            bool
	Reason        string
	Detail        string
	SelectedRunID string
	Candidates    []RunSummary
}

type validatedResume struct {
	state   ResumeState
	outputs map[string]flow.StepOutput
}

func validateResumeState(f *flow.Flow, snap RunSnapshot, read func(OutputRef) ([]byte, error)) (validatedResume, error) {
	var result validatedResume
	if f == nil {
		return result, errors.New("invalid resume state: flow is nil")
	}
	state := cloneResumeState(snap.Resume)
	if state.Version != 1 {
		return result, fmt.Errorf("invalid resume state: unsupported version %d", state.Version)
	}
	stepIndex := make(map[string]int, len(f.Steps))
	for i := range f.Steps {
		stepIndex[f.Steps[i].ID] = i
	}

	counts := map[string]int{}
	successAttempts := map[string]map[int]bool{}
	latestSuccess := map[string]int{}
	lastSuccessID := ""
	for _, rec := range snap.Steps {
		idx, ok := stepIndex[rec.ID]
		if !ok {
			return result, fmt.Errorf("invalid resume state: steps[] references unknown step %q", rec.ID)
		}
		if rec.Index != idx+1 {
			return result, fmt.Errorf("invalid resume state: step %q has wrong index", rec.ID)
		}
		if rec.Attempt < 1 {
			return result, fmt.Errorf("invalid resume state: step %q has invalid attempt number", rec.ID)
		}
		counts[rec.ID]++
		if rec.Status == StatusSucceeded {
			if successAttempts[rec.ID] == nil {
				successAttempts[rec.ID] = map[int]bool{}
			}
			successAttempts[rec.ID][rec.Attempt] = true
			if rec.Attempt > latestSuccess[rec.ID] {
				latestSuccess[rec.ID] = rec.Attempt
			}
			lastSuccessID = rec.ID
		}
	}
	for id, n := range state.Attempts {
		if _, ok := stepIndex[id]; !ok {
			return result, fmt.Errorf("invalid resume state: attempts references unknown step %q", id)
		}
		if n < 0 {
			return result, fmt.Errorf("invalid resume state: step %q has negative attempts", id)
		}
	}
	for id := range stepIndex {
		got := state.Attempts[id]
		if got != counts[id] {
			return result, fmt.Errorf("invalid resume state: step %q attempt count mismatch", id)
		}
	}

	for id, counter := range state.RouteCounters {
		idx, ok := stepIndex[id]
		if !ok {
			return result, fmt.Errorf("invalid resume state: route counter references unknown step %q", id)
		}
		wantLen := len(f.Steps[idx].Routes())
		if len(counter) != wantLen {
			return result, fmt.Errorf("invalid resume state: step %q route counter length mismatch", id)
		}
		for _, n := range counter {
			if n < 0 {
				return result, fmt.Errorf("invalid resume state: step %q has negative route counter", id)
			}
		}
	}
	for i := range f.Steps {
		step := f.Steps[i]
		if len(step.Routes()) == 0 {
			continue
		}
		counter, ok := state.RouteCounters[step.ID]
		if !ok || len(counter) != len(step.Routes()) {
			return result, fmt.Errorf("invalid resume state: step %q route counter is missing", step.ID)
		}
	}
	for id, n := range state.FailureCounters {
		if _, ok := stepIndex[id]; !ok {
			return result, fmt.Errorf("invalid resume state: failure counter references unknown step %q", id)
		}
		if n < 0 {
			return result, fmt.Errorf("invalid resume state: step %q has negative failure counter", id)
		}
	}

	outputs := make(map[string]flow.StepOutput, len(state.StepOutputs))
	for id, ref := range state.StepOutputs {
		idx, ok := stepIndex[id]
		if !ok {
			return result, fmt.Errorf("invalid resume state: step output references unknown step %q", id)
		}
		if ref.Attempt < 1 || !successAttempts[id][ref.Attempt] {
			return result, fmt.Errorf("invalid resume state: step %q output does not reference a successful attempt", id)
		}
		if ref.Attempt != latestSuccess[id] {
			return result, fmt.Errorf("invalid resume state: step %q output does not reference the latest successful attempt", id)
		}
		_, wantFile, _, _ := ArtifactFilesForAttempt(idx+1, id, ref.Attempt)
		if ref.File != wantFile {
			return result, fmt.Errorf("invalid resume state: step %q output file name does not match expected pattern", id)
		}
		if ref.Size < 0 {
			return result, fmt.Errorf("invalid resume state: step %q output size is invalid", id)
		}
		data, err := read(ref)
		if err != nil {
			return result, fmt.Errorf("cannot restore output for step %q: %w", id, err)
		}
		if int64(len(data)) != ref.Size {
			return result, fmt.Errorf("output file %s for step %q does not match recorded state", ref.File, id)
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != ref.SHA256 {
			return result, fmt.Errorf("output file %s for step %q does not match recorded state", ref.File, id)
		}
		schema := f.Steps[idx].OutputSchema()
		if schema != nil {
			vals, verr := schema.Validate(string(data))
			if verr != nil {
				return result, fmt.Errorf("output file %s for step %q is invalid for its output schema", ref.File, id)
			}
			validated := flow.JSONObject(vals)
			if ref.JSON == nil || !reflect.DeepEqual(map[string]any(ref.JSON), map[string]any(validated)) {
				return result, fmt.Errorf("output file %s for step %q does not match recorded JSON state", ref.File, id)
			}
			state.StepOutputs[id] = OutputRef{Attempt: ref.Attempt, File: ref.File, SHA256: ref.SHA256, Size: ref.Size, JSON: validated}
			outputs[id] = flow.StepOutput{Output: string(data), JSON: validated}
		} else {
			if ref.JSON != nil {
				return result, fmt.Errorf("invalid resume state: step %q plain output has JSON state", id)
			}
			state.StepOutputs[id] = OutputRef{Attempt: ref.Attempt, File: ref.File, SHA256: ref.SHA256, Size: ref.Size}
			outputs[id] = flow.StepOutput{Output: string(data)}
		}
	}

	for i := range f.Steps {
		id := f.Steps[i].ID
		if latestSuccess[id] == 0 {
			continue
		}
		if _, ok := state.StepOutputs[id]; !ok {
			return result, fmt.Errorf("invalid resume state: step %q has a succeeded attempt but no recorded output", id)
		}
	}

	if state.LastOutputStep != lastSuccessID {
		return result, fmt.Errorf("invalid resume state: last output step %q does not match recorded successes", state.LastOutputStep)
	}

	if state.Loop.From != "" {
		if _, ok := stepIndex[state.Loop.From]; !ok {
			return result, fmt.Errorf("invalid resume state: loop context references unknown step %q", state.Loop.From)
		}
	}
	if state.Failure.Step != "" {
		if _, ok := stepIndex[state.Failure.Step]; !ok {
			return result, fmt.Errorf("invalid resume state: failure context references unknown step %q", state.Failure.Step)
		}
	}
	if state.Human.Round < 0 {
		return result, errors.New("invalid resume state: human context has a negative round")
	}
	if state.HumanPreviousOutput != nil {
		prev := *state.HumanPreviousOutput
		idx, ok := stepIndex[prev.StepID]
		if !ok {
			return result, fmt.Errorf("invalid resume state: previous human output references unknown step %q", prev.StepID)
		}
		if state.Human.Round < 1 {
			return result, errors.New("invalid resume state: previous human output requires a revision round")
		}
		if prev.Attempt < 1 || !successAttempts[prev.StepID][prev.Attempt] {
			return result, fmt.Errorf("invalid resume state: previous human output for step %q does not reference a successful attempt", prev.StepID)
		}
		_, wantFile, _, _ := ArtifactFilesForAttempt(idx+1, prev.StepID, prev.Attempt)
		if prev.File != wantFile {
			return result, fmt.Errorf("invalid resume state: previous human output file name does not match expected pattern for step %q", prev.StepID)
		}
		if prev.Size < 0 {
			return result, fmt.Errorf("invalid resume state: previous human output size is invalid for step %q", prev.StepID)
		}
		data, err := read(OutputRef{Attempt: prev.Attempt, File: prev.File, SHA256: prev.SHA256, Size: prev.Size})
		if err != nil {
			return result, fmt.Errorf("cannot restore previous human output for step %q: %w", prev.StepID, err)
		}
		if int64(len(data)) != prev.Size {
			return result, fmt.Errorf("previous human output %s for step %q does not match recorded state", prev.File, prev.StepID)
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != prev.SHA256 {
			return result, fmt.Errorf("previous human output %s for step %q does not match recorded state", prev.File, prev.StepID)
		}
		state.Human.PreviousOutput = string(data)
	}
	if snap.Status == StatusWaitingHuman && state.Next.Kind != "human_gate" {
		return result, errors.New("invalid resume state: waiting_human run has no human_gate cursor")
	}

	switch state.Next.Kind {
	case "step":
		if _, ok := stepIndex[state.Next.StepID]; !ok {
			return result, fmt.Errorf("invalid resume state: next step %q is unknown", state.Next.StepID)
		}
		if state.HumanGate != nil {
			return result, errors.New("invalid resume state: human gate state present outside a human_gate cursor")
		}
	case "complete":
		if state.HumanGate != nil {
			return result, errors.New("invalid resume state: human gate state present outside a human_gate cursor")
		}
	case "human_gate":
		idx, ok := stepIndex[state.Next.StepID]
		if !ok {
			return result, fmt.Errorf("invalid resume state: next gate step %q is unknown", state.Next.StepID)
		}
		step := f.Steps[idx]
		gate, hasGate := step.HumanGate()
		if !hasGate {
			return result, fmt.Errorf("invalid resume state: step %q has no human_gate", state.Next.StepID)
		}
		hg := state.HumanGate
		if hg == nil {
			return result, errors.New("invalid resume state: human_gate cursor has no gate state")
		}
		if hg.StepID != state.Next.StepID {
			return result, fmt.Errorf("invalid resume state: human gate step %q does not match next step %q", hg.StepID, state.Next.StepID)
		}
		if hg.Question != gate.Question {
			return result, errors.New("invalid resume state: human gate question does not match the flow snapshot")
		}
		if hg.Round < 0 {
			return result, errors.New("invalid resume state: human gate has a negative round")
		}
		if hg.SessionID != "" && !validSessionToken(hg.SessionID) {
			return result, errors.New("invalid resume state: human gate session id is not a safe token")
		}
		if _, ok := state.StepOutputs[state.Next.StepID]; !ok {
			return result, fmt.Errorf("invalid resume state: human gate step %q has no recorded output", state.Next.StepID)
		}
	case "route_limit", "failure_limit":
		if state.HumanGate != nil {
			return result, errors.New("invalid resume state: human gate state present outside a human_gate cursor")
		}
		if _, ok := stepIndex[state.Next.StepID]; !ok {
			return result, fmt.Errorf("invalid resume state: next limit step %q is unknown", state.Next.StepID)
		}
		if _, ok := stepIndex[state.Next.GotoID]; !ok {
			return result, fmt.Errorf("invalid resume state: next limit goto %q is unknown", state.Next.GotoID)
		}
		if state.Next.MaxRounds <= 0 {
			return result, errors.New("invalid resume state: next limit max_rounds is invalid")
		}
	default:
		return result, fmt.Errorf("invalid resume state: unknown next action %q", state.Next.Kind)
	}

	result.state = state
	result.outputs = outputs
	return result, nil
}

func preflightResume(store RunStore, runID, dir string, snap RunSnapshot) (RunSnapshot, *flow.Flow, validatedResume, error) {
	rawFlow, err := store.LoadFlowSnapshot(runID)
	if err != nil {
		return snap, nil, validatedResume{}, fmt.Errorf("failed to load flow snapshot for run %q: %w", runID, err)
	}
	f, err := flow.Parse(rawFlow)
	if err != nil {
		return snap, nil, validatedResume{}, fmt.Errorf("flow snapshot flow.yaml for run %q is invalid", runID)
	}
	if err := flow.Validate(f, dir); err != nil {
		return snap, nil, validatedResume{}, fmt.Errorf("flow snapshot for run %q failed validation: %w", runID, err)
	}
	validated, err := validateResumeState(f, snap, func(ref OutputRef) ([]byte, error) {
		return store.ReadOutput(runID, ref)
	})
	if err != nil {
		return snap, nil, validatedResume{}, fmt.Errorf("run %q: %w", runID, err)
	}
	return snap, f, validated, nil
}

// SelectResumable applies the deterministic candidate selection rule shared by
// the CLI and the plugin pre-check. A nil runID scans the project for
// candidates; a non-nil runID requires that exact run and rejects unsafe or
// empty ids without falling back to auto-selection. It only reads state and
// never locks, writes, cleans stale locks, or calls a harness.
func SelectResumable(store RunStore, dir string, runID *string, parentSession string) (SelectionResult, error) {
	if store == nil {
		return SelectionResult{}, errors.New("store is nil")
	}
	if runID != nil && !ValidRunID(*runID) {
		return SelectionResult{Reason: "invalid_run_id", Candidates: []RunSummary{}}, nil
	}
	summaries, err := store.ListRuns()
	if err != nil {
		return SelectionResult{}, err
	}
	if runID != nil {
		id := *runID
		var found *RunSummary
		for i := range summaries {
			if summaries[i].RunID == id {
				s := summaries[i]
				found = &s
				break
			}
		}
		if found == nil {
			return SelectionResult{Reason: "run_not_found", Candidates: []RunSummary{}}, nil
		}
		candidates := []RunSummary{*found}
		if found.Status == StatusSucceeded || found.Reason == "run_succeeded" {
			return SelectionResult{Reason: "run_succeeded", Candidates: candidates}, nil
		}
		if found.Reason == "run_locked" || found.LockPID > 0 {
			detail := fmt.Sprintf("run %q is locked by an active process", id)
			if found.LockPID > 0 {
				detail = fmt.Sprintf("run %q is locked by process %d", id, found.LockPID)
			}
			return SelectionResult{Reason: "run_locked", Detail: detail, Candidates: candidates}, nil
		}
		if !found.Resumable {
			reason := found.Reason
			if reason == "" || reason == "run_succeeded" {
				reason = "invalid_state"
			}
			detail := ""
			if reason == "invalid_state" {
				if _, err := store.LoadRun(id); err != nil {
					detail = err.Error()
				}
			}
			return SelectionResult{Reason: reason, Detail: detail, Candidates: candidates}, nil
		}
		snap, err := store.LoadRun(id)
		if err != nil {
			return SelectionResult{Reason: "invalid_state", Detail: err.Error(), Candidates: candidates}, nil
		}
		if snap.Status == StatusSucceeded {
			return SelectionResult{Reason: "run_succeeded", Candidates: candidates}, nil
		}
		if _, _, _, err := preflightResume(store, id, dir, snap); err != nil {
			return SelectionResult{Reason: "invalid_state", Detail: err.Error(), Candidates: candidates}, nil
		}
		return SelectionResult{OK: true, SelectedRunID: id, Candidates: candidates}, nil
	}

	candidates := make([]RunSummary, 0)
	for _, summary := range summaries {
		if !summary.Resumable {
			continue
		}
		if parentSession != "" && summary.ParentSessionID != parentSession {
			continue
		}
		snap, err := store.LoadRun(summary.RunID)
		if err != nil || snap.Status == StatusSucceeded {
			continue
		}
		if _, _, _, err := preflightResume(store, summary.RunID, dir, snap); err != nil {
			continue
		}
		candidates = append(candidates, summary)
	}
	switch len(candidates) {
	case 0:
		return SelectionResult{Reason: "no_resumable_run", Candidates: []RunSummary{}}, nil
	case 1:
		return SelectionResult{OK: true, SelectedRunID: candidates[0].RunID, Candidates: candidates}, nil
	default:
		return SelectionResult{Reason: "multiple_candidates", Candidates: candidates}, nil
	}
}

// Resume loads the persisted snapshot and resume state for opts.RunID, acquires
// the run lock, revalidates snapshot/state/outputs, and continues from the last
// committed cursor. Succeeded runs, active locks, and invalid state are rejected
// before any state mutation or harness call.
func (r *Runner) Resume(ctx context.Context, opts ResumeOptions) (RunResult, error) {
	var result RunResult
	if !ValidRunID(opts.RunID) {
		return result, fmt.Errorf("invalid run id %q", opts.RunID)
	}
	if opts.TimeoutOverride != nil && *opts.TimeoutOverride < 0 {
		return result, errors.New("step timeout must not be negative")
	}
	if opts.Dir == "" {
		opts.Dir = "."
	}

	// Read-only preflight first: succeeded/invalid runs must not touch any file.
	snap, err := r.store.LoadRun(opts.RunID)
	if err != nil {
		return result, err
	}
	if snap.Status == StatusSucceeded {
		return result, fmt.Errorf("run %q has already succeeded; start a new run instead", opts.RunID)
	}
	if !resumableSnapshotStatus(snap.Status) {
		return result, fmt.Errorf("run %q has unsupported status %q", opts.RunID, snap.Status)
	}
	_, _, preflight, err := preflightResume(r.store, opts.RunID, opts.Dir, snap)
	if err != nil {
		return result, err
	}
	if err := validateHumanAction(preflight.state, opts.HumanAction, opts.Feedback); err != nil {
		return result, err
	}

	if err := r.store.AcquireRun(opts.RunID); err != nil {
		return result, err
	}
	defer func() { _ = r.store.ReleaseRun(opts.RunID) }()

	// Reload and revalidate after acquiring the lock to close preflight races.
	snap, err = r.store.LoadRun(opts.RunID)
	if err != nil {
		return result, err
	}
	if snap.Status == StatusSucceeded {
		return result, fmt.Errorf("run %q has already succeeded; start a new run instead", opts.RunID)
	}
	if !resumableSnapshotStatus(snap.Status) {
		return result, fmt.Errorf("run %q has unsupported status %q", opts.RunID, snap.Status)
	}
	snap, f, validated, err := preflightResume(r.store, opts.RunID, opts.Dir, snap)
	if err != nil {
		return result, err
	}
	if err := validateHumanAction(validated.state, opts.HumanAction, opts.Feedback); err != nil {
		return result, err
	}

	effectiveTimeout := snap.Meta.Timeout
	if opts.TimeoutOverride != nil {
		effectiveTimeout = *opts.TimeoutOverride
	}
	effectiveSave := snap.Meta.SaveOutput || opts.EnableSaveOutput
	resumeCount := snap.ResumeCount + 1
	state := validated.state
	if err := r.store.SaveState(opts.RunID, state, &effectiveSave, &effectiveTimeout, StatusRunning); err != nil {
		return result, fmt.Errorf("failed to save resume state for run %q: %w", opts.RunID, err)
	}

	logFile, err := r.store.OpenLog(opts.RunID)
	if err != nil {
		openErr := fmt.Errorf("failed to open log file for run %q: %w", opts.RunID, err)
		if ferr := r.store.FinishRun(opts.RunID, StatusFailed, openErr.Error(), state); ferr != nil {
			return result, fmt.Errorf("%w; failed to update run.json: %w", openErr, ferr)
		}
		return result, openErr
	}
	defer func() { _ = logFile.Close() }()

	logger := logging.NewJSONLogger(logFile, opts.LogLevel,
		slog.String("run_id", opts.RunID),
		slog.String("flow_name", f.Name),
	)
	ctx = logging.WithLogger(ctx, logger)
	runLog := logger.With(slog.String("component", "engine"))
	started := time.Now()
	runLog.Info("resume started",
		slog.String("dir", opts.Dir),
		slog.Int("steps_total", len(f.Steps)),
		slog.Int("resume_count", resumeCount),
		slog.Int64("timeout_ms", effectiveTimeout.Milliseconds()),
		slog.Bool("save_output", effectiveSave),
	)

	a := &activeRun{
		r:             r,
		f:             f,
		runID:         opts.RunID,
		dir:           opts.Dir,
		input:         snap.Meta.Input,
		timeout:       effectiveTimeout,
		onStepStart:   opts.OnStepStart,
		runLog:        runLog,
		state:         state,
		outputs:       validated.outputs,
		stepIndexByID: buildStepIndex(f),
		lastOutput:    lastOutputFrom(validated.outputs, state),
		startedAt:     started,
		parentSession: opts.ParentSessionID,
		humanAction:   opts.HumanAction,
		feedback:      opts.Feedback,
		result: RunResult{
			RunID:      opts.RunID,
			FlowName:   f.Name,
			Status:     StatusRunning,
			Steps:      append([]StepRecord(nil), snap.Steps...),
			SaveOutput: effectiveSave,
		},
	}
	res, runErr := a.execute(ctx)
	runLog.Info("resume finished",
		slog.String("status", string(res.Status)),
		slog.Int("resume_count", resumeCount),
		slog.Int64("duration_ms", time.Since(started).Milliseconds()),
		slog.Int("steps_recorded", len(res.Steps)),
	)
	return res, runErr
}

func buildStepIndex(f *flow.Flow) map[string]int {
	m := make(map[string]int, len(f.Steps))
	for i := range f.Steps {
		m[f.Steps[i].ID] = i
	}
	return m
}

func lastOutputFrom(outputs map[string]flow.StepOutput, state ResumeState) string {
	if state.LastOutputStep == "" {
		return ""
	}
	return outputs[state.LastOutputStep].Output
}

func resumableSnapshotStatus(status RunStatus) bool {
	switch status {
	case StatusRunning, StatusInterrupted, StatusFailed, StatusWaitingHuman:
		return true
	default:
		return false
	}
}

func cloneResumeState(in ResumeState) ResumeState {
	out := ResumeState{
		Version:         in.Version,
		Next:            in.Next,
		StepOutputs:     make(map[string]OutputRef, len(in.StepOutputs)),
		LastOutputStep:  in.LastOutputStep,
		Loop:            cloneLoopContext(in.Loop),
		Failure:         in.Failure,
		Human:           in.Human,
		RouteCounters:   make(map[string][]int, len(in.RouteCounters)),
		FailureCounters: make(map[string]int, len(in.FailureCounters)),
		Attempts:        make(map[string]int, len(in.Attempts)),
	}
	if in.HumanGate != nil {
		hg := *in.HumanGate
		out.HumanGate = &hg
	}
	if in.HumanPreviousOutput != nil {
		prev := *in.HumanPreviousOutput
		out.HumanPreviousOutput = &prev
	}
	for k, v := range in.StepOutputs {
		cp := v
		if v.JSON != nil {
			cp.JSON = cloneJSONObject(v.JSON)
		}
		out.StepOutputs[k] = cp
	}
	for k, v := range in.RouteCounters {
		out.RouteCounters[k] = append([]int(nil), v...)
	}
	for k, v := range in.FailureCounters {
		out.FailureCounters[k] = v
	}
	for k, v := range in.Attempts {
		out.Attempts[k] = v
	}
	return out
}

func hashOutput(data []byte) (string, int64) {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), int64(len(data))
}
