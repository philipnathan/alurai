package engine

import (
	"context"
	"io"
	"time"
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

// SessionContinueRequest asks a harness that supports reusable sessions to send
// a follow-up prompt to an existing child session and return only the outcome
// of the new turn.
type SessionContinueRequest struct {
	Dir       string
	SessionID string
	Prompt    string
	Agent     string
	Model     string
	Title     string
}

// SessionContinuer is an optional Harness capability used for human gate
// revisions in child-session mode. Harnesses that cannot reuse a session (for
// example the terminal CLI harness) do not implement it; the engine then
// always falls back to a fresh Run.
type SessionContinuer interface {
	Continue(ctx context.Context, req SessionContinueRequest) (AgentResult, error)
}

// RunStore is the port for storing run state, locks, and artifacts.
type RunStore interface {
	CreateRun(meta RunMeta, state ResumeState) (string, error)
	OpenLog(runID string) (io.WriteCloser, error)
	LoadRun(runID string) (RunSnapshot, error)
	LoadFlowSnapshot(runID string) ([]byte, error)
	ReadOutput(runID string, ref OutputRef) ([]byte, error)
	AcquireRun(runID string) error
	ReleaseRun(runID string) error
	ListRuns() ([]RunSummary, error)
	RecordStep(runID string, rec StepRecord, art StepArtifacts, state ResumeState) error
	SaveState(runID string, state ResumeState, saveOutput *bool, timeout *time.Duration, status RunStatus) error
	FinishRun(runID string, status RunStatus, errMsg string, state ResumeState) error
}
