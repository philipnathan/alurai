//go:build unix

package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestResumeRejectsSymlinkedRunStateDirectories(t *testing.T) {
	t.Run("runs symlink", func(t *testing.T) {
		isolateGlobalConfig(t)
		victimProject := t.TempDir()
		victimID := createFailedCLIRun(t, victimProject, resumeCLIFlow, createRunOptions{planOutput: "VICTIM_PLAN"})
		victimRuns := filepath.Join(victimProject, ".alurai", "runs")
		if err := os.Chmod(victimRuns, 0o755); err != nil {
			t.Fatal(err)
		}
		before := snapshotTree(t, victimProject)

		project := t.TempDir()
		if err := os.Mkdir(filepath.Join(project, ".alurai"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victimRuns, filepath.Join(project, ".alurai", "runs")); err != nil {
			t.Fatal(err)
		}
		_, countFile := installFakeOpenCodePATH(t, fakeSuccessAction())

		code, stdout, stderr := callCLI(t, "resume", "-check", "-dir", project)
		if code != 1 || stderr != "" {
			t.Fatalf("resume -check symlink exit/stderr = %d/%q", code, stderr)
		}
		check := parseCheck(t, stdout)
		if check.OK || check.Reason != "preflight_failed" || len(check.Candidates) != 0 {
			t.Errorf("resume -check symlink output = %+v", check)
		}
		if strings.Contains(stdout, victimID) {
			t.Errorf("resume -check leaked victim run id: %s", stdout)
		}

		code, stdout, stderr = callCLI(t, "resume", "-dir", project)
		if code != 1 || stdout != "" || !strings.Contains(stderr, "failed to select resumable run") {
			t.Fatalf("resume symlink exit/stdout/stderr = %d/%q/%q", code, stdout, stderr)
		}
		if strings.Contains(stderr, victimID) {
			t.Errorf("resume error leaked victim run id: %s", stderr)
		}

		flowFile := filepath.Join(t.TempDir(), "flow.yaml")
		if err := os.WriteFile(flowFile, []byte(resumeCLIFlow), 0o644); err != nil {
			t.Fatal(err)
		}
		code, stdout, stderr = callCLI(t, "run", "-dir", project, "-input", "x", "-bin", "opencode", "-save-output", flowFile)
		if code != 1 || stdout != "" || !strings.Contains(stderr, "failed to create run") {
			t.Fatalf("run symlink exit/stdout/stderr = %d/%q/%q", code, stdout, stderr)
		}
		if fileCount(countFile) != 0 {
			t.Errorf("harness was spawned despite symlinked runs directory")
		}
		info, err := os.Lstat(victimRuns)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o755 {
			t.Errorf("victim runs mode = %04o, want 0755 unchanged", info.Mode().Perm())
		}
		if after := snapshotTree(t, victimProject); !reflect.DeepEqual(before, after) {
			t.Errorf("victim project tree changed through symlink")
		}
	})

	t.Run("alurai symlink", func(t *testing.T) {
		isolateGlobalConfig(t)
		victimProject := t.TempDir()
		victimID := createFailedCLIRun(t, victimProject, resumeCLIFlow, createRunOptions{planOutput: "VICTIM_PLAN"})
		victimAlurai := filepath.Join(victimProject, ".alurai")
		before := snapshotTree(t, victimProject)

		project := t.TempDir()
		if err := os.Symlink(victimAlurai, filepath.Join(project, ".alurai")); err != nil {
			t.Fatal(err)
		}
		_, countFile := installFakeOpenCodePATH(t, fakeSuccessAction())

		code, stdout, stderr := callCLI(t, "resume", "-check", "-dir", project)
		if code != 1 || stderr != "" {
			t.Fatalf("resume -check symlink exit/stderr = %d/%q", code, stderr)
		}
		check := parseCheck(t, stdout)
		if check.OK || check.Reason != "preflight_failed" || len(check.Candidates) != 0 {
			t.Errorf("resume -check symlink output = %+v", check)
		}
		if strings.Contains(stdout, victimID) {
			t.Errorf("resume -check leaked victim run id: %s", stdout)
		}

		code, stdout, stderr = callCLI(t, "resume", "-dir", project)
		if code != 1 || stdout != "" || !strings.Contains(stderr, "failed to select resumable run") {
			t.Fatalf("resume symlink exit/stdout/stderr = %d/%q/%q", code, stdout, stderr)
		}

		flowFile := filepath.Join(t.TempDir(), "flow.yaml")
		if err := os.WriteFile(flowFile, []byte(resumeCLIFlow), 0o644); err != nil {
			t.Fatal(err)
		}
		code, stdout, stderr = callCLI(t, "run", "-dir", project, "-input", "x", "-bin", "opencode", "-save-output", flowFile)
		if code != 1 || stdout != "" || !strings.Contains(stderr, "failed to create run") {
			t.Fatalf("run symlink exit/stdout/stderr = %d/%q/%q", code, stdout, stderr)
		}
		if fileCount(countFile) != 0 {
			t.Errorf("harness was spawned despite symlinked .alurai directory")
		}
		if after := snapshotTree(t, victimProject); !reflect.DeepEqual(before, after) {
			t.Errorf("victim project tree changed through symlink")
		}
	})
}

func TestResumeFIFOLogFailsFastWithoutHarness(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, resumeCLIFlow)
	runID := createFailedCLIRun(t, projectDir, resumeCLIFlow, createRunOptions{save: true, planOutput: "PLAN_OUTPUT"})

	logPath := filepath.Join(projectDir, ".alurai", "runs", runID, "alurai.log.jsonl")
	if err := os.Remove(logPath); err != nil {
		t.Fatalf("remove existing log: %v", err)
	}
	if err := mkFIFO(logPath); err != nil {
		t.Fatal(err)
	}
	_, countFile := installFakeOpenCodePATH(t, fakeSuccessAction())

	done := make(chan struct{})
	var code int
	var stdout, stderr string
	go func() {
		defer close(done)
		code, stdout, stderr = callCLI(t, "resume", "-dir", projectDir, runID)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("resume with FIFO log hung instead of failing immediately")
	}
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stdout=%q stderr=%q", code, stdout, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout must be empty, got %q", stdout)
	}
	if !strings.Contains(stderr, "failed to open log file") || !strings.Contains(stderr, "regular file") {
		t.Errorf("stderr = %q, want safe log-open error", stderr)
	}
	if buf, err := os.ReadFile(countFile); err == nil && len(buf) != 0 {
		t.Errorf("harness was spawned despite FIFO log failure")
	}

	runMap := readRunMap(t, projectDir, runID)
	if runMap["status"] != "failed" {
		t.Errorf("status = %v, want failed", runMap["status"])
	}
	errText, _ := runMap["error"].(string)
	if !strings.Contains(errText, "failed to open log file") || !strings.Contains(errText, "regular file") {
		t.Errorf("run error = %q, want safe log-open error", errText)
	}
	lockData, err := os.ReadFile(filepath.Join(projectDir, ".alurai", "runs", runID, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(lockData)) != "" {
		t.Errorf("lock was not released after FIFO log failure: %q", lockData)
	}
	info, err := os.Lstat(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeNamedPipe == 0 {
		t.Errorf("FIFO log path was replaced: %v", info.Mode())
	}
}
