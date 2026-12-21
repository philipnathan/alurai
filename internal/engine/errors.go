package engine

import (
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
)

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
