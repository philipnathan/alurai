// Package filerun implements engine.RunStore backed by files under
// <root>/.alurai/runs/<run-id>/.
package filerun

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"alurai/internal/engine"
)

const (
	runFileName  = "run.json"
	flowSnapsh   = "flow.yaml"
	logFileName  = "alurai.log.jsonl"
	lockFileName = "lock"

	maxRunIDAttempts = 16
	maxRunJSONBytes  = 16 << 20
	maxOutputBytes   = 64 << 20
	maxLockBytes     = 64
)

var validRunIDRegexp = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// heldLock keeps the lock file and the verified run directory handle open for
// the lifetime of the lock so release can remove files without path lookups.
type heldLock struct {
	file *os.File
	root *os.Root
}

// Store stores run state and artifacts as files under rootDir/.alurai/runs.
type Store struct {
	root string
	now  func() time.Time
	rand io.Reader

	mu         sync.Mutex
	held       map[string]*heldLock
	createTemp func(dir, pattern string) (*os.File, error)
	rename     func(oldpath, newpath string) error
}

var _ engine.RunStore = (*Store)(nil)

// New creates a Store rooted at the project root rootDir.
func New(rootDir string) *Store {
	return &Store{
		root: rootDir,
		now:  time.Now,
		rand: rand.Reader,
		held: map[string]*heldLock{},
	}
}

// run.json v1 with additive resume state.
type runState struct {
	Version    int         `json:"version"`
	RunID      string      `json:"run_id"`
	FlowName   string      `json:"flow_name"`
	FlowPath   string      `json:"flow_path"`
	Input      string      `json:"input"`
	Status     string      `json:"status"`
	StartedAt  string      `json:"started_at"`
	FinishedAt string      `json:"finished_at"`
	Error      string      `json:"error"`
	Steps      []stepState `json:"steps"`

	ParentSessionID string    `json:"parent_session_id"`
	Timeout         string    `json:"timeout"`
	SaveOutput      bool      `json:"save_output"`
	ResumeCount     int       `json:"resume_count"`
	UpdatedAt       string    `json:"updated_at"`
	Resume          resumeDTO `json:"resume"`
}

type stepState struct {
	Index        int    `json:"index"`
	ID           string `json:"id"`
	Type         string `json:"type"`
	Status       string `json:"status"`
	Attempts     int    `json:"attempts"`
	Attempt      int    `json:"attempt"`
	RetryAttempt int    `json:"retry_attempt"`
	LoopFrom     string `json:"loop_from"`
	LoopRound    int    `json:"loop_round"`
	FailureFrom  string `json:"failure_from"`
	FailureRound int    `json:"failure_round"`
	Agent        string `json:"agent"`
	Model        string `json:"model"`
	SessionID    string `json:"session_id"`
	ExitCode     int    `json:"exit_code"`
	ToolErrors   int    `json:"tool_errors"`
	PromptFile   string `json:"prompt_file"`
	OutputFile   string `json:"output_file"`
	RawFile      string `json:"raw_file"`
	StderrFile   string `json:"stderr_file"`
	StartedAt    string `json:"started_at"`
	FinishedAt   string `json:"finished_at"`
	DurationMS   int64  `json:"duration_ms"`
	Error        string `json:"error"`
}

func (s *Store) runsDir() string {
	return filepath.Join(s.root, ".alurai", "runs")
}

func (s *Store) runDir(runID string) string {
	return filepath.Join(s.runsDir(), runID)
}

func (s *Store) currentTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func formatTimestamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func validRunID(runID string) bool {
	return validRunIDRegexp.MatchString(runID)
}

func (s *Store) openRunForUpdate(runID string) (*os.Root, string, error) {
	root, dir, err := s.openRunRoot(runID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, dir, fmt.Errorf("run %q not found (%s does not exist): %w", runID, dir, fs.ErrNotExist)
		}
		return nil, dir, fmt.Errorf("run %q: %w", runID, err)
	}
	return root, dir, nil
}

// CreateRun creates a new run directory (guaranteed not to overwrite an
// existing one), acquires its lock, writes the flow.yaml snapshot, and writes
// the initial run.json with status running.
func (s *Store) CreateRun(meta engine.RunMeta, state engine.ResumeState) (string, error) {
	runsRoot, err := s.openRunsRoot(true)
	if err != nil {
		return "", fmt.Errorf("failed to create runs directory: %w", err)
	}
	defer func() { _ = runsRoot.Close() }()

	now := s.currentTime()
	var runID, dir string
	var runRoot *os.Root
	created := false
	for attempt := 0; attempt < maxRunIDAttempts; attempt++ {
		id, err := newRunID(now, s.rand)
		if err != nil {
			return "", err
		}
		if err := runsRoot.Mkdir(id, 0o700); err != nil {
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			return "", fmt.Errorf("failed to create run directory: %w", err)
		}
		root, err := openVerifiedDir(runsRoot, id)
		if err != nil {
			_ = runsRoot.RemoveAll(id)
			return "", fmt.Errorf("failed to verify run directory: %w", err)
		}
		runID, dir, runRoot, created = id, s.runDir(id), root, true
		break
	}
	if !created {
		return "", fmt.Errorf("failed to create a unique run directory after %d attempts", maxRunIDAttempts)
	}

	cleanup := true
	defer func() {
		if cleanup {
			if runRoot != nil {
				_ = runRoot.Close()
				runRoot = nil
			}
			_ = runsRoot.RemoveAll(runID)
		}
	}()

	if err := ensureDirPerm(runRoot, 0o700); err != nil {
		return "", fmt.Errorf("failed to secure run directory: %w", err)
	}
	if err := s.acquireLock(runID); err != nil {
		return "", err
	}
	releaseOnError := true
	defer func() {
		if releaseOnError {
			_ = s.releaseLock(runID)
		}
	}()

	if err := s.writeAtomic(runRoot, dir, flowSnapsh, meta.FlowYAML); err != nil {
		return "", fmt.Errorf("failed to write snapshot %s: %w", flowSnapsh, err)
	}

	initial := runState{
		Version:         1,
		RunID:           runID,
		FlowName:        meta.FlowName,
		FlowPath:        meta.FlowPath,
		Input:           meta.Input,
		Status:          string(engine.StatusRunning),
		StartedAt:       formatTimestamp(now),
		Steps:           []stepState{},
		ParentSessionID: meta.ParentSessionID,
		Timeout:         meta.Timeout.String(),
		SaveOutput:      meta.SaveOutput,
		ResumeCount:     0,
		UpdatedAt:       formatTimestamp(now),
		Resume:          resumeToDTO(state),
	}
	if err := s.writeState(runRoot, dir, initial); err != nil {
		return "", err
	}

	releaseOnError = false
	cleanup = false
	_ = runRoot.Close()
	runRoot = nil
	return runID, nil
}

// OpenLog creates/opens alurai.log.jsonl in the run directory only when
// save_output is enabled. Otherwise it returns a discard writer without
// creating any file.
func (s *Store) OpenLog(runID string) (io.WriteCloser, error) {
	if !validRunID(runID) {
		return nil, fmt.Errorf("invalid run id %q", runID)
	}
	state, _, err := s.readState(runID)
	if err != nil {
		return nil, err
	}
	if !state.SaveOutput {
		return nopWriteCloser{Writer: io.Discard}, nil
	}
	root, _, err := s.openRunForUpdate(runID)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := openLogFileAt(root)
	if err != nil {
		return nil, fmt.Errorf("failed to open %s: %w", logFileName, err)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("failed to secure %s: %w", logFileName, err)
	}
	return f, nil
}

// RecordStep writes the step artifact files (full set with save_output, only
// the successful output file otherwise), then updates run.json atomically with
// the new step record and the supplied resume state.
func (s *Store) RecordStep(runID string, rec engine.StepRecord, art engine.StepArtifacts, state engine.ResumeState) error {
	if !validRunID(runID) {
		return fmt.Errorf("invalid run id %q", runID)
	}
	if rec.Index < 1 {
		return fmt.Errorf("invalid step index: %d", rec.Index)
	}
	if rec.ID == "" {
		return errors.New("step id must not be empty")
	}
	if rec.Attempt < 1 {
		return fmt.Errorf("invalid attempt number: %d", rec.Attempt)
	}

	root, dir, err := s.openRunForUpdate(runID)
	if err != nil {
		return err
	}
	defer root.Close()
	current, err := s.readStateAt(root, runID, dir)
	if err != nil {
		return err
	}

	promptFile, outputFile, rawFile, stderrFile := engine.ArtifactFilesForAttempt(rec.Index, rec.ID, rec.Attempt)
	if current.SaveOutput {
		files := []struct {
			name string
			data []byte
		}{
			{promptFile, art.Prompt},
			{outputFile, art.Output},
			{rawFile, art.Events},
			{stderrFile, art.Stderr},
		}
		for _, f := range files {
			if err := s.writeAtomic(root, dir, f.name, f.data); err != nil {
				return err
			}
		}
	} else {
		promptFile, rawFile, stderrFile = "", "", ""
		if rec.Status == engine.StatusSucceeded {
			if err := s.writeAtomic(root, dir, outputFile, art.Output); err != nil {
				return err
			}
		} else {
			outputFile = ""
		}
	}

	current.Steps = append(current.Steps, stepState{
		Index:        rec.Index,
		ID:           rec.ID,
		Type:         rec.Type,
		Status:       string(rec.Status),
		Attempts:     rec.Attempts,
		Attempt:      rec.Attempt,
		RetryAttempt: rec.RetryAttempt,
		LoopFrom:     rec.LoopFrom,
		LoopRound:    rec.LoopRound,
		FailureFrom:  rec.FailureFrom,
		FailureRound: rec.FailureRound,
		Agent:        rec.Agent,
		Model:        rec.Model,
		SessionID:    rec.SessionID,
		ExitCode:     rec.ExitCode,
		ToolErrors:   rec.ToolErrors,
		PromptFile:   promptFile,
		OutputFile:   outputFile,
		RawFile:      rawFile,
		StderrFile:   stderrFile,
		StartedAt:    formatTimestamp(rec.StartedAt),
		FinishedAt:   formatTimestamp(rec.FinishedAt),
		DurationMS:   rec.DurationMS,
		Error:        rec.Error,
	})
	current.Resume = resumeToDTO(state)
	current.UpdatedAt = formatTimestamp(s.currentTime())
	return s.writeState(root, dir, current)
}

// SaveState updates resume state and optional run options atomically.
func (s *Store) SaveState(runID string, state engine.ResumeState, saveOutput *bool, timeout *time.Duration, status engine.RunStatus) error {
	if !validRunID(runID) {
		return fmt.Errorf("invalid run id %q", runID)
	}
	root, dir, err := s.openRunForUpdate(runID)
	if err != nil {
		return err
	}
	defer root.Close()
	current, err := s.readStateAt(root, runID, dir)
	if err != nil {
		return err
	}
	if saveOutput != nil {
		current.SaveOutput = *saveOutput
	}
	if timeout != nil {
		current.Timeout = timeout.String()
	}
	if status != "" {
		current.Status = string(status)
	}
	if status == engine.StatusRunning {
		current.Error = ""
		current.FinishedAt = ""
		current.ResumeCount++
	}
	current.Resume = resumeToDTO(state)
	current.UpdatedAt = formatTimestamp(s.currentTime())
	return s.writeState(root, dir, current)
}

// FinishRun updates the final status, finished_at, error, and resume state,
// then releases the run lock.
func (s *Store) FinishRun(runID string, status engine.RunStatus, errMsg string, state engine.ResumeState) error {
	defer func() { _ = s.releaseLock(runID) }()
	if !validRunID(runID) {
		return fmt.Errorf("invalid run id %q", runID)
	}
	if status != engine.StatusSucceeded && status != engine.StatusFailed && status != engine.StatusWaitingHuman {
		return fmt.Errorf("invalid final run status: %q", status)
	}

	root, dir, err := s.openRunForUpdate(runID)
	if err != nil {
		return err
	}
	defer root.Close()
	current, err := s.readStateAt(root, runID, dir)
	if err != nil {
		return err
	}
	now := s.currentTime()
	current.Status = string(status)
	current.Error = errMsg
	if status == engine.StatusWaitingHuman {
		// A waiting run is not final: finished_at stays empty until it
		// succeeds or fails. The lock is still released by the deferred call.
		current.Error = ""
		current.FinishedAt = ""
	} else {
		current.FinishedAt = formatTimestamp(now)
	}
	current.UpdatedAt = formatTimestamp(now)
	current.Resume = resumeToDTO(state)
	return s.writeState(root, dir, current)
}

// LoadRun reads and converts run.json into a RunSnapshot without modifying
// any file.
func (s *Store) LoadRun(runID string) (engine.RunSnapshot, error) {
	if !validRunID(runID) {
		return engine.RunSnapshot{}, fmt.Errorf("invalid run id %q", runID)
	}
	state, _, err := s.readState(runID)
	if err != nil {
		return engine.RunSnapshot{}, err
	}
	return stateToSnapshot(state)
}

// LoadFlowSnapshot reads the bounded flow.yaml snapshot of a run.
func (s *Store) LoadFlowSnapshot(runID string) ([]byte, error) {
	if !validRunID(runID) {
		return nil, fmt.Errorf("invalid run id %q", runID)
	}
	root, _, err := s.openRunForUpdate(runID)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	data, err := readRegularAt(root, flowSnapsh, 1<<20)
	if err != nil {
		return nil, fmt.Errorf("run %q flow snapshot %s: %w", runID, flowSnapsh, err)
	}
	return data, nil
}

// ReadOutput reads a referenced step output file with bounded, regular-file
// only reads. The file name must be a single safe path component.
func (s *Store) ReadOutput(runID string, ref engine.OutputRef) ([]byte, error) {
	if !validRunID(runID) {
		return nil, fmt.Errorf("invalid run id %q", runID)
	}
	if err := validateOutputFileName(ref.File); err != nil {
		return nil, err
	}
	root, _, err := s.openRunForUpdate(runID)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	data, err := readRegularAt(root, ref.File, maxOutputBytes)
	if err != nil {
		return nil, fmt.Errorf("output file %s: %w", ref.File, err)
	}
	return data, nil
}

func validateOutputFileName(name string) error {
	if name == "" {
		return errors.New("output file name is empty")
	}
	if strings.ContainsAny(name, `/\`) || name == "." || name == ".." || strings.Contains(name, "..") {
		return fmt.Errorf("invalid output file name %q", name)
	}
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			continue
		}
		return fmt.Errorf("invalid output file name %q", name)
	}
	return nil
}

// ListRuns scans run directories and returns deterministic safe metadata
// sorted by run_id ascending. It never modifies files or cleans stale locks.
// A symlinked .alurai or .alurai/runs path is rejected fail-closed.
func (s *Store) ListRuns() ([]engine.RunSummary, error) {
	runsRoot, err := s.openRunsRoot(false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []engine.RunSummary{}, nil
		}
		return nil, fmt.Errorf("failed to list runs: %w", err)
	}
	defer runsRoot.Close()
	dir, err := runsRoot.Open(".")
	if err != nil {
		return nil, fmt.Errorf("failed to list runs: %w", err)
	}
	entries, err := dir.ReadDir(-1)
	closeErr := dir.Close()
	if err != nil {
		return nil, fmt.Errorf("failed to list runs: %w", err)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("failed to list runs: %w", closeErr)
	}
	summaries := make([]engine.RunSummary, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if !validRunID(name) {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 || !entry.IsDir() {
			continue
		}
		summaries = append(summaries, s.summarizeRun(name))
	}
	sort.Slice(summaries, func(i, j int) bool { return summaries[i].RunID < summaries[j].RunID })
	return summaries, nil
}

func (s *Store) summarizeRun(runID string) engine.RunSummary {
	summary := engine.RunSummary{RunID: runID, Resumable: false, Reason: "invalid_state"}
	state, _, err := s.readState(runID)
	if err != nil {
		return summary
	}
	if state.Version != 1 || state.RunID != runID {
		return summary
	}
	summary.FlowName = sanitizeMeta(state.FlowName)
	summary.Status = engine.RunStatus(sanitizeMeta(state.Status))
	summary.ParentSessionID = sanitizeMeta(state.ParentSessionID)
	summary.UpdatedAt = sanitizeMeta(state.UpdatedAt)
	if summary.UpdatedAt == "" {
		summary.UpdatedAt = sanitizeMeta(state.FinishedAt)
	}
	if summary.UpdatedAt == "" {
		summary.UpdatedAt = sanitizeMeta(state.StartedAt)
	}
	if len(state.Steps) > 0 {
		summary.LastStep = sanitizeMeta(state.Steps[len(state.Steps)-1].ID)
	}
	summary.Progress = summarizeProgress(state)
	if state.Resume.Version != 1 {
		return summary
	}
	switch engine.RunStatus(state.Status) {
	case engine.StatusRunning, engine.StatusInterrupted, engine.StatusFailed, engine.StatusWaitingHuman:
	default:
		if state.Status == string(engine.StatusSucceeded) {
			summary.Reason = "run_succeeded"
		}
		return summary
	}
	if locked, pid, _ := s.lockStatusPID(runID); locked {
		summary.Reason = "run_locked"
		summary.LockPID = pid
		return summary
	}
	summary.Resumable = true
	summary.Reason = ""
	return summary
}

func summarizeProgress(state runState) string {
	next := state.Resume.Next
	progress := fmt.Sprintf("steps=%d", len(state.Steps))
	switch next.Kind {
	case "step":
		if next.StepID != "" {
			progress += " next=" + sanitizeMeta(next.StepID)
		}
	case "complete":
		progress += " complete"
	case "human_gate":
		progress += " next=human_gate"
	case "route_limit", "failure_limit":
		progress += " " + sanitizeMeta(next.Kind)
	}
	if state.Input != "" {
		// Input content is intentionally never included in progress.
	}
	return progress
}

func sanitizeMeta(value string) string {
	var b strings.Builder
	for _, r := range value {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == 0x2028 || r == 0x2029:
			continue
		default:
			b.WriteRune(r)
		}
		if b.Len() >= 256 {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

func stateToSnapshot(state runState) (engine.RunSnapshot, error) {
	var snap engine.RunSnapshot
	if state.Version != 1 {
		return snap, fmt.Errorf("unsupported run.json version %d", state.Version)
	}
	timeout, err := time.ParseDuration(state.Timeout)
	if err != nil {
		if state.Timeout == "" {
			timeout = 0
		} else {
			return snap, fmt.Errorf("invalid timeout in run.json")
		}
	}
	snap.Meta = engine.RunMeta{
		FlowName:        state.FlowName,
		FlowPath:        state.FlowPath,
		Input:           state.Input,
		Timeout:         timeout,
		ParentSessionID: state.ParentSessionID,
		SaveOutput:      state.SaveOutput,
	}
	snap.Status = engine.RunStatus(state.Status)
	snap.Error = state.Error
	snap.ResumeCount = state.ResumeCount
	if state.StartedAt != "" {
		if t, err := time.Parse(time.RFC3339, state.StartedAt); err == nil {
			snap.StartedAt = t
		} else {
			return snap, fmt.Errorf("invalid started_at in run.json")
		}
	}
	if state.FinishedAt != "" {
		if t, err := time.Parse(time.RFC3339, state.FinishedAt); err == nil {
			snap.FinishedAt = t
		} else {
			return snap, fmt.Errorf("invalid finished_at in run.json")
		}
	}
	if state.UpdatedAt != "" {
		t, err := time.Parse(time.RFC3339, state.UpdatedAt)
		if err != nil {
			return snap, fmt.Errorf("invalid updated_at in run.json")
		}
		snap.UpdatedAt = t
	}
	snap.Steps = make([]engine.StepRecord, 0, len(state.Steps))
	for _, st := range state.Steps {
		rec, err := stepFromState(st)
		if err != nil {
			return snap, err
		}
		snap.Steps = append(snap.Steps, rec)
	}
	resume, err := resumeFromDTO(state.Resume)
	if err != nil {
		return snap, err
	}
	snap.Resume = resume
	return snap, nil
}

func stepFromState(st stepState) (engine.StepRecord, error) {
	rec := engine.StepRecord{
		Index:        st.Index,
		ID:           st.ID,
		Type:         st.Type,
		Status:       engine.RunStatus(st.Status),
		Attempts:     st.Attempts,
		Attempt:      st.Attempt,
		RetryAttempt: st.RetryAttempt,
		LoopFrom:     st.LoopFrom,
		LoopRound:    st.LoopRound,
		FailureFrom:  st.FailureFrom,
		FailureRound: st.FailureRound,
		Agent:        st.Agent,
		Model:        st.Model,
		SessionID:    st.SessionID,
		ExitCode:     st.ExitCode,
		ToolErrors:   st.ToolErrors,
		DurationMS:   st.DurationMS,
		Error:        st.Error,
	}
	if st.StartedAt != "" {
		t, err := time.Parse(time.RFC3339, st.StartedAt)
		if err != nil {
			return rec, fmt.Errorf("invalid step started_at in run.json")
		}
		rec.StartedAt = t
	}
	if st.FinishedAt != "" {
		t, err := time.Parse(time.RFC3339, st.FinishedAt)
		if err != nil {
			return rec, fmt.Errorf("invalid step finished_at in run.json")
		}
		rec.FinishedAt = t
	}
	return rec, nil
}

func (s *Store) readState(runID string) (runState, string, error) {
	var state runState
	if !validRunID(runID) {
		return state, "", fmt.Errorf("invalid run id %q", runID)
	}
	root, dir, err := s.openRunForUpdate(runID)
	if err != nil {
		return state, dir, err
	}
	defer root.Close()
	state, err = s.readStateAt(root, runID, dir)
	return state, dir, err
}

func (s *Store) readStateAt(root *os.Root, runID, dir string) (runState, error) {
	var state runState
	path := filepath.Join(dir, runFileName)
	data, err := readRegularAt(root, runFileName, maxRunJSONBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return state, fmt.Errorf("run %q not found (%s does not exist): %w", runID, path, err)
		}
		return state, fmt.Errorf("failed to read %s: %w", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&state); err != nil {
		return state, fmt.Errorf("invalid %s for run %q: %w", runFileName, runID, err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return state, fmt.Errorf("invalid %s for run %q: trailing content", runFileName, runID)
	}
	return state, nil
}

// writeState rewrites run.json atomically via a temp file in the same directory.
func (s *Store) writeState(root *os.Root, dir string, state runState) error {
	if state.Steps == nil {
		state.Steps = []stepState{}
	}
	if state.Resume.StepOutputs == nil {
		state.Resume.StepOutputs = map[string]outputRefDTO{}
	}
	if state.Resume.RouteCounters == nil {
		state.Resume.RouteCounters = map[string][]int{}
	}
	if state.Resume.FailureCounters == nil {
		state.Resume.FailureCounters = map[string]int{}
	}
	if state.Resume.Attempts == nil {
		state.Resume.Attempts = map[string]int{}
	}
	if state.Resume.Loop.Outcome == nil {
		state.Resume.Loop.Outcome = flowJSON{}
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to encode %s: %w", runFileName, err)
	}
	data = append(data, '\n')
	if len(data) > maxRunJSONBytes {
		return fmt.Errorf("failed to encode %s: state exceeds %d bytes", runFileName, maxRunJSONBytes)
	}
	return s.writeAtomic(root, dir, runFileName, data)
}

func (s *Store) writeAtomic(root *os.Root, dir, name string, data []byte) error {
	tmp, tmpName, err := s.createTempInRoot(root, dir, name)
	if err != nil {
		return fmt.Errorf("failed to create temporary file for %s: %w", name, err)
	}
	removeTmp := true
	defer func() {
		if removeTmp {
			_ = root.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to set permissions on %s: %w", name, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to write temporary file for %s: %w", name, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to sync temporary file for %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("failed to close temporary file for %s: %w", name, err)
	}
	if s.rename != nil {
		if err := s.rename(filepath.Join(dir, tmpName), filepath.Join(dir, name)); err != nil {
			return fmt.Errorf("failed to replace %s: %w", name, err)
		}
		removeTmp = false
		return nil
	}
	if err := root.Rename(tmpName, name); err != nil {
		return fmt.Errorf("failed to replace %s: %w", name, err)
	}
	removeTmp = false
	return nil
}

func (s *Store) createTempInRoot(root *os.Root, dir, name string) (*os.File, string, error) {
	pattern := "." + name + "-*.tmp"
	if s.createTemp != nil {
		f, err := s.createTemp(dir, pattern)
		if err != nil {
			return nil, "", err
		}
		return f, filepath.Base(f.Name()), nil
	}
	for attempt := 0; attempt < 16; attempt++ {
		var b [8]byte
		if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
			return nil, "", err
		}
		tmpName := fmt.Sprintf(".%s-%x.tmp", name, b)
		f, err := root.OpenFile(tmpName, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			return f, tmpName, nil
		}
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		return nil, "", err
	}
	return nil, "", errors.New("failed to create unique temporary file")
}

type nopWriteCloser struct {
	io.Writer
}

func (nopWriteCloser) Close() error { return nil }
