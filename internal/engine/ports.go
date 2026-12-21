package engine

import (
	"context"
	"io"
)

// AgentRequest is a request for one agent harness call.
type AgentRequest struct {
	Dir    string
	Prompt string
	Agent  string
	Model  string
	// Title is an optional human-readable label used by harnesses that run
	// each request in a separate session (for example a child-session panel).
	Title string
}

// AgentResult is the raw result of one agent harness call.
type AgentResult struct {
	Output     string
	SessionID  string
	Raw        []byte // raw stdout NDJSON
	Stderr     []byte
	ExitCode   int
	ToolErrors int
}

// Harness is the port to an agent harness (e.g. the OpenCode CLI).
type Harness interface {
	// On error, the adapter still fills Raw/Stderr/SessionID when available.
	Run(ctx context.Context, req AgentRequest) (AgentResult, error)
}

// RunStore is the port for storing run artifacts and state.
type RunStore interface {
	CreateRun(meta RunMeta) (string, error) // returns runID
	OpenLog(runID string) (io.WriteCloser, error)
	RecordStep(runID string, rec StepRecord, art StepArtifacts) error
	FinishRun(runID string, status RunStatus, errMsg string) error
}
