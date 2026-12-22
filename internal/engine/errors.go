package engine

import (
	"context"
	"errors"
	"fmt"

	"alurai/internal/flow"
)

var (
	// ErrTimeout marks a step that exceeded its time limit.
	ErrTimeout = errors.New("step timeout exceeded")
	// ErrEmptyOutput marks empty agent output after a step completed.
	ErrEmptyOutput = errors.New("empty agent output")
	// ErrUnsupportedStepType marks an unsupported step type.
	// This sentinel is the same as flow.ErrUnsupportedStepType so flow
	// validation and the executor registry share the same error class.
	ErrUnsupportedStepType = flow.ErrUnsupportedStepType
	// ErrSessionUnavailable marks an agent child session that no longer exists
	// (for example 404/410/gone). The engine falls back to a new session with
	// the re-rendered initial prompt plus human input instead of failing.
	ErrSessionUnavailable = errors.New("agent session unavailable")
)

// PromptError marks a prompt loading or rendering failure (for example a
// missing prompt_file or .File include, an invalid template, or a disconnected
// template value). Prompt preparation errors are deterministic for the same
// flow/repository state and are never retried automatically.
type PromptError struct {
	Err error
}

func (e *PromptError) Error() string {
	if e == nil || e.Err == nil {
		return "prompt error"
	}
	return e.Err.Error()
}

func (e *PromptError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// isRetryableStepError reports whether retrying the same step execution can
// plausibly recover from err. Cancellation and prompt preparation failures are
// never retryable; harness errors, timeouts, empty output, and output-contract
// validation failures are retryable (bounded by the effective retry policy).
func isRetryableStepError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	var pe *PromptError
	if errors.As(err, &pe) {
		return false
	}
	return true
}

// LogError is implemented by errors whose full message contains details that
// must not be written to logs (for example stderr tails or raw NDJSON snippets).
type LogError interface {
	error
	LogMessage() string
}

// ErrorForLog returns an error message that is safe to write to logs: it uses
// LogMessage when available, or Error() otherwise.
func ErrorForLog(err error) string {
	if err == nil {
		return ""
	}
	var le LogError
	if errors.As(err, &le) {
		return le.LogMessage()
	}
	return err.Error()
}

// stepError wraps an error with step context (1-based index and id).
type stepError struct {
	index int
	id    string
	err   error
}

func (e *stepError) Error() string {
	return fmt.Sprintf("step #%d %q: %v", e.index, e.id, e.err)
}

func (e *stepError) Unwrap() error { return e.err }

func (e *stepError) LogMessage() string {
	return fmt.Sprintf("step #%d %q: %s", e.index, e.id, ErrorForLog(e.err))
}
