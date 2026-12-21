// Package opencode is the engine.Harness adapter for the OpenCode CLI
// (`opencode run --format json --archived`).
package opencode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
	"time"

	"alurai/internal/engine"
	"alurai/internal/logging"
)

const (
	defaultBin       = "opencode"
	defaultWaitDelay = 5 * time.Second
	stderrTailMax    = 2048
)

// Harness runs `opencode run` without a shell.
type Harness struct {
	Bin       string
	WaitDelay time.Duration // grace period after SIGINT before forcing a kill
}

var _ engine.Harness = (*Harness)(nil)

// New creates an OpenCode adapter. An empty bin means "opencode".
func New(bin string) *Harness {
	if bin == "" {
		bin = defaultBin
	}
	return &Harness{Bin: bin, WaitDelay: defaultWaitDelay}
}

// BuildArgs builds the arguments:
// run --format json --archived [--agent A] [--model M] <prompt>.
// It never adds --auto.
func BuildArgs(req engine.AgentRequest) []string {
	args := []string{"run", "--format", "json", "--archived"}
	if req.Agent != "" {
		args = append(args, "--agent", req.Agent)
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	args = append(args, req.Prompt)
	return args
}

// runError carries a full message (which may include a stderr tail) and a
// separate log-safe message, so operational logs never contain stderr content.
type runError struct {
	msg    string
	logMsg string
}

func (e *runError) Error() string      { return e.msg }
func (e *runError) LogMessage() string { return e.logMsg }

// Run runs `opencode run` in req.Dir, captures stdout/stderr, then parses stdout
// NDJSON. AgentResult is always filled as far as possible even on error.
func (h *Harness) Run(ctx context.Context, req engine.AgentRequest) (engine.AgentResult, error) {
	bin := h.Bin
	if bin == "" {
		bin = defaultBin
	}
	waitDelay := h.WaitDelay
	if waitDelay <= 0 {
		waitDelay = defaultWaitDelay
	}

	start := time.Now()
	log := logging.FromContext(ctx).With(slog.String("component", "harness.opencode"))
	log.Debug("opencode run args",
		slog.String("bin", bin),
		slog.String("dir", req.Dir),
		slog.String("agent", req.Agent),
		slog.String("model", req.Model),
		slog.Int("prompt_bytes", len(req.Prompt)),
	)

	cmd := exec.CommandContext(ctx, bin, BuildArgs(req)...)
	cmd.Dir = req.Dir
	configureProcessGroup(cmd)
	cmd.Cancel = func() error { return interruptProcess(cmd) }
	cmd.WaitDelay = waitDelay
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	runErr := cmd.Run()

	var res engine.AgentResult
	res.Raw = append([]byte(nil), stdout.Bytes()...)
	res.Stderr = append([]byte(nil), stderr.Bytes()...)
	res.ExitCode = -1
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}

	parsed, parseErr := ParseBytes(res.Raw)
	res.Output = parsed.Output
	res.SessionID = parsed.SessionID
	res.ToolErrors = parsed.ToolErrors

	log.Debug("opencode run finished",
		slog.String("bin", bin),
		slog.String("session_id", res.SessionID),
		slog.Int("exit_code", res.ExitCode),
		slog.Int("tool_errors", res.ToolErrors),
		slog.Int64("duration_ms", time.Since(start).Milliseconds()),
		slog.Int("output_bytes", len(res.Output)),
		slog.Int("raw_bytes", len(res.Raw)),
		slog.Int("stderr_bytes", len(res.Stderr)),
		slog.Any("event_counts", parsed.EventCounts),
	)
	if res.ToolErrors > 0 {
		log.Warn("tool errors detected",
			slog.String("session_id", res.SessionID),
			slog.Int("exit_code", res.ExitCode),
			slog.Int("tool_errors", res.ToolErrors),
		)
	}

	// 1. Context timeout or cancellation.
	if ctxErr := ctx.Err(); ctxErr != nil {
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			return res, fmt.Errorf("%w: opencode did not finish within the time limit", engine.ErrTimeout)
		}
		return res, fmt.Errorf("opencode canceled: %w", ctxErr)
	}

	// 2. Process never started (e.g. executable not found).
	if cmd.ProcessState == nil {
		if runErr == nil {
			runErr = errors.New("process did not start")
		}
		return res, fmt.Errorf("failed to run %q: %w", bin, runErr)
	}

	// 3. Non-zero exit code: code + error event message + stderr tail.
	if runErr != nil || res.ExitCode != 0 {
		if res.ExitCode == 0 {
			return res, fmt.Errorf("opencode failed: %w", runErr)
		}
		safe := fmt.Sprintf("opencode exited with code %d", res.ExitCode)
		full := safe
		if parsed.HasError {
			msg := errorMessage(parsed)
			safe += ": " + msg
			full += ": " + msg
		}
		if parseErr != nil {
			safe += "; output could not be parsed: " + engine.ErrorForLog(parseErr)
			full += "; output could not be parsed: " + parseErr.Error()
		}
		if tail := stderrTail(res.Stderr, stderrTailMax); tail != "" {
			full += "; stderr: " + tail
		}
		return res, &runError{msg: full, logMsg: safe}
	}

	// 4. Exit 0, but stdout is not valid NDJSON.
	if parseErr != nil {
		return res, fmt.Errorf("invalid opencode output: %w", parseErr)
	}

	// 5. Exit 0, but there is an error event.
	if parsed.HasError {
		return res, fmt.Errorf("opencode reported an error: %s", errorMessage(parsed))
	}

	// 6. Success; Output may be empty and will be rejected by the engine.
	return res, nil
}

func errorMessage(p Parsed) string {
	if p.ErrorMessage != "" {
		return p.ErrorMessage
	}
	return "no message"
}

// stderrTail takes the tail of stderr (at most max bytes) and flattens it into
// a single line so error messages stay deterministic.
func stderrTail(b []byte, max int) string {
	if len(b) == 0 {
		return ""
	}
	if max > 0 && len(b) > max {
		b = b[len(b)-max:]
	}
	s := strings.ToValidUTF8(string(b), "")
	s = strings.TrimSpace(s)
	replacer := strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ")
	return strings.TrimSpace(replacer.Replace(s))
}
