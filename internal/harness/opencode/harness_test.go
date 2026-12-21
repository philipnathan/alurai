package opencode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alurai/internal/engine"
	"alurai/internal/logging"
)

func fixtureAbs(t *testing.T, name string) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("fixture path: %v", err)
	}
	return abs
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func writeScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-opencode")
	content := "#!/bin/sh\n" + body
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("write fake script: %v", err)
	}
	return path
}

func TestBuildArgs(t *testing.T) {
	tests := []struct {
		name string
		req  engine.AgentRequest
		want []string
	}{
		{
			name: "without agent and model",
			req:  engine.AgentRequest{Prompt: "Hello world"},
			want: []string{"run", "--format", "json", "--archived", "Hello world"},
		},
		{
			name: "with agent",
			req:  engine.AgentRequest{Agent: "build", Prompt: "Hello"},
			want: []string{"run", "--format", "json", "--archived", "--agent", "build", "Hello"},
		},
		{
			name: "with model",
			req:  engine.AgentRequest{Model: "opencode-go/deepseek-v4.1-flash", Prompt: "Hello"},
			want: []string{"run", "--format", "json", "--archived", "--model", "opencode-go/deepseek-v4.1-flash", "Hello"},
		},
		{
			name: "with agent and model",
			req:  engine.AgentRequest{Agent: "build", Model: "p/m", Prompt: "-prompt like a flag"},
			want: []string{"run", "--format", "json", "--archived", "--agent", "build", "--model", "p/m", "-prompt like a flag"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := BuildArgs(tc.req)
			if strings.Join(got, "\x00") != strings.Join(tc.want, "\x00") {
				t.Errorf("BuildArgs = %q, want %q", got, tc.want)
			}
			for _, a := range got {
				if a == "--auto" {
					t.Errorf("BuildArgs must not include --auto: %q", got)
				}
			}
		})
	}
}

func TestRunSuccessWithFakeScript(t *testing.T) {
	script := writeScript(t, "cat "+shellQuote(fixtureAbs(t, "success.ndjson"))+"\n")
	h := New(script)

	res, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Output != "OK" {
		t.Errorf("Output = %q, want OK", res.Output)
	}
	if res.SessionID != "ses_abc123" {
		t.Errorf("SessionID = %q", res.SessionID)
	}
	if res.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0", res.ExitCode)
	}
	if res.ToolErrors != 0 {
		t.Errorf("ToolErrors = %d, want 0", res.ToolErrors)
	}
	if len(res.Stderr) != 0 {
		t.Errorf("Stderr = %q, want empty", res.Stderr)
	}
	if got, want := string(res.Raw), string(readFixture(t, "success.ndjson")); got != want {
		t.Errorf("Raw does not match fixture stdout:\ngot:  %q\nwant: %q", got, want)
	}
}

func TestRunPassesArgsAndDir(t *testing.T) {
	// The script only emits events when the marker file exists in the working
	// directory (proving cmd.Dir = req.Dir), then echoes the received arguments.
	script := writeScript(t, `if [ -f dir-marker.txt ]; then
  printf '{"type":"text","sessionID":"ses_args","part":{"type":"text","text":"%s"}}\n' "$*"
fi
`)
	h := New(script)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "dir-marker.txt"), []byte("present"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := h.Run(context.Background(), engine.AgentRequest{
		Dir:    dir,
		Prompt: "TEST_PROMPT",
		Agent:  "build",
		Model:  "p/m",
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if want := "run --format json --archived --agent build --model p/m TEST_PROMPT"; res.Output != want {
		t.Errorf("Output = %q, want %q (wrong cmd.Dir or wrong args)", res.Output, want)
	}
}

func TestRunExit1MapsErrorAndFillsResult(t *testing.T) {
	script := writeScript(t,
		"cat "+shellQuote(fixtureAbs(t, "exit1.ndjson"))+"\n"+
			`echo "secret stderr line" >&2`+"\n"+
			"exit 1\n")
	h := New(script)

	res, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
	if err == nil {
		t.Fatal("exit 1 must return an error")
	}
	for _, part := range []string{"code 1", "Model not available", "secret stderr line"} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not contain %q", err.Error(), part)
		}
	}
	if errors.Is(err, engine.ErrTimeout) {
		t.Error("exit 1 error must not be treated as a timeout")
	}
	if res.ExitCode != 1 {
		t.Errorf("ExitCode = %d, want 1", res.ExitCode)
	}
	if res.SessionID != "ses_exit1" {
		t.Errorf("SessionID = %q, want ses_exit1", res.SessionID)
	}
	if res.ToolErrors != 1 {
		t.Errorf("ToolErrors = %d, want 1", res.ToolErrors)
	}
	if got, want := string(res.Raw), string(readFixture(t, "exit1.ndjson")); got != want {
		t.Errorf("Raw does not match stdout:\ngot:  %q\nwant: %q", got, want)
	}
	if !strings.Contains(string(res.Stderr), "secret stderr line") {
		t.Errorf("Stderr = %q", res.Stderr)
	}
	// The log-safe message must not contain stderr content.
	safe := engine.ErrorForLog(err)
	if strings.Contains(safe, "secret stderr line") {
		t.Errorf("ErrorForLog contains stderr content: %q", safe)
	}
	for _, part := range []string{"code 1", "Model not available"} {
		if !strings.Contains(safe, part) {
			t.Errorf("ErrorForLog %q does not contain %q", safe, part)
		}
	}
}

func TestRunErrorEventWithExit0(t *testing.T) {
	script := writeScript(t, "cat "+shellQuote(fixtureAbs(t, "error_event.ndjson"))+"\n")
	h := New(script)

	res, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
	if err == nil {
		t.Fatal("an error event with exit 0 must return an error")
	}
	if !strings.Contains(err.Error(), "Model unavailable: fake/missing") {
		t.Errorf("error = %q", err)
	}
	if res.Output != "" {
		t.Errorf("Output = %q, want empty", res.Output)
	}
	if res.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0", res.ExitCode)
	}
	if res.SessionID != "ses_err" {
		t.Errorf("SessionID = %q, want ses_err", res.SessionID)
	}
	if len(res.Raw) == 0 {
		t.Error("Raw must still be filled on error")
	}
}

func TestRunParseErrorReturnsRaw(t *testing.T) {
	script := writeScript(t, "cat "+shellQuote(fixtureAbs(t, "bad_line.ndjson"))+"\n")
	h := New(script)

	res, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
	if err == nil {
		t.Fatal("a broken line must return an error")
	}
	var pe *ParseError
	if !errors.As(err, &pe) {
		t.Fatalf("error is not *ParseError: %T %v", err, err)
	}
	if pe.Line != 3 {
		t.Errorf("Line = %d, want 3", pe.Line)
	}
	if got, want := string(res.Raw), string(readFixture(t, "bad_line.ndjson")); got != want {
		t.Errorf("Raw does not match stdout:\ngot:  %q\nwant: %q", got, want)
	}
	if res.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0", res.ExitCode)
	}
	if res.SessionID != "ses_bad" {
		t.Errorf("partial SessionID = %q, want ses_bad", res.SessionID)
	}
	if strings.Contains(engine.ErrorForLog(err), "broken") {
		t.Errorf("ErrorForLog contains the NDJSON snippet: %q", engine.ErrorForLog(err))
	}
}

func TestRunEmptyStdoutIsNotAdapterError(t *testing.T) {
	script := writeScript(t, "exit 0\n")
	h := New(script)

	res, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
	if err != nil {
		t.Fatalf("empty stdout with exit 0 is not an adapter error: %v", err)
	}
	if res.Output != "" {
		t.Errorf("Output = %q, want empty", res.Output)
	}
	if res.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0", res.ExitCode)
	}
	if len(res.Raw) != 0 {
		t.Errorf("Raw = %q, want empty", res.Raw)
	}
}

func TestRunTimeout(t *testing.T) {
	script := writeScript(t, "exec sleep 5\n")
	h := New(script)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	res, err := h.Run(ctx, engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("timeout must return an error")
	}
	if !errors.Is(err, engine.ErrTimeout) {
		t.Errorf("error %v must wrap engine.ErrTimeout", err)
	}
	if elapsed > 3*time.Second {
		t.Errorf("timeout took too long: %s", elapsed)
	}
	if res.ExitCode != -1 {
		t.Errorf("ExitCode = %d, want -1 (process killed)", res.ExitCode)
	}
	if len(res.Raw) != 0 {
		t.Errorf("Raw = %q, want empty", res.Raw)
	}
}

func TestRunCanceledContext(t *testing.T) {
	script := writeScript(t, "exec sleep 5\n")
	h := New(script)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := h.Run(ctx, engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
	if err == nil {
		t.Fatal("a canceled context must return an error")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error %v must wrap context.Canceled", err)
	}
	if errors.Is(err, engine.ErrTimeout) {
		t.Errorf("cancellation must not be treated as a timeout: %v", err)
	}
	if res.ExitCode != -1 {
		t.Errorf("ExitCode = %d, want -1", res.ExitCode)
	}
}

func TestHelperProcessInterrupt(t *testing.T) {
	if os.Getenv("ALURAI_HELPER_PROCESS") != "1" {
		return
	}
	ready := os.Getenv("ALURAI_HELPER_READY")
	marker := os.Getenv("ALURAI_HELPER_MARKER")
	if err := os.WriteFile(ready, []byte("ready"), 0o644); err != nil {
		os.Exit(2)
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	<-sig
	_ = os.WriteFile(marker, []byte("interrupted"), 0o644)
	os.Exit(130)
}

func TestRunCancelSendsInterruptToProcessGroup(t *testing.T) {
	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	marker := filepath.Join(dir, "interrupted")
	t.Setenv("ALURAI_HELPER_PROCESS", "1")
	t.Setenv("ALURAI_HELPER_READY", ready)
	t.Setenv("ALURAI_HELPER_MARKER", marker)

	script := writeScript(t, "exec "+shellQuote(os.Args[0])+" -test.run='^TestHelperProcessInterrupt$' -- \"$@\"\n")
	h := New(script)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for i := 0; i < 200; i++ {
			if _, err := os.Stat(ready); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	start := time.Now()
	res, err := h.Run(ctx, engine.AgentRequest{Dir: dir, Prompt: "hello"})
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("a canceled context must return an error")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	if elapsed > 3*time.Second {
		t.Errorf("cancellation took too long: %s", elapsed)
	}
	if res.ExitCode != 130 {
		t.Errorf("ExitCode = %d, want 130 (handled interrupt)", res.ExitCode)
	}
	if _, statErr := os.Stat(marker); statErr != nil {
		t.Errorf("child did not receive SIGINT: %v", statErr)
	}
}

func TestRunBinaryNotFound(t *testing.T) {
	h := New("alurai-opencode-missing-xyz")
	res, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
	if err == nil {
		t.Fatal("a missing binary must return an error")
	}
	if !strings.Contains(err.Error(), "failed to run") {
		t.Errorf("error = %q", err)
	}
	if res.ExitCode != -1 {
		t.Errorf("ExitCode = %d, want -1", res.ExitCode)
	}
}

func TestRunLoggingDebugWarnAndNoLeak(t *testing.T) {
	script := writeScript(t,
		`printf '%s\n' '{"type":"step_start","sessionID":"ses_log"}'`+"\n"+
			`printf '%s\n' '{"type":"tool_use","sessionID":"ses_log","part":{"type":"tool-use","tool":"bash","state":{"status":"error","error":"STDERR_SECRET_999"}}}'`+"\n"+
			`printf '%s\n' '{"type":"text","sessionID":"ses_log","part":{"type":"text","text":"OUTPUT_SECRET_XYZ"}}'`+"\n"+
			`echo "STDERR_SECRET_999" >&2`+"\n")
	h := New(script)

	var buf bytes.Buffer
	logger := logging.NewJSONLogger(&buf, slog.LevelDebug,
		slog.String("run_id", "20261220T123045Z-a1b2c3d4"),
		slog.String("flow_name", "test-log"),
	)
	ctx := logging.WithLogger(context.Background(), logger)
	prompt := "PROMPT_SECRET_ABC"

	res, err := h.Run(ctx, engine.AgentRequest{Dir: t.TempDir(), Prompt: prompt, Agent: "build", Model: "p/m"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Output != "OUTPUT_SECRET_XYZ" {
		t.Errorf("Output = %q", res.Output)
	}
	if res.ToolErrors != 1 {
		t.Errorf("ToolErrors = %d, want 1", res.ToolErrors)
	}

	rawLog := buf.String()
	for _, secret := range []string{prompt, "OUTPUT_SECRET_XYZ", "STDERR_SECRET_999", `"type":"text"`, `"type":"step_start"`, `"type":"tool_use"`} {
		if strings.Contains(rawLog, secret) {
			t.Errorf("log leaks %q:\n%s", secret, rawLog)
		}
	}

	var records []map[string]any
	sc := bufio.NewScanner(&buf)
	for sc.Scan() {
		var rec map[string]any
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			t.Fatalf("log line is not valid JSON: %v (%q)", err, sc.Text())
		}
		records = append(records, rec)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}

	byMsg := map[string]map[string]any{}
	for _, rec := range records {
		msg, _ := rec["msg"].(string)
		if _, exists := byMsg[msg]; !exists {
			byMsg[msg] = rec
		}
		if rec["component"] != "harness.opencode" {
			t.Errorf("component = %v on %q", rec["component"], msg)
		}
		if rec["run_id"] != "20261220T123045Z-a1b2c3d4" || rec["flow_name"] != "test-log" {
			t.Errorf("fixed attributes missing on %q: %v", msg, rec)
		}
	}

	argsLog, ok := byMsg["opencode run args"]
	if !ok {
		t.Fatalf("missing DEBUG log opencode run args: %v", records)
	}
	if argsLog["level"] != "DEBUG" {
		t.Errorf("opencode run args level = %v, want DEBUG", argsLog["level"])
	}
	if argsLog["bin"] != script || argsLog["agent"] != "build" || argsLog["model"] != "p/m" {
		t.Errorf("args attributes incomplete: %v", argsLog)
	}
	if argsLog["prompt_bytes"] != float64(len(prompt)) {
		t.Errorf("prompt_bytes = %v, want %d", argsLog["prompt_bytes"], len(prompt))
	}

	finLog, ok := byMsg["opencode run finished"]
	if !ok {
		t.Fatalf("missing log opencode run finished: %v", records)
	}
	if finLog["session_id"] != "ses_log" || finLog["exit_code"] != float64(0) || finLog["tool_errors"] != float64(1) {
		t.Errorf("summary attributes mismatch: %v", finLog)
	}
	if _, ok := finLog["duration_ms"]; !ok {
		t.Errorf("duration_ms missing: %v", finLog)
	}
	counts, ok := finLog["event_counts"].(map[string]any)
	if !ok {
		t.Fatalf("event_counts is not an object: %v", finLog["event_counts"])
	}
	if counts["text"] != float64(1) || counts["tool_use"] != float64(1) || counts["step_start"] != float64(1) {
		t.Errorf("event_counts = %v", counts)
	}

	warnLog, ok := byMsg["tool errors detected"]
	if !ok {
		t.Fatalf("missing WARN log tool errors detected: %v", records)
	}
	if warnLog["level"] != "WARN" || warnLog["tool_errors"] != float64(1) {
		t.Errorf("WARN log mismatch: %v", warnLog)
	}
}

func TestRunLoggingInfoHidesDebug(t *testing.T) {
	script := writeScript(t, "cat "+shellQuote(fixtureAbs(t, "success.ndjson"))+"\n")
	h := New(script)

	var buf bytes.Buffer
	ctx := logging.WithLogger(context.Background(), logging.NewJSONLogger(&buf, slog.LevelInfo))
	if _, err := h.Run(ctx, engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if buf.Len() != 0 {
		t.Errorf("INFO level must not write adapter DEBUG logs: %q", buf.String())
	}
}
