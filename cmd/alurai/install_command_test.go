package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"alurai/examples"
)

func TestInstallCommandProjectLocal(t *testing.T) {
	projectDir := t.TempDir()
	var stdout, stderr bytes.Buffer

	code := run([]string{"install-command", "-dir", projectDir}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	target := filepath.Join(projectDir, ".opencode", "plugins", "alurai.ts")
	pluginData, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read installed plugin: %v", err)
	}
	if string(pluginData) != examples.RunFlowPlugin {
		t.Errorf("installed plugin content differs from examples.RunFlowPlugin")
	}
	if _, err := os.Stat(filepath.Join(projectDir, ".opencode", "commands", "run-flow.md")); !os.IsNotExist(err) {
		t.Errorf("obsolete command file must not be installed")
	}
	if _, err := os.Stat(filepath.Join(projectDir, ".opencode", "agents", "alurai-runner.md")); !os.IsNotExist(err) {
		t.Errorf("obsolete agent file must not be installed")
	}
	for _, want := range []string{"plugin alurai", target} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout = %q, want %q", stdout.String(), want)
		}
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want empty", stderr.String())
	}
}

func TestInstallCommandExistingFileNeedsForce(t *testing.T) {
	projectDir := t.TempDir()
	target := filepath.Join(projectDir, ".opencode", "plugins", "alurai.ts")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("custom plugin"), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{"install-command", "-dir", projectDir}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "already exists") || !strings.Contains(stderr.String(), "-force") {
		t.Errorf("stderr = %q, want exists hint with -force", stderr.String())
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "custom plugin" {
		t.Errorf("existing file was modified without -force: %q", data)
	}

	stdout.Reset()
	stderr.Reset()
	code = run([]string{"install-command", "-dir", projectDir, "-force"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code with -force = %d, want 0; stderr: %s", code, stderr.String())
	}
	data, err = os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != examples.RunFlowPlugin {
		t.Errorf("file was not overwritten with plugin template")
	}
}

func TestInstallCommandUpgradeFromOldPluginWithFlowSupport(t *testing.T) {
	projectDir := t.TempDir()
	target := filepath.Join(projectDir, ".opencode", "plugins", "alurai.ts")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	oldPlugin := "// old plugin without flow selection\n"
	if err := os.WriteFile(target, []byte(oldPlugin), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if code := run([]string{"install-command", "-dir", projectDir}, &stdout, &stderr); code != 1 {
		t.Fatalf("without -force exit code = %d, want 1", code)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"install-command", "-dir", projectDir, "-force"}, &stdout, &stderr); code != 0 {
		t.Fatalf("with -force exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	if content != examples.RunFlowPlugin {
		t.Errorf("upgraded plugin differs from embedded plugin")
	}
	for _, want := range []string{"--flow", "-flow"} {
		if !strings.Contains(content, want) {
			t.Errorf("upgraded plugin does not contain %q", want)
		}
	}
}

func TestInstallCommandGlobalUsesXDGConfigHome(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	var stdout, stderr bytes.Buffer

	code := run([]string{"install-command", "-global"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	target := filepath.Join(xdg, "opencode", "plugins", "alurai.ts")
	pluginData, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read global plugin: %v", err)
	}
	if string(pluginData) != examples.RunFlowPlugin {
		t.Errorf("global plugin content differs from examples.RunFlowPlugin")
	}
	if !strings.Contains(stdout.String(), target) {
		t.Errorf("stdout = %q, want %q", stdout.String(), target)
	}
}

func TestInstallCommandRemovesLegacyTemplates(t *testing.T) {
	projectDir := t.TempDir()
	opencodeDir := filepath.Join(projectDir, ".opencode")
	legacyCommand := filepath.Join(opencodeDir, "commands", "run-flow.md")
	legacyAgent := filepath.Join(opencodeDir, "agents", "alurai-runner.md")
	if err := os.MkdirAll(filepath.Dir(legacyCommand), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(legacyAgent), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyCommand, []byte("---\nagent: alurai-runner\n---\n\n/run-flow $ARGUMENTS\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyAgent, []byte("---\nmode: primary\n---\n\nYou are the Alurai flow runner.\nCall `alurai_run` once.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{"install-command", "-dir", projectDir}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	for _, path := range []string{legacyCommand, legacyAgent} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("legacy file %s should have been removed", path)
		}
		if !strings.Contains(stdout.String(), "removed legacy OpenCode") || !strings.Contains(stdout.String(), path) {
			t.Errorf("stdout should report removal of %s:\n%s", path, stdout.String())
		}
	}
	if _, err := os.Stat(filepath.Join(opencodeDir, "plugins", "alurai.ts")); err != nil {
		t.Errorf("plugin was not installed: %v", err)
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want empty", stderr.String())
	}
}

func TestInstallCommandPreservesUserModifiedLegacyPaths(t *testing.T) {
	projectDir := t.TempDir()
	opencodeDir := filepath.Join(projectDir, ".opencode")
	customCommand := filepath.Join(opencodeDir, "commands", "run-flow.md")
	customAgent := filepath.Join(opencodeDir, "agents", "alurai-runner.md")
	if err := os.MkdirAll(filepath.Dir(customCommand), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(customAgent), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(customCommand, []byte("my custom command\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(customAgent, []byte("my custom agent\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{"install-command", "-dir", projectDir}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, stderr.String())
	}
	for _, path := range []string{customCommand, customAgent} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("user file %s must be preserved: %v", path, err)
		}
		if !strings.Contains(stderr.String(), path) {
			t.Errorf("stderr should note preserved file %s: %q", path, stderr.String())
		}
	}
}

func TestResolveGlobalConfigDir(t *testing.T) {
	tests := []struct {
		name    string
		xdg     string
		home    string
		want    string
		wantErr bool
	}{
		{
			name: "XDG_CONFIG_HOME takes precedence",
			xdg:  "/xdg",
			home: "/home/user",
			want: filepath.Join("/xdg", "opencode"),
		},
		{
			name: "home fallback",
			home: "/home/user",
			want: filepath.Join("/home/user", ".config", "opencode"),
		},
		{
			name:    "no config location",
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveGlobalConfigDir(tc.xdg, tc.home)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("resolveGlobalConfigDir() = %q, want error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveGlobalConfigDir() error: %v", err)
			}
			if got != tc.want {
				t.Errorf("resolveGlobalConfigDir() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestInstallCommandUsageErrors(t *testing.T) {
	file := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"unknown flag", []string{"install-command", "-x"}, "flag provided but not defined"},
		{"too many arguments", []string{"install-command", "extra"}, "too many arguments"},
		{"missing dir", []string{"install-command", "-dir", filepath.Join(t.TempDir(), "missing")}, "not found"},
		{"dir is a file", []string{"install-command", "-dir", file}, "is not a directory"},
		{"global with dir", []string{"install-command", "-global", "-dir", t.TempDir()}, "cannot be used with -global"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			var stdout, stderr bytes.Buffer
			if code := run(tc.args, &stdout, &stderr); code != 2 {
				t.Errorf("exit code = %d, want 2; stderr: %s", code, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want empty", stdout.String())
			}
			if !strings.Contains(stderr.String(), tc.wantErr) {
				t.Errorf("stderr = %q, want %q", stderr.String(), tc.wantErr)
			}
		})
	}
}
