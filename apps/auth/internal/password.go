package internal

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"log/slog"
	"strconv"
	"strings"

	"grain_game/apps/shared/identity"
)

// GenerateOpaqueToken produces 32 random bytes encoded with unpadded base64url.
func GenerateOpaqueToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

// GenerateSessionID returns a non-secret public session identifier safe for logging.
func GenerateSessionID() (identity.SessionID, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return identity.SessionID("sess_" + hex.EncodeToString(raw[:])), nil
}

// GenerateAccountID allocates a random positive 63-bit account ID.
func GenerateAccountID() (identity.AccountID, error) {
	for range 4 {
		var raw [8]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return 0, err
		}
		id := identity.AccountID(binary.BigEndian.Uint64(raw[:]) >> 1)
		if id > 0 {
			return id, nil
		}
	}
	return 0, errors.New("account ID generation failed")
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
	if isSensitiveKey(a.Key) {
		return slog.String(a.Key, "[REDACTED]")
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

func isSensitiveKey(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	if k == "sessionid" || k == "session_id" {
		return false
	}
	for _, needle := range []string{"password", "passwd", "secret", "token", "ticket", "authorization", "cookie", "credential", "key"} {
		if strings.Contains(k, needle) {
			return true
		}
	}
	return false
}

// ParseAccountID parses a positive int64 account identifier from path or header strings.
func ParseAccountID(raw string) (identity.AccountID, error) {
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		return 0, errors.New("invalid account ID")
	}
	return identity.AccountID(v), nil
}
