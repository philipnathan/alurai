package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alurai/internal/engine"
)

const fakeChildAPIScript = `#!/bin/sh
LOG="$FAKE_CHILD_LOG"
printf '%s\n' "$*" >> "$LOG"
method=""; path=""; prev=""; data=""
for a in "$@"; do
  if [ "$prev" = "--data" ]; then data="$a"; fi
  case "$a" in
    get|post|delete) method="$a" ;;
  esac
  case "$a" in
    /api/*) path="$a" ;;
  esac
  prev="$a"
done
case "$method $path" in
  "post /api/session")
    printf '%s' "$data" > "$FAKE_CHILD_CREATE"
    printf '%s\n' '{"data":{"id":"ses_child_1","parentID":"ses_parent","outcome":""}}'
    ;;
  "post /api/session/ses_child_1/prompt")
    if [ -n "$FAKE_CHILD_PROMPT_ERROR" ]; then
      printf 'HTTP %s Error\n' "$FAKE_CHILD_PROMPT_ERROR" >&2
      printf 'SENTINEL_PROMPT_ERROR_QA\n' >&2
      exit 1
    fi
    printf '%s' "$data" > "$FAKE_CHILD_PROMPT"
    printf '%s\n' '{"data":{}}'
    ;;
  "post /api/session/ses_child_1/interrupt")
    : > "$FAKE_CHILD_INTERRUPT"
    printf '%s\n' '{"data":{}}'
    ;;
  "get /api/session/ses_child_1")
    if [ -n "$FAKE_CHILD_404" ]; then
      printf '%s\n' '{"_tag":"SessionNotFoundError","sessionID":"ses_child_1","message":"Session not found: ses_child_1"}'
      printf '%s\n' 'HTTP 404 Not Found' >&2
      exit 1
    fi
    n=0
    if [ -f "$FAKE_CHILD_POLLS" ]; then n=$(cat "$FAKE_CHILD_POLLS"); fi
    n=$((n+1))
    printf '%s' "$n" > "$FAKE_CHILD_POLLS"
    if [ -n "$FAKE_CHILD_FAIL_POLLS" ] && [ "$n" -le "$FAKE_CHILD_FAIL_POLLS" ]; then
      printf '%s\n' 'UnknownError: transient poll failure' >&2
      exit 1
    fi
    if [ -n "$FAKE_CHILD_RUNNING_POLLS" ] && [ "$n" -le "$FAKE_CHILD_RUNNING_POLLS" ]; then
      printf '%s\n' '{"data":{"id":"ses_child_1","parentID":"ses_parent","outcome":""}}'
      exit 0
    fi
    if [ -n "$FAKE_CHILD_IDLE_FALLBACK" ]; then
      printf '%s\n' '{"data":{"id":"ses_child_1","parentID":"ses_parent","outcome":"","time":{"busy":10,"idle":20}}}'
      exit 0
    fi
    printf '{"data":{"id":"ses_child_1","parentID":"ses_parent","outcome":"%s"}}\n' "${FAKE_CHILD_OUTCOME:-succeeded}"
    ;;
  "get /api/session/ses_child_1/message?type=idle&order=desc&limit=1")
    printf '{"data":'; cat "$FAKE_CHILD_IDLE_MESSAGES"; printf ',"cursor":{"next":null}}\n'
    ;;
  "get /api/session/ses_child_1/message?order=asc&limit=200")
    if [ -n "$FAKE_CHILD_PAGINATED" ]; then
      printf '{"data":'; cat "$FAKE_CHILD_MESSAGES"; printf ',"cursor":{"next":"PAGE2"}}\n'
    else
      printf '{"data":'; cat "$FAKE_CHILD_MESSAGES"; printf ',"cursor":{"next":null}}\n'
    fi
    ;;
  "get /api/session/ses_child_1/message?limit=200&cursor=PAGE2")
    printf '{"data":'; cat "$FAKE_CHILD_MESSAGES_P2"; printf ',"cursor":{"next":null}}\n'
    ;;
  *)
    printf 'unexpected api call: %s %s\n' "$method" "$path" >&2
    exit 1
    ;;
esac
`

type childFixture struct {
	script   string
	logPath  string
	create   string
	prompt   string
	msgPath  string
	p2Path   string
	idlePath string
	polls    string
}

func setupFakeChildAPI(t *testing.T, outcome string) childFixture {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-opencode")
	if err := os.WriteFile(script, []byte(fakeChildAPIScript), 0o755); err != nil {
		t.Fatal(err)
	}
	fx := childFixture{
		script:   script,
		logPath:  filepath.Join(dir, "calls.log"),
		create:   filepath.Join(dir, "create.json"),
		prompt:   filepath.Join(dir, "prompt.json"),
		msgPath:  filepath.Join(dir, "messages.json"),
		p2Path:   filepath.Join(dir, "messages-p2.json"),
		idlePath: filepath.Join(dir, "idle-messages.json"),
		polls:    filepath.Join(dir, "polls.count"),
	}

	messages := `[
  {"id":"m3","type":"assistant","time":{"created":30},"content":[{"type":"text","text":"final answer"}]},
  {"id":"m2","type":"assistant","time":{"created":20},"content":[{"type":"text","text":"first part"},{"type":"tool","id":"t1","name":"shell","state":{"status":"error"}}]},
  {"id":"m1","type":"user","time":{"created":10},"text":"hello"}
]`
	if err := os.WriteFile(fx.msgPath, []byte(messages), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fx.p2Path, []byte(`[]`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fx.idlePath, []byte(`[]`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_CHILD_LOG", fx.logPath)
	t.Setenv("FAKE_CHILD_CREATE", fx.create)
	t.Setenv("FAKE_CHILD_PROMPT", fx.prompt)
	t.Setenv("FAKE_CHILD_INTERRUPT", filepath.Join(dir, "interrupted"))
	t.Setenv("FAKE_CHILD_POLLS", fx.polls)
	t.Setenv("FAKE_CHILD_MESSAGES", fx.msgPath)
	t.Setenv("FAKE_CHILD_MESSAGES_P2", fx.p2Path)
	t.Setenv("FAKE_CHILD_IDLE_MESSAGES", fx.idlePath)
	t.Setenv("FAKE_CHILD_OUTCOME", outcome)
	t.Setenv("OPENCODE_API_SERVER", "http://127.0.0.1:9999")
	return fx
}

func newTestChildHarness(script string) *ChildHarness {
	h := NewChildSessions(script, "ses_parent")
	h.PollInterval = time.Millisecond
	h.MaxPollInterval = 3 * time.Millisecond
	return h
}

func assertNoInboxRequests(t *testing.T, logPath string) {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read child api call log: %v", err)
	}
	callLog := string(data)
	for _, forbidden := range []string{"/" + "inbox", "delete "} {
		if strings.Contains(callLog, forbidden) {
			t.Errorf("child harness must not call the parent inbox (%q):\n%s", forbidden, callLog)
		}
	}
}

func TestChildHarnessRun(t *testing.T) {
	fx := setupFakeChildAPI(t, "succeeded")
	h := newTestChildHarness(fx.script)
	dir := t.TempDir()

	res, err := h.Run(context.Background(), engine.AgentRequest{
		Dir:    dir,
		Prompt: "Solve: {{ .Input }}",
		Agent:  "build",
		Model:  "provider/model#high",
		Title:  "Alurai: spec",
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.SessionID != "ses_child_1" {
		t.Errorf("SessionID = %q", res.SessionID)
	}
	if res.Output != "first part\nfinal answer" {
		t.Errorf("Output = %q, want chronological text", res.Output)
	}
	if res.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0", res.ExitCode)
	}
	if res.ToolErrors != 1 {
		t.Errorf("ToolErrors = %d, want 1", res.ToolErrors)
	}
	if got := strings.Count(string(res.Raw), "\n"); got != 3 {
		t.Errorf("Raw has %d lines, want 3: %q", got, string(res.Raw))
	}

	var create map[string]any
	data, err := os.ReadFile(fx.create)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &create); err != nil {
		t.Fatal(err)
	}
	if create["parentID"] != "ses_parent" || create["title"] != "Alurai: spec" || create["agent"] != "build" {
		t.Errorf("create body = %v", create)
	}
	model, _ := create["model"].(map[string]any)
	if model["providerID"] != "provider" || model["id"] != "model" || model["variant"] != "high" {
		t.Errorf("model ref = %v", model)
	}

	var prompt map[string]string
	data, err = os.ReadFile(fx.prompt)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &prompt); err != nil {
		t.Fatal(err)
	}
	if prompt["text"] != "Solve: {{ .Input }}" {
		t.Errorf("prompt = %q", prompt["text"])
	}

	calls, err := os.ReadFile(fx.logPath)
	if err != nil {
		t.Fatal(err)
	}
	callLog := string(calls)
	if strings.Contains(callLog, "/wait") {
		t.Errorf("child harness must not call the experimental wait endpoint:\n%s", callLog)
	}
	for _, want := range []string{
		"--server http://127.0.0.1:9999",
		"--header x-opencode-directory: " + dir,
		"post /api/session",
		"post /api/session/ses_child_1/prompt",
		"get /api/session/ses_child_1 --header",
		"get /api/session/ses_child_1/message?order=asc&limit=200",
	} {
		if !strings.Contains(callLog, want) {
			t.Errorf("call log does not contain %q:\n%s", want, callLog)
		}
	}
	assertNoInboxRequests(t, fx.logPath)
}

func TestChildHarnessPollsUntilOutcome(t *testing.T) {
	fx := setupFakeChildAPI(t, "succeeded")
	t.Setenv("FAKE_CHILD_RUNNING_POLLS", "3")
	h := newTestChildHarness(fx.script)

	res, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Output != "first part\nfinal answer" {
		t.Errorf("Output = %q", res.Output)
	}
	calls, _ := os.ReadFile(fx.logPath)
	if got := strings.Count(string(calls), "get /api/session/ses_child_1 --header"); got != 4 {
		t.Errorf("session GET count = %d, want 4 (3 running + 1 finished)\n%s", got, calls)
	}
}

func TestChildHarnessRetriesTransientPollErrors(t *testing.T) {
	fx := setupFakeChildAPI(t, "succeeded")
	t.Setenv("FAKE_CHILD_FAIL_POLLS", "2")
	t.Setenv("FAKE_CHILD_RUNNING_POLLS", "3")
	interrupt := os.Getenv("FAKE_CHILD_INTERRUPT")
	h := newTestChildHarness(fx.script)

	res, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
	if err != nil {
		t.Fatalf("Run must recover from transient poll errors: %v", err)
	}
	if res.Output != "first part\nfinal answer" || res.ExitCode != 0 {
		t.Errorf("result = %+v", res)
	}
	calls, _ := os.ReadFile(fx.logPath)
	if got := strings.Count(string(calls), "get /api/session/ses_child_1 --header"); got != 4 {
		t.Errorf("session GET count = %d, want 4\n%s", got, calls)
	}
	if _, err := os.Stat(interrupt); err == nil {
		t.Errorf("transient poll errors must not interrupt the child session")
	}
	assertNoInboxRequests(t, fx.logPath)
}

func TestChildHarnessPermanentPollErrorFails(t *testing.T) {
	fx := setupFakeChildAPI(t, "succeeded")
	t.Setenv("FAKE_CHILD_404", "1")
	h := newTestChildHarness(fx.script)

	start := time.Now()
	_, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
	if err == nil {
		t.Fatal("404 session lookup must fail")
	}
	if !strings.Contains(err.Error(), "HTTP 404 Not Found") {
		t.Errorf("error = %v, want HTTP 404 detail", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("permanent error retried too long: %s", time.Since(start))
	}
	if _, statErr := os.Stat(os.Getenv("FAKE_CHILD_INTERRUPT")); statErr == nil {
		t.Errorf("404 must not call interrupt")
	}
	assertNoInboxRequests(t, fx.logPath)
}

func TestChildHarnessPaginatesMessages(t *testing.T) {
	fx := setupFakeChildAPI(t, "succeeded")
	t.Setenv("FAKE_CHILD_PAGINATED", "1")
	// Page 1 has the older messages, page 2 has the newest assistant message.
	if err := os.WriteFile(fx.msgPath, []byte(`[
  {"id":"m1","type":"user","time":{"created":10},"text":"hello"},
  {"id":"m2","type":"assistant","time":{"created":20},"content":[{"type":"text","text":"first part"},{"type":"tool","id":"t1","name":"shell","state":{"status":"error"}}]}
]`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fx.p2Path, []byte(`[
  {"id":"m3","type":"assistant","time":{"created":30},"content":[{"type":"text","text":"final answer"}]},
  {"id":"idle1","type":"idle","time":{"created":40},"outcome":"succeeded"}
]`), 0o644); err != nil {
		t.Fatal(err)
	}
	h := newTestChildHarness(fx.script)

	res, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Output != "first part\nfinal answer" {
		t.Errorf("Output = %q, want text from both pages", res.Output)
	}
	if res.ToolErrors != 1 {
		t.Errorf("ToolErrors = %d, want 1", res.ToolErrors)
	}
	if got := strings.Count(string(res.Raw), "\n"); got != 4 {
		t.Errorf("Raw has %d lines, want 4:\n%s", got, res.Raw)
	}
	calls, _ := os.ReadFile(fx.logPath)
	if !strings.Contains(string(calls), "cursor=PAGE2") {
		t.Errorf("second page was not requested:\n%s", calls)
	}
}

func TestChildHarnessIdleOutcomeFallback(t *testing.T) {
	fx := setupFakeChildAPI(t, "succeeded")
	t.Setenv("FAKE_CHILD_IDLE_FALLBACK", "1")
	if err := os.WriteFile(fx.idlePath, []byte(`[
  {"id":"idle1","type":"idle","time":{"created":40},"outcome":"succeeded"}
]`), 0o644); err != nil {
		t.Fatal(err)
	}
	h := newTestChildHarness(fx.script)

	res, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.ExitCode != 0 || res.Output != "first part\nfinal answer" {
		t.Errorf("result = %+v", res)
	}
	calls, _ := os.ReadFile(fx.logPath)
	if !strings.Contains(string(calls), "message?type=idle&order=desc&limit=1") {
		t.Errorf("idle fallback endpoint was not called:\n%s", calls)
	}
}

func TestChildHarnessFailedOutcome(t *testing.T) {
	fx := setupFakeChildAPI(t, "failed")
	h := newTestChildHarness(fx.script)
	res, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
	if err == nil {
		t.Fatal("failed child outcome must return an error")
	}
	if !strings.Contains(err.Error(), `outcome "failed"`) {
		t.Errorf("error = %v, want failed outcome", err)
	}
	if res.SessionID != "ses_child_1" || res.ExitCode != -1 {
		t.Errorf("result = %+v", res)
	}
	if res.Output == "" {
		t.Errorf("failure result should still include collected output")
	}
	assertNoInboxRequests(t, fx.logPath)
}

func TestChildHarnessRequiresParentSession(t *testing.T) {
	h := NewChildSessions("opencode", "")
	if _, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"}); err == nil {
		t.Fatal("empty parent session must return an error")
	}
}

func TestChildHarnessCancellationInterruptsChild(t *testing.T) {
	fx := setupFakeChildAPI(t, "succeeded")
	t.Setenv("FAKE_CHILD_RUNNING_POLLS", "100000")
	interrupt := filepath.Join(t.TempDir(), "interrupted")
	t.Setenv("FAKE_CHILD_INTERRUPT", interrupt)

	h := newTestChildHarness(fx.script)
	h.PollInterval = 5 * time.Millisecond
	h.MaxPollInterval = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for i := 0; i < 200; i++ {
			if _, err := os.Stat(fx.polls); err == nil {
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
	}()

	start := time.Now()
	_, err := h.Run(ctx, engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
	if err == nil {
		t.Fatal("canceled child run must return an error")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("cancellation took too long: %s", time.Since(start))
	}
	if _, statErr := os.Stat(interrupt); statErr != nil {
		t.Errorf("child session was not interrupted: %v", statErr)
	}
	assertNoInboxRequests(t, fx.logPath)
}

func TestChildHarnessTimeoutInterruptsChild(t *testing.T) {
	fx := setupFakeChildAPI(t, "succeeded")
	t.Setenv("FAKE_CHILD_RUNNING_POLLS", "100000")
	interrupt := filepath.Join(t.TempDir(), "interrupted")
	t.Setenv("FAKE_CHILD_INTERRUPT", interrupt)

	h := newTestChildHarness(fx.script)
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()

	_, err := h.Run(ctx, engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
	if !errors.Is(err, engine.ErrTimeout) {
		t.Fatalf("error = %v, want engine.ErrTimeout", err)
	}
	if _, statErr := os.Stat(interrupt); statErr != nil {
		t.Errorf("timed-out child session was not interrupted: %v", statErr)
	}
	assertNoInboxRequests(t, fx.logPath)
}

func TestChildHarnessNoInboxRequests(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		fx := setupFakeChildAPI(t, "succeeded")
		h := newTestChildHarness(fx.script)
		res, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if res.ExitCode != 0 || res.Output != "first part\nfinal answer" || res.ToolErrors != 1 {
			t.Errorf("result = %+v", res)
		}
		assertNoInboxRequests(t, fx.logPath)
	})

	t.Run("prompt error", func(t *testing.T) {
		fx := setupFakeChildAPI(t, "succeeded")
		t.Setenv("FAKE_CHILD_PROMPT_ERROR", "500")
		h := newTestChildHarness(fx.script)
		_, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
		if err == nil {
			t.Fatal("prompt HTTP error must fail the run")
		}
		if !strings.Contains(err.Error(), "HTTP 500 Error") {
			t.Errorf("error = %v, want HTTP 500 detail", err)
		}
		if _, statErr := os.Stat(os.Getenv("FAKE_CHILD_INTERRUPT")); statErr == nil {
			t.Errorf("prompt error must not interrupt the child session")
		}
		assertNoInboxRequests(t, fx.logPath)
	})

	t.Run("permanent poll error", func(t *testing.T) {
		fx := setupFakeChildAPI(t, "succeeded")
		t.Setenv("FAKE_CHILD_404", "1")
		h := newTestChildHarness(fx.script)
		_, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
		if err == nil || !strings.Contains(err.Error(), "HTTP 404 Not Found") {
			t.Fatalf("error = %v, want HTTP 404 detail", err)
		}
		assertNoInboxRequests(t, fx.logPath)
	})

	t.Run("transient poll error recovers", func(t *testing.T) {
		fx := setupFakeChildAPI(t, "succeeded")
		t.Setenv("FAKE_CHILD_FAIL_POLLS", "2")
		t.Setenv("FAKE_CHILD_RUNNING_POLLS", "3")
		h := newTestChildHarness(fx.script)
		res, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if res.ExitCode != 0 {
			t.Errorf("result = %+v", res)
		}
		assertNoInboxRequests(t, fx.logPath)
	})

	t.Run("timeout", func(t *testing.T) {
		fx := setupFakeChildAPI(t, "succeeded")
		t.Setenv("FAKE_CHILD_RUNNING_POLLS", "100000")
		interrupt := filepath.Join(t.TempDir(), "interrupted")
		t.Setenv("FAKE_CHILD_INTERRUPT", interrupt)
		h := newTestChildHarness(fx.script)
		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		defer cancel()
		_, err := h.Run(ctx, engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
		if !errors.Is(err, engine.ErrTimeout) {
			t.Fatalf("error = %v, want engine.ErrTimeout", err)
		}
		if _, statErr := os.Stat(interrupt); statErr != nil {
			t.Errorf("timed-out child session was not interrupted: %v", statErr)
		}
		assertNoInboxRequests(t, fx.logPath)
	})

	t.Run("cancel", func(t *testing.T) {
		fx := setupFakeChildAPI(t, "succeeded")
		t.Setenv("FAKE_CHILD_RUNNING_POLLS", "100000")
		interrupt := filepath.Join(t.TempDir(), "interrupted")
		t.Setenv("FAKE_CHILD_INTERRUPT", interrupt)
		h := newTestChildHarness(fx.script)
		h.PollInterval = 5 * time.Millisecond
		h.MaxPollInterval = 10 * time.Millisecond
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			for i := 0; i < 200; i++ {
				if _, err := os.Stat(fx.polls); err == nil {
					cancel()
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
			cancel()
		}()
		_, err := h.Run(ctx, engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
		if _, statErr := os.Stat(interrupt); statErr != nil {
			t.Errorf("child session was not interrupted: %v", statErr)
		}
		assertNoInboxRequests(t, fx.logPath)
	})

	t.Run("failed outcome", func(t *testing.T) {
		fx := setupFakeChildAPI(t, "failed")
		h := newTestChildHarness(fx.script)
		_, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
		if err == nil || !strings.Contains(err.Error(), `outcome "failed"`) {
			t.Fatalf("error = %v, want failed outcome", err)
		}
		assertNoInboxRequests(t, fx.logPath)
	})
}

func TestParseModelRef(t *testing.T) {
	tests := []struct {
		in      string
		want    map[string]string
		wantErr bool
	}{
		{"provider/model", map[string]string{"providerID": "provider", "id": "model"}, false},
		{"provider/model#high", map[string]string{"providerID": "provider", "id": "model", "variant": "high"}, false},
		{"provider/a/b", map[string]string{"providerID": "provider", "id": "a/b"}, false},
		{"", nil, true},
		{"nonslash", nil, true},
		{"/model", nil, true},
		{"provider/", nil, true},
	}
	for _, tc := range tests {
		got, err := parseModelRef(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("parseModelRef(%q) = %v, want error", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("parseModelRef(%q): %v", tc.in, err)
			continue
		}
		for k, v := range tc.want {
			if got[k] != v {
				t.Errorf("parseModelRef(%q)[%q] = %q, want %q", tc.in, k, got[k], v)
			}
		}
		if len(got) != len(tc.want) {
			t.Errorf("parseModelRef(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}
