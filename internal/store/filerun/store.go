// Package filerun implements engine.RunStore backed by files under
// <root>/.alurai/runs/<run-id>/.
package filerun

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"alurai/internal/engine"
)

const (
	runFileName = "run.json"
	flowSnapsh  = "flow.yaml"
	logFileName = "alurai.log.jsonl"

	maxRunIDAttempts = 16
)

// Store stores run artifacts as files under rootDir/.alurai/runs.
type Store struct {
	root string
	now  func() time.Time
	rand io.Reader
}

var _ engine.RunStore = (*Store)(nil)

// New creates a Store rooted at the project root rootDir.
func New(rootDir string) *Store {
	return &Store{
		root: rootDir,
		now:  time.Now,
		rand: rand.Reader,
	}
}

// run.json v1.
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
	return t.UTC().Format(time.RFC3339)
}

// CreateRun creates a new run directory (guaranteed not to overwrite an
// existing one), writes the flow.yaml snapshot, and writes the initial run.json
// with status running.
func (s *Store) CreateRun(meta engine.RunMeta) (string, error) {
	if err := os.MkdirAll(s.runsDir(), 0o700); err != nil {
		return "", fmt.Errorf("failed to create runs directory: %w", err)
	}

	now := s.currentTime()
	var runID, dir string
	created := false
	for attempt := 0; attempt < maxRunIDAttempts; attempt++ {
		id, err := newRunID(now, s.rand)
		if err != nil {
			return "", err
		}
		d := s.runDir(id)
		err = os.Mkdir(d, 0o700)
		if err == nil {
			runID, dir, created = id, d, true
			break
		}
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		return "", fmt.Errorf("failed to create run directory: %w", err)
	}
	if !created {
		return "", fmt.Errorf("failed to create a unique run directory after %d attempts", maxRunIDAttempts)
	}

	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(dir)
		}
	}()

	snapshotPath := filepath.Join(dir, flowSnapsh)
	if err := os.WriteFile(snapshotPath, meta.FlowYAML, 0o600); err != nil {
		return "", fmt.Errorf("failed to write snapshot %s: %w", flowSnapsh, err)
	}

	state := runState{
		Version:   1,
		RunID:     runID,
		FlowName:  meta.FlowName,
		FlowPath:  meta.FlowPath,
		Input:     meta.Input,
		Status:    string(engine.StatusRunning),
		StartedAt: formatTimestamp(now),
		Steps:     []stepState{},
	}
	if err := s.writeState(dir, state); err != nil {
		return "", err
	}

	cleanup = false
	return runID, nil
}

// OpenLog creates/opens alurai.log.jsonl in the run directory (append/create mode).
func (s *Store) OpenLog(runID string) (io.WriteCloser, error) {
	dir := s.runDir(runID)
	info, err := os.Stat(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("run directory %q not found", runID)
		}
		return nil, fmt.Errorf("failed to check run directory %q: %w", runID, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("run path %q is not a directory", runID)
	}
	f, err := os.OpenFile(filepath.Join(dir, logFileName), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("failed to open %s: %w", logFileName, err)
	}
	return f, nil
}

// RecordStep writes the four step artifact files, then updates run.json
// atomically.
func (s *Store) RecordStep(runID string, rec engine.StepRecord, art engine.StepArtifacts) error {
	if rec.Index < 1 {
		return fmt.Errorf("invalid step index: %d", rec.Index)
	}
	if rec.ID == "" {
		return errors.New("step id must not be empty")
	}

	state, dir, err := s.readState(runID)
	if err != nil {
		return err
	}

	promptFile, outputFile, rawFile, stderrFile := engine.ArtifactFilesForAttempt(rec.Index, rec.ID, rec.Attempt)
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
		if err := os.WriteFile(filepath.Join(dir, f.name), f.data, 0o600); err != nil {
			return fmt.Errorf("failed to write artifact %s: %w", f.name, err)
		}
	}

	state.Steps = append(state.Steps, stepState{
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
	return s.writeState(dir, state)
}

// FinishRun updates the final status, finished_at, and error in run.json atomically.
func (s *Store) FinishRun(runID string, status engine.RunStatus, errMsg string) error {
	if status != engine.StatusSucceeded && status != engine.StatusFailed {
		return fmt.Errorf("invalid final run status: %q", status)
	}

	state, dir, err := s.readState(runID)
	if err != nil {
		return err
	}
	state.Status = string(status)
	state.Error = errMsg
	state.FinishedAt = formatTimestamp(s.currentTime())
	return s.writeState(dir, state)
}

func (s *Store) readState(runID string) (runState, string, error) {
	dir := s.runDir(runID)
	var state runState
	path := filepath.Join(dir, runFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return state, dir, fmt.Errorf("run %q not found (%s does not exist): %w", runID, path, err)
		}
		return state, dir, fmt.Errorf("failed to read %s: %w", path, err)
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return state, dir, fmt.Errorf("invalid %s for run %q: %w", runFileName, runID, err)
	}
	return state, dir, nil
}

// writeState rewrites run.json atomically: write a temporary file in the same
// directory, sync it, then rename over the old file.
func (s *Store) writeState(dir string, state runState) error {
	if state.Steps == nil {
		state.Steps = []stepState{}
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to encode %s: %w", runFileName, err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".run-*.json.tmp")
	if err != nil {
		return fmt.Errorf("failed to create temporary %s file: %w", runFileName, err)
	}
	tmpName := tmp.Name()
	removeTmp := true
	defer func() {
		if removeTmp {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to write temporary %s file: %w", runFileName, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to sync temporary %s file: %w", runFileName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("failed to close temporary %s file: %w", runFileName, err)
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return fmt.Errorf("failed to set permissions on %s: %w", runFileName, err)
	}
	if err := os.Rename(tmpName, filepath.Join(dir, runFileName)); err != nil {
		return fmt.Errorf("failed to replace %s: %w", runFileName, err)
	}
	removeTmp = false
	return nil
}
