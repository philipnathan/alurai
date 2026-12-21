package filerun

import (
	"bytes"
	"regexp"
	"testing"
	"time"

	"alurai/internal/engine"
)

func TestEphemeralStoreWritesNothing(t *testing.T) {
	fixed := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	store := &EphemeralStore{now: func() time.Time { return fixed }, rand: bytes.NewReader([]byte{0xa1, 0xb2, 0xc3, 0xd4})}

	runID, err := store.CreateRun(engine.RunMeta{FlowName: "x", FlowYAML: []byte("name: x")})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if runID != "20261221T090000Z-a1b2c3d4" {
		t.Errorf("runID = %q", runID)
	}
	if !regexp.MustCompile(`^\d{8}T\d{6}Z-[0-9a-f]{8}$`).MatchString(runID) {
		t.Errorf("runID format = %q", runID)
	}

	logFile, err := store.OpenLog(runID)
	if err != nil {
		t.Fatalf("OpenLog: %v", err)
	}
	if n, err := logFile.Write([]byte("discarded")); err != nil || n != len("discarded") {
		t.Errorf("Write = %d, %v", n, err)
	}
	if err := logFile.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}

	if err := store.RecordStep(runID, engine.StepRecord{Index: 1, ID: "plan"}, engine.StepArtifacts{Prompt: []byte("p")}); err != nil {
		t.Errorf("RecordStep: %v", err)
	}
	if err := store.FinishRun(runID, engine.StatusSucceeded, ""); err != nil {
		t.Errorf("FinishRun: %v", err)
	}
	if err := store.FinishRun(runID, engine.StatusRunning, ""); err == nil {
		t.Errorf("FinishRun with non-final status must fail")
	}
}
