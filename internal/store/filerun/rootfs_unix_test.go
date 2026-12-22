//go:build unix

package filerun

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"alurai/internal/engine"
)

func TestCreateRunRejectsSymlinkedParentDirectories(t *testing.T) {
	t.Run("alurai symlink", func(t *testing.T) {
		project := t.TempDir()
		outside := filepath.Join(t.TempDir(), "outside")
		if err := os.Mkdir(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(project, ".alurai")); err != nil {
			t.Fatal(err)
		}
		store := New(project)
		if _, err := store.CreateRun(engine.RunMeta{FlowName: "f", FlowYAML: []byte("x")}, testResumeState()); err == nil {
			t.Fatal("CreateRun must reject symlinked .alurai")
		} else if !strings.Contains(err.Error(), "symlink") {
			t.Errorf("CreateRun error = %v, want symlink rejection", err)
		}
		entries, err := os.ReadDir(outside)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Errorf("outside directory was written through symlink: %v", entries)
		}
		info, err := os.Lstat(outside)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o755 {
			t.Errorf("outside directory mode = %04o, want 0755 unchanged", info.Mode().Perm())
		}
		if summaries, err := store.ListRuns(); err == nil {
			t.Errorf("ListRuns must reject symlinked .alurai, got summaries=%v", summaries)
		}
	})

	t.Run("runs symlink", func(t *testing.T) {
		project := t.TempDir()
		aluraiDir := filepath.Join(project, ".alurai")
		if err := os.Mkdir(aluraiDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(aluraiDir, 0o755); err != nil {
			t.Fatal(err)
		}
		victim := filepath.Join(t.TempDir(), "victim")
		if err := os.Mkdir(victim, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(victim, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, filepath.Join(aluraiDir, "runs")); err != nil {
			t.Fatal(err)
		}
		store := New(project)
		if _, err := store.CreateRun(engine.RunMeta{FlowName: "f", FlowYAML: []byte("x")}, testResumeState()); err == nil {
			t.Fatal("CreateRun must reject symlinked .alurai/runs")
		} else if !strings.Contains(err.Error(), "symlink") {
			t.Errorf("CreateRun error = %v, want symlink rejection", err)
		}
		entries, err := os.ReadDir(victim)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Errorf("victim directory was written through symlink: %v", entries)
		}
		info, err := os.Lstat(victim)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o755 {
			t.Errorf("victim mode = %04o, want 0755 unchanged", info.Mode().Perm())
		}
		aluraiInfo, err := os.Lstat(aluraiDir)
		if err != nil {
			t.Fatal(err)
		}
		if aluraiInfo.Mode().Perm() != 0o755 {
			t.Errorf(".alurai mode = %04o, want 0755 unchanged before symlink check", aluraiInfo.Mode().Perm())
		}
		if summaries, err := store.ListRuns(); err == nil {
			t.Errorf("ListRuns must reject symlinked .alurai/runs, got summaries=%v", summaries)
		}
	})
}

func TestRunOperationsRejectSymlinkedRunDirectoryAndFiles(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 30, 45, 0, time.UTC)
	rec := engine.StepRecord{
		Index: 1, ID: "plan", Type: "agent", Status: engine.StatusSucceeded,
		Attempts: 1, Attempt: 1, StartedAt: now, FinishedAt: now,
	}

	t.Run("run directory symlink", func(t *testing.T) {
		store, _ := fixedStore(t, now)
		id := mustCreate(t, store, engine.RunMeta{FlowName: "f", FlowYAML: []byte("name: f")})
		if err := store.ReleaseRun(id); err != nil {
			t.Fatal(err)
		}
		dir := store.runDir(id)
		backup := dir + ".bak"
		if err := os.Rename(dir, backup); err != nil {
			t.Fatal(err)
		}
		victim := filepath.Join(t.TempDir(), "victim-run")
		if err := os.Mkdir(victim, 0o700); err != nil {
			t.Fatal(err)
		}
		marker := filepath.Join(victim, "run.json")
		original := []byte(`{"version":1,"run_id":"` + id + `","flow_name":"f","status":"failed","steps":[],"resume":{"version":1,"step_outputs":{},"route_counters":{},"failure_counters":{},"attempts":{}}}`)
		if err := os.WriteFile(marker, original, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, dir); err != nil {
			t.Fatal(err)
		}
		if _, err := store.LoadRun(id); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Errorf("LoadRun symlinked run dir error = %v, want symlink rejection", err)
		}
		if err := store.AcquireRun(id); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Errorf("AcquireRun symlinked run dir error = %v, want symlink rejection", err)
		}
		summaries, err := store.ListRuns()
		if err != nil {
			t.Fatal(err)
		}
		for _, summary := range summaries {
			if summary.RunID == id {
				t.Errorf("ListRuns must skip symlinked run directory: %+v", summaries)
			}
		}
		if after, err := os.ReadFile(marker); err != nil || string(after) != string(original) {
			t.Errorf("victim run.json modified: %q, %v", after, err)
		}
	})

	t.Run("run.json symlink", func(t *testing.T) {
		store, _ := fixedStore(t, now)
		id := mustCreate(t, store, engine.RunMeta{FlowName: "f", FlowYAML: []byte("name: f")})
		if err := store.ReleaseRun(id); err != nil {
			t.Fatal(err)
		}
		dir := store.runDir(id)
		target := filepath.Join(t.TempDir(), "target.json")
		targetData := []byte("TARGET_UNCHANGED")
		if err := os.WriteFile(target, targetData, 0o600); err != nil {
			t.Fatal(err)
		}
		runJSON := filepath.Join(dir, "run.json")
		if err := os.Remove(runJSON); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, runJSON); err != nil {
			t.Fatal(err)
		}
		if _, err := store.LoadRun(id); err == nil || !strings.Contains(err.Error(), "regular file") {
			t.Errorf("LoadRun symlinked run.json error = %v, want non-regular rejection", err)
		}
		if after, _ := os.ReadFile(target); string(after) != string(targetData) {
			t.Errorf("symlink target modified: %q", after)
		}
	})

	t.Run("output symlink", func(t *testing.T) {
		store, _ := fixedStore(t, now)
		id := mustCreate(t, store, engine.RunMeta{FlowName: "f", FlowYAML: []byte("name: f")})
		output := []byte("PLAN_OUTPUT")
		state := coreStateWithJSON("plan", 1, output)
		if err := store.RecordStep(id, rec, engine.StepArtifacts{Output: output}, state); err != nil {
			t.Fatal(err)
		}
		if err := store.ReleaseRun(id); err != nil {
			t.Fatal(err)
		}
		outPath := filepath.Join(store.runDir(id), "01_plan.output.txt")
		target := filepath.Join(t.TempDir(), "target.out")
		targetData := []byte("TARGET_OUTPUT")
		if err := os.WriteFile(target, targetData, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(outPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, outPath); err != nil {
			t.Fatal(err)
		}
		ref := engine.OutputRef{Attempt: 1, File: "01_plan.output.txt"}
		if _, err := store.ReadOutput(id, ref); err == nil || !strings.Contains(err.Error(), "regular file") {
			t.Errorf("ReadOutput symlink error = %v, want non-regular rejection", err)
		}
		if after, _ := os.ReadFile(target); string(after) != string(targetData) {
			t.Errorf("symlink target modified: %q", after)
		}
	})

	t.Run("flow snapshot symlink", func(t *testing.T) {
		store, _ := fixedStore(t, now)
		id := mustCreate(t, store, engine.RunMeta{FlowName: "f", FlowYAML: []byte("name: f")})
		if err := store.ReleaseRun(id); err != nil {
			t.Fatal(err)
		}
		snapshot := filepath.Join(store.runDir(id), "flow.yaml")
		target := filepath.Join(t.TempDir(), "target.yaml")
		targetData := []byte("TARGET_FLOW")
		if err := os.WriteFile(target, targetData, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(snapshot); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, snapshot); err != nil {
			t.Fatal(err)
		}
		if _, err := store.LoadFlowSnapshot(id); err == nil || !strings.Contains(err.Error(), "regular file") {
			t.Errorf("LoadFlowSnapshot symlink error = %v, want non-regular rejection", err)
		}
		if after, _ := os.ReadFile(target); string(after) != string(targetData) {
			t.Errorf("symlink target modified: %q", after)
		}
	})
}

func TestOpenLogRejectsNonRegularAndSymlinkWithoutHanging(t *testing.T) {
	store := New(t.TempDir())
	id := mustCreate(t, store, engine.RunMeta{FlowName: "f", FlowYAML: []byte("x"), SaveOutput: true})
	defer func() { _ = store.ReleaseRun(id) }()
	logPath := filepath.Join(store.runDir(id), logFileName)
	if err := syscall.Mkfifo(logPath, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		w, err := store.OpenLog(id)
		if err == nil {
			_ = w.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "regular file") {
			t.Fatalf("OpenLog FIFO error = %v, want non-regular rejection", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("OpenLog on FIFO hung instead of failing immediately")
	}
	info, err := os.Lstat(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeNamedPipe == 0 {
		t.Errorf("FIFO entry was replaced: %v", info.Mode())
	}

	target := filepath.Join(t.TempDir(), "target.log")
	if err := os.WriteFile(target, []byte("TARGET_UNCHANGED"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(logPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, logPath); err != nil {
		t.Fatal(err)
	}
	w, err := store.OpenLog(id)
	if err == nil {
		_ = w.Close()
		t.Fatal("OpenLog must reject a symlinked log file")
	}
	if !strings.Contains(err.Error(), "regular file") {
		t.Errorf("OpenLog symlink error = %v, want non-regular rejection", err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "TARGET_UNCHANGED" {
		t.Errorf("symlink target modified: %q, %v", data, err)
	}
}
