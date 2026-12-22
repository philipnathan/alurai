package engine

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"alurai/internal/flow"
)

// RunStatus is the status of a run or a step.
type RunStatus string

const (
	StatusRunning   RunStatus = "running"
	StatusSucceeded RunStatus = "succeeded"
	StatusFailed    RunStatus = "failed"
)

// RunMeta is the metadata passed to RunStore.CreateRun.
type RunMeta struct {
	FlowName string
	FlowPath string
	FlowYAML []byte // original YAML snapshot for flow.yaml
	Input    string
}

// StepRecord is the state of one step attempt saved to run.json.
type StepRecord struct {
	Index        int
	ID           string
	Type         string
	Status       RunStatus
	Attempts     int
	Attempt      int
	RetryAttempt int
	LoopFrom     string
	LoopRound    int
	FailureFrom  string
	FailureRound int
	Agent        string
	Model        string
	SessionID    string
	ExitCode     int
	ToolErrors   int
	StartedAt    time.Time
	FinishedAt   time.Time
	DurationMS   int64
	Error        string
}

// StepArtifacts is the content of one step's artifact files.
type StepArtifacts struct {
	Prompt []byte
	Output []byte
	Events []byte // raw stdout NDJSON
	Stderr []byte
}

// StepEnv is the environment passed to a StepExecutor.
type StepEnv struct {
	Dir     string
	Input   string
	Steps   map[string]flow.StepOutput
	Loop    flow.LoopContext
	Failure flow.FailureContext
	Harness Harness
}

// StepResult is the result of executing one step.
type StepResult struct {
	Output     string
	SessionID  string
	Raw        []byte
	Stderr     []byte
	ExitCode   int
	ToolErrors int
	Prompt     string // rendered prompt
}

// StepExecutor executes one step type.
type StepExecutor interface {
	Execute(ctx context.Context, env *StepEnv, step flow.Step) (StepResult, error)
}

// RunOptions are the options for one Runner.Run call.
type RunOptions struct {
	Dir      string
	Input    string
	Timeout  time.Duration // per-step timeout; 0 disables the deadline
	LogLevel slog.Level    // zero value = INFO
	// FlowPath is the resolved flow path to write to run.json.
	FlowPath string
	// OnStepStart, when non-nil, is called before each step starts.
	// The CLI uses it to write progress to stderr.
	OnStepStart func(index, total int, stepID string)
}

// RunResult is the run result summary for the final CLI report.
type RunResult struct {
	RunID      string
	FlowName   string
	Status     RunStatus
	Steps      []StepRecord
	FailedStep string
	Output     string
}

// ArtifactFiles returns the standard artifact file names for a step attempt 1:
// NN_<id>.prompt.txt, NN_<id>.output.txt, NN_<id>.events.ndjson,
// NN_<id>.stderr.txt.
func ArtifactFiles(index int, id string) (prompt, output, raw, stderr string) {
	return ArtifactFilesForAttempt(index, id, 1)
}

// ArtifactFilesForAttempt returns the artifact file names for one attempt.
// Attempt 1 keeps the original unsuffixed names; attempt N >= 2 uses the
// NN_<id>.attempt-N prefix so repeated executions never overwrite each other.
func ArtifactFilesForAttempt(index int, id string, attempt int) (prompt, output, raw, stderr string) {
	prefix := fmt.Sprintf("%02d_%s", index, id)
	if attempt >= 2 {
		prefix = fmt.Sprintf("%s.attempt-%d", prefix, attempt)
	}
	return prefix + ".prompt.txt", prefix + ".output.txt", prefix + ".events.ndjson", prefix + ".stderr.txt"
}
