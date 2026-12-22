package filerun

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"alurai/internal/engine"
	"alurai/internal/flow"
)

var runIDTestPattern = regexp.MustCompile(`^\d{8}T\d{6}Z-[0-9a-f]{8}$`)

func fixedStore(t *testing.T, now time.Time) (*Store, string) {
	t.Helper()
	root := t.TempDir()
	s := New(root)
	s.now = func() time.Time { return now }
	s.rand = bytes.NewReader([]byte{0xa1, 0xb2, 0xc3, 0xd4})
	return s, root
}

func testResumeState() engine.ResumeState {
	return engine.ResumeState{
		Version:         1,
		Next:            engine.NextAction{Kind: "complete"},
		StepOutputs:     map[string]engine.OutputRef{},
		Loop:            flow.LoopContext{Outcome: flow.JSONObject{}},
		RouteCounters:   map[string][]int{},
		FailureCounters: map[string]int{},
		Attempts:        map[string]int{},
	}
}

func mustCreate(t *testing.T, s *Store, meta engine.RunMeta) string {
	t.Helper()
	id, err := s.CreateRun(meta, testResumeState())
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	return id
}

func readStateFile(t *testing.T, dir string) runState {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		t.Fatalf("read run.json: %v", err)
	}
	var st runState
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatalf("run.json is not valid JSON: %v\n%s", err, data)
	}
	return st
}

func TestFormatRunID(t *testing.T) {
	loc := time.FixedZone("WIB", 7*3600)
	// 19:30:45 WIB = 12:30:45 UTC.
	now := time.Date(2026, 12, 20, 19, 30, 45, 0, loc)
	got := formatRunID(now, []byte{0xa1, 0xb2, 0xc3, 0xd4})
	want := "20261220T123045Z-a1b2c3d4"
	if got != want {
		t.Errorf("formatRunID = %q, want %q", got, want)
	}
	if !runIDTestPattern.MatchString(got) {
		t.Errorf("formatRunID %q does not match the pattern", got)
	}
}

func TestCreateRun(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 30, 45, 0, time.UTC)
	store, root := fixedStore(t, now)
	meta := engine.RunMeta{
		FlowName: "ecommerce-feature",
		FlowPath: ".alurai/flow.yaml",
		FlowYAML: []byte("name: ecommerce-feature\nsteps: []\n"),
		Input:    "shopping cart feature",
	}

	runID, err := store.CreateRun(meta, testResumeState())
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if runID != "20261220T123045Z-a1b2c3d4" {
		t.Errorf("runID = %q", runID)
	}

	dir := filepath.Join(root, ".alurai", "runs", runID)
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("run directory not created: %v", err)
	}

	snapshot, err := os.ReadFile(filepath.Join(dir, "flow.yaml"))
	if err != nil {
		t.Fatalf("read flow.yaml: %v", err)
	}
	if string(snapshot) != string(meta.FlowYAML) {
		t.Errorf("flow.yaml snapshot = %q", snapshot)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		t.Fatalf("read run.json: %v", err)
	}
	var generic map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatalf("run.json is not valid: %v", err)
	}
	if steps, ok := generic["steps"].([]any); !ok || len(steps) != 0 {
		t.Errorf("initial steps must be an empty array, got %v", generic["steps"])
	}

	st := readStateFile(t, dir)
	if st.Version != 1 {
		t.Errorf("version = %d", st.Version)
	}
	if st.RunID != runID {
		t.Errorf("run_id = %q", st.RunID)
	}
	if st.FlowName != meta.FlowName {
		t.Errorf("flow_name = %q", st.FlowName)
	}
	if st.FlowPath != meta.FlowPath {
		t.Errorf("flow_path = %q", st.FlowPath)
	}
	if st.Input != meta.Input {
		t.Errorf("input = %q", st.Input)
	}
	if st.Status != string(engine.StatusRunning) {
		t.Errorf("status = %q", st.Status)
	}
	if st.StartedAt != "2026-12-20T12:30:45Z" {
		t.Errorf("started_at = %q", st.StartedAt)
	}
	if _, err := time.Parse(time.RFC3339, st.StartedAt); err != nil {
		t.Errorf("started_at is not RFC3339: %v", err)
	}
	if st.FinishedAt != "" {
		t.Errorf("finished_at = %q, want empty", st.FinishedAt)
	}
	if st.Error != "" {
		t.Errorf("error = %q, want empty", st.Error)
	}
}

func TestCreateRunUniqueIDs(t *testing.T) {
	store := New(t.TempDir())
	meta := engine.RunMeta{FlowName: "f", FlowYAML: []byte("x")}

	id1, err := store.CreateRun(meta, testResumeState())
	if err != nil {
		t.Fatalf("first CreateRun: %v", err)
	}
	id2, err := store.CreateRun(meta, testResumeState())
	if err != nil {
		t.Fatalf("second CreateRun: %v", err)
	}
	if id1 == id2 {
		t.Fatalf("run IDs are not unique: %q", id1)
	}
	for _, id := range []string{id1, id2} {
		if !runIDTestPattern.MatchString(id) {
			t.Errorf("invalid run ID format: %q", id)
		}
		if info, err := os.Stat(store.runDir(id)); err != nil || !info.IsDir() {
			t.Errorf("run directory %q does not exist: %v", id, err)
		}
	}
}

func TestCreateRunRetriesWhenFolderExists(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 30, 45, 0, time.UTC)
	root := t.TempDir()
	store := New(root)
	store.now = func() time.Time { return now }

	existing := store.runDir("20261220T123045Z-00000000")
	if err := os.MkdirAll(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(existing, "old-owner.txt")
	if err := os.WriteFile(marker, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Every attempt produces the same id and collides.
	store.rand = bytes.NewReader(make([]byte, 4*maxRunIDAttempts))
	if _, err := store.CreateRun(engine.RunMeta{FlowName: "f"}, testResumeState()); err == nil {
		t.Fatal("CreateRun must fail after all attempts collide")
	} else if !strings.Contains(err.Error(), "attempts") {
		t.Errorf("error does not mention attempts: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("old run directory was deleted: %v", err)
	}

	// First attempt collides; second attempt gets a unique id.
	store.rand = bytes.NewReader([]byte{0, 0, 0, 0, 1, 2, 3, 4})
	id, err := store.CreateRun(engine.RunMeta{FlowName: "f"}, testResumeState())
	if err != nil {
		t.Fatalf("CreateRun retry: %v", err)
	}
	if id != "20261220T123045Z-01020304" {
		t.Errorf("runID = %q, want 20261220T123045Z-01020304", id)
	}
	if _, err := os.Stat(filepath.Join(store.runDir(id), "run.json")); err != nil {
		t.Errorf("run.json was not created: %v", err)
	}
}

func TestOpenLog(t *testing.T) {
	store := New(t.TempDir())
	runID := mustCreate(t, store, engine.RunMeta{FlowName: "f", FlowYAML: []byte("x"), SaveOutput: true})
	logPath := filepath.Join(store.runDir(runID), "alurai.log.jsonl")

	w, err := store.OpenLog(runID)
	if err != nil {
		t.Fatalf("OpenLog: %v", err)
	}
	if _, err := w.Write([]byte("line one\n")); err != nil {
		t.Fatalf("write log: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close log: %v", err)
	}

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if string(data) != "line one\n" {
		t.Errorf("log content = %q", data)
	}

	// The next OpenLog opens in append mode.
	w2, err := store.OpenLog(runID)
	if err != nil {
		t.Fatalf("second OpenLog: %v", err)
	}
	if _, err := w2.Write([]byte("line two\n")); err != nil {
		t.Fatal(err)
	}
	if err := w2.Close(); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "line one\nline two\n" {
		t.Errorf("log content after append = %q", data)
	}

	if _, err := store.OpenLog("does-not-exist"); err == nil {
		t.Error("OpenLog for a missing run must return an error")
	}
}

func TestRecordStepWritesArtifactsAndState(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 30, 45, 0, time.UTC)
	store, _ := fixedStore(t, now)
	runID := mustCreate(t, store, engine.RunMeta{FlowName: "feature", FlowYAML: []byte("x"), SaveOutput: true})
	dir := store.runDir(runID)

	rec1 := engine.StepRecord{
		Index:      1,
		ID:         "plan",
		Type:       "agent",
		Status:     engine.StatusSucceeded,
		Attempts:   1,
		Attempt:    1,
		Agent:      "build",
		Model:      "opencode-go/deepseek-v4.1-flash",
		SessionID:  "ses_abc",
		ExitCode:   0,
		ToolErrors: 1,
		StartedAt:  now,
		FinishedAt: now.Add(1234 * time.Millisecond),
		DurationMS: 1234,
		Error:      "",
	}
	art1 := engine.StepArtifacts{
		Prompt: []byte("plan prompt"),
		Output: []byte("plan output"),
		Events: []byte(`{"type":"text"}` + "\n"),
		Stderr: []byte("plan stderr"),
	}
	if err := store.RecordStep(runID, rec1, art1, testResumeState()); err != nil {
		t.Fatalf("first RecordStep: %v", err)
	}

	files := map[string]string{
		"01_plan.prompt.txt":    "plan prompt",
		"01_plan.output.txt":    "plan output",
		"01_plan.events.ndjson": "{\"type\":\"text\"}\n",
		"01_plan.stderr.txt":    "plan stderr",
	}
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Errorf("artifact file %s is missing: %v", name, err)
			continue
		}
		if string(got) != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}

	st := readStateFile(t, dir)
	if st.Status != string(engine.StatusRunning) {
		t.Errorf("status after RecordStep = %q, must remain running", st.Status)
	}
	if len(st.Steps) != 1 {
		t.Fatalf("step count in run.json = %d, want 1", len(st.Steps))
	}
	got := st.Steps[0]
	want := stepState{
		Index:      1,
		ID:         "plan",
		Type:       "agent",
		Status:     "succeeded",
		Attempts:   1,
		Attempt:    1,
		Agent:      "build",
		Model:      "opencode-go/deepseek-v4.1-flash",
		SessionID:  "ses_abc",
		ExitCode:   0,
		ToolErrors: 1,
		PromptFile: "01_plan.prompt.txt",
		OutputFile: "01_plan.output.txt",
		RawFile:    "01_plan.events.ndjson",
		StderrFile: "01_plan.stderr.txt",
		StartedAt:  "2026-12-20T12:30:45Z",
		FinishedAt: "2026-12-20T12:30:46Z",
		DurationMS: 1234,
		Error:      "",
	}
	if got != want {
		t.Errorf("step record = %+v\nwant        = %+v", got, want)
	}

	// A second (failed) step adds 02_* files and a new entry.
	rec2 := engine.StepRecord{
		Index:      2,
		ID:         "implement",
		Type:       "agent",
		Status:     engine.StatusFailed,
		Attempts:   1,
		Attempt:    1,
		ExitCode:   1,
		StartedAt:  now.Add(2 * time.Second),
		FinishedAt: now.Add(3 * time.Second),
		DurationMS: 1000,
		Error:      "opencode exited with code 1",
	}
	art2 := engine.StepArtifacts{Prompt: []byte("p2"), Output: []byte(""), Events: []byte("raw2"), Stderr: []byte("err2")}
	if err := store.RecordStep(runID, rec2, art2, testResumeState()); err != nil {
		t.Fatalf("second RecordStep: %v", err)
	}
	for _, name := range []string{"02_implement.prompt.txt", "02_implement.output.txt", "02_implement.events.ndjson", "02_implement.stderr.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("file %s is missing: %v", name, err)
		}
	}
	st = readStateFile(t, dir)
	if len(st.Steps) != 2 {
		t.Fatalf("step count = %d, want 2", len(st.Steps))
	}
	if st.Steps[1].Status != "failed" || st.Steps[1].Error == "" || st.Steps[1].RawFile != "02_implement.events.ndjson" {
		t.Errorf("second step mismatch: %+v", st.Steps[1])
	}

	// Argument validation.
	if err := store.RecordStep(runID, engine.StepRecord{Index: 0, ID: "x"}, engine.StepArtifacts{}, testResumeState()); err == nil {
		t.Error("RecordStep with index 0 must return an error")
	}
	if err := store.RecordStep(runID, engine.StepRecord{Index: 3}, engine.StepArtifacts{}, testResumeState()); err == nil {
		t.Error("RecordStep with an empty id must return an error")
	}
	if err := store.RecordStep("does-not-exist", rec1, art1, testResumeState()); err == nil {
		t.Error("RecordStep for a missing run must return an error")
	}

	// No temporary files may be left behind.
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

func TestFinishRun(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 30, 45, 0, time.UTC)
	store, _ := fixedStore(t, now)
	clock := now
	store.now = func() time.Time { return clock }
	runID := mustCreate(t, store, engine.RunMeta{FlowName: "feature", FlowYAML: []byte("x"), SaveOutput: true})
	dir := store.runDir(runID)

	rec := engine.StepRecord{
		Index:      1,
		ID:         "plan",
		Type:       "agent",
		Status:     engine.StatusFailed,
		Attempts:   1,
		Attempt:    1,
		StartedAt:  now,
		FinishedAt: now.Add(time.Second),
		DurationMS: 1000,
		Error:      "boom",
	}
	if err := store.RecordStep(runID, rec, engine.StepArtifacts{}, testResumeState()); err != nil {
		t.Fatal(err)
	}

	clock = now.Add(5 * time.Second)
	if err := store.FinishRun(runID, engine.StatusFailed, `step #1 "plan": boom`, testResumeState()); err != nil {
		t.Fatalf("FinishRun: %v", err)
	}
	st := readStateFile(t, dir)
	if st.Status != "failed" {
		t.Errorf("status = %q, want failed", st.Status)
	}
	if st.Error != `step #1 "plan": boom` {
		t.Errorf("error = %q", st.Error)
	}
	if st.FinishedAt != "2026-12-20T12:30:50Z" {
		t.Errorf("finished_at = %q", st.FinishedAt)
	}
	if _, err := time.Parse(time.RFC3339, st.FinishedAt); err != nil {
		t.Errorf("finished_at is not RFC3339: %v", err)
	}
	if len(st.Steps) != 1 {
		t.Errorf("steps lost after FinishRun: %+v", st.Steps)
	}

	// Success status and empty error.
	clock = now.Add(time.Minute)
	store.rand = bytes.NewReader([]byte{5, 6, 7, 8})
	runID2 := mustCreate(t, store, engine.RunMeta{FlowName: "second", SaveOutput: true})
	clock = now.Add(2 * time.Minute)
	if err := store.FinishRun(runID2, engine.StatusSucceeded, "old message", testResumeState()); err != nil {
		t.Fatalf("FinishRun success: %v", err)
	}
	st2 := readStateFile(t, store.runDir(runID2))
	if st2.Status != "succeeded" || st2.Error != "old message" {
		t.Errorf("status/error = %q/%q", st2.Status, st2.Error)
	}
	if st2.FinishedAt != "2026-12-20T12:32:45Z" {
		t.Errorf("second run finished_at = %q", st2.FinishedAt)
	}
	if err := store.FinishRun(runID2, engine.StatusSucceeded, "", testResumeState()); err != nil {
		t.Fatal(err)
	}
	st2 = readStateFile(t, store.runDir(runID2))
	if st2.Status != "succeeded" || st2.Error != "" {
		t.Errorf("status/error = %q/%q", st2.Status, st2.Error)
	}

	if err := store.FinishRun(runID2, engine.StatusRunning, "", testResumeState()); err == nil {
		t.Error("FinishRun with running status must return an error")
	}
	if err := store.FinishRun("does-not-exist", engine.StatusFailed, "x", testResumeState()); err == nil {
		t.Error("FinishRun for a missing run must return an error")
	}
}

func TestRunJSONValidThroughLifecycle(t *testing.T) {
	store := New(t.TempDir())
	runID := mustCreate(t, store, engine.RunMeta{FlowName: "lifecycle", FlowPath: "f.yaml", FlowYAML: []byte("name: lifecycle"), SaveOutput: true})
	dir := store.runDir(runID)

	check := func(stage string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, "run.json"))
		if err != nil {
			t.Fatalf("%s: read run.json: %v", stage, err)
		}
		var v any
		if err := json.Unmarshal(data, &v); err != nil {
			t.Fatalf("%s: run.json is not valid JSON: %v", stage, err)
		}
		if !bytes.HasSuffix(data, []byte("\n")) {
			t.Errorf("%s: run.json does not end with a newline", stage)
		}
	}
	check("create")

	for i := 1; i <= 3; i++ {
		rec := engine.StepRecord{
			Index:      i,
			ID:         "step_" + string(rune('a'+i-1)),
			Type:       "agent",
			Status:     engine.StatusSucceeded,
			Attempts:   1,
			Attempt:    1,
			StartedAt:  time.Now(),
			FinishedAt: time.Now(),
		}
		if err := store.RecordStep(runID, rec, engine.StepArtifacts{Prompt: []byte("p"), Output: []byte("o")}, testResumeState()); err != nil {
			t.Fatalf("RecordStep %d: %v", i, err)
		}
		check("record")
	}
	if err := store.FinishRun(runID, engine.StatusSucceeded, "", testResumeState()); err != nil {
		t.Fatal(err)
	}
	check("finish")

	st := readStateFile(t, dir)
	if len(st.Steps) != 3 {
		t.Fatalf("step count = %d, want 3", len(st.Steps))
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range files {
		names = append(names, f.Name())
	}
	sort.Strings(names)
	want := []string{
		"01_step_a.events.ndjson", "01_step_a.output.txt", "01_step_a.prompt.txt", "01_step_a.stderr.txt",
		"02_step_b.events.ndjson", "02_step_b.output.txt", "02_step_b.prompt.txt", "02_step_b.stderr.txt",
		"03_step_c.events.ndjson", "03_step_c.output.txt", "03_step_c.prompt.txt", "03_step_c.stderr.txt",
		"flow.yaml", "lock", "run.json",
	}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Errorf("run directory contents:\n got: %v\nwant: %v", names, want)
	}
}

func TestReadStateErrors(t *testing.T) {
	store := New(t.TempDir())
	if _, _, err := store.readState("does-not-exist"); err == nil || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("readState for a missing run must wrap os.ErrNotExist, got: %v", err)
	}
}
