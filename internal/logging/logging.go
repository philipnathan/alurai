// Package logging provides log/slog JSONL helpers for operational run logs.
//
// The logger is carried through the context so the engine, adapter, and other
// components share the same run logger without passing it to every function.
package logging

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"
)

type ctxKey struct{}

var discardLogger = slog.New(slog.DiscardHandler)

// ParseLevel converts "debug|info|warn|error" (case-insensitive) into slog.Level.
func ParseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("invalid log level %q (use debug|info|warn|error)", s)
	}
}

// WithLogger stores a logger in the context. A nil logger is replaced with the
// discard logger.
func WithLogger(ctx context.Context, logger *slog.Logger) context.Context {
	if logger == nil {
		logger = discardLogger
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKey{}, logger)
}

// FromContext retrieves the logger from the context. When absent (or nil), it
// returns the discard logger so callers never receive nil.
func FromContext(ctx context.Context) *slog.Logger {
	if ctx != nil {
		if l, ok := ctx.Value(ctxKey{}).(*slog.Logger); ok && l != nil {
			return l
		}
	}
	return discardLogger
}

// NewJSONLogger creates a slog logger with a JSON handler, the given level, and
// UTC RFC3339 timestamps. Additional attributes are attached as fixed attributes.
func NewJSONLogger(w io.Writer, level slog.Level, attrs ...slog.Attr) *slog.Logger {
	if w == nil {
		w = io.Discard
	}
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level:       level,
		ReplaceAttr: replaceTimeUTC,
	})
	if len(attrs) > 0 {
		return slog.New(h.WithAttrs(attrs))
	}
	return slog.New(h)
}

func replaceTimeUTC(groups []string, a slog.Attr) slog.Attr {
	if a.Key == slog.TimeKey && len(groups) == 0 {
		if t, ok := a.Value.Any().(time.Time); ok {
			return slog.String(slog.TimeKey, t.UTC().Format(time.RFC3339))
		}
	}
	return a
}
