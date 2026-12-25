// Package traceid provides W3C-compatible 128-bit TraceID generation, context propagation,
// slog correlation, and a lightweight slow-call telemetry hook for cross-service tracing
// across Gate -> Game -> World -> Peripheral services -> DB.
package traceid

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"
)

const (
	traceByteLen           = 16
	defaultSlowThresholdMs = 200
)

type ctxKey struct{}

// SpanHook receives completed cross-service span timings (e.g. for future OTLP export).
type SpanHook func(service, op, traceID string, dur time.Duration, err error)

var (
	slowThresholdMs atomic.Int64
	spanHook        atomic.Pointer[SpanHook]
)

func init() {
	slowThresholdMs.Store(defaultSlowThresholdMs)
}

// New generates a random 32-hex-character W3C-compatible TraceID.
func New() string {
	var raw [traceByteLen]byte
	_, _ = rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

// WithContext returns a derived context carrying traceID.
func WithContext(ctx context.Context, traceID string) context.Context {
	traceID = strings.TrimSpace(traceID)
	if traceID == "" {
		return ctx
	}
	return context.WithValue(ctx, ctxKey{}, traceID)
}

// FromContext extracts the TraceID from ctx (empty string if unset).
func FromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxKey{}).(string)
	return v
}

// Ensure returns ctx's existing TraceID or generates and attaches a fresh one.
func Ensure(ctx context.Context) (context.Context, string) {
	if existing := FromContext(ctx); existing != "" {
		return ctx, existing
	}
	id := New()
	return WithContext(ctx, id), id
}

// Logger returns a child slog.Logger annotated with traceId when present in ctx.
func Logger(base *slog.Logger, ctx context.Context) *slog.Logger {
	if base == nil {
		base = slog.Default()
	}
	if id := FromContext(ctx); id != "" {
		return base.With("traceId", id)
	}
	return base
}

// SetSlowThreshold configures the slow-call logging threshold in milliseconds.
func SetSlowThreshold(d time.Duration) {
	if d <= 0 {
		slowThresholdMs.Store(defaultSlowThresholdMs)
		return
	}
	slowThresholdMs.Store(d.Milliseconds())
}

// SetSpanHook installs an optional global span telemetry callback (lock-free).
func SetSpanHook(fn SpanHook) {
	if fn == nil {
		spanHook.Store(nil)
		return
	}
	spanHook.Store(&fn)
}

// RecordSpan notifies the optional span hook and emits a slow-call warning when duration exceeds threshold.
func RecordSpan(logger *slog.Logger, service, op, traceID string, dur time.Duration, err error) {
	if hp := spanHook.Load(); hp != nil && *hp != nil {
		(*hp)(service, op, traceID, dur, err)
	}
	if dur.Milliseconds() >= slowThresholdMs.Load() {
		if logger == nil {
			logger = slog.Default()
		}
		logger.Warn("slow cross-service span",
			"service", service,
			"op", op,
			"traceId", traceID,
			"durationMs", dur.Milliseconds(),
			"err", err,
		)
	}
}
