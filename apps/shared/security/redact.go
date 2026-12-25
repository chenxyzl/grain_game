package security

import (
	"context"
	"log/slog"
	"strings"
)

const (
	// RedactedValue replaces secret attribute values in redacted logs.
	RedactedValue = "[REDACTED]"
)

var sensitiveKeySubstrings = [...]string{
	"password",
	"passwd",
	"secret",
	"token",
	"ticket",
	"authorization",
	"cookie",
	"credential",
	"key",
}

// IsSensitiveKey reports whether an attribute or query key name likely carries credentials.
func IsSensitiveKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	if k == "sessionid" || k == "session_id" {
		return false
	}
	for _, needle := range sensitiveKeySubstrings {
		if strings.Contains(k, needle) {
			return true
		}
	}
	return false
}

// NewRedactedLogger wraps a logger so secret attribute keys are always redacted.
func NewRedactedLogger(base *slog.Logger) *slog.Logger {
	if base == nil {
		base = slog.Default()
	}
	return slog.New(redactHandler{next: base.Handler()})
}

type redactHandler struct {
	next slog.Handler
}

func (h redactHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h redactHandler) Handle(ctx context.Context, r slog.Record) error {
	clean := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	r.Attrs(func(a slog.Attr) bool {
		clean.AddAttrs(redactAttr(a))
		return true
	})
	return h.next.Handle(ctx, clean)
}

func (h redactHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	clean := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		clean[i] = redactAttr(a)
	}
	return redactHandler{next: h.next.WithAttrs(clean)}
}

func (h redactHandler) WithGroup(name string) slog.Handler {
	return redactHandler{next: h.next.WithGroup(name)}
}

func redactAttr(a slog.Attr) slog.Attr {
	if IsSensitiveKey(a.Key) {
		return slog.String(a.Key, RedactedValue)
	}
	if a.Value.Kind() == slog.KindGroup {
		group := a.Value.Group()
		clean := make([]slog.Attr, len(group))
		for i, g := range group {
			clean[i] = redactAttr(g)
		}
		return slog.Group(a.Key, attrsToAny(clean)...)
	}
	return a
}

func attrsToAny(attrs []slog.Attr) []any {
	out := make([]any, len(attrs))
	for i, a := range attrs {
		out[i] = a
	}
	return out
}
