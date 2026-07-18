// Package trace carries a per-request correlation ID through context.Context so every
// log line in a request's call chain shares a single trace_id. stdlib only, no deps.
package trace

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
)

type key int

const (
	loggerKey  key = 0
	traceIDKey key = 1
)

// NewID returns a random 128-bit hex string (like a UUID but without the dashes).
// ponytail: stdlib crypto/rand instead of google/uuid; upgrade to full UUIDv7 if
// you need sortable IDs.
func NewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%x", b)
}

// WithLogger attaches a logger (enriched with a trace ID) to the context.
func WithLogger(ctx context.Context, log *slog.Logger) context.Context {
	return context.WithValue(ctx, loggerKey, log)
}

// Logger extracts the contextual logger, falling back to the default if none exists.
func Logger(ctx context.Context, fallback *slog.Logger) *slog.Logger {
	if l, ok := ctx.Value(loggerKey).(*slog.Logger); ok {
		return l
	}
	return fallback
}

// WithTraceID stores a raw trace ID string in the context for non-logging use
// (e.g., persisting to the database).
func WithTraceID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, traceIDKey, id)
}

// TraceID extracts the trace ID string, or "" if none.
func TraceID(ctx context.Context) string {
	if id, ok := ctx.Value(traceIDKey).(string); ok {
		return id
	}
	return ""
}
