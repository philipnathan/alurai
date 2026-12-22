package opencode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"alurai/internal/engine"
	"alurai/internal/logging"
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
  "get /api/session/ses_parent/inbox")
    if [ -n "$FAKE_CHILD_INBOX_ERROR" ]; then
      printf 'HTTP %s Error\n' "$FAKE_CHILD_INBOX_ERROR" >&2
      printf 'SENTINEL_INBOX_ERROR_QA\n' >&2
      exit 1
    fi
    if [ -n "$FAKE_CHILD_INBOX_BAD_JSON" ]; then
      printf '{"data": [SENTINEL_INBOX_PAYLOAD_QA'
      exit 0
    fi
    n=0
    if [ -f "$FAKE_CHILD_INBOX_POLLS" ]; then n=$(cat "$FAKE_CHILD_INBOX_POLLS"); fi
    n=$((n+1))
    printf '%s' "$n" > "$FAKE_CHILD_INBOX_POLLS"
    if [ -n "$FAKE_CHILD_INBOX_DELAY" ] && [ "$n" -le "$FAKE_CHILD_INBOX_DELAY" ]; then
      printf '%s\n' '{"data":[]}'
      exit 0
    fi
    if [ -f "$FAKE_CHILD_INBOX" ]; then
      printf '{"data":'; cat "$FAKE_CHILD_INBOX"; printf '}\n'
    else
      printf '%s\n' '{"data":[]}'
    fi
    ;;
  "delete /api/session/ses_parent/inbox/"*)
    if [ -n "$FAKE_CHILD_INBOX_DELETE_ERROR" ]; then
      printf 'HTTP %s Error\n' "$FAKE_CHILD_INBOX_DELETE_ERROR" >&2
      printf 'SENTINEL_INBOX_DELETE_QA\n' >&2
      exit 1
    fi
    id="${path#/api/session/ses_parent/inbox/}"
    if [ -n "$FAKE_CHILD_INBOX_DELETED" ]; then
      printf '%s\n' "$id" >> "$FAKE_CHILD_INBOX_DELETED"
    fi
    printf '%s\n' '{}'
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
	script       string
	logPath      string
	create       string
	prompt       string
	msgPath      string
	p2Path       string
	idlePath     string
	polls        string
	inbox        string
	inboxDeleted string
	inboxPolls   string
}

func setupFakeChildAPI(t *testing.T, outcome string) childFixture {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-opencode")
	if err := os.WriteFile(script, []byte(fakeChildAPIScript), 0o755); err != nil {
		t.Fatal(err)
	}
	fx := childFixture{
		script:       script,
		logPath:      filepath.Join(dir, "calls.log"),
		create:       filepath.Join(dir, "create.json"),
		prompt:       filepath.Join(dir, "prompt.json"),
		msgPath:      filepath.Join(dir, "messages.json"),
		p2Path:       filepath.Join(dir, "messages-p2.json"),
		idlePath:     filepath.Join(dir, "idle-messages.json"),
		polls:        filepath.Join(dir, "polls.count"),
		inbox:        filepath.Join(dir, "inbox.json"),
		inboxDeleted: filepath.Join(dir, "inbox-deleted.log"),
		inboxPolls:   filepath.Join(dir, "inbox-polls.count"),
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
	t.Setenv("FAKE_CHILD_INBOX", fx.inbox)
	t.Setenv("FAKE_CHILD_INBOX_DELETED", fx.inboxDeleted)
	t.Setenv("FAKE_CHILD_INBOX_POLLS", fx.inboxPolls)
	t.Setenv("OPENCODE_API_SERVER", "http://127.0.0.1:9999")
	return fx
}

func newTestChildHarness(script string) *ChildHarness {
	h := NewChildSessions(script, "ses_parent")
	h.PollInterval = time.Millisecond
	h.MaxPollInterval = 3 * time.Millisecond
	h.inboxCleanupTimeout = 100 * time.Millisecond
	h.inboxCleanupInterval = 10 * time.Millisecond
	return h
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

func writeInboxFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestChildHarnessCancelsOnlyOwnSubagentNotification(t *testing.T) {
	fx := setupFakeChildAPI(t, "succeeded")
	writeInboxFile(t, fx.inbox, `[
  {"id":"inb_own_1","type":"synthetic","payload":{"text":"<background-result kind=\"subagent\">SENTINEL_INBOX_QA</background-result>","metadata":{"source":"subagent","childID":"ses_child_1","agent":"build","state":"completed"}}},
  {"id":"inb_own_2","type":"synthetic","payload":{"metadata":{"source":"subagent","childID":"ses_child_1","agent":"build","state":"completed"}}},
  {"id":"inb_other_child","type":"synthetic","payload":{"metadata":{"source":"subagent","childID":"ses_child_other"}}},
  {"id":"inb_user","type":"user","payload":{"metadata":{"source":"subagent","childID":"ses_child_1"}}},
  {"id":"inb_other_source","type":"synthetic","payload":{"metadata":{"source":"automation","childID":"ses_child_1"}}},
  {"id":"inb_no_meta","type":"synthetic","payload":{"text":"hello"}}
]`)
	h := newTestChildHarness(fx.script)
	var childIDs []string
	h.OnChildSession = func(id string) { childIDs = append(childIDs, id) }

	res, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello", Title: "Alurai: spec"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Output != "first part\nfinal answer" || res.ExitCode != 0 || res.ToolErrors != 1 {
		t.Errorf("result changed by cleanup: %+v", res)
	}
	if len(childIDs) != 1 || childIDs[0] != "ses_child_1" {
		t.Errorf("OnChildSession = %v, want [ses_child_1]", childIDs)
	}
	deleted, err := os.ReadFile(fx.inboxDeleted)
	if err != nil {
		t.Fatalf("read deleted inbox ids: %v", err)
	}
	if got := string(deleted); got != "inb_own_1\ninb_own_2\n" {
		t.Errorf("deleted inbox items = %q, want only the two matching child items", got)
	}
	calls, _ := os.ReadFile(fx.logPath)
	callLog := string(calls)
	if strings.Contains(callLog, "delete /api/session/ses_parent/inbox/inb_other_child") ||
		strings.Contains(callLog, "delete /api/session/ses_parent/inbox/inb_user") ||
		strings.Contains(callLog, "delete /api/session/ses_parent/inbox/inb_other_source") ||
		strings.Contains(callLog, "delete /api/session/ses_parent/inbox/inb_no_meta") {
		t.Errorf("cleanup deleted an unrelated inbox item:\n%s", callLog)
	}
	if !strings.Contains(callLog, "get /api/session/ses_parent/inbox") {
		t.Errorf("inbox list was not called:\n%s", callLog)
	}
	var create map[string]any
	data, _ := os.ReadFile(fx.create)
	_ = json.Unmarshal(data, &create)
	if create["parentID"] != "ses_parent" || create["title"] != "Alurai: spec" {
		t.Errorf("create body changed: %v", create)
	}
}

func TestChildHarnessCleanupRetriesDelayedNotification(t *testing.T) {
	fx := setupFakeChildAPI(t, "succeeded")
	writeInboxFile(t, fx.inbox, `[
  {"id":"inb_delayed","type":"synthetic","payload":{"metadata":{"source":"subagent","childID":"ses_child_1"}}}
]`)
	t.Setenv("FAKE_CHILD_INBOX_DELAY", "3")
	h := newTestChildHarness(fx.script)
	h.inboxCleanupTimeout = 500 * time.Millisecond
	h.inboxCleanupInterval = 10 * time.Millisecond

	res, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.ExitCode != 0 || res.Output != "first part\nfinal answer" {
		t.Errorf("result = %+v", res)
	}
	deleted, err := os.ReadFile(fx.inboxDeleted)
	if err != nil {
		t.Fatalf("delayed notification was not cancelled: %v", err)
	}
	if string(deleted) != "inb_delayed\n" {
		t.Errorf("deleted = %q", deleted)
	}
	calls, _ := os.ReadFile(fx.logPath)
	if got := strings.Count(string(calls), "get /api/session/ses_parent/inbox"); got != 4 {
		t.Errorf("inbox GET count = %d, want 4 (3 empty + 1 with item)\n%s", got, calls)
	}
}

func TestChildHarnessCleanupIsBoundedWhenNotificationNeverArrives(t *testing.T) {
	fx := setupFakeChildAPI(t, "succeeded")
	writeInboxFile(t, fx.inbox, `[
  {"id":"inb_never","type":"synthetic","payload":{"metadata":{"source":"subagent","childID":"ses_child_1"}}}
]`)
	t.Setenv("FAKE_CHILD_INBOX_DELAY", "100000")
	h := newTestChildHarness(fx.script)
	h.inboxCleanupTimeout = 80 * time.Millisecond
	h.inboxCleanupInterval = 10 * time.Millisecond

	start := time.Now()
	res, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.ExitCode != 0 || res.Output != "first part\nfinal answer" {
		t.Errorf("result = %+v", res)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("bounded cleanup took too long: %s", elapsed)
	}
	if _, err := os.Stat(fx.inboxDeleted); err == nil {
		t.Errorf("unexpected inbox delete")
	}
	calls, _ := os.ReadFile(fx.logPath)
	gets := strings.Count(string(calls), "get /api/session/ses_parent/inbox")
	if gets < 1 || gets > 20 {
		t.Errorf("inbox GET count = %d, want bounded 1..20\n%s", gets, calls)
	}
}

func TestChildHarnessCleanupFailuresDoNotFailRunAndLogSafely(t *testing.T) {
	cases := []struct {
		name      string
		env       map[string]string
		inboxItem string
		wantLog   string
	}{
		{
			name:    "inbox HTTP error",
			env:     map[string]string{"FAKE_CHILD_INBOX_ERROR": "500"},
			wantLog: "cleanup list failed",
		},
		{
			name:    "inbox 404 no-op",
			env:     map[string]string{"FAKE_CHILD_INBOX_ERROR": "404"},
			wantLog: "cleanup unavailable",
		},
		{
			name:    "inbox malformed JSON",
			env:     map[string]string{"FAKE_CHILD_INBOX_BAD_JSON": "1"},
			wantLog: "cleanup list failed",
		},
		{
			name:      "delete HTTP error",
			inboxItem: `[{"id":"inb_own","type":"synthetic","payload":{"text":"SENTINEL_INBOX_PAYLOAD_QA","metadata":{"source":"subagent","childID":"ses_child_1"}}}]`,
			env:       map[string]string{"FAKE_CHILD_INBOX_DELETE_ERROR": "500"},
			wantLog:   "cleanup delete failed",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := setupFakeChildAPI(t, "succeeded")
			if tc.inboxItem != "" {
				writeInboxFile(t, fx.inbox, tc.inboxItem)
			}
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			h := newTestChildHarness(fx.script)
			var logBuf bytes.Buffer
			ctx := logging.WithLogger(context.Background(), logging.NewJSONLogger(&logBuf, slog.LevelDebug))

			start := time.Now()
			res, err := h.Run(ctx, engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
			if err != nil {
				t.Fatalf("Run must ignore cleanup failure: %v", err)
			}
			if res.ExitCode != 0 || res.Output != "first part\nfinal answer" {
				t.Errorf("result = %+v", res)
			}
			if elapsed := time.Since(start); elapsed > time.Second {
				t.Errorf("cleanup failure took too long: %s", elapsed)
			}
			logs := logBuf.String()
			if !strings.Contains(logs, tc.wantLog) {
				t.Errorf("log missing %q:\n%s", tc.wantLog, logs)
			}
			for _, sentinel := range []string{"SENTINEL_INBOX_ERROR_QA", "SENTINEL_INBOX_DELETE_QA", "SENTINEL_INBOX_PAYLOAD_QA"} {
				if strings.Contains(logs, sentinel) {
					t.Errorf("log leaked %q:\n%s", sentinel, logs)
				}
			}
		})
	}
}

func TestChildHarnessCleanupSkipsUnsafeInboxIDs(t *testing.T) {
	fx := setupFakeChildAPI(t, "succeeded")
	writeInboxFile(t, fx.inbox, `[
  {"id":"bad/id?x=1","type":"synthetic","payload":{"metadata":{"source":"subagent","childID":"ses_child_1"}}},
  {"id":"..","type":"synthetic","payload":{"metadata":{"source":"subagent","childID":"ses_child_1"}}}
]`)
	h := newTestChildHarness(fx.script)

	res, err := h.Run(context.Background(), engine.AgentRequest{Dir: t.TempDir(), Prompt: "hello"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.ExitCode != 0 {
		t.Errorf("result = %+v", res)
	}
	calls, _ := os.ReadFile(fx.logPath)
	if strings.Contains(string(calls), "delete /api/session/ses_parent/inbox/") {
		t.Errorf("unsafe inbox id was used in DELETE path:\n%s", calls)
	}
}

func TestChildHarnessCancellationCleansNotification(t *testing.T) {
	fx := setupFakeChildAPI(t, "succeeded")
	t.Setenv("FAKE_CHILD_RUNNING_POLLS", "100000")
	interrupt := filepath.Join(t.TempDir(), "interrupted")
	t.Setenv("FAKE_CHILD_INTERRUPT", interrupt)
	writeInboxFile(t, fx.inbox, `[
  {"id":"inb_cancel","type":"synthetic","payload":{"metadata":{"source":"subagent","childID":"ses_child_1"}}}
]`)

	h := newTestChildHarness(fx.script)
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
	deleted, readErr := os.ReadFile(fx.inboxDeleted)
	if readErr != nil {
		t.Fatalf("cancellation did not clean subagent notification: %v", readErr)
	}
	if string(deleted) != "inb_cancel\n" {
		t.Errorf("deleted = %q", deleted)
	}
}
