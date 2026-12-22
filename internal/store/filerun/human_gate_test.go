package filerun

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alurai/internal/engine"
	"alurai/internal/flow"
)

func waitingState() engine.ResumeState {
	st := testResumeState()
	st.Next = engine.NextAction{Kind: "human_gate", StepID: "design"}
	st.HumanGate = &engine.HumanGateState{
		StepID:    "design",
		Question:  "Review design?",
		Round:     2,
		SessionID: "ses_child_1",
	}
	st.Human = flow.HumanContext{
		Feedback:       "SENTINEL_FEEDBACK_STORE",
		Round:          2,
		PreviousOutput: "PREVIOUS_OUTPUT",
	}
	return st
}

func TestWaitingHumanRunJSONAdditiveCompatible(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	store, root := fixedStore(t, now)
	meta := engine.RunMeta{
		FlowName: "human-gate", FlowPath: ".alurai/flow.yaml",
		FlowYAML: []byte("name: human-gate\nsteps: []\n"),
		Input:    "SENTINEL_INPUT_STORE", ParentSessionID: "ses_parent",
	}
	id, err := store.CreateRun(meta, waitingState())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishRun(id, engine.StatusWaitingHuman, "ignored error", waitingState()); err != nil {
		t.Fatalf("FinishRun waiting: %v", err)
	}
	dir := filepath.Join(root, ".alurai", "runs", id)
	raw, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["version"] != float64(1) || doc["status"] != "waiting_human" || doc["run_id"] != id {
		t.Errorf("run.json core fields = version:%v status:%v run_id:%v", doc["version"], doc["status"], doc["run_id"])
	}
	for _, key := range []string{"flow_name", "flow_path", "input", "started_at", "finished_at", "error", "steps", "resume"} {
		if _, ok := doc[key]; !ok {
			t.Errorf("run.json missing field %q", key)
		}
	}
	if doc["finished_at"] != "" || doc["error"] != "" {
		t.Errorf("waiting run finished_at/error = %v/%v, want empty", doc["finished_at"], doc["error"])
	}
	resume := doc["resume"].(map[string]any)
	gate := resume["human_gate"].(map[string]any)
	if gate["step_id"] != "design" || gate["question"] != "Review design?" || gate["round"] != float64(2) || gate["session_id"] != "ses_child_1" {
		t.Errorf("resume.human_gate = %v", gate)
	}
	human := resume["human"].(map[string]any)
	if human["feedback"] != "SENTINEL_FEEDBACK_STORE" || human["round"] != float64(2) || human["previous_output"] != "PREVIOUS_OUTPUT" {
		t.Errorf("resume.human = %v", human)
	}
	next := resume["next"].(map[string]any)
	if next["kind"] != "human_gate" || next["step_id"] != "design" {
		t.Errorf("resume.next = %v", next)
	}
	snap, err := store.LoadRun(id)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Status != engine.StatusWaitingHuman || snap.Resume.HumanGate == nil || snap.Resume.HumanGate.Question != "Review design?" {
		t.Errorf("loaded snapshot = %+v", snap)
	}
	if snap.Resume.Human.Feedback != "SENTINEL_FEEDBACK_STORE" || snap.Resume.Human.Round != 2 {
		t.Errorf("loaded human = %+v", snap.Resume.Human)
	}

	// Lock was released by FinishRun waiting.
	info, err := os.Stat(filepath.Join(dir, "lock"))
	if err == nil && info.Size() > 0 {
		t.Errorf("lock still held after waiting finish")
	}
	summaryList, err := store.ListRuns()
	if err != nil || len(summaryList) != 1 {
		t.Fatalf("ListRuns = %+v, %v", summaryList, err)
	}
	sum := summaryList[0]
	if !sum.Resumable || sum.Status != engine.StatusWaitingHuman || sum.Progress != "steps=0 next=human_gate" {
		t.Errorf("summary = %+v", sum)
	}
	encoded, _ := json.Marshal(sum)
	for _, sentinel := range []string{"SENTINEL_INPUT_STORE", "SENTINEL_FEEDBACK_STORE", "PREVIOUS_OUTPUT", "PREVIOUS_OUTPUT"} {
		if strings.Contains(string(encoded), sentinel) {
			t.Errorf("safe summary leaked %q: %s", sentinel, encoded)
		}
	}

	// File permissions stay 0700 directory and 0600 run.json.
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Errorf("run dir perm = %o, want 700", dirInfo.Mode().Perm())
	}
	jsonInfo, err := os.Stat(filepath.Join(dir, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	if jsonInfo.Mode().Perm() != 0o600 {
		t.Errorf("run.json perm = %o, want 600", jsonInfo.Mode().Perm())
	}
}

func TestWaitingHumanLegacyRunJSONReadsZeroValues(t *testing.T) {
	store, root := fixedStore(t, time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC))
	id, err := store.CreateRun(engine.RunMeta{FlowName: "legacy-shape", FlowYAML: []byte("name: f")}, testResumeState())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, ".alurai", "runs", id)
	legacy := `{"version":1,"run_id":"` + id + `","flow_name":"legacy-shape","status":"failed","steps":[],"resume":{"version":1,"step_outputs":{},"route_counters":{},"failure_counters":{},"attempts":{}}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "run.json"), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := store.LoadRun(id)
	if err != nil {
		t.Fatalf("legacy run.json rejected: %v", err)
	}
	if snap.Resume.HumanGate != nil || snap.Resume.Human.Feedback != "" || snap.Resume.Human.Round != 0 {
		t.Errorf("legacy zero values not preserved: %+v", snap.Resume)
	}
}

func TestWaitingHumanLockStatusBlocksCandidate(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	store, _ := fixedStore(t, now)
	id, err := store.CreateRun(engine.RunMeta{FlowName: "locked", FlowYAML: []byte("name: locked")}, waitingState())
	if err != nil {
		t.Fatal(err)
	}
	// CreateRun holds the lock; the waiting run is not a candidate while locked.
	summaries, err := store.ListRuns()
	if err != nil || len(summaries) != 1 {
		t.Fatalf("ListRuns = %+v, %v", summaries, err)
	}
	if summaries[0].Resumable || summaries[0].Reason != "run_locked" || summaries[0].LockPID <= 0 {
		t.Errorf("locked summary = %+v", summaries[0])
	}
	if err := store.ReleaseRun(id); err != nil {
		t.Fatal(err)
	}
	summaries, err = store.ListRuns()
	if err != nil || len(summaries) != 1 {
		t.Fatalf("ListRuns after release = %+v, %v", summaries, err)
	}
	if !summaries[0].Resumable {
		t.Errorf("released waiting summary = %+v, want resumable", summaries[0])
	}
}

func TestWriteStateRejectsOversizedRunJSON(t *testing.T) {
	store, root := fixedStore(t, time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC))
	id, err := store.CreateRun(engine.RunMeta{FlowName: "bounded", FlowYAML: []byte("name: bounded\nsteps: []\n")}, testResumeState())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.ReleaseRun(id) }()
	path := filepath.Join(root, ".alurai", "runs", id, "run.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	oversized := testResumeState()
	oversized.Human.PreviousOutput = strings.Repeat("Z", (16<<20)+1)
	err = store.SaveState(id, oversized, nil, nil, engine.StatusRunning)
	if err == nil || !strings.Contains(err.Error(), "state exceeds") {
		t.Fatalf("SaveState oversized error = %v, want state exceeds", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("failed oversized write modified run.json")
	}
	if _, err := store.LoadRun(id); err != nil {
		t.Fatalf("existing run.json unreadable after rejected write: %v", err)
	}
}
