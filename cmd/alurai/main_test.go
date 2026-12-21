package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunNoArgsAndUnknownCommand(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"no arguments", nil},
		{"unknown command", []string{"fly"}},
		{"unknown global flag", []string{"-x"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(tc.args, &stdout, &stderr); code != 2 {
				t.Errorf("exit code = %d, want 2", code)
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout must be empty, got: %q", stdout.String())
			}
			if !strings.Contains(stderr.String(), "Usage:") {
				t.Errorf("stderr does not contain usage: %q", stderr.String())
			}
			if tc.name == "no arguments" && !strings.Contains(stderr.String(), "-save-output") {
				t.Errorf("usage does not mention -save-output: %q", stderr.String())
			}
		})
	}
}

func TestUsageDocumentsFlowFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(nil, &stdout, &stderr); code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	usage := stderr.String()
	for _, want := range []string{
		"alurai validate [-flow string] [flow.yaml]",
		"[-save-output] [-flow string] [flow.yaml]",
		"-flow string",
		"<dir>/.alurai/flows then the global alurai/flows directory",
		"never falls back to the default flow.yaml",
		"cannot be combined with a positional [flow.yaml]",
		"relative to the shell cwd",
	} {
		if !strings.Contains(usage, want) {
			t.Errorf("usage does not contain %q:\n%s", want, usage)
		}
	}

	for _, args := range [][]string{
		{"run", "-help"},
		{"validate", "-help"},
	} {
		stdout.Reset()
		stderr.Reset()
		if code := run(args, &stdout, &stderr); code != 2 {
			t.Errorf("%v exit code = %d, want 2", args, code)
		}
		help := stderr.String()
		for _, want := range []string{"-flow", "never falls back to the default flow.yaml", "cannot be combined with a positional"} {
			if !strings.Contains(help, want) {
				t.Errorf("%v help does not contain %q:\n%s", args, want, help)
			}
		}
	}
}
