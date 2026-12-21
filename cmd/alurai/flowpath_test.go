package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveFlowPath(t *testing.T) {
	base := t.TempDir()
	projectDir := filepath.Join(base, "project")
	projectFlow := filepath.Join(projectDir, ".alurai", "flow.yaml")
	if err := os.MkdirAll(filepath.Dir(projectFlow), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(projectFlow, []byte("project"), 0o644); err != nil {
		t.Fatal(err)
	}
	globalDir := filepath.Join(base, "xdg", "opencode", "alurai")
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	globalFlow := filepath.Join(globalDir, "flow.yaml")
	if err := os.WriteFile(globalFlow, []byte("global"), 0o644); err != nil {
		t.Fatal(err)
	}
	explicitFlow := filepath.Join(base, "explicit.yaml")
	if err := os.WriteFile(explicitFlow, []byte("explicit"), 0o644); err != nil {
		t.Fatal(err)
	}
	emptyDir := filepath.Join(base, "empty")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dirAsFlow := filepath.Join(base, "dir-flow")
	if err := os.MkdirAll(filepath.Join(dirAsFlow, ".alurai", "flow.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Run("explicit argument wins", func(t *testing.T) {
		got, err := resolveFlowPath(explicitFlow, projectDir, globalFlow)
		if err != nil {
			t.Fatalf("resolveFlowPath: %v", err)
		}
		if got != explicitFlow {
			t.Errorf("path = %q, want %q", got, explicitFlow)
		}
	})

	t.Run("explicit argument kept as-is", func(t *testing.T) {
		got, err := resolveFlowPath(filepath.Join("testdata", "valid.yaml"), projectDir, globalFlow)
		if err != nil {
			t.Fatalf("resolveFlowPath: %v", err)
		}
		if got != filepath.Join("testdata", "valid.yaml") {
			t.Errorf("path = %q", got)
		}
	})

	t.Run("explicit argument missing", func(t *testing.T) {
		missing := filepath.Join(base, "missing.yaml")
		_, err := resolveFlowPath(missing, projectDir, globalFlow)
		if err == nil {
			t.Fatal("must return an error")
		}
		if !strings.Contains(err.Error(), "not found") || !strings.Contains(err.Error(), missing) {
			t.Errorf("error = %q", err)
		}
	})

	t.Run("explicit argument is a directory", func(t *testing.T) {
		_, err := resolveFlowPath(projectDir, projectDir, globalFlow)
		if err == nil || !strings.Contains(err.Error(), "directory") {
			t.Errorf("error = %v, want it to mention directory", err)
		}
	})

	t.Run("project is used before global", func(t *testing.T) {
		got, err := resolveFlowPath("", projectDir, globalFlow)
		if err != nil {
			t.Fatalf("resolveFlowPath: %v", err)
		}
		if got != projectFlow {
			t.Errorf("path = %q, want %q", got, projectFlow)
		}
	})

	t.Run("global fallback when project has no flow", func(t *testing.T) {
		got, err := resolveFlowPath("", emptyDir, globalFlow)
		if err != nil {
			t.Fatalf("resolveFlowPath: %v", err)
		}
		if got != globalFlow {
			t.Errorf("path = %q, want %q", got, globalFlow)
		}
	})

	t.Run("not found anywhere", func(t *testing.T) {
		missingGlobal := filepath.Join(base, "global-missing", "flow.yaml")
		_, err := resolveFlowPath("", emptyDir, missingGlobal)
		if err == nil {
			t.Fatal("must return an error")
		}
		for _, part := range []string{"not found", filepath.Join(emptyDir, ".alurai", "flow.yaml"), missingGlobal} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("error %q does not contain %q", err.Error(), part)
			}
		}
	})

	t.Run("without global path", func(t *testing.T) {
		_, err := resolveFlowPath("", emptyDir, "")
		if err == nil {
			t.Fatal("must return an error")
		}
		if !strings.Contains(err.Error(), filepath.Join(emptyDir, ".alurai", "flow.yaml")) {
			t.Errorf("error = %q", err)
		}
	})

	t.Run("project flow is a directory", func(t *testing.T) {
		_, err := resolveFlowPath("", dirAsFlow, globalFlow)
		if err == nil || !strings.Contains(err.Error(), "directory") {
			t.Errorf("error = %v, want it to mention directory", err)
		}
	})
}

func TestResolveGlobalFlowPath(t *testing.T) {
	tests := []struct {
		name string
		xdg  string
		home string
		want string
	}{
		{"xdg wins", "/xdg", "/home/u", filepath.Join("/xdg", "opencode", "alurai", "flow.yaml")},
		{"home fallback", "", "/home/u", filepath.Join("/home/u", ".config", "opencode", "alurai", "flow.yaml")},
		{"both empty", "", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveGlobalFlowPath(tc.xdg, tc.home); got != tc.want {
				t.Errorf("resolveGlobalFlowPath = %q, want %q", got, tc.want)
			}
		})
	}
}
