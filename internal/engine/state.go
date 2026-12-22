package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"alurai/internal/flow"
)

// RunStatus is the status of a run or a step.
type RunStatus string

const (
	StatusRunning      RunStatus = "running"
	StatusSucceeded    RunStatus = "succeeded"
	StatusFailed       RunStatus = "failed"
	StatusInterrupted  RunStatus = "interrupted"
	StatusWaitingHuman RunStatus = "waiting_human"
)

// RunMeta is the metadata passed to RunStore.CreateRun and persisted in
// run.json. FlowYAML is the original YAML snapshot for flow.yaml.
type RunMeta struct {
	FlowName        string
	FlowPath        string
	FlowYAML        []byte
	Input           string
	Timeout         time.Duration
	ParentSessionID string
	SaveOutput      bool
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
	Human   flow.HumanContext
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
	// ParentSessionID is recorded in run.json for audit and chat filtering.
	ParentSessionID string
	// SaveOutput enables full per-attempt artifacts (prompt, events, stderr,
	// log). Core resume state is always saved.
	SaveOutput bool
	// OnStepStart, when non-nil, is called before each step starts.
	// The CLI uses it to write progress to stderr.
	OnStepStart func(index, total int, stepID string)
}

// ResumeOptions are the options for Runner.Resume.
type ResumeOptions struct {
	RunID            string
	Dir              string
	LogLevel         slog.Level
	TimeoutOverride  *time.Duration // nil = keep the stored timeout
	EnableSaveOutput bool           // OR-enabled with the stored save_output
	OnStepStart      func(index, total int, stepID string)
	// ParentSessionID selects child-session mode for revisions when non-empty;
	// empty uses the terminal harness path.
	ParentSessionID string
	// HumanAction is required for runs waiting at a human gate: continue or
	// feedback. It must be empty for runs that are not waiting.
	HumanAction HumanAction
	// Feedback is the user's revision request for HumanActionFeedback. It is
	// sensitive prompt data and is never formatted into errors or logs.
	Feedback string
}

// HumanAction is the user's response to a waiting human gate.
type HumanAction string

const (
	// HumanActionContinue approves the reviewed output and resumes the flow.
	HumanActionContinue HumanAction = "continue"
	// HumanActionFeedback requests a revision of the gated step's output.
	HumanActionFeedback HumanAction = "feedback"
)

// ErrInvalidHumanAction marks a missing, conflicting, or inapplicable human
// gate action (an invalid CLI usage class error).
var ErrInvalidHumanAction = errors.New("invalid human gate action")

// MaxFeedbackBytes bounds one feedback message so it cannot grow run.json past
// the store's readable state limit.
const MaxFeedbackBytes = 1 << 20

// PreviousOutputRef identifies the earlier successful output file that backs
// .Human.PreviousOutput without copying the full output into run.json.
type PreviousOutputRef struct {
	StepID  string
	Attempt int
	File    string
	SHA256  string
	Size    int64
}

// HumanGateState is the persisted cursor for a run waiting at a human gate.
type HumanGateState struct {
	StepID    string
	Question  string
	Round     int
	SessionID string
}

// HumanGateResult is the safe report summary for a waiting_human run.
type HumanGateResult struct {
	StepID   string
	Question string
	Round    int
	Output   string
}

// RunResult is the run result summary for the final CLI report.
type RunResult struct {
	RunID      string
	FlowName   string
	Status     RunStatus
	Steps      []StepRecord
	FailedStep string
	Output     string
	SaveOutput bool
	HumanGate  *HumanGateResult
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

// NextAction is the deterministic resume cursor committed after each step
// attempt and transition.
type NextAction struct {
	Kind      string `json:"kind"` // "step" | "complete" | "human_gate" | "route_limit" | "failure_limit"
	StepID    string `json:"step_id,omitempty"`
	GotoID    string `json:"goto_id,omitempty"`
	MaxRounds int    `json:"max_rounds,omitempty"`
}

// OutputRef records one successful step output file and its validated JSON.
type OutputRef struct {
	Attempt int
	File    string
	SHA256  string
	Size    int64
	JSON    flow.JSONObject
}

// ResumeState is the explicit, versioned resume state stored in run.json.
type ResumeState struct {
	Version             int
	Next                NextAction
	StepOutputs         map[string]OutputRef
	LastOutputStep      string
	Loop                flow.LoopContext
	Failure             flow.FailureContext
	HumanGate           *HumanGateState
	Human               flow.HumanContext
	HumanPreviousOutput *PreviousOutputRef
	RouteCounters       map[string][]int
	FailureCounters     map[string]int
	Attempts            map[string]int
}

// RunSnapshot is the full persisted run state loaded from run.json.
type RunSnapshot struct {
	Meta        RunMeta
	Status      RunStatus
	Error       string
	StartedAt   time.Time
	FinishedAt  time.Time
	UpdatedAt   time.Time
	ResumeCount int
	Steps       []StepRecord
	Resume      ResumeState
}

// RunSummary is safe candidate metadata derived from a run directory. It never
// contains input, prompts, outputs, JSON values, feedback, raw errors, or stderr.
type RunSummary struct {
	RunID           string
	FlowName        string
	Status          RunStatus
	LastStep        string
	Progress        string
	UpdatedAt       string
	ParentSessionID string
	Resumable       bool
	Reason          string
	LockPID         int
}

// InitialResumeState builds the starting resume cursor for a validated flow.
func InitialResumeState(f *flow.Flow) ResumeState {
	state := ResumeState{
		Version:         1,
		StepOutputs:     map[string]OutputRef{},
		Loop:            flow.LoopContext{Outcome: flow.JSONObject{}},
		RouteCounters:   map[string][]int{},
		FailureCounters: map[string]int{},
		Attempts:        map[string]int{},
	}
	if f == nil || len(f.Steps) == 0 {
		state.Next = NextAction{Kind: "complete"}
		return state
	}
	for i := range f.Steps {
		step := f.Steps[i]
		if routes := step.Routes(); len(routes) > 0 {
			state.RouteCounters[step.ID] = make([]int, len(routes))
		}
	}
	state.Next = NextAction{Kind: "step", StepID: f.Steps[0].ID}
	return state
}
