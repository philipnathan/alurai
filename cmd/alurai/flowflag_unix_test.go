//go:build unix

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestFlowFlagRejectsNonRegularFIFO(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, flagDefaultFlowYAML)
	t.Chdir(projectDir)
	fifoRel := filepath.Join(".alurai", "flows", "pipe.yaml")
	fifoPath := filepath.Join(projectDir, fifoRel)
	if err := mkFIFO(fifoPath); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	var stdout, stderr bytes.Buffer
	var code int
	go func() {
		defer close(done)
		code = run([]string{"validate", "-flow", fifoRel}, &stdout, &stderr)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("validate -flow FIFO hung instead of failing immediately")
	}
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr: %s", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout must be empty: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), fifoPath) || !strings.Contains(stderr.String(), "regular file") {
		t.Errorf("stderr = %q, want path %q and non-regular file error", stderr.String(), fifoPath)
	}
	if strings.Contains(stderr.String(), "searched:") {
		t.Errorf("stderr must not mention fallback candidates: %q", stderr.String())
	}
	assertNoRunsDir(t, projectDir)
}

func TestFlowFlagRejectsSymlinkToFIFO(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, flagDefaultFlowYAML)
	t.Chdir(projectDir)
	fifoPath := filepath.Join(projectDir, ".alurai", "flows", "pipe.yaml")
	if err := mkFIFO(fifoPath); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(projectDir, ".alurai", "flows", "pipe-link.yaml")
	if err := os.Symlink(fifoPath, linkPath); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{"validate", "-flow", ".alurai/flows/pipe-link.yaml"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr: %s", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout must be empty: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), linkPath) || !strings.Contains(stderr.String(), "regular file") {
		t.Errorf("stderr = %q, want %q and non-regular file error", stderr.String(), linkPath)
	}
}

func TestFlowFlagDefaultCandidateRejectsNonRegular(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir := t.TempDir()
	t.Chdir(projectDir)
	if err := mkFIFO(filepath.Join(projectDir, ".alurai", "flow.yaml")); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var stdout, stderr bytes.Buffer
	var code int
	go func() {
		defer close(done)
		code = run([]string{"validate"}, &stdout, &stderr)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("validate default FIFO hung instead of failing immediately")
	}
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr: %s", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout must be empty: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "regular file") {
		t.Errorf("stderr = %q, want non-regular file error", stderr.String())
	}
}

func mkFIFO(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return syscall.Mkfifo(path, 0o644)
}
