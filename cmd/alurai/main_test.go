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
