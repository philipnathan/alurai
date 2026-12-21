//go:build unix

package flow

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRenderFileRejectsFIFOWithoutBlocking(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(root, "docs", "pipe.md")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := Render(`{{ .File "docs/pipe.md" }}`, NewTemplateData(root, "", nil))
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected error for FIFO")
		}
		for _, part := range []string{"docs/pipe.md", "not a regular file"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("error %q does not contain %q", err, part)
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Render blocked on a FIFO")
	}
}

func TestRenderFileSymlinkToDirectoryRejected(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "docs", "dir")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "docs", "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	_, err := Render(`{{ .File "docs/link" }}`, NewTemplateData(root, "", nil))
	if err == nil || !strings.Contains(err.Error(), "directory") {
		t.Errorf("symlink to directory must be rejected as directory, got: %v", err)
	}
}

func TestRenderFileSymlinkToFIFORejectedWithoutBlocking(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(root, "docs", "target.fifo")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "docs", "link.md")
	if err := os.Symlink(fifo, link); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := Render(`{{ .File "docs/link.md" }}`, NewTemplateData(root, "", nil))
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("symlink to FIFO must be rejected as non-regular, got: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Render blocked on a symlink to a FIFO")
	}
}
