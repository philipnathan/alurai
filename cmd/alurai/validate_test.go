package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateCommand(t *testing.T) {
	t.Run("valid fixture via explicit argument", func(t *testing.T) {
		isolateGlobalConfig(t)
		var stdout, stderr bytes.Buffer
		code := run([]string{"validate", filepath.Join("testdata", "valid.yaml")}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
		}
		if got, want := stdout.String(), "OK: \"valid-test\", 2 steps\n"; got != want {
			t.Errorf("stdout = %q, want %q", got, want)
		}
		if stderr.Len() != 0 {
			t.Errorf("stderr must be empty: %q", stderr.String())
		}
	})

	t.Run("invalid fixture", func(t *testing.T) {
		isolateGlobalConfig(t)
		var stdout, stderr bytes.Buffer
		code := run([]string{"validate", filepath.Join("testdata", "invalid.yaml")}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		if stdout.Len() != 0 {
			t.Errorf("stdout must be empty: %q", stdout.String())
		}
		for _, part := range []string{"error:", `step #1 "plan"`, "failed to render prompt"} {
			if !strings.Contains(stderr.String(), part) {
				t.Errorf("stderr %q does not contain %q", stderr.String(), part)
			}
		}
	})

	t.Run("project .alurai/flow.yaml fallback", func(t *testing.T) {
		isolateGlobalConfig(t)
		projectDir, _ := setupProject(t, cliFlowYAML)
		t.Chdir(projectDir)
		var stdout, stderr bytes.Buffer
		code := run([]string{"validate"}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
		}
		if got, want := stdout.String(), "OK: \"test-cli\", 2 steps\n"; got != want {
			t.Errorf("stdout = %q, want %q", got, want)
		}
		assertNoRunsDir(t, projectDir)
	})

	t.Run("global XDG_CONFIG_HOME fallback", func(t *testing.T) {
		xdg := t.TempDir()
		globalDir := filepath.Join(xdg, "opencode", "alurai")
		if err := os.MkdirAll(globalDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(globalDir, "flow.yaml"), []byte(cliFlowYAML), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_CONFIG_HOME", xdg)
		t.Chdir(t.TempDir())
		var stdout, stderr bytes.Buffer
		code := run([]string{"validate"}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
		}
		if got, want := stdout.String(), "OK: \"test-cli\", 2 steps\n"; got != want {
			t.Errorf("stdout = %q, want %q", got, want)
		}
	})

	t.Run("missing file", func(t *testing.T) {
		isolateGlobalConfig(t)
		missing := filepath.Join(t.TempDir(), "does-not-exist.yaml")
		var stdout, stderr bytes.Buffer
		code := run([]string{"validate", missing}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		if stdout.Len() != 0 {
			t.Errorf("stdout must be empty: %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "not found") || !strings.Contains(stderr.String(), missing) {
			t.Errorf("stderr = %q", stderr.String())
		}
	})

	t.Run("no flow anywhere", func(t *testing.T) {
		isolateGlobalConfig(t)
		t.Chdir(t.TempDir())
		var stdout, stderr bytes.Buffer
		code := run([]string{"validate"}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		for _, part := range []string{"not found", ".alurai/flow.yaml", "opencode/alurai/flow.yaml"} {
			if !strings.Contains(stderr.String(), part) {
				t.Errorf("stderr %q does not contain %q", stderr.String(), part)
			}
		}
	})

	t.Run("too many arguments", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if code := run([]string{"validate", "a.yaml", "b.yaml"}, &stdout, &stderr); code != 2 {
			t.Errorf("exit code = %d, want 2", code)
		}
		if stdout.Len() != 0 || stderr.Len() == 0 {
			t.Errorf("stdout/stderr = %q/%q", stdout.String(), stderr.String())
		}
	})

	t.Run("unknown flag", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if code := run([]string{"validate", "-missing"}, &stdout, &stderr); code != 2 {
			t.Errorf("exit code = %d, want 2", code)
		}
		if stdout.Len() != 0 || stderr.Len() == 0 {
			t.Errorf("stdout/stderr = %q/%q", stdout.String(), stderr.String())
		}
	})
}

func TestValidatePrintsSingularStep(t *testing.T) {
	isolateGlobalConfig(t)
	flowPath := filepath.Join(t.TempDir(), "one-step.yaml")
	if err := os.WriteFile(flowPath, []byte("name: one\nsteps:\n  - id: only\n    prompt: hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if code := run([]string{"validate", flowPath}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	if got, want := stdout.String(), "OK: \"one\", 1 step\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
}
func TestValidateOutputWriteFailure(t *testing.T) {
	isolateGlobalConfig(t)
	writeErr := errors.New("stdout write failed")

	var stderr bytes.Buffer
	code := run([]string{"validate", filepath.Join("testdata", "valid.yaml")}, failingWriter{err: writeErr}, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "error: failed to write output: stdout write failed") {
		t.Errorf("stderr = %q, want output write error", stderr.String())
	}
}
