package filerun

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alurai/internal/engine"
	"alurai/internal/flow"
	"alurai/internal/outputjson"
)

func coreStateWithJSON(stepID string, attempt int, output []byte) engine.ResumeState {
	_, outFile, _, _ := engine.ArtifactFilesForAttempt(1, stepID, attempt)
	sum := sha256.Sum256(output)
	state := testResumeState()
	state.Next = engine.NextAction{Kind: "complete"}
	state.Attempts = map[string]int{stepID: attempt}
	state.LastOutputStep = stepID
	state.StepOutputs = map[string]engine.OutputRef{
		stepID: {
			Attempt: attempt,
			File:    outFile,
			SHA256:  hex.EncodeToString(sum[:]),
			Size:    int64(len(output)),
			JSON: flow.JSONObject{
				"verdict": "pass",
				"score":   outputjson.Number("12345678901234567890"),
			},
		},
	}
	state.Loop = flow.LoopContext{From: stepID, Round: 1, Outcome: flow.JSONObject{
		"ratio": outputjson.Number("1.50"),
	}}
	return state
}

func TestRunCoreStateWithoutSaveOutput(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 30, 45, 0, time.UTC)
	store, _ := fixedStore(t, now)
	meta := engine.RunMeta{
		FlowName:        "core",
		FlowPath:        "flow.yaml",
		FlowYAML:        []byte("name: core\n"),
		Input:           "SENTINEL_INPUT_CORE",
		Timeout:         15 * time.Second,
		ParentSessionID: "ses_parent",
		SaveOutput:      false,
	}
	id, err := store.CreateRun(meta, testResumeState())
	if err != nil {
		t.Fatal(err)
	}
	dir := store.runDir(id)
	output := []byte("MODEL_RAW_OUTPUT")
	state := coreStateWithJSON("plan", 1, output)
	recSuccess := engine.StepRecord{
		Index: 1, ID: "plan", Type: "agent", Status: engine.StatusSucceeded,
		Attempts: 1, Attempt: 1, StartedAt: now, FinishedAt: now.Add(time.Second),
	}
	if err := store.RecordStep(id, recSuccess, engine.StepArtifacts{Prompt: []byte("PROMPT_SECRET"), Output: output, Events: []byte("EVENTS_SECRET"), Stderr: []byte("STDERR_SECRET")}, state); err != nil {
		t.Fatal(err)
	}
	// Failed attempt without save-output writes no output/prompt/events/stderr.
	recFailed := engine.StepRecord{
		Index: 2, ID: "review", Type: "agent", Status: engine.StatusFailed,
		Attempts: 1, Attempt: 1, StartedAt: now, FinishedAt: now,
		Error: "failed",
	}
	if err := store.RecordStep(id, recFailed, engine.StepArtifacts{Prompt: []byte("P2"), Output: []byte("OUT2"), Events: []byte("E2"), Stderr: []byte("S2")}, state); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishRun(id, engine.StatusFailed, "done", state); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"run.json", "flow.yaml", "lock", "01_plan.output.txt"} {
		if _, err := os.Stat(filepath.Join(dir, want)); err != nil {
			t.Errorf("core file %s missing: %v", want, err)
		}
	}
	for _, absent := range []string{
		"01_plan.prompt.txt", "01_plan.events.ndjson", "01_plan.stderr.txt",
		"02_review.output.txt", "02_review.prompt.txt", "alurai.log.jsonl",
	} {
		if _, err := os.Stat(filepath.Join(dir, absent)); !os.IsNotExist(err) {
			t.Errorf("full artifact %s must not exist without save_output: %v", absent, err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"score": "12345678901234567890"`) ||
		!strings.Contains(string(raw), `"score": 12345678901234567890`) {
		t.Errorf("run.json number not encoded lexically: %s", raw)
	}
	if !strings.Contains(string(raw), `"ratio": 1.50`) {
		t.Errorf("loop outcome number not encoded lexically: %s", raw)
	}
	st := readStateFile(t, dir)
	if st.ParentSessionID != "ses_parent" || st.Timeout != "15s" || st.SaveOutput || st.ResumeCount != 0 || st.UpdatedAt == "" {
		t.Errorf("additive metadata = %+v", st)
	}
	if len(st.Steps) != 2 || st.Steps[0].PromptFile != "" || st.Steps[0].RawFile != "" ||
		st.Steps[0].StderrFile != "" || st.Steps[0].OutputFile != "01_plan.output.txt" {
		t.Errorf("step paths without save-output = %+v", st.Steps)
	}
	if st.Steps[1].OutputFile != "" || st.Steps[1].PromptFile != "" || st.Steps[1].RawFile != "" || st.Steps[1].StderrFile != "" {
		t.Errorf("failed step paths without save-output = %+v", st.Steps[1])
	}
	if st.Resume.Version != 1 || len(st.Resume.StepOutputs) != 1 {
		t.Errorf("resume state not persisted: %+v", st.Resume)
	}
	snap, err := store.LoadRun(id)
	if err != nil {
		t.Fatal(err)
	}
	ref := snap.Resume.StepOutputs["plan"]
	if ref.JSON == nil {
		t.Fatal("validated JSON not restored")
	}
	if got, ok := ref.JSON["score"].(outputjson.Number); !ok || got.String() != "12345678901234567890" {
		t.Errorf("restored JSON score = %#v", ref.JSON["score"])
	}
	if got, ok := snap.Resume.Loop.Outcome["ratio"].(outputjson.Number); !ok || got.String() != "1.50" {
		t.Errorf("restored loop ratio = %#v", snap.Resume.Loop.Outcome["ratio"])
	}
	if snap.Meta.ParentSessionID != "ses_parent" || snap.Meta.Timeout != 15*time.Second || snap.Meta.SaveOutput {
		t.Errorf("snapshot meta = %+v", snap.Meta)
	}
}

func TestRunFullArtifactsWithSaveOutput(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 30, 45, 0, time.UTC)
	store, _ := fixedStore(t, now)
	id, err := store.CreateRun(engine.RunMeta{FlowName: "full", FlowYAML: []byte("x"), SaveOutput: true}, testResumeState())
	if err != nil {
		t.Fatal(err)
	}
	dir := store.runDir(id)
	rec := engine.StepRecord{Index: 1, ID: "plan", Type: "agent", Status: engine.StatusFailed, Attempts: 1, Attempt: 1, StartedAt: now, FinishedAt: now}
	art := engine.StepArtifacts{Prompt: []byte("P"), Output: []byte("O"), Events: []byte("E"), Stderr: []byte("S")}
	if err := store.RecordStep(id, rec, art, testResumeState()); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"01_plan.prompt.txt":    "P",
		"01_plan.output.txt":    "O",
		"01_plan.events.ndjson": "E",
		"01_plan.stderr.txt":    "S",
	} {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", name, got, err, want)
		}
	}
	logFile, err := store.OpenLog(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := logFile.Write([]byte("{\"ok\":true}\n")); err != nil {
		t.Fatal(err)
	}
	_ = logFile.Close()
	if _, err := os.Stat(filepath.Join(dir, "alurai.log.jsonl")); err != nil {
		t.Errorf("log file missing with save_output: %v", err)
	}
	st := readStateFile(t, dir)
	s := st.Steps[0]
	if s.PromptFile != "01_plan.prompt.txt" || s.OutputFile != "01_plan.output.txt" || s.RawFile != "01_plan.events.ndjson" || s.StderrFile != "01_plan.stderr.txt" {
		t.Errorf("full artifact paths = %+v", s)
	}
}

func TestSaveStateRunningClearsErrorAndFinishedAt(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 30, 45, 0, time.UTC)
	store, _ := fixedStore(t, now)
	id, err := store.CreateRun(engine.RunMeta{FlowName: "resume-state", FlowYAML: []byte("x")}, testResumeState())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishRun(id, engine.StatusFailed, "previous failure", testResumeState()); err != nil {
		t.Fatal(err)
	}
	dir := store.runDir(id)
	st := readStateFile(t, dir)
	if st.Status != "failed" || st.Error != "previous failure" || st.FinishedAt == "" {
		t.Fatalf("failed state = %+v", st)
	}

	current := now.Add(time.Minute)
	store.now = func() time.Time { return current }
	if err := store.SaveState(id, testResumeState(), nil, nil, engine.StatusRunning); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	var generic map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatal(err)
	}
	if generic["status"] != "running" || generic["error"] != "" || generic["finished_at"] != "" || generic["resume_count"] != float64(1) {
		t.Errorf("running state after resume start = %v", generic)
	}
	if generic["updated_at"] != "2026-12-20T12:31:45Z" {
		t.Errorf("updated_at = %v", generic["updated_at"])
	}

	current = current.Add(time.Minute)
	if err := store.FinishRun(id, engine.StatusFailed, "resume failure", testResumeState()); err != nil {
		t.Fatal(err)
	}
	st = readStateFile(t, dir)
	if st.Status != "failed" || st.Error != "resume failure" || st.FinishedAt == "" {
		t.Errorf("failed state after resume = %+v", st)
	}

	current = current.Add(time.Minute)
	if err := store.SaveState(id, testResumeState(), nil, nil, engine.StatusRunning); err != nil {
		t.Fatal(err)
	}
	st = readStateFile(t, dir)
	if st.Status != "running" || st.Error != "" || st.FinishedAt != "" || st.ResumeCount != 2 {
		t.Errorf("running state after second resume start = %+v", st)
	}
	if err := store.FinishRun(id, engine.StatusSucceeded, "", testResumeState()); err != nil {
		t.Fatal(err)
	}
	st = readStateFile(t, dir)
	if st.Status != "succeeded" || st.Error != "" || st.FinishedAt == "" {
		t.Errorf("final state = %+v", st)
	}
}

func TestRunFilePermissionsCoreAndFull(t *testing.T) {
	for _, save := range []bool{false, true} {
		now := time.Date(2026, 12, 20, 12, 30, 45, 0, time.UTC)
		store, root := fixedStore(t, now)
		id, err := store.CreateRun(engine.RunMeta{FlowName: "perm", FlowYAML: []byte("x"), SaveOutput: save}, testResumeState())
		if err != nil {
			t.Fatal(err)
		}
		dir := store.runDir(id)
		rec := engine.StepRecord{Index: 1, ID: "plan", Type: "agent", Status: engine.StatusSucceeded, Attempts: 1, Attempt: 1, StartedAt: now, FinishedAt: now}
		if err := store.RecordStep(id, rec, engine.StepArtifacts{Prompt: []byte("P"), Output: []byte("O"), Events: []byte("E"), Stderr: []byte("S")}, testResumeState()); err != nil {
			t.Fatal(err)
		}
		logFile, _ := store.OpenLog(id)
		_ = logFile.Close()
		check := func(path string, wantDir bool) {
			info, err := os.Stat(path)
			if err != nil {
				t.Errorf("stat %s: %v", path, err)
				return
			}
			perm := info.Mode().Perm()
			if perm&0o077 != 0 {
				t.Errorf("%s has group/other permissions: %04o", path, perm)
			}
			if wantDir && perm != 0o700 {
				t.Errorf("dir %s mode = %04o, want 0700", path, perm)
			}
			if !wantDir && perm != 0o600 {
				t.Errorf("file %s mode = %04o, want 0600", path, perm)
			}
		}
		check(filepath.Join(root, ".alurai", "runs"), true)
		check(dir, true)
		for _, name := range []string{"flow.yaml", "run.json", "lock", "01_plan.output.txt"} {
			check(filepath.Join(dir, name), false)
		}
		if save {
			for _, name := range []string{"01_plan.prompt.txt", "01_plan.events.ndjson", "01_plan.stderr.txt", "alurai.log.jsonl"} {
				check(filepath.Join(dir, name), false)
			}
		}
	}
}

func TestAtomicWriteFailureLeavesValidStateAndOrdersOutputFirst(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 30, 45, 0, time.UTC)
	store, _ := fixedStore(t, now)
	id, err := store.CreateRun(engine.RunMeta{FlowName: "atomic", FlowYAML: []byte("x"), SaveOutput: true}, testResumeState())
	if err != nil {
		t.Fatal(err)
	}
	dir := store.runDir(id)
	runPath := filepath.Join(dir, "run.json")
	original, err := os.ReadFile(runPath)
	if err != nil {
		t.Fatal(err)
	}
	rec := engine.StepRecord{Index: 1, ID: "plan", Type: "agent", Status: engine.StatusSucceeded, Attempts: 1, Attempt: 1, StartedAt: now, FinishedAt: now}

	// Rename failure leaves old run.json valid and no temp files.
	renameErr := errors.New("rename failed")
	var order []string
	store.rename = func(oldpath, newpath string) error {
		order = append(order, filepath.Base(newpath))
		if filepath.Base(newpath) == "run.json" {
			return renameErr
		}
		return os.Rename(oldpath, newpath)
	}
	if err := store.RecordStep(id, rec, engine.StepArtifacts{Prompt: []byte("P"), Output: []byte("O")}, testResumeState()); err == nil || !errors.Is(err, renameErr) {
		t.Fatalf("RecordStep rename error = %v", err)
	}
	after, _ := os.ReadFile(runPath)
	if string(after) != string(original) {
		t.Errorf("run.json changed on failed rename")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp") {
			t.Errorf("temp file left behind: %s", e.Name())
		}
	}

	// CreateTemp failure also leaves old state.
	createErr := errors.New("temp failed")
	store.rename = nil
	store.createTemp = func(dir, pattern string) (*os.File, error) { return nil, createErr }
	if err := store.RecordStep(id, rec, engine.StepArtifacts{Prompt: []byte("P"), Output: []byte("O")}, testResumeState()); err == nil || !errors.Is(err, createErr) {
		t.Fatalf("RecordStep temp error = %v", err)
	}
	after, _ = os.ReadFile(runPath)
	if string(after) != string(original) {
		t.Errorf("run.json changed on failed temp create")
	}
	store.createTemp = nil

	// Success: output file renamed before run.json.
	order = nil
	store.rename = func(oldpath, newpath string) error {
		order = append(order, filepath.Base(newpath))
		return os.Rename(oldpath, newpath)
	}
	if err := store.RecordStep(id, rec, engine.StepArtifacts{Prompt: []byte("P"), Output: []byte("O")}, testResumeState()); err != nil {
		t.Fatal(err)
	}
	outputIdx, runIdx := -1, -1
	for i, name := range order {
		if name == "01_plan.output.txt" {
			outputIdx = i
		}
		if name == "run.json" {
			runIdx = i
		}
	}
	if outputIdx < 0 || runIdx < 0 || outputIdx >= runIdx {
		t.Errorf("rename order = %v, want output before run.json", order)
	}
	if _, err := os.Stat(filepath.Join(dir, ".run.json-")); err == nil {
		t.Errorf("unexpected temp path")
	}
}

func TestAttemptFileNamesDoNotOverwriteAndCoreAttempts(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 30, 45, 0, time.UTC)
	store, _ := fixedStore(t, now)
	id, err := store.CreateRun(engine.RunMeta{FlowName: "attempts", FlowYAML: []byte("x")}, testResumeState())
	if err != nil {
		t.Fatal(err)
	}
	dir := store.runDir(id)
	for _, entry := range []struct {
		attempt int
		out     string
	}{{1, "OLD"}, {2, "NEW"}} {
		rec := engine.StepRecord{
			Index: 1, ID: "plan", Type: "agent", Status: engine.StatusSucceeded,
			Attempts: 1, Attempt: entry.attempt, StartedAt: now, FinishedAt: now,
		}
		if err := store.RecordStep(id, rec, engine.StepArtifacts{Output: []byte(entry.out)}, testResumeState()); err != nil {
			t.Fatal(err)
		}
	}
	got1, err := os.ReadFile(filepath.Join(dir, "01_plan.output.txt"))
	if err != nil || string(got1) != "OLD" {
		t.Errorf("attempt1 output = %q, %v", got1, err)
	}
	got2, err := os.ReadFile(filepath.Join(dir, "01_plan.attempt-2.output.txt"))
	if err != nil || string(got2) != "NEW" {
		t.Errorf("attempt2 output = %q, %v", got2, err)
	}
	st := readStateFile(t, dir)
	if len(st.Steps) != 2 || st.Steps[0].OutputFile != "01_plan.output.txt" || st.Steps[1].OutputFile != "01_plan.attempt-2.output.txt" {
		t.Errorf("step output file names = %+v", st.Steps)
	}
}

func TestListRunsDeterministicSafeMetadata(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 30, 45, 0, time.UTC)
	store, _ := fixedStore(t, now)
	create := func(randBytes []byte, meta engine.RunMeta) string {
		store.rand = bytes.NewReader(randBytes)
		id, err := store.CreateRun(meta, testResumeState())
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	id1 := create([]byte{1, 1, 1, 1}, engine.RunMeta{
		FlowName: "flow-one", Input: "SENTINEL_INPUT_1", ParentSessionID: "ses_a", SaveOutput: true,
	})
	id2 := create([]byte{2, 2, 2, 2}, engine.RunMeta{
		FlowName: "flow-two", Input: "SENTINEL_INPUT_2", ParentSessionID: "ses_b",
	})
	// Finish id2 succeeded, id1 failed, then add an invalid run dir.
	if err := store.FinishRun(id2, engine.StatusSucceeded, "", testResumeState()); err != nil {
		t.Fatal(err)
	}
	if err := store.ReleaseRun(id1); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishRun(id1, engine.StatusFailed, "boom", testResumeState()); err != nil {
		t.Fatal(err)
	}
	badDir := filepath.Join(store.runsDir(), "zzzz-bad")
	if err := os.MkdirAll(badDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "run.json"), []byte("{invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	summaries, err := store.ListRuns()
	if err != nil {
		t.Fatal(err)
	}
	if len(summaries) != 3 {
		t.Fatalf("summaries = %d, want 3: %+v", len(summaries), summaries)
	}
	if summaries[0].RunID >= summaries[1].RunID || summaries[1].RunID >= summaries[2].RunID {
		t.Errorf("not sorted by run_id ascending: %q %q %q", summaries[0].RunID, summaries[1].RunID, summaries[2].RunID)
	}
	var byID = map[string]engine.RunSummary{}
	for _, s := range summaries {
		byID[s.RunID] = s
	}
	s1 := byID[id1]
	if !s1.Resumable || s1.Status != engine.StatusFailed || s1.FlowName != "flow-one" || s1.ParentSessionID != "ses_a" {
		t.Errorf("failed summary = %+v", s1)
	}
	if !strings.Contains(s1.Progress, "steps=") || s1.UpdatedAt == "" {
		t.Errorf("failed progress/updated = %+v", s1)
	}
	s2 := byID[id2]
	if s2.Resumable || s2.Reason != "run_succeeded" || s2.Status != engine.StatusSucceeded {
		t.Errorf("succeeded summary = %+v", s2)
	}
	bad := byID["zzzz-bad"]
	if bad.Resumable || bad.Reason != "invalid_state" {
		t.Errorf("invalid summary = %+v", bad)
	}
	raw, _ := json.Marshal(summaries)
	for _, sentinel := range []string{"SENTINEL_INPUT_1", "SENTINEL_INPUT_2", "boom"} {
		if strings.Contains(string(raw), sentinel) {
			t.Errorf("ListRuns leaked %q: %s", sentinel, raw)
		}
	}
}
