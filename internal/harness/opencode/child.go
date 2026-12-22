package opencode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"alurai/internal/engine"
	"alurai/internal/logging"
)

const (
	apiServerEnv = "OPENCODE_API_SERVER"
	// ChildSessionEventsEnv opts in to a machine-readable stderr line
	// ("alurai-child-session: <id>") so the OpenCode plugin can scope its
	// context-hook fallback to verified Alurai child sessions. It is not set
	// for terminal runs, leaving their stderr contract unchanged.
	ChildSessionEventsEnv   = "ALURAI_PLUGIN_CHILD_EVENTS"
	defaultPollInterval     = 500 * time.Millisecond
	defaultMaxPollInterval  = 5 * time.Second
	messagePageLimit        = 200
	childInterruptTimeout   = 5 * time.Second
	childAPIFirstLineMaxLen = 200

	defaultInboxCleanupTimeout  = 1500 * time.Millisecond
	defaultInboxCleanupInterval = 75 * time.Millisecond
)

// ChildHarness runs each step in a native OpenCode child session linked to a
// parent chat session (parentID). It talks to the running OpenCode server via
// `opencode api`, so it can be used from the OpenCode plugin tool while keeping
// the deterministic Alurai engine in control of the flow.
type ChildHarness struct {
	Bin           string
	ParentSession string

	// PollInterval and MaxPollInterval control how often the harness checks
	// whether the child session has finished. Zero values use production
	// defaults; tests set small values.
	PollInterval    time.Duration
	MaxPollInterval time.Duration

	// OnChildSession, when set, is called with the native child session ID as
	// soon as OpenCode creates it. The plugin uses this out-of-band signal to
	// scope its context hook fallback to verified Alurai child sessions.
	OnChildSession func(childSessionID string)

	inboxCleanupTimeout  time.Duration
	inboxCleanupInterval time.Duration
}

var _ engine.Harness = (*ChildHarness)(nil)

// NewChildSessions creates a harness that creates child sessions under
// parentSession using the OpenCode CLI named by bin.
func NewChildSessions(bin, parentSession string) *ChildHarness {
	if bin == "" {
		bin = defaultBin
	}
	return &ChildHarness{Bin: bin, ParentSession: parentSession}
}

type childSessionInfo struct {
	ID       string `json:"id"`
	ParentID string `json:"parentID"`
	Outcome  string `json:"outcome"`
	Time     struct {
		Busy int64 `json:"busy"`
		Idle int64 `json:"idle"`
	} `json:"time"`
}

type childMessage struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Time struct {
		Created int64 `json:"created"`
	} `json:"time"`
	Content []struct {
		Type  string `json:"type"`
		Text  string `json:"text"`
		State struct {
			Status string `json:"status"`
		} `json:"state"`
	} `json:"content"`
	Outcome string `json:"outcome,omitempty"`
	Error   *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type childAPIError struct {
	msg       string
	logMsg    string
	permanent bool
}

func (e *childAPIError) Error() string      { return e.msg }
func (e *childAPIError) LogMessage() string { return e.logMsg }

// Run creates a child session under h.ParentSession, prompts it, waits until
// it stops running, then collects the final assistant text and transcript.
func (h *ChildHarness) Run(ctx context.Context, req engine.AgentRequest) (engine.AgentResult, error) {
	res := engine.AgentResult{ExitCode: -1}
	if h.ParentSession == "" {
		return res, errors.New("parent session ID must not be empty")
	}

	log := logging.FromContext(ctx).With(slog.String("component", "harness.opencode.child"))
	start := time.Now()

	title := req.Title
	if title == "" {
		title = "Alurai step"
	}
	createBody := map[string]any{
		"parentID": h.ParentSession,
		"title":    title,
	}
	if req.Agent != "" {
		createBody["agent"] = req.Agent
	}
	if req.Model != "" {
		ref, err := parseModelRef(req.Model)
		if err != nil {
			return res, err
		}
		createBody["model"] = ref
	}

	raw, err := h.api(ctx, req.Dir, "post", "/api/session", createBody)
	if err != nil {
		if ctx.Err() != nil {
			return res, childContextError(ctx)
		}
		return res, err
	}
	var info childSessionInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return res, fmt.Errorf("decode child session: %w", err)
	}
	if info.ID == "" {
		return res, errors.New("opencode created a child session without an id")
	}
	res.SessionID = info.ID
	if h.OnChildSession != nil {
		h.OnChildSession(info.ID)
	}
	log.Debug("child session created",
		slog.String("session_id", info.ID),
		slog.String("agent", req.Agent),
		slog.String("model", req.Model),
		slog.Int("prompt_bytes", len(req.Prompt)),
	)

	if _, err := h.api(ctx, req.Dir, "post", "/api/session/"+info.ID+"/prompt", map[string]string{"text": req.Prompt}); err != nil {
		if ctx.Err() != nil {
			h.interrupt(info.ID, req.Dir)
			h.cancelChildSubagentNotification(req.Dir, info.ID, log)
			return res, childContextError(ctx)
		}
		h.cancelChildSubagentNotification(req.Dir, info.ID, log)
		return res, err
	}

	// Do not use /api/experimental/session/{id}/wait: it holds one HTTP
	// request open for the whole step and can fail on long runs while the
	// child session keeps working. Poll the session outcome instead.
	final, err := h.waitForChild(ctx, req.Dir, info.ID)
	if err != nil {
		if ctx.Err() != nil {
			h.interrupt(info.ID, req.Dir)
			h.cancelChildSubagentNotification(req.Dir, info.ID, log)
			return res, childContextError(ctx)
		}
		h.cancelChildSubagentNotification(req.Dir, info.ID, log)
		return res, err
	}
	// A finished child session queues a synthetic <background-result>
	// notification in the parent inbox and can wake the parent model. Remove
	// only the notification belonging to this Alurai child so the parent chat
	// transcript stays clean while the child remains visible as a subagent.
	h.cancelChildSubagentNotification(req.Dir, info.ID, log)

	msgs, err := h.listMessages(ctx, req.Dir, info.ID)
	if err != nil {
		if ctx.Err() != nil {
			return res, childContextError(ctx)
		}
		return res, err
	}

	var transcript bytes.Buffer
	var texts []string
	toolErrors := 0
	var idleOutcome, idleErrMsg string
	for _, m := range msgs {
		line, err := json.Marshal(m)
		if err == nil {
			transcript.Write(line)
			transcript.WriteByte('\n')
		}
		if m.Type == "idle" {
			if m.Outcome != "" {
				idleOutcome = m.Outcome
			}
			if m.Error != nil && m.Error.Message != "" {
				idleErrMsg = m.Error.Message
			}
			continue
		}
		if m.Type != "assistant" {
			continue
		}
		for _, c := range m.Content {
			switch c.Type {
			case "text":
				if c.Text != "" {
					texts = append(texts, c.Text)
				}
			case "tool":
				if c.State.Status == "error" {
					toolErrors++
				}
			}
		}
	}
	res.Raw = transcript.Bytes()
	res.Output = strings.TrimSpace(strings.Join(texts, "\n"))
	res.ToolErrors = toolErrors

	outcome := final.Outcome
	if outcome == "" {
		outcome = idleOutcome
	}

	log.Debug("child session finished",
		slog.String("session_id", info.ID),
		slog.String("outcome", outcome),
		slog.Int("tool_errors", toolErrors),
		slog.Int("messages", len(msgs)),
		slog.Int("output_bytes", len(res.Output)),
		slog.Int("raw_bytes", len(res.Raw)),
		slog.Int64("duration_ms", time.Since(start).Milliseconds()),
	)

	if outcome != "" && outcome != "succeeded" {
		if idleErrMsg != "" {
			return res, fmt.Errorf("opencode child session %s ended with outcome %q: %s", info.ID, outcome, idleErrMsg)
		}
		return res, fmt.Errorf("opencode child session %s ended with outcome %q", info.ID, outcome)
	}
	res.ExitCode = 0
	return res, nil
}

func (h *ChildHarness) pollInterval() time.Duration {
	if h.PollInterval > 0 {
		return h.PollInterval
	}
	return defaultPollInterval
}

func (h *ChildHarness) maxPollInterval() time.Duration {
	if h.MaxPollInterval > 0 {
		return h.MaxPollInterval
	}
	return defaultMaxPollInterval
}

func childContextError(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("%w: opencode did not finish within the time limit", engine.ErrTimeout)
	}
	return fmt.Errorf("opencode canceled: %w", ctx.Err())
}

// waitForChild polls GET /api/session/{id} until the session reports a terminal
// outcome. Transient API failures are logged and retried with exponential
// backoff; only context cancellation or a permanent 4xx error stops polling.
func (h *ChildHarness) waitForChild(ctx context.Context, dir, sessionID string) (childSessionInfo, error) {
	log := logging.FromContext(ctx).With(
		slog.String("component", "harness.opencode.child"),
		slog.String("session_id", sessionID),
	)
	interval := h.pollInterval()
	maxInterval := h.maxPollInterval()
	if maxInterval < interval {
		maxInterval = interval
	}

	for {
		info, err := h.getChildSession(ctx, dir, sessionID)
		if err == nil {
			if info.Outcome != "" {
				return info, nil
			}
			// Fallback for servers that do not populate Session.Info.outcome:
			// when the session looks idle (idle timestamp at/after busy), read
			// the latest idle message to obtain its outcome.
			if info.Time.Idle > 0 && info.Time.Idle >= info.Time.Busy {
				idle, idleErr := h.latestIdleMessage(ctx, dir, sessionID)
				if idleErr == nil && idle.Outcome != "" {
					info.Outcome = idle.Outcome
					return info, nil
				}
				if idleErr != nil && ctx.Err() == nil {
					if isPermanentChildAPIError(idleErr) {
						return childSessionInfo{}, idleErr
					}
					log.Warn("child session idle probe failed; retrying",
						slog.String("error", engine.ErrorForLog(idleErr)),
						slog.Int64("retry_in_ms", interval.Milliseconds()),
					)
				}
			}
		} else if ctx.Err() == nil {
			if isPermanentChildAPIError(err) {
				return childSessionInfo{}, err
			}
			log.Warn("child session poll failed; retrying",
				slog.String("error", engine.ErrorForLog(err)),
				slog.Int64("retry_in_ms", interval.Milliseconds()),
			)
		}

		if err := sleepWithContext(ctx, interval); err != nil {
			return childSessionInfo{}, err
		}
		interval *= 2
		if interval > maxInterval {
			interval = maxInterval
		}
	}
}

func (h *ChildHarness) getChildSession(ctx context.Context, dir, sessionID string) (childSessionInfo, error) {
	raw, err := h.api(ctx, dir, "get", "/api/session/"+sessionID, nil)
	if err != nil {
		return childSessionInfo{}, err
	}
	var info childSessionInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return childSessionInfo{}, fmt.Errorf("decode child session result: %w", err)
	}
	return info, nil
}

func (h *ChildHarness) latestIdleMessage(ctx context.Context, dir, sessionID string) (childMessage, error) {
	raw, err := h.api(ctx, dir, "get", "/api/session/"+sessionID+"/message?type=idle&order=desc&limit=1", nil)
	if err != nil {
		return childMessage{}, err
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return childMessage{}, nil
	}
	var msgs []childMessage
	if err := json.Unmarshal(raw, &msgs); err != nil {
		return childMessage{}, fmt.Errorf("decode child session idle message: %w", err)
	}
	if len(msgs) == 0 {
		return childMessage{}, nil
	}
	return msgs[0], nil
}

// listMessages reads every page of GET /api/session/{id}/message (following
// cursor.next) and returns the messages ordered by creation time.
func (h *ChildHarness) listMessages(ctx context.Context, dir, sessionID string) ([]childMessage, error) {
	var all []childMessage
	seenIDs := map[string]bool{}
	seenCursors := map[string]bool{}
	cursor := ""

	for {
		limit := fmt.Sprintf("%d", messagePageLimit)
		path := "/api/session/" + sessionID + "/message?order=asc&limit=" + limit
		if cursor != "" {
			// The OpenCode API rejects cursor combined with order; the cursor
			// already carries the pagination direction.
			path = "/api/session/" + sessionID + "/message?limit=" + limit + "&cursor=" + url.QueryEscape(cursor)
		}
		raw, err := h.apiRaw(ctx, dir, "get", path, nil)
		if err != nil {
			return nil, err
		}
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 {
			break
		}
		var page struct {
			Data   []childMessage `json:"data"`
			Cursor struct {
				Next *string `json:"next"`
			} `json:"cursor"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, fmt.Errorf("decode child session messages: %w", err)
		}
		for _, m := range page.Data {
			if m.ID != "" {
				if seenIDs[m.ID] {
					continue
				}
				seenIDs[m.ID] = true
			}
			all = append(all, m)
		}
		next := ""
		if page.Cursor.Next != nil {
			next = strings.TrimSpace(*page.Cursor.Next)
		}
		if next == "" || seenCursors[next] || len(page.Data) == 0 {
			break
		}
		seenCursors[next] = true
		cursor = next
	}

	sort.SliceStable(all, func(i, j int) bool {
		return all[i].Time.Created < all[j].Time.Created
	})
	return all, nil
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func isPermanentChildAPIError(err error) bool {
	var apiErr *childAPIError
	return errors.As(err, &apiErr) && apiErr.permanent
}

// interrupt asks the OpenCode server to stop a child session. It uses a
// separate short-lived context because the step context may already be done.
func (h *ChildHarness) interrupt(sessionID, dir string) {
	ctx, cancel := context.WithTimeout(context.Background(), childInterruptTimeout)
	defer cancel()
	_, _ = h.api(ctx, dir, "post", "/api/session/"+sessionID+"/interrupt", nil)
}

// api runs `opencode api` for one request and returns the JSON `data` field.
func (h *ChildHarness) api(ctx context.Context, dir, method, path string, body any) (json.RawMessage, error) {
	out, err := h.apiRaw(ctx, dir, method, path, body)
	if err != nil || len(out) == 0 {
		return nil, err
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(out, &envelope); err == nil && len(envelope.Data) > 0 {
		return envelope.Data, nil
	}
	return out, nil
}

// apiRaw runs `opencode api` and returns the trimmed stdout bytes. Unlike api,
// it keeps the full response envelope (including cursor) for paginated calls.
func (h *ChildHarness) apiRaw(ctx context.Context, dir, method, path string, body any) ([]byte, error) {
	bin := h.Bin
	if bin == "" {
		bin = defaultBin
	}
	args := []string{"api"}
	if server := strings.TrimSpace(os.Getenv(apiServerEnv)); server != "" {
		args = append(args, "--server", server)
	}
	args = append(args, method, path)
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode request body: %w", err)
		}
		args = append(args, "--data", string(data))
	}

	workDir := dir
	if workDir == "" {
		workDir = "."
	}
	if abs, err := filepath.Abs(workDir); err == nil {
		workDir = abs
	}
	args = append(args, "--header", "x-opencode-directory: "+workDir)

	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = workDir
	configureProcessGroup(cmd)
	cmd.Cancel = func() error { return killProcessGroup(cmd) }
	cmd.WaitDelay = defaultWaitDelay
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()

	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if runErr != nil {
		statusLine := firstLine(stderr.String())
		bodyLine := firstLine(stdout.String())
		logMsg := fmt.Sprintf("opencode api %s %s failed", method, path)
		msg := logMsg + ": " + runErr.Error()
		if statusLine != "" {
			msg += ": " + statusLine
		} else if bodyLine != "" {
			msg += ": " + bodyLine
		}
		return nil, &childAPIError{
			msg:       msg,
			logMsg:    logMsg,
			permanent: isPermanentAPIResponse(statusLine, stdout.String()),
		}
	}

	return bytes.TrimSpace(stdout.Bytes()), nil
}

// isPermanentAPIResponse reports whether an `opencode api` failure should not
// be retried while polling: missing/invalid session or 4xx other than 408/429.
func isPermanentAPIResponse(statusLine, stdout string) bool {
	if strings.Contains(stdout, "SessionNotFoundError") ||
		strings.Contains(stdout, "InvalidRequestError") ||
		strings.Contains(stdout, "UnauthorizedError") {
		return true
	}
	if strings.HasPrefix(statusLine, "HTTP 4") &&
		!strings.HasPrefix(statusLine, "HTTP 408") &&
		!strings.HasPrefix(statusLine, "HTTP 429") {
		return true
	}
	return false
}

// parseModelRef converts a flow model string (provider/model[#variant]) into
// the OpenCode Model.Ref JSON shape.
func parseModelRef(model string) (map[string]string, error) {
	s := strings.TrimSpace(model)
	if s == "" {
		return nil, errors.New("model must not be empty")
	}
	provider, rest, ok := strings.Cut(s, "/")
	if !ok || provider == "" || rest == "" {
		return nil, fmt.Errorf("invalid model %q (use provider/model)", model)
	}
	id, variant, _ := strings.Cut(rest, "#")
	if id == "" {
		return nil, fmt.Errorf("invalid model %q (use provider/model)", model)
	}
	ref := map[string]string{"providerID": provider, "id": id}
	if variant != "" {
		ref["variant"] = variant
	}
	return ref, nil
}

func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			if len(line) > childAPIFirstLineMaxLen {
				line = line[:childAPIFirstLineMaxLen] + "..."
			}
			return line
		}
	}
	return ""
}

func (h *ChildHarness) effectiveInboxCleanupTimeout() time.Duration {
	if h.inboxCleanupTimeout > 0 {
		return h.inboxCleanupTimeout
	}
	return defaultInboxCleanupTimeout
}

func (h *ChildHarness) effectiveInboxCleanupInterval() time.Duration {
	if h.inboxCleanupInterval > 0 {
		return h.inboxCleanupInterval
	}
	return defaultInboxCleanupInterval
}

type childInboxItem struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Payload struct {
		Metadata json.RawMessage `json:"metadata"`
	} `json:"payload"`
}

func (i childInboxItem) belongsToChild(childID string) bool {
	if i.Type != "synthetic" || childID == "" || len(i.Payload.Metadata) == 0 {
		return false
	}
	var meta struct {
		Source  string `json:"source"`
		ChildID string `json:"childID"`
	}
	if err := json.Unmarshal(i.Payload.Metadata, &meta); err != nil {
		return false
	}
	return meta.Source == "subagent" && meta.ChildID == childID
}

func isSafeInboxItemID(id string) bool {
	if id == "" || len(id) > 256 || id == "." || id == ".." {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		switch {
		case c >= 'a' && c <= 'z',
			c >= 'A' && c <= 'Z',
			c >= '0' && c <= '9',
			c == '_', c == '-', c == '.', c == ':':
		default:
			return false
		}
	}
	return true
}

// cancelChildSubagentNotification removes the synthetic subagent completion
// notification for childID from the parent session inbox. It is strictly
// best-effort: failures are logged without payloads and never affect the run
// result. The bounded retry handles the small race between a child reaching a
// terminal outcome and OpenCode enqueueing its parent notification.
func (h *ChildHarness) cancelChildSubagentNotification(dir, childID string, log *slog.Logger) {
	if h.ParentSession == "" || childID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), h.effectiveInboxCleanupTimeout())
	defer cancel()
	interval := h.effectiveInboxCleanupInterval()
	cleanupLog := log.With(
		slog.String("child_session_id", childID),
		slog.String("parent_session_id", h.ParentSession),
	)

	for {
		items, err := h.listChildInbox(ctx, dir, h.ParentSession)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				cleanupLog.Debug("subagent notification cleanup timed out")
				return
			}
			if isPermanentChildAPIError(err) {
				cleanupLog.Debug("subagent notification cleanup unavailable",
					slog.String("error", engine.ErrorForLog(err)))
				return
			}
			cleanupLog.Warn("subagent notification cleanup list failed",
				slog.String("error", engine.ErrorForLog(err)))
			return
		}

		attempted := false
		cancelled := false
		for _, item := range items {
			if !item.belongsToChild(childID) {
				continue
			}
			if !isSafeInboxItemID(item.ID) {
				continue
			}
			attempted = true
			if err := h.deleteChildInboxItem(ctx, dir, h.ParentSession, item.ID); err != nil {
				if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
					cleanupLog.Debug("subagent notification cleanup timed out")
					return
				}
				if isPermanentChildAPIError(err) {
					// Already delivered or no longer pending (404/409): a no-op.
					cleanupLog.Debug("subagent notification no longer pending",
						slog.String("error", engine.ErrorForLog(err)))
					continue
				}
				cleanupLog.Warn("subagent notification cleanup delete failed",
					slog.String("error", engine.ErrorForLog(err)))
				return
			}
			cancelled = true
		}
		if cancelled {
			cleanupLog.Debug("subagent notification cancelled")
			return
		}
		if attempted {
			return
		}
		if err := sleepWithContext(ctx, interval); err != nil {
			cleanupLog.Debug("subagent notification not found")
			return
		}
	}
}

func (h *ChildHarness) listChildInbox(ctx context.Context, dir, sessionID string) ([]childInboxItem, error) {
	raw, err := h.apiRaw(ctx, dir, "get", "/api/session/"+sessionID+"/inbox", nil)
	if err != nil {
		return nil, err
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	var page struct {
		Data []childInboxItem `json:"data"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		return nil, fmt.Errorf("decode session inbox: %w", err)
	}
	return page.Data, nil
}

func (h *ChildHarness) deleteChildInboxItem(ctx context.Context, dir, sessionID, itemID string) error {
	_, err := h.apiRaw(ctx, dir, "delete", "/api/session/"+sessionID+"/inbox/"+itemID, nil)
	return err
}
