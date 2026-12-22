package filerun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alurai/internal/engine"
)

func TestRecordStepAttemptFilesAndAdditiveFields(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 30, 45, 0, time.UTC)
	store, _ := fixedStore(t, now)
	rawFlow := []byte("# raw snapshot comment\nname: loop-feature\nsteps: []\n")
	runID := mustCreate(t, store, engine.RunMeta{
		FlowName:   "loop-feature",
		FlowPath:   "flow.yaml",
		FlowYAML:   rawFlow,
		SaveOutput: true,
	})
	dir := store.runDir(runID)

	rec1 := engine.StepRecord{
		Index:      2,
		ID:         "implement",
		Type:       "agent",
		Status:     engine.StatusSucceeded,
		Attempts:   1,
		Attempt:    1,
		LoopFrom:   "",
		LoopRound:  0,
		StartedAt:  now,
		FinishedAt: now.Add(time.Second),
		DurationMS: 1000,
	}
	art1 := engine.StepArtifacts{
		Prompt: []byte("attempt-1-prompt"),
		Output: []byte("attempt-1-output"),
		Events: []byte("attempt-1-events"),
		Stderr: []byte("attempt-1-stderr"),
	}
	if err := store.RecordStep(runID, rec1, art1, testResumeState()); err != nil {
		t.Fatalf("RecordStep attempt 1: %v", err)
	}

	rec2 := engine.StepRecord{
		Index:        2,
		ID:           "implement",
		Type:         "agent",
		Status:       engine.StatusSucceeded,
		Attempts:     1,
		Attempt:      2,
		RetryAttempt: 2,
		LoopFrom:     "qa",
		LoopRound:    1,
		FailureFrom:  "security",
		FailureRound: 1,
		StartedAt:    now.Add(2 * time.Second),
		FinishedAt:   now.Add(3 * time.Second),
		DurationMS:   1000,
	}
	art2 := engine.StepArtifacts{
		Prompt: []byte("attempt-2-prompt"),
		Output: []byte("attempt-2-output"),
		Events: []byte("attempt-2-events"),
		Stderr: []byte("attempt-2-stderr"),
	}
	if err := store.RecordStep(runID, rec2, art2, testResumeState()); err != nil {
		t.Fatalf("RecordStep attempt 2: %v", err)
	}

	// Attempt 1 keeps the original unsuffixed names; attempt 2 uses the
	// attempt-2 suffix and does not overwrite attempt 1.
	wantFiles := map[string]string{
		"02_implement.prompt.txt":              "attempt-1-prompt",
		"02_implement.output.txt":              "attempt-1-output",
		"02_implement.events.ndjson":           "attempt-1-events",
		"02_implement.stderr.txt":              "attempt-1-stderr",
		"02_implement.attempt-2.prompt.txt":    "attempt-2-prompt",
		"02_implement.attempt-2.output.txt":    "attempt-2-output",
		"02_implement.attempt-2.events.ndjson": "attempt-2-events",
		"02_implement.attempt-2.stderr.txt":    "attempt-2-stderr",
	}
	for name, want := range wantFiles {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Errorf("artifact %s missing: %v", name, err)
			continue
		}
		if string(got) != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}

	st := readStateFile(t, dir)
	if st.Version != 1 {
		t.Errorf("version = %d, want 1", st.Version)
	}
	if len(st.Steps) != 2 {
		t.Fatalf("steps = %d, want 2 (one per attempt)", len(st.Steps))
	}
	s1, s2 := st.Steps[0], st.Steps[1]
	if s1.Attempt != 1 || s1.LoopFrom != "" || s1.LoopRound != 0 || s1.Attempts != 1 {
		t.Errorf("attempt 1 fields = attempt %d loop %q/%d attempts %d", s1.Attempt, s1.LoopFrom, s1.LoopRound, s1.Attempts)
	}
	if s2.Attempt != 2 || s2.LoopFrom != "qa" || s2.LoopRound != 1 || s2.Attempts != 1 {
		t.Errorf("attempt 2 fields = attempt %d loop %q/%d attempts %d", s2.Attempt, s2.LoopFrom, s2.LoopRound, s2.Attempts)
	}
	if s1.RetryAttempt != 0 || s1.FailureFrom != "" || s1.FailureRound != 0 {
		t.Errorf("attempt 1 additive failure/retry fields = %+v", s1)
	}
	if s2.RetryAttempt != 2 || s2.FailureFrom != "security" || s2.FailureRound != 1 {
		t.Errorf("attempt 2 additive failure/retry fields = %+v", s2)
	}
	if s1.Index != 2 || s2.Index != 2 || s1.ID != "implement" || s2.ID != "implement" {
		t.Errorf("index/id mismatch: %+v / %+v", s1, s2)
	}
	if s1.PromptFile != "02_implement.prompt.txt" || s1.OutputFile != "02_implement.output.txt" ||
		s1.RawFile != "02_implement.events.ndjson" || s1.StderrFile != "02_implement.stderr.txt" {
		t.Errorf("attempt 1 file paths = %+v", s1)
	}
	if s2.PromptFile != "02_implement.attempt-2.prompt.txt" || s2.OutputFile != "02_implement.attempt-2.output.txt" ||
		s2.RawFile != "02_implement.attempt-2.events.ndjson" || s2.StderrFile != "02_implement.attempt-2.stderr.txt" {
		t.Errorf("attempt 2 file paths = %+v", s2)
	}

	snapshot, err := os.ReadFile(filepath.Join(dir, "flow.yaml"))
	if err != nil {
		t.Fatalf("read flow.yaml: %v", err)
	}
	if string(snapshot) != string(rawFlow) {
		t.Errorf("flow.yaml snapshot = %q, want raw %q", snapshot, rawFlow)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".run-") {
			t.Errorf("temporary file left behind: %s", e.Name())
		}
	}
}

func TestRecordStepZeroAttemptKeepsLegacyNames(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 30, 45, 0, time.UTC)
	store, _ := fixedStore(t, now)
	runID := mustCreate(t, store, engine.RunMeta{FlowName: "legacy-record", FlowYAML: []byte("x"), SaveOutput: true})
	dir := store.runDir(runID)
	rec := engine.StepRecord{
		Index:      1,
		ID:         "plan",
		Type:       "agent",
		Status:     engine.StatusSucceeded,
		Attempts:   1,
		Attempt:    1,
		StartedAt:  now,
		FinishedAt: now.Add(time.Second),
		DurationMS: 1000,
	}
	if err := store.RecordStep(runID, rec, engine.StepArtifacts{Prompt: []byte("p"), Output: []byte("o")}, testResumeState()); err != nil {
		t.Fatalf("RecordStep: %v", err)
	}
	for _, name := range []string{"01_plan.prompt.txt", "01_plan.output.txt", "01_plan.events.ndjson", "01_plan.stderr.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("legacy artifact %s missing: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "01_plan.attempt-0.prompt.txt")); !os.IsNotExist(err) {
		t.Errorf("attempt-0 suffix must not be used: %v", err)
	}
	st := readStateFile(t, dir)
	if len(st.Steps) != 1 || st.Steps[0].Attempt != 1 || st.Steps[0].LoopFrom != "" || st.Steps[0].LoopRound != 0 {
		t.Errorf("zero-attempt record = %+v", st.Steps)
	}
}

func TestRunFilesUseOwnerOnlyPermissions(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 30, 45, 0, time.UTC)
	store, root := fixedStore(t, now)
	runID := mustCreate(t, store, engine.RunMeta{FlowName: "secure-perms", FlowYAML: []byte("name: secure\n"), SaveOutput: true})
	dir := store.runDir(runID)

	rec := engine.StepRecord{
		Index:      1,
		ID:         "plan",
		Type:       "agent",
		Status:     engine.StatusSucceeded,
		Attempts:   1,
		Attempt:    1,
		StartedAt:  now,
		FinishedAt: now.Add(time.Second),
		DurationMS: 1000,
	}
	if err := store.RecordStep(runID, rec, engine.StepArtifacts{Prompt: []byte("p"), Output: []byte("o")}, testResumeState()); err != nil {
		t.Fatalf("RecordStep: %v", err)
	}
	logFile, err := store.OpenLog(runID)
	if err != nil {
		t.Fatalf("OpenLog: %v", err)
	}
	if _, err := logFile.Write([]byte("{}\n")); err != nil {
		t.Fatalf("write log: %v", err)
	}
	if err := logFile.Close(); err != nil {
		t.Fatalf("close log: %v", err)
	}

	checkNoGroupOther := func(name, path string, wantOwner os.FileMode) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		if perm := info.Mode().Perm(); perm&0o077 != 0 || perm&wantOwner != wantOwner {
			t.Errorf("%s mode = %04o, want owner-only %04o", name, perm, wantOwner)
		}
	}
	checkNoGroupOther("runs dir", filepath.Join(root, ".alurai", "runs"), 0o700)
	checkNoGroupOther("run dir", dir, 0o700)
	for _, name := range []string{
		"flow.yaml",
		"lock",
		"run.json",
		"alurai.log.jsonl",
		"01_plan.prompt.txt",
		"01_plan.output.txt",
		"01_plan.events.ndjson",
		"01_plan.stderr.txt",
	} {
		checkNoGroupOther(name, filepath.Join(dir, name), 0o600)
	}
}
