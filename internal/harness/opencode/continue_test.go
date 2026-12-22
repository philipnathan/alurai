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

const fakeContinueScript = `#!/bin/sh
LOG="$FAKE_CONTINUE_LOG"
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
unavailable() {
  case "$1" in
    gone)
      printf '%s\n' 'HTTP 410 Gone' >&2
      printf '%s\n' '{"_tag":"SessionGone"}' >&2
      ;;
    session_not_found)
      printf '%s\n' 'HTTP 404 Not Found' >&2
      printf '%s\n' '{"_tag":"SessionNotFoundError","sessionID":"ses_child_1"}' >&2
      ;;
    *)
      printf '%s\n' 'HTTP 404 Not Found' >&2
      ;;
  esac
  exit 1
}
case "$method $path" in
  "post /api/session/ses_child_1/prompt")
    if [ -n "$FAKE_UNAVAILABLE_ON" ] && [ "$FAKE_UNAVAILABLE_ON" != "get" ]; then
      unavailable "$FAKE_UNAVAILABLE"
    fi
    if [ -n "$FAKE_TRANSIENT" ]; then
      printf '%s\n' 'HTTP 500 Internal Server Error' >&2
      printf '%s\n' 'SENTINEL_BODY_SECRET' >&2
      exit 1
    fi
    printf '%s' "$data" > "$FAKE_CONTINUE_PROMPT"
    : > "$FAKE_CONTINUE_SENT"
    printf '%s\n' '{"data":{}}'
    ;;
  "get /api/session/ses_child_1")
    if [ -n "$FAKE_UNAVAILABLE_ON" ] && [ "$FAKE_UNAVAILABLE_ON" != "get" ]; then
      unavailable "$FAKE_UNAVAILABLE"
    fi
    if [ -n "$FAKE_TRANSIENT" ]; then
      printf '%s\n' 'HTTP 500 Internal Server Error' >&2
      exit 1
    fi
    printf '%s\n' '{"data":{"id":"ses_child_1","parentID":"ses_parent","outcome":"succeeded"}}'
    ;;
  "get /api/session/ses_child_1/message?type=idle&order=desc&limit=1")
    printf '%s\n' '{"data":[],"cursor":{"next":null}}'
    ;;
  "get /api/session/ses_child_1/message?order=asc&limit=200")
    if [ -n "$FAKE_UNAVAILABLE_ON" ] && [ "$FAKE_UNAVAILABLE_ON" = "get" ]; then
      unavailable "$FAKE_UNAVAILABLE"
    fi
    if [ -f "$FAKE_CONTINUE_SENT" ]; then
      printf '{"data":'; cat "$FAKE_CONTINUE_AFTER"; printf ',"cursor":{"next":null}}\n'
    else
      printf '{"data":'; cat "$FAKE_CONTINUE_BEFORE"; printf ',"cursor":{"next":null}}\n'
    fi
    ;;
  *)
    printf 'unexpected api call: %s %s\n' "$method" "$path" >&2
    exit 1
    ;;
esac
`

type continueFixture struct {
	script  string
	logPath string
	prompt  string
}

func setupContinueAPI(t *testing.T) continueFixture {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-opencode")
	if err := os.WriteFile(script, []byte(fakeContinueScript), 0o755); err != nil {
		t.Fatal(err)
	}
	before := `[
  {"id":"old-assistant","type":"assistant","time":{"created":10},"content":[{"type":"text","text":"OLD_ANSWER"},{"type":"tool","id":"t_old","name":"shell","state":{"status":"error"}}]},
  {"id":"old-user","type":"user","time":{"created":5},"text":"old prompt"}
]`
	after := `[
  {"id":"old-assistant","type":"assistant","time":{"created":10},"content":[{"type":"text","text":"OLD_ANSWER"},{"type":"tool","id":"t_old","name":"shell","state":{"status":"error"}}]},
  {"id":"old-user","type":"user","time":{"created":5},"text":"old prompt"},
  {"id":"new-user","type":"user","time":{"created":20},"text":"revise"},
  {"id":"new-assistant","type":"assistant","time":{"created":30},"content":[{"type":"text","text":"NEW_ANSWER"},{"type":"tool","id":"t_new","name":"edit","state":{"status":"error"}},{"type":"tool","id":"t_ok","name":"read","state":{"status":"completed"}}]}
]`
	fx := continueFixture{
		script:  script,
		logPath: filepath.Join(dir, "calls.log"),
		prompt:  filepath.Join(dir, "prompt.json"),
	}
	beforePath := filepath.Join(dir, "before.json")
	afterPath := filepath.Join(dir, "after.json")
	if err := os.WriteFile(beforePath, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(afterPath, []byte(after), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_CONTINUE_LOG", fx.logPath)
	t.Setenv("FAKE_CONTINUE_PROMPT", fx.prompt)
	t.Setenv("FAKE_CONTINUE_SENT", filepath.Join(dir, "sent"))
	t.Setenv("FAKE_CONTINUE_BEFORE", beforePath)
	t.Setenv("FAKE_CONTINUE_AFTER", afterPath)
	t.Setenv("OPENCODE_API_SERVER", "http://127.0.0.1:9999")
	return fx
}

func TestChildContinueBaselineNewTurn(t *testing.T) {
	fx := setupContinueAPI(t)
	h := newTestChildHarness(fx.script)
	dir := t.TempDir()
	res, err := h.Continue(context.Background(), engine.SessionContinueRequest{
		Dir: dir, SessionID: "ses_child_1", Prompt: "Revise with feedback", Agent: "build", Model: "provider/model",
	})
	if err != nil {
		t.Fatalf("Continue: %v", err)
	}
	if res.Output != "NEW_ANSWER" {
		t.Errorf("output = %q, want NEW_ANSWER", res.Output)
	}
	if res.ToolErrors != 1 {
		t.Errorf("tool errors = %d, want 1 (old error ignored, new error counted)", res.ToolErrors)
	}
	if res.SessionID != "ses_child_1" || res.ExitCode != 0 {
		t.Errorf("session/exit = %q/%d", res.SessionID, res.ExitCode)
	}
	if strings.Contains(string(res.Raw), "OLD_ANSWER") {
		t.Errorf("raw transcript mixed old turn: %s", res.Raw)
	}
	if !strings.Contains(string(res.Raw), "NEW_ANSWER") {
		t.Errorf("raw transcript missing new turn: %s", res.Raw)
	}
	promptRaw, err := os.ReadFile(fx.prompt)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]string
	if err := json.Unmarshal(promptRaw, &body); err != nil {
		t.Fatal(err)
	}
	if body["text"] != "Revise with feedback" {
		t.Errorf("prompt text = %q", body["text"])
	}
	calls, _ := os.ReadFile(fx.logPath)
	if strings.Contains(string(calls), "/api/session\"") || strings.Contains(string(calls), "post /api/session ") {
		t.Errorf("Continue must not create a new session: %s", calls)
	}
}

func TestChildContinueSessionUnavailableMapping(t *testing.T) {
	variants := []struct {
		name, unavailable, on string
	}{
		{"404 get", "404", "get"},
		{"410 gone prompt", "gone", "prompt"},
		{"session not found prompt", "session_not_found", "prompt"},
		{"session not found get", "session_not_found", "get"},
	}
	for _, tc := range variants {
		t.Run(tc.name, func(t *testing.T) {
			fx := setupContinueAPI(t)
			t.Setenv("FAKE_UNAVAILABLE", tc.unavailable)
			t.Setenv("FAKE_UNAVAILABLE_ON", tc.on)
			h := newTestChildHarness(fx.script)
			_, err := h.Continue(context.Background(), engine.SessionContinueRequest{
				Dir: t.TempDir(), SessionID: "ses_child_1", Prompt: "revise",
			})
			if !errors.Is(err, engine.ErrSessionUnavailable) {
				t.Fatalf("error = %v, want ErrSessionUnavailable", err)
			}
			if strings.Contains(err.Error(), "SENTINEL") {
				t.Errorf("error leaked body: %v", err)
			}
		})
	}
}

func TestChildContinueTransientErrorStaysError(t *testing.T) {
	fx := setupContinueAPI(t)
	t.Setenv("FAKE_TRANSIENT", "1")
	h := newTestChildHarness(fx.script)
	_, err := h.Continue(context.Background(), engine.SessionContinueRequest{
		Dir: t.TempDir(), SessionID: "ses_child_1", Prompt: "revise",
	})
	if err == nil {
		t.Fatal("transient error must fail")
	}
	if errors.Is(err, engine.ErrSessionUnavailable) {
		t.Fatalf("transient 500 mapped to session unavailable: %v", err)
	}
	var apiErr *childAPIError
	if errors.As(err, &apiErr) && strings.Contains(apiErr.LogMessage(), "SENTINEL") {
		t.Errorf("log message leaked stderr body: %q", apiErr.LogMessage())
	}
}

const fakeStaleContinueScript = `#!/bin/sh
LOG="$FAKE_STALE_LOG"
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
sent=0
[ -f "$FAKE_STALE_SENT" ] && sent=1
polls=0
[ -f "$FAKE_STALE_POLLS" ] && polls=$(cat "$FAKE_STALE_POLLS")
case "$method $path" in
  "post /api/session/ses_child_1/prompt")
    printf '%s' "$data" > "$FAKE_STALE_PROMPT"
    : > "$FAKE_STALE_SENT"
    printf '0' > "$FAKE_STALE_POLLS"
    printf '%s\n' '{"data":{}}'
    ;;
  "get /api/session/ses_child_1")
    if [ "$sent" = 1 ]; then
      polls=$((polls+1))
      printf '%s' "$polls" > "$FAKE_STALE_POLLS"
      if [ "$polls" -le 2 ]; then
        printf '{"data":{"id":"ses_child_1","parentID":"ses_parent","outcome":"%s","time":{"busy":10,"idle":20}}}\n' "$FAKE_STALE_OUTCOME"
        exit 0
      fi
      printf '%s\n' '{"data":{"id":"ses_child_1","parentID":"ses_parent","outcome":"succeeded","time":{"busy":100,"idle":120}}}'
      exit 0
    fi
    printf '{"data":{"id":"ses_child_1","parentID":"ses_parent","outcome":"%s","time":{"busy":10,"idle":20}}}\n' "$FAKE_STALE_OUTCOME"
    ;;
  "get /api/session/ses_child_1/message?type=idle&order=desc&limit=1")
    if [ "$sent" = 1 ] && [ "$polls" -gt 2 ]; then
      printf '{"data":'; cat "$FAKE_STALE_IDLE_AFTER"; printf ',"cursor":{"next":null}}\n'
    else
      printf '{"data":'; cat "$FAKE_STALE_IDLE_BEFORE"; printf ',"cursor":{"next":null}}\n'
    fi
    ;;
  "get /api/session/ses_child_1/message?order=asc&limit=200")
    if [ "$sent" = 1 ] && [ "$polls" -gt 2 ]; then
      printf '{"data":'; cat "$FAKE_STALE_AFTER"; printf ',"cursor":{"next":null}}\n'
    else
      printf '{"data":'; cat "$FAKE_STALE_BEFORE"; printf ',"cursor":{"next":null}}\n'
    fi
    ;;
  *)
    printf 'unexpected api call: %s %s\n' "$method" "$path" >&2
    exit 1
    ;;
esac
`

func setupStaleContinueAPI(t *testing.T, staleOutcome string) continueFixture {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-opencode")
	if err := os.WriteFile(script, []byte(fakeStaleContinueScript), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	before := `[
  {"id":"old-assistant","type":"assistant","time":{"created":10},"content":[{"type":"text","text":"OLD_ANSWER"}]},
  {"id":"old-user","type":"user","time":{"created":5},"text":"old prompt"},
  {"id":"idle-old","type":"idle","time":{"created":40},"outcome":"` + staleOutcome + `"}
]`
	after := `[
  {"id":"old-assistant","type":"assistant","time":{"created":10},"content":[{"type":"text","text":"OLD_ANSWER"}]},
  {"id":"old-user","type":"user","time":{"created":5},"text":"old prompt"},
  {"id":"idle-old","type":"idle","time":{"created":40},"outcome":"` + staleOutcome + `"},
  {"id":"new-user","type":"user","time":{"created":100},"text":"revise"},
  {"id":"new-assistant","type":"assistant","time":{"created":110},"content":[{"type":"text","text":"NEW_ANSWER"}]},
  {"id":"idle-new","type":"idle","time":{"created":120},"outcome":"succeeded"}
]`
	idleBefore := `[{"id":"idle-old","type":"idle","time":{"created":40},"outcome":"` + staleOutcome + `"}]`
	idleAfter := `[{"id":"idle-new","type":"idle","time":{"created":120},"outcome":"succeeded"}]`

	fx := continueFixture{
		script:  script,
		logPath: filepath.Join(dir, "calls.log"),
		prompt:  filepath.Join(dir, "prompt.json"),
	}
	t.Setenv("FAKE_STALE_LOG", fx.logPath)
	t.Setenv("FAKE_STALE_PROMPT", fx.prompt)
	t.Setenv("FAKE_STALE_SENT", filepath.Join(dir, "sent"))
	t.Setenv("FAKE_STALE_POLLS", filepath.Join(dir, "polls"))
	t.Setenv("FAKE_STALE_OUTCOME", staleOutcome)
	t.Setenv("FAKE_STALE_BEFORE", write("before.json", before))
	t.Setenv("FAKE_STALE_AFTER", write("after.json", after))
	t.Setenv("FAKE_STALE_IDLE_BEFORE", write("idle-before.json", idleBefore))
	t.Setenv("FAKE_STALE_IDLE_AFTER", write("idle-after.json", idleAfter))
	t.Setenv("OPENCODE_API_SERVER", "http://127.0.0.1:9999")
	return fx
}

func TestChildContinueIgnoresStalePreviousOutcome(t *testing.T) {
	for _, staleOutcome := range []string{"succeeded", "failed"} {
		t.Run("stale_"+staleOutcome, func(t *testing.T) {
			fx := setupStaleContinueAPI(t, staleOutcome)
			h := newTestChildHarness(fx.script)
			res, err := h.Continue(context.Background(), engine.SessionContinueRequest{
				Dir: t.TempDir(), SessionID: "ses_child_1", Prompt: "Revise with feedback",
			})
			if err != nil {
				t.Fatalf("Continue: %v", err)
			}
			if res.Output != "NEW_ANSWER" {
				t.Errorf("output = %q, want NEW_ANSWER (stale outcome must not finish the turn)", res.Output)
			}
			if res.SessionID != "ses_child_1" || res.ExitCode != 0 {
				t.Errorf("session/exit = %q/%d", res.SessionID, res.ExitCode)
			}
			if strings.Contains(string(res.Raw), "OLD_ANSWER") {
				t.Errorf("raw transcript mixed old turn: %s", res.Raw)
			}
			pollsRaw, err := os.ReadFile(filepath.Join(filepath.Dir(fx.logPath), "polls"))
			if err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(string(pollsRaw)) != "3" {
				t.Errorf("polls = %q, want 3 (two stale then completed turn)", strings.TrimSpace(string(pollsRaw)))
			}
		})
	}
}

func TestChildContinueTimeoutMapsTimeout(t *testing.T) {
	fx := setupContinueAPI(t)
	// Hold the script's prompt handling open by using a very short deadline;
	// listMessages before the prompt will finish, then the prompt POST hangs.
	hangDir := t.TempDir()
	hangScript := filepath.Join(hangDir, "fake-opencode")
	script := `#!/bin/sh
for a in "$@"; do
  case "$a" in
    post) method="$a" ;;
  esac
done
if [ "$method" = "post" ]; then
  sleep 2
  exit 0
fi
exec "` + fx.script + `" "$@"
`
	if err := os.WriteFile(hangScript, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	h := newTestChildHarness(hangScript)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := h.Continue(ctx, engine.SessionContinueRequest{
		Dir: t.TempDir(), SessionID: "ses_child_1", Prompt: "revise",
	})
	if !errors.Is(err, engine.ErrTimeout) {
		t.Fatalf("error = %v, want ErrTimeout", err)
	}
}
