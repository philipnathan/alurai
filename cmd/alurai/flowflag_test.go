package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const flagDefaultFlowYAML = `version: 1
name: default
steps:
  - id: default_step
    prompt: "Default: {{ .Input }}"
`

const flagBugfixFlowYAML = `version: 1
# unique bugfix flow comment (snapshot must match byte-for-byte)
name: bugfix
steps:
  - id: bugfix_step
    prompt: "Bugfix: {{ .Input }}"
`

const flagDevelopmentFlowYAML = `version: 1
name: development
steps:
  - id: dev_one
    prompt: "One: {{ .Input }}"
  - id: dev_two
    prompt: "Two: {{ .Steps.dev_one.Output }}"
  - id: dev_three
    prompt: "Three: {{ .Steps.dev_two.Output }}"
`

const flagReviewFlowYAML = `version: 1
name: review
steps:
  - id: review_step
    prompt: "Review: {{ .Input }}"
`

func writeTestFlow(t *testing.T, root, rel, content string) string {
	t.Helper()
	path := rel
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, rel)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeSentinelHarness(t *testing.T) (script, marker string) {
	t.Helper()
	dir := t.TempDir()
	marker = filepath.Join(dir, "harness-called")
	script = filepath.Join(dir, "fake-opencode")
	body := fmt.Sprintf("#!/bin/sh\ntouch '%s'\ncat <<'EOF'\n{\"type\":\"step_start\",\"sessionID\":\"ses_sentinel\"}\n{\"type\":\"text\",\"sessionID\":\"ses_sentinel\",\"part\":{\"type\":\"text\",\"text\":\"SENTINEL\"}}\n{\"type\":\"step_finish\",\"sessionID\":\"ses_sentinel\"}\nEOF\n",
		strings.ReplaceAll(marker, "'", `'\''`))
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script, marker
}

func assertNoFile(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("file %s must not exist (stat err: %v)", path, err)
	}
}

func TestRunFlowFlagRelativeToProjectRoot(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, flagDefaultFlowYAML)
	bugfixPath := writeTestFlow(t, projectDir, filepath.Join(".alurai", "flows", "bugfix.yaml"), flagBugfixFlowYAML)

	cwd := t.TempDir()
	writeTestFlow(t, cwd, filepath.Join(".alurai", "flows", "bugfix.yaml"), strings.Replace(flagBugfixFlowYAML, "name: bugfix", "name: cwd-decoy", 1))
	t.Chdir(cwd)

	script := writeFakeOpenCode(t, successScriptBody)
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"run",
		"-dir", projectDir,
		"-flow", filepath.Join(".alurai", "flows", "bugfix.yaml"),
		"-input", "x",
		"-bin", script,
		"-save-output",
		"-log-level", "debug",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	if stderr.String() != "[1/1] bugfix_step ...\n" {
		t.Errorf("stderr = %q, want bugfix_step progress only", stderr.String())
	}
	if !strings.Contains(stdout.String(), "flow: bugfix\n") {
		t.Errorf("report does not show selected bugfix flow:\n%s", stdout.String())
	}
	if strings.Contains(stdout.String(), "cwd-decoy") || strings.Contains(stdout.String(), "flow: default") {
		t.Errorf("wrong flow selected:\n%s", stdout.String())
	}

	runID := extractRunID(t, stdout.String())
	artifactsDir := filepath.Join(projectDir, ".alurai", "runs", runID)
	snapshot, err := os.ReadFile(filepath.Join(artifactsDir, "flow.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(snapshot) != flagBugfixFlowYAML {
		t.Errorf("flow.yaml snapshot differs from selected file:\ngot:\n%s\nwant:\n%s", snapshot, flagBugfixFlowYAML)
	}
	cleanBugfix, err := filepath.Abs(bugfixPath)
	if err != nil {
		t.Fatal(err)
	}
	rf := readRunFile(t, artifactsDir)
	if rf.FlowName != "bugfix" {
		t.Errorf("flow_name = %q, want bugfix", rf.FlowName)
	}
	if rf.FlowPath != cleanBugfix {
		t.Errorf("flow_path = %q, want %q", rf.FlowPath, cleanBugfix)
	}
	records, _ := readJSONLog(t, filepath.Join(artifactsDir, "alurai.log.jsonl"))
	for _, msg := range []string{"run started", "run config resolved"} {
		matches := logsWith(t, records, "msg", msg)
		if len(matches) == 0 {
			t.Errorf("log has no %q event", msg)
			continue
		}
		if matches[0]["flow_path"] != cleanBugfix {
			t.Errorf("%s flow_path = %v, want %q", msg, matches[0]["flow_path"], cleanBugfix)
		}
	}
}

func TestRunFlowFlagAbsoluteAndPathForms(t *testing.T) {
	isolateGlobalConfig(t)
	base := t.TempDir()
	projectDir := filepath.Join(base, "project")
	writeTestFlow(t, projectDir, filepath.Join(".alurai", "flow.yaml"), flagDefaultFlowYAML)
	script := writeFakeOpenCode(t, successScriptBody)

	sharedDir := filepath.Join(base, "shared")
	absFlow := writeTestFlow(t, sharedDir, "review.yaml", flagReviewFlowYAML)
	spacedRel := filepath.Join(".alurai", "flows", "bug fix.yaml")
	writeTestFlow(t, projectDir, spacedRel, strings.Replace(flagReviewFlowYAML, "name: review", "name: spaced", 1))
	writeTestFlow(t, projectDir, "-dash-flow.yaml", strings.Replace(flagReviewFlowYAML, "name: review", "name: dash", 1))

	tests := []struct {
		name     string
		flowArg  string
		wantName string
		wantStep string
		wantPath string
	}{
		{
			name:     "absolute outside project with separate arg",
			flowArg:  absFlow,
			wantName: "review",
			wantStep: "review_step",
			wantPath: absFlow,
		},
		{
			name:     "absolute outside project with equals form",
			flowArg:  "-flow=" + absFlow,
			wantName: "review",
			wantStep: "review_step",
			wantPath: absFlow,
		},
		{
			name:     "relative parent traversal",
			flowArg:  filepath.Join("..", "shared", "review.yaml"),
			wantName: "review",
			wantStep: "review_step",
			wantPath: absFlow,
		},
		{
			name:     "path with spaces",
			flowArg:  spacedRel,
			wantName: "spaced",
			wantStep: "review_step",
			wantPath: filepath.Join(projectDir, spacedRel),
		},
		{
			name:     "path value starting with a dash",
			flowArg:  "-dash-flow.yaml",
			wantName: "dash",
			wantStep: "review_step",
			wantPath: filepath.Join(projectDir, "-dash-flow.yaml"),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var args []string
			if strings.HasPrefix(tc.flowArg, "-flow=") {
				args = []string{"run", "-dir", projectDir, tc.flowArg, "-input", "x", "-bin", script, "-save-output"}
			} else {
				args = []string{"run", "-dir", projectDir, "-flow", tc.flowArg, "-input", "x", "-bin", script, "-save-output"}
			}
			var stdout, stderr bytes.Buffer
			code := run(args, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
			}
			if !strings.Contains(stdout.String(), "flow: "+tc.wantName+"\n") {
				t.Errorf("report missing flow %q:\n%s", tc.wantName, stdout.String())
			}
			if !strings.Contains(stderr.String(), tc.wantStep) {
				t.Errorf("stderr missing step %q: %q", tc.wantStep, stderr.String())
			}
			runID := extractRunID(t, stdout.String())
			rf := readRunFile(t, filepath.Join(projectDir, ".alurai", "runs", runID))
			if rf.FlowPath != tc.wantPath {
				t.Errorf("flow_path = %q, want %q", rf.FlowPath, tc.wantPath)
			}
		})
	}
}

func TestValidateFlowFlag(t *testing.T) {
	t.Run("validates selected flow offline without artifacts", func(t *testing.T) {
		isolateGlobalConfig(t)
		projectDir, _ := setupProject(t, flagDefaultFlowYAML)
		writeTestFlow(t, projectDir, filepath.Join(".alurai", "flows", "development.yaml"), flagDevelopmentFlowYAML)
		t.Chdir(projectDir)

		binDir := t.TempDir()
		marker := filepath.Join(t.TempDir(), "opencode-called")
		fakeOpencode := filepath.Join(binDir, "opencode")
		if err := os.WriteFile(fakeOpencode, []byte(fmt.Sprintf("#!/bin/sh\ntouch '%s'\n", strings.ReplaceAll(marker, "'", `'\''`))), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

		var stdout, stderr bytes.Buffer
		code := run([]string{"validate", "-flow", filepath.Join(".alurai", "flows", "development.yaml")}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
		}
		if got, want := stdout.String(), "OK: \"development\", 3 steps\n"; got != want {
			t.Errorf("stdout = %q, want %q", got, want)
		}
		if stderr.Len() != 0 {
			t.Errorf("stderr must be empty: %q", stderr.String())
		}
		assertNoRunsDir(t, projectDir)
		assertNoFile(t, marker)
	})

	t.Run("relative path uses cwd for validate", func(t *testing.T) {
		isolateGlobalConfig(t)
		projectDir, _ := setupProject(t, flagDefaultFlowYAML)
		subdir := filepath.Join(projectDir, "sub")
		if err := os.MkdirAll(subdir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeTestFlow(t, subdir, filepath.Join(".alurai", "flows", "sub.yaml"), strings.Replace(flagBugfixFlowYAML, "name: bugfix", "name: sub-flow", 1))
		t.Chdir(subdir)

		var stdout, stderr bytes.Buffer
		code := run([]string{"validate", "-flow", filepath.Join(".alurai", "flows", "sub.yaml")}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
		}
		if got, want := stdout.String(), "OK: \"sub-flow\", 1 step\n"; got != want {
			t.Errorf("stdout = %q, want %q", got, want)
		}
	})

	t.Run("repeated flag uses last value", func(t *testing.T) {
		isolateGlobalConfig(t)
		projectDir, _ := setupProject(t, flagDefaultFlowYAML)
		writeTestFlow(t, projectDir, filepath.Join(".alurai", "flows", "a.yaml"), strings.Replace(flagBugfixFlowYAML, "name: bugfix", "name: a", 1))
		writeTestFlow(t, projectDir, filepath.Join(".alurai", "flows", "b.yaml"), strings.Replace(flagBugfixFlowYAML, "name: bugfix", "name: b", 1))
		t.Chdir(projectDir)

		for _, args := range [][]string{
			{"validate", "-flow", ".alurai/flows/a.yaml", "-flow", ".alurai/flows/b.yaml"},
			{"validate", "-flow=.alurai/flows/a.yaml", "-flow", ".alurai/flows/b.yaml"},
			{"validate", "-flow", ".alurai/flows/hilang.yaml", "-flow", ".alurai/flows/b.yaml"},
		} {
			var stdout, stderr bytes.Buffer
			code := run(args, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("args %v: exit code = %d, want 0; stderr: %s", args, code, stderr.String())
			}
			if got, want := stdout.String(), "OK: \"b\", 1 step\n"; got != want {
				t.Errorf("args %v: stdout = %q, want %q", args, got, want)
			}
		}
	})

	t.Run("positive symlink is accepted and dangling symlink fails", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlink creation may require privileges on Windows")
		}
		isolateGlobalConfig(t)
		projectDir, _ := setupProject(t, flagDefaultFlowYAML)
		t.Chdir(projectDir)
		realFlow := writeTestFlow(t, projectDir, filepath.Join(".alurai", "flows", "real.yaml"), flagBugfixFlowYAML)
		linkDir := filepath.Join(projectDir, ".alurai", "flows")
		linkPath := filepath.Join(linkDir, "link.yaml")
		if err := os.Symlink(realFlow, linkPath); err != nil {
			t.Fatal(err)
		}
		dangling := filepath.Join(linkDir, "dangling.yaml")
		if err := os.Symlink(filepath.Join(linkDir, "missing.yaml"), dangling); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		if code := run([]string{"validate", "-flow", ".alurai/flows/link.yaml"}, &stdout, &stderr); code != 0 {
			t.Fatalf("symlink validate exit = %d, want 0; stderr: %s", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), `OK: "bugfix"`) {
			t.Errorf("stdout = %q", stdout.String())
		}

		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"validate", "-flow", ".alurai/flows/dangling.yaml"}, &stdout, &stderr); code != 1 {
			t.Fatalf("dangling symlink exit = %d, want 1", code)
		}
		if stdout.Len() != 0 {
			t.Errorf("stdout must be empty: %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "dangling.yaml") || !strings.Contains(stderr.String(), "not found") {
			t.Errorf("stderr = %q", stderr.String())
		}
	})
}

func TestRunFlowFlagMissingFailsWithoutFallback(t *testing.T) {
	isolateGlobalConfig(t)
	// A valid global fallback is prepared too, to prove no fallback happens.
	xdg := t.TempDir()
	writeTestFlow(t, xdg, filepath.Join("opencode", "alurai", "flow.yaml"), flagReviewFlowYAML)
	t.Setenv("XDG_CONFIG_HOME", xdg)
	globalPath := filepath.Join(xdg, "opencode", "alurai", "flow.yaml")

	t.Run("run missing flow with save-output", func(t *testing.T) {
		projectDir, _ := setupProject(t, flagDefaultFlowYAML)
		script, marker := writeSentinelHarness(t)
		flowDir := filepath.Join(projectDir, ".alurai", "flows")

		var stdout, stderr bytes.Buffer
		code := run([]string{
			"run", "-dir", projectDir,
			"-flow", filepath.Join(".alurai", "flows", "hilang.yaml"),
			"-save-output", "-input", "x", "-bin", script,
		}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("stdout must be empty: %q", stdout.String())
		}
		wantPath := filepath.Join(projectDir, ".alurai", "flows", "hilang.yaml")
		if !strings.Contains(stderr.String(), wantPath) || !strings.Contains(stderr.String(), "not found") {
			t.Errorf("stderr = %q, want missing path %q and cause", stderr.String(), wantPath)
		}
		if strings.Contains(stderr.String(), filepath.Join(projectDir, ".alurai", "flow.yaml")) ||
			strings.Contains(stderr.String(), globalPath) ||
			strings.Contains(stderr.String(), "searched:") {
			t.Errorf("stderr must not mention default/global fallback candidates: %q", stderr.String())
		}
		if strings.Contains(stderr.String(), "[") {
			t.Errorf("stderr must not contain step progress: %q", stderr.String())
		}
		assertNoFile(t, marker)
		assertNoRunsDir(t, projectDir)
		if _, err := os.Stat(flowDir); !os.IsNotExist(err) {
			t.Errorf("flows dir must not be created: %v", err)
		}
	})

	t.Run("run selected path is a directory", func(t *testing.T) {
		projectDir, _ := setupProject(t, flagDefaultFlowYAML)
		script, marker := writeSentinelHarness(t)
		if err := os.MkdirAll(filepath.Join(projectDir, ".alurai", "flows"), 0o755); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		code := run([]string{
			"run", "-dir", projectDir,
			"-flow", ".alurai/flows",
			"-save-output", "-bin", script,
		}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		if stdout.Len() != 0 {
			t.Errorf("stdout must be empty: %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "directory") || !strings.Contains(stderr.String(), filepath.Join(projectDir, ".alurai", "flows")) {
			t.Errorf("stderr = %q", stderr.String())
		}
		if strings.Contains(stderr.String(), "searched:") || strings.Contains(stderr.String(), globalPath) {
			t.Errorf("stderr must not mention fallback candidates: %q", stderr.String())
		}
		assertNoFile(t, marker)
		assertNoRunsDir(t, projectDir)
	})

	t.Run("validate missing flow without fallback", func(t *testing.T) {
		projectDir, _ := setupProject(t, flagDefaultFlowYAML)
		t.Chdir(projectDir)

		var stdout, stderr bytes.Buffer
		code := run([]string{"validate", "-flow", ".alurai/flows/hilang.yaml"}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		if stdout.Len() != 0 {
			t.Errorf("stdout must be empty: %q", stdout.String())
		}
		wantPath := filepath.Join(projectDir, ".alurai", "flows", "hilang.yaml")
		if !strings.Contains(stderr.String(), wantPath) || !strings.Contains(stderr.String(), "not found") {
			t.Errorf("stderr = %q, want %q and cause", stderr.String(), wantPath)
		}
		if strings.Contains(stderr.String(), "searched:") || strings.Contains(stderr.String(), globalPath) ||
			strings.Contains(stderr.String(), filepath.Join(projectDir, ".alurai", "flow.yaml")) {
			t.Errorf("stderr must not mention fallback candidates: %q", stderr.String())
		}
	})

	t.Run("unreadable selected file", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("permission checks are bypassed when running as root/administrator")
		}
		projectDir, _ := setupProject(t, flagDefaultFlowYAML)
		t.Chdir(projectDir)
		unreadable := writeTestFlow(t, projectDir, filepath.Join(".alurai", "flows", "secret.yaml"), flagBugfixFlowYAML)
		if err := os.Chmod(unreadable, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(unreadable, 0o644) })

		var stdout, stderr bytes.Buffer
		code := run([]string{"validate", "-flow", ".alurai/flows/secret.yaml"}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		if stdout.Len() != 0 {
			t.Errorf("stdout must be empty: %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), unreadable) {
			t.Errorf("stderr = %q, want selected path %q", stderr.String(), unreadable)
		}
		if strings.Contains(stderr.String(), "searched:") || strings.Contains(stderr.String(), globalPath) {
			t.Errorf("stderr must not mention fallback candidates: %q", stderr.String())
		}
	})
}

func TestRunFlowFlagInvalidFailsPreflight(t *testing.T) {
	isolateGlobalConfig(t)
	invalidCases := []struct {
		name    string
		content string
	}{
		{"broken yaml", "name: [unterminated\n"},
		{"unknown field", "version: 1\nname: bad\nunknown_field: true\nsteps:\n  - id: only\n    prompt: hi\n"},
		{"template error", "version: 1\nname: bad-tpl\nsteps:\n  - id: plan\n    prompt: \"Use {{ .Steps.review.Output }}\"\n  - id: review\n    prompt: \"Review\"\n"},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			projectDir, _ := setupProject(t, flagDefaultFlowYAML)
			rel := filepath.Join(".alurai", "flows", "rusak.yaml")
			badPath := writeTestFlow(t, projectDir, rel, tc.content)
			script, marker := writeSentinelHarness(t)

			var stdout, stderr bytes.Buffer
			code := run([]string{
				"run", "-dir", projectDir,
				"-flow", rel,
				"-save-output", "-input", "x", "-bin", script,
			}, &stdout, &stderr)
			if code != 1 {
				t.Fatalf("exit code = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout must be empty: %q", stdout.String())
			}
			if !strings.Contains(stderr.String(), badPath) {
				t.Errorf("stderr = %q, want flow path %q", stderr.String(), badPath)
			}
			if strings.Contains(stderr.String(), "searched:") || strings.Contains(stderr.String(), "flow file not found") {
				t.Errorf("stderr must not suggest fallback: %q", stderr.String())
			}
			if strings.Contains(stderr.String(), "[1/") {
				t.Errorf("stderr must not contain step progress: %q", stderr.String())
			}
			assertNoFile(t, marker)
			assertNoRunsDir(t, projectDir)
		})
	}

	t.Run("validate selected invalid flow", func(t *testing.T) {
		projectDir, _ := setupProject(t, flagDefaultFlowYAML)
		rel := filepath.Join(".alurai", "flows", "rusak.yaml")
		badPath := writeTestFlow(t, projectDir, rel, "version: 1\nname: bad\nunknown_field: true\nsteps:\n  - id: only\n    prompt: hi\n")
		t.Chdir(projectDir)

		var stdout, stderr bytes.Buffer
		code := run([]string{"validate", "-flow", rel}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		if stdout.Len() != 0 {
			t.Errorf("stdout must be empty: %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), badPath) || !strings.Contains(stderr.String(), "invalid") {
			t.Errorf("stderr = %q, want invalid path %q", stderr.String(), badPath)
		}
		assertNoRunsDir(t, projectDir)
	})
}

func TestFlowFlagOversizedFailsPreflight(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, flagDefaultFlowYAML)
	rel := filepath.Join(".alurai", "flows", "besar.yaml")
	hugePath := writeTestFlow(t, projectDir, rel, "version: 1\nname: huge\n#"+strings.Repeat("x", 1<<20)+"\nsteps:\n  - id: only\n    prompt: hi\n")
	script, marker := writeSentinelHarness(t)

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"run", "-dir", projectDir,
		"-flow", rel,
		"-save-output", "-input", "x", "-bin", script,
	}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr: %s", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout must be empty: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), hugePath) || !strings.Contains(stderr.String(), "too large") {
		t.Errorf("stderr = %q, want oversized path %q error", stderr.String(), hugePath)
	}
	assertNoFile(t, marker)
	assertNoRunsDir(t, projectDir)

	t.Chdir(projectDir)
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"validate", "-flow", rel}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "too large") {
		t.Fatalf("validate exit code = %d, stderr = %q; want exit 1 with size error", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout must be empty: %q", stdout.String())
	}
	assertNoRunsDir(t, projectDir)
}

func TestFlowFlagUsageErrors(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, flagDefaultFlowYAML)
	writeTestFlow(t, projectDir, filepath.Join(".alurai", "flows", "a.yaml"), flagBugfixFlowYAML)
	script, marker := writeSentinelHarness(t)
	missingDir := filepath.Join(t.TempDir(), "missing")
	installDir := t.TempDir()

	tests := []struct {
		name     string
		args     []string
		wantPart []string
	}{
		{
			name:     "run conflict with positional",
			args:     []string{"run", "-dir", projectDir, "-flow", ".alurai/flows/a.yaml", "other.yaml", "-bin", script},
			wantPart: []string{"-flow", "cannot be combined"},
		},
		{
			name:     "validate conflict with positional",
			args:     []string{"validate", "-flow", ".alurai/flows/a.yaml", "other.yaml"},
			wantPart: []string{"-flow", "cannot be combined"},
		},
		{
			name:     "run empty flow value",
			args:     []string{"run", "-dir", projectDir, "-flow", "", "-bin", script},
			wantPart: []string{"-flow", "must not be empty"},
		},
		{
			name:     "validate empty flow value",
			args:     []string{"validate", "-flow", ""},
			wantPart: []string{"-flow", "must not be empty"},
		},
		{
			name:     "run equals empty flow value",
			args:     []string{"run", "-dir", projectDir, "-flow=", "-bin", script},
			wantPart: []string{"-flow", "must not be empty"},
		},
		{
			name:     "validate equals empty flow value",
			args:     []string{"validate", "-flow="},
			wantPart: []string{"-flow", "must not be empty"},
		},
		{
			name:     "run flow flag without value",
			args:     []string{"run", "-dir", projectDir, "-flow"},
			wantPart: []string{"-flow", "argument"},
		},
		{
			name:     "validate flow flag without value",
			args:     []string{"validate", "-flow"},
			wantPart: []string{"-flow", "argument"},
		},
		{
			name:     "usage check before missing dir",
			args:     []string{"run", "-dir", missingDir, "-flow", "", "-bin", script},
			wantPart: []string{"-flow", "must not be empty"},
		},
		{
			name:     "install-command rejects flow flag",
			args:     []string{"install-command", "-dir", installDir, "-flow", ".alurai/flows/a.yaml"},
			wantPart: []string{"-flow", "flag provided but not defined"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(tc.args, &stdout, &stderr)
			if code != 2 {
				t.Errorf("exit code = %d, want 2; stderr: %s", code, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout must be empty: %q", stdout.String())
			}
			for _, part := range tc.wantPart {
				if !strings.Contains(stderr.String(), part) {
					t.Errorf("stderr %q does not contain %q", stderr.String(), part)
				}
			}
			assertNoFile(t, marker)
			assertNoRunsDir(t, projectDir)
		})
	}
	if _, err := os.Stat(filepath.Join(installDir, ".opencode", "plugins", "alurai.ts")); !os.IsNotExist(err) {
		t.Errorf("install-command with unknown -flow must not write plugin: %v", err)
	}
}

func TestFlowFlagResolveFlagFlowPath(t *testing.T) {
	base := t.TempDir()
	projectDir := filepath.Join(base, "project")
	flowPath := writeTestFlow(t, projectDir, filepath.Join(".alurai", "flows", "bugfix.yaml"), flagBugfixFlowYAML)
	external := writeTestFlow(t, base, filepath.Join("shared", "review.yaml"), flagReviewFlowYAML)

	t.Run("relative resolves against project root and is absolute clean", func(t *testing.T) {
		got, err := resolveFlagFlowPath(filepath.Join(".alurai", "flows", "bugfix.yaml"), projectDir, "")
		if err != nil {
			t.Fatalf("resolveFlagFlowPath: %v", err)
		}
		if got != flowPath {
			t.Errorf("path = %q, want %q", got, flowPath)
		}
		if !filepath.IsAbs(got) || filepath.Clean(got) != got {
			t.Errorf("path = %q, want absolute clean path", got)
		}
	})

	t.Run("absolute path outside project", func(t *testing.T) {
		got, err := resolveFlagFlowPath(external, projectDir, "")
		if err != nil {
			t.Fatalf("resolveFlagFlowPath: %v", err)
		}
		if got != external {
			t.Errorf("path = %q, want %q", got, external)
		}
	})

	t.Run("parent traversal", func(t *testing.T) {
		got, err := resolveFlagFlowPath(filepath.Join("..", "shared", "review.yaml"), projectDir, "")
		if err != nil {
			t.Fatalf("resolveFlagFlowPath: %v", err)
		}
		if got != external {
			t.Errorf("path = %q, want %q", got, external)
		}
	})

	t.Run("missing path error names only selected path", func(t *testing.T) {
		rel := filepath.Join(".alurai", "flows", "missing.yaml")
		wantAbs := filepath.Join(projectDir, rel)
		_, err := resolveFlagFlowPath(rel, projectDir, "")
		if err == nil {
			t.Fatal("must return an error")
		}
		msg := err.Error()
		if !strings.Contains(msg, wantAbs) || !strings.Contains(msg, "not found") {
			t.Errorf("error = %q, want path %q and not found", msg, wantAbs)
		}
		for _, forbidden := range []string{filepath.Join(projectDir, ".alurai", "flow.yaml"), "global", "searched:"} {
			if strings.Contains(msg, forbidden) {
				t.Errorf("error %q must not contain %q", msg, forbidden)
			}
		}
	})

	t.Run("directory rejected", func(t *testing.T) {
		_, err := resolveFlagFlowPath(filepath.Join(".alurai", "flows"), projectDir, "")
		if err == nil || !strings.Contains(err.Error(), "directory") {
			t.Errorf("error = %v, want directory error", err)
		}
	})

	t.Run("empty value rejected", func(t *testing.T) {
		if _, err := resolveFlagFlowPath("", projectDir, ""); err == nil {
			t.Fatal("must return an error for empty value")
		}
	})
}

func TestRunFlowFlagRepeatedLastWins(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, flagDefaultFlowYAML)
	writeTestFlow(t, projectDir, filepath.Join(".alurai", "flows", "a.yaml"), strings.Replace(flagBugfixFlowYAML, "name: bugfix", "name: a", 1))
	writeTestFlow(t, projectDir, filepath.Join(".alurai", "flows", "b.yaml"), strings.Replace(flagBugfixFlowYAML, "name: bugfix", "name: b", 1))
	script := writeFakeOpenCode(t, successScriptBody)

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"run", "-dir", projectDir,
		"-flow", ".alurai/flows/a.yaml",
		"-flow", ".alurai/flows/hilang.yaml",
		"-flow", ".alurai/flows/b.yaml",
		"-input", "x", "-bin", script,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "flow: b\n") {
		t.Errorf("report should use last flow b:\n%s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "bugfix_step") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

func TestFlowFlagWithoutSaveOutputAndDuplicateNames(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir, _ := setupProject(t, flagDefaultFlowYAML)
	oneYAML := "version: 1\nname: shared\nsteps:\n  - id: one_step\n    prompt: \"one\"\n"
	twoYAML := "version: 1\nname: shared\nsteps:\n  - id: two_step\n    prompt: \"two\"\n"
	onePath := writeTestFlow(t, projectDir, filepath.Join(".alurai", "flows", "one.yaml"), oneYAML)
	twoPath := writeTestFlow(t, projectDir, filepath.Join(".alurai", "flows", "two.yaml"), twoYAML)
	script := writeFakeOpenCode(t, successScriptBody)

	t.Run("without save-output no run dir", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := run([]string{
			"run", "-dir", projectDir,
			"-flow", ".alurai/flows/one.yaml",
			"-input", "x", "-bin", script,
		}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
		}
		runID := extractRunID(t, stdout.String())
		runDir := filepath.Join(projectDir, ".alurai", "runs", runID)
		if !strings.Contains(stdout.String(), "flow: shared\n") ||
			!strings.Contains(stdout.String(), "state: "+runDir+"/\n") ||
			!strings.Contains(stdout.String(), "artifacts: core-only\n") {
			t.Errorf("unexpected report:\n%s", stdout.String())
		}
		if !strings.Contains(stderr.String(), "one_step") {
			t.Errorf("stderr = %q, want one_step", stderr.String())
		}
		if _, err := os.Stat(filepath.Join(runDir, "run.json")); err != nil {
			t.Errorf("core run.json missing: %v", err)
		}
	})

	t.Run("duplicate flow names distinguished by metadata and snapshot", func(t *testing.T) {
		for _, tc := range []struct {
			rel     string
			path    string
			content string
			step    string
		}{
			{".alurai/flows/one.yaml", onePath, oneYAML, "one_step"},
			{".alurai/flows/two.yaml", twoPath, twoYAML, "two_step"},
		} {
			var stdout, stderr bytes.Buffer
			code := run([]string{
				"run", "-dir", projectDir,
				"-flow", tc.rel,
				"-input", "x", "-bin", script, "-save-output",
			}, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("flow %s: exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", tc.rel, code, stdout.String(), stderr.String())
			}
			if !strings.Contains(stdout.String(), "flow: shared\n") {
				t.Errorf("flow %s: report missing flow: shared:\n%s", tc.rel, stdout.String())
			}
			runID := extractRunID(t, stdout.String())
			artifactsDir := filepath.Join(projectDir, ".alurai", "runs", runID)
			rf := readRunFile(t, artifactsDir)
			if rf.FlowPath != tc.path {
				t.Errorf("flow %s: flow_path = %q, want %q", tc.rel, rf.FlowPath, tc.path)
			}
			snapshot, err := os.ReadFile(filepath.Join(artifactsDir, "flow.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			if string(snapshot) != tc.content {
				t.Errorf("flow %s: snapshot mismatch", tc.rel)
			}
		}
	})
}

func TestFlowFlagPositionalBackwardCompatibility(t *testing.T) {
	isolateGlobalConfig(t)
	cwd := t.TempDir()
	customYAML := strings.Replace(flagBugfixFlowYAML, "name: bugfix", "name: positional", 1)
	if err := os.WriteFile(filepath.Join(cwd, "custom.yaml"), []byte(customYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	projectDir, _ := setupProject(t, flagDefaultFlowYAML)
	script := writeFakeOpenCode(t, successScriptBody)
	t.Chdir(cwd)

	// Positional path stays relative to the shell cwd even with another -dir.
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"run", "-dir", projectDir, "-input", "x", "-bin", script, "-save-output", "custom.yaml",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "flow: positional\n") {
		t.Errorf("report missing positional flow:\n%s", stdout.String())
	}
	runID := extractRunID(t, stdout.String())
	rf := readRunFile(t, filepath.Join(projectDir, ".alurai", "runs", runID))
	if rf.FlowPath != "custom.yaml" {
		t.Errorf("positional flow_path = %q, want unchanged relative path", rf.FlowPath)
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"validate", "custom.yaml"}, &stdout, &stderr); code != 0 {
		t.Fatalf("validate positional exit = %d, want 0; stderr: %s", code, stderr.String())
	}
	if got, want := stdout.String(), "OK: \"positional\", 1 step\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}

	// Flags after a positional argument are not parsed as flags (legacy Go flag behavior).
	for _, args := range [][]string{
		{"run", "custom.yaml", "-save-output", "-dir", projectDir, "-bin", script},
		{"validate", "custom.yaml", "-flow", "other.yaml"},
	} {
		stdout.Reset()
		stderr.Reset()
		if code := run(args, &stdout, &stderr); code != 2 {
			t.Errorf("args %v: exit code = %d, want 2; stderr: %s", args, code, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("args %v: stdout must be empty: %q", args, stdout.String())
		}
	}
}

func TestRunFlowFlagBareFilenameSearch(t *testing.T) {
	isolateGlobalConfig(t)
	base := t.TempDir()
	xdg := filepath.Join(base, "xdg")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	globalFlowsDir := filepath.Join(xdg, "opencode", "alurai", "flows")
	globalFlowPath := filepath.Join(globalFlowsDir, "ringkas-dokumen.yaml")
	projectDir, _ := setupProject(t, flagDefaultFlowYAML)
	projectFlowPath := writeTestFlow(t, projectDir, filepath.Join(".alurai", "flows", "ringkas-dokumen.yaml"),
		strings.Replace(flagBugfixFlowYAML, "name: bugfix", "name: ringkas-project", 1))
	writeTestFlow(t, xdg, filepath.Join("opencode", "alurai", "flows", "ringkas-dokumen.yaml"),
		strings.Replace(flagReviewFlowYAML, "name: review", "name: ringkas-global", 1))
	writeTestFlow(t, xdg, filepath.Join("opencode", "alurai", "flow.yaml"), flagReviewFlowYAML)
	script := writeFakeOpenCode(t, successScriptBody)
	t.Chdir(t.TempDir())

	runSelected := func(t *testing.T, name string) (string, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := run([]string{
			"run", "-dir", projectDir, "-flow", name,
			"-input", "x", "-bin", script, "-save-output",
		}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("exit code = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
		}
		return stdout.String(), stderr.String()
	}

	t.Run("bare filename found in project flows dir beats default", func(t *testing.T) {
		stdout, stderr := runSelected(t, "ringkas-dokumen.yaml")
		if !strings.Contains(stdout, "flow: ringkas-project\n") || !strings.Contains(stderr, "bugfix_step") {
			t.Errorf("expected project named flow, stdout:\n%s\nstderr:\n%s", stdout, stderr)
		}
		if strings.Contains(stdout, "flow: default") || strings.Contains(stdout, "ringkas-global") {
			t.Errorf("unexpected flow selected:\n%s", stdout)
		}
		runID := extractRunID(t, stdout)
		rf := readRunFile(t, filepath.Join(projectDir, ".alurai", "runs", runID))
		if rf.FlowPath != projectFlowPath {
			t.Errorf("flow_path = %q, want %q", rf.FlowPath, projectFlowPath)
		}
	})

	t.Run("bare filename falls back to global flows dir", func(t *testing.T) {
		if err := os.Remove(projectFlowPath); err != nil {
			t.Fatal(err)
		}
		stdout, stderr := runSelected(t, "ringkas-dokumen.yaml")
		if !strings.Contains(stdout, "flow: ringkas-global\n") || !strings.Contains(stderr, "review_step") {
			t.Errorf("expected global named flow, stdout:\n%s\nstderr:\n%s", stdout, stderr)
		}
		runID := extractRunID(t, stdout)
		rf := readRunFile(t, filepath.Join(projectDir, ".alurai", "runs", runID))
		if rf.FlowPath != globalFlowPath {
			t.Errorf("flow_path = %q, want %q", rf.FlowPath, globalFlowPath)
		}
	})

	t.Run("missing bare filename lists searched paths as bullets and available flows", func(t *testing.T) {
		t.Chdir(projectDir)
		var stdout, stderr bytes.Buffer
		code := run([]string{"validate", "-flow", "salah-tulis.yaml"}, &stdout, &stderr)
		if code != 1 {
			t.Fatalf("exit code = %d, want 1; stderr: %s", code, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("stdout must be empty: %q", stdout.String())
		}
		msg := stderr.String()
		for _, want := range []string{
			`salah-tulis.yaml`,
			"not found",
			"searched:\n  - " + filepath.Join(projectDir, ".alurai", "flows", "salah-tulis.yaml"),
			"\n  - " + filepath.Join(globalFlowsDir, "salah-tulis.yaml"),
			"available flows:",
			"ringkas-dokumen.yaml",
		} {
			if !strings.Contains(msg, want) {
				t.Errorf("stderr %q is missing %q", msg, want)
			}
		}
	})

	t.Run("validate supports bare filename relative to cwd", func(t *testing.T) {
		writeTestFlow(t, projectDir, filepath.Join(".alurai", "flows", "ringkas-dokumen.yaml"),
			strings.Replace(flagBugfixFlowYAML, "name: bugfix", "name: ringkas-project", 1))
		t.Chdir(projectDir)
		var stdout, stderr bytes.Buffer
		code := run([]string{"validate", "-flow", "ringkas-dokumen.yaml"}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("validate exit = %d, want 0; stderr: %s", code, stderr.String())
		}
		if got, want := stdout.String(), "OK: \"ringkas-project\", 1 step\n"; got != want {
			t.Errorf("stdout = %q, want %q", got, want)
		}
	})
}

func TestDefaultFlowCanonicalInsideFlowsDir(t *testing.T) {
	isolateGlobalConfig(t)
	projectDir := t.TempDir()
	writeTestFlow(t, projectDir, filepath.Join(".alurai", "flow.yaml"), flagDefaultFlowYAML)
	writeTestFlow(t, projectDir, filepath.Join(".alurai", "flows", "flow.yaml"), flagBugfixFlowYAML)
	t.Chdir(projectDir)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"validate"}, &stdout, &stderr); code != 0 {
		t.Fatalf("validate exit = %d; stderr: %s", code, stderr.String())
	}
	if got, want := stdout.String(), "OK: \"bugfix\", 1 step\n"; got != want {
		t.Errorf("stdout = %q, want canonical flows/flow.yaml %q", got, want)
	}

	if err := os.Remove(filepath.Join(projectDir, ".alurai", "flows", "flow.yaml")); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"validate"}, &stdout, &stderr); code != 0 {
		t.Fatalf("validate legacy exit = %d; stderr: %s", code, stderr.String())
	}
	if got, want := stdout.String(), "OK: \"default\", 1 step\n"; got != want {
		t.Errorf("stdout = %q, want legacy %q", got, want)
	}
}
