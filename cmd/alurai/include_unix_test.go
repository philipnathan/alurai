//go:build unix

package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestValidateWithFileIncludeFIFODoesNotHang(t *testing.T) {
	isolateGlobalConfig(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(root, "docs", "pipe.md"), 0o644); err != nil {
		t.Fatal(err)
	}
	flowYAML := `name: fifo
steps:
  - id: plan
    prompt: 'R={{ .File "docs/pipe.md" }}'
`
	flowPath := filepath.Join(root, "flow.yaml")
	if err := os.WriteFile(flowPath, []byte(flowYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	type result struct {
		code   int
		stdout string
		stderr string
	}
	done := make(chan result, 1)
	go func() {
		var stdout, stderr bytes.Buffer
		code := run([]string{"validate", flowPath}, &stdout, &stderr)
		done <- result{code: code, stdout: stdout.String(), stderr: stderr.String()}
	}()
	select {
	case res := <-done:
		if res.code != 1 {
			t.Fatalf("exit code = %d, want 1; stdout=%q stderr=%q", res.code, res.stdout, res.stderr)
		}
		if res.stdout != "" {
			t.Errorf("stdout must be empty: %q", res.stdout)
		}
		for _, part := range []string{"docs/pipe.md", "not a regular file", "failed to render prompt"} {
			if !strings.Contains(res.stderr, part) {
				t.Errorf("stderr %q does not contain %q", res.stderr, part)
			}
		}
		assertNoRunsDir(t, root)
	case <-time.After(3 * time.Second):
		t.Fatal("validate hung on a FIFO")
	}
}

func TestRunFileIncludePreflightFIFODoesNotHang(t *testing.T) {
	isolateGlobalConfig(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(root, "docs", "pipe.md"), 0o644); err != nil {
		t.Fatal(err)
	}
	flowYAML := `name: fifo
steps:
  - id: plan
    prompt: 'R={{ .File "docs/pipe.md" }}'
`
	if err := os.MkdirAll(filepath.Join(root, ".alurai"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".alurai", "flow.yaml"), []byte(flowYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	callFile := filepath.Join(t.TempDir(), "opencode-called")
	script := writeFakeOpenCode(t, "#!/bin/sh\necho called >> \""+callFile+"\"\n")

	type result struct {
		code   int
		stdout string
		stderr string
	}
	done := make(chan result, 1)
	go func() {
		var stdout, stderr bytes.Buffer
		code := run([]string{"run", "-dir", root, "-bin", script, "-save-output"}, &stdout, &stderr)
		done <- result{code: code, stdout: stdout.String(), stderr: stderr.String()}
	}()
	select {
	case res := <-done:
		if res.code != 1 {
			t.Fatalf("exit code = %d, want 1; stdout=%q stderr=%q", res.code, res.stdout, res.stderr)
		}
		if res.stdout != "" {
			t.Errorf("stdout must be empty: %q", res.stdout)
		}
		for _, part := range []string{"docs/pipe.md", "not a regular file"} {
			if !strings.Contains(res.stderr, part) {
				t.Errorf("stderr %q does not contain %q", res.stderr, part)
			}
		}
		if _, err := os.Stat(callFile); !os.IsNotExist(err) {
			t.Errorf("fake opencode must not be called: %v", err)
		}
		assertNoRunsDir(t, root)
	case <-time.After(3 * time.Second):
		t.Fatal(fmt.Sprintf("run hung on a FIFO"))
	}
}
