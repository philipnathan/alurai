package filerun

import (
	"crypto/rand"
	"fmt"
	"io"
	"time"

	"alurai/internal/engine"
)

// EphemeralStore implements engine.RunStore without writing anything to disk.
// It is used when the run artifacts are not requested (-save-output=false):
// the engine still gets a run ID, a discard log writer, and no-op step/run
// recording, so the deterministic execution and report stay unchanged.
type EphemeralStore struct {
	now  func() time.Time
	rand io.Reader
}

var _ engine.RunStore = (*EphemeralStore)(nil)

// NewEphemeral creates a no-persistence RunStore.
func NewEphemeral() *EphemeralStore {
	return &EphemeralStore{now: time.Now, rand: rand.Reader}
}

func (s *EphemeralStore) currentTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// CreateRun returns a fresh run ID without creating a directory.
func (s *EphemeralStore) CreateRun(engine.RunMeta) (string, error) {
	r := s.rand
	if r == nil {
		r = rand.Reader
	}
	return newRunID(s.currentTime(), r)
}

// OpenLog returns a writer that discards everything.
func (s *EphemeralStore) OpenLog(string) (io.WriteCloser, error) {
	return nopWriteCloser{Writer: io.Discard}, nil
}

// RecordStep intentionally does nothing.
func (s *EphemeralStore) RecordStep(string, engine.StepRecord, engine.StepArtifacts) error {
	return nil
}

// FinishRun validates the final status and persists nothing.
func (s *EphemeralStore) FinishRun(_ string, status engine.RunStatus, _ string) error {
	if status != engine.StatusSucceeded && status != engine.StatusFailed {
		return fmt.Errorf("invalid final run status: %q", status)
	}
	return nil
}

type nopWriteCloser struct {
	io.Writer
}

func (nopWriteCloser) Close() error { return nil }
