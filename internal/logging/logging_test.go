package logging

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"
)

func TestParseLevel(t *testing.T) {
	valid := []struct {
		in   string
		want slog.Level
	}{
		{"debug", slog.LevelDebug},
		{"info", slog.LevelInfo},
		{"warn", slog.LevelWarn},
		{"error", slog.LevelError},
		{"DEBUG", slog.LevelDebug},
		{"Info", slog.LevelInfo},
		{"WARN", slog.LevelWarn},
		{"Error", slog.LevelError},
		{" info ", slog.LevelInfo},
	}
	for _, tc := range valid {
		got, err := ParseLevel(tc.in)
		if err != nil {
			t.Errorf("ParseLevel(%q) error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseLevel(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}

	invalid := []string{"", "trace", "warning", "fatal", "verbose", "infoo"}
	for _, in := range invalid {
		if _, err := ParseLevel(in); err == nil {
			t.Errorf("ParseLevel(%q) must return an error", in)
		}
	}
}

func TestContextLogger(t *testing.T) {
	fallback := FromContext(context.Background())
	if fallback == nil {
		t.Fatal("FromContext without a logger must not return nil")
	}
	// The fallback logger discards output and is safe to use.
	fallback.Info("not shown", "key", "value")

	var nilCtx context.Context
	if FromContext(nilCtx) == nil {
		t.Fatal("FromContext(nil) must not return nil")
	}

	var buf bytes.Buffer
	custom := NewJSONLogger(&buf, slog.LevelInfo)
	ctx := WithLogger(context.Background(), custom)
	if got := FromContext(ctx); got != custom {
		t.Fatal("FromContext did not return the stored logger")
	}

	// WithLogger(ctx, nil) still provides a non-nil logger.
	ctxNil := WithLogger(context.Background(), nil)
	if FromContext(ctxNil) == nil {
		t.Fatal("WithLogger(nil) must not produce a nil logger")
	}

	if buf.Len() != 0 {
		t.Errorf("discard logger wrote output: %q", buf.String())
	}
}

func TestNewJSONLoggerFormat(t *testing.T) {
	var buf bytes.Buffer
	logger := NewJSONLogger(
		&buf,
		slog.LevelDebug,
		slog.String("run_id", "20261220T123045Z-a1b2c3d4"),
		slog.String("flow_name", "feature"),
	)
	logger.Debug("hello\nworld", slog.String("component", "engine"), slog.Int("step_index", 1), slog.Float64("ratio", 1.5))
	logger.Info("done", slog.String("component", "engine"))

	lines := scanLines(t, &buf)
	if len(lines) != 2 {
		t.Fatalf("line count = %d, want 2: %q", len(lines), buf.String())
	}

	for i, line := range lines {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("line %d is not valid JSON: %v (%q)", i+1, err, line)
		}
		for _, key := range []string{"time", "level", "msg", "run_id", "flow_name"} {
			if _, ok := rec[key]; !ok {
				t.Errorf("line %d is missing field %q: %s", i+1, key, line)
			}
		}
		if rec["run_id"] != "20261220T123045Z-a1b2c3d4" {
			t.Errorf("run_id = %v", rec["run_id"])
		}
		if rec["flow_name"] != "feature" {
			t.Errorf("flow_name = %v", rec["flow_name"])
		}
		ts, ok := rec["time"].(string)
		if !ok {
			t.Fatalf("time is not a string: %v", rec["time"])
		}
		if !bytes.HasSuffix([]byte(ts), []byte("Z")) {
			t.Errorf("timestamp is not UTC (does not end in Z): %q", ts)
		}
		parsed, err := time.Parse(time.RFC3339, ts)
		if err != nil {
			t.Errorf("timestamp %q is not RFC3339: %v", ts, err)
		} else if _, offset := parsed.Zone(); offset != 0 {
			t.Errorf("timestamp %q is not UTC (offset %d)", ts, offset)
		}
	}

	var first map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	if first["level"] != "DEBUG" {
		t.Errorf("first line level = %v, want DEBUG", first["level"])
	}
	if first["msg"] != "hello\nworld" {
		t.Errorf("msg = %q", first["msg"])
	}
	if first["component"] != "engine" {
		t.Errorf("component = %v", first["component"])
	}
	if first["step_index"] != float64(1) {
		t.Errorf("step_index = %v", first["step_index"])
	}
}

func TestNewJSONLoggerLevelFiltering(t *testing.T) {
	var buf bytes.Buffer
	logger := NewJSONLogger(&buf, slog.LevelWarn, slog.String("component", "test"))
	logger.Debug("debug")
	logger.Info("info")
	logger.Warn("warn")
	logger.Error("error")

	lines := scanLines(t, &buf)
	if len(lines) != 2 {
		t.Fatalf("line count = %d, want 2: %q", len(lines), buf.String())
	}
	msgs := make([]string, 0, len(lines))
	for _, line := range lines {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		msgs = append(msgs, rec["msg"].(string))
		if rec["component"] != "test" {
			t.Errorf("component = %v", rec["component"])
		}
	}
	if msgs[0] != "warn" || msgs[1] != "error" {
		t.Errorf("msg = %v, want [warn error]", msgs)
	}

	// A nil writer must not panic.
	NewJSONLogger(nil, slog.LevelInfo).Info("safe")
}

func scanLines(t *testing.T, r io.Reader) []string {
	t.Helper()
	var lines []string
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	return lines
}
