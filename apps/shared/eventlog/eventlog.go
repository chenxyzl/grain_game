// Package eventlog writes structured, ELK/ClickHouse-ready JSON Lines (JSONL) event files
// separated by category (audit, item, currency, behavior) with automatic log rotation.
// Designed for shipping via Filebeat/Vector/FluentBit without blocking business logic or
// holding user-space business mutexes.
package eventlog

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"gopkg.in/natefinch/lumberjack.v2"
	"grain_game/apps/shared/config"
)

// Category separates event streams into dedicated JSONL files (<dir>/<category>.log).
type Category string

const (
	CategoryAudit    Category = "audit"
	CategoryItem     Category = "item"
	CategoryCurrency Category = "currency"
	CategoryBehavior Category = "behavior"
)

var allCategories = []Category{
	CategoryAudit,
	CategoryItem,
	CategoryCurrency,
	CategoryBehavior,
}

// Options configures rotated JSONL event output.
// When Dir is empty, events are silently discarded (useful in minimal unit tests).
type Options struct {
	Dir        string
	MaxSizeMB  int
	MaxBackups int
	MaxAgeDays int
	Mirror     *slog.Logger // Optional mirror for Audit entries into runtime operational logs.
}

// AuditEvent 记录后台实名操作审计事件（写入独立轮转 audit.log，支持关联 Maker-Checker 双人审批单号与复核人）。
type AuditEvent struct {
	ID           int64     `json:"id"`
	Time         time.Time `json:"time"`
	Category     Category  `json:"category"`
	OperatorType string    `json:"operatorType,omitempty"` // "human" | "service" | "cli"
	OperatorID   string    `json:"operatorId,omitempty"`
	Operator     string    `json:"operator"`
	Roles        []string  `json:"roles,omitempty"`
	Role         string    `json:"role,omitempty"` // domain label ("gm" | "ops" | "admin" | "auth")
	Action       string    `json:"action"`
	Target       string    `json:"target"`
	Detail       string    `json:"detail,omitempty"`
	Reason       string    `json:"reason,omitempty"`
	ApprovalID   string    `json:"approvalId,omitempty"`
	Approver     string    `json:"approver,omitempty"`
	OK           bool      `json:"ok"`
	Error        string    `json:"error,omitempty"`
	RemoteIP     string    `json:"remoteIp,omitempty"`
	RequestID    string    `json:"requestId,omitempty"`
}

// AuditFilter 控制尾读 audit.log 时的多维过滤条件（域、操作人、动作、目标、条数上限）。
type AuditFilter struct {
	Role     string
	Operator string
	Action   string
	Target   string
	Limit    int
}

// ItemEvent records an inventory/equipment item addition or removal with reconciliation balances.
type ItemEvent struct {
	Time       time.Time `json:"time"`
	Category   Category  `json:"category"`
	ServerID   string    `json:"serverId,omitempty"`
	AccountID  int64     `json:"accountId,omitempty"`
	CharID     int64     `json:"charId"`
	TxID       string    `json:"txId,omitempty"`
	TraceID    string    `json:"traceId,omitempty"`
	Event      string    `json:"event"` // "item_add" | "item_remove"
	ItemUID    int64     `json:"itemUid,string,omitempty"`
	TemplateID uint64    `json:"templateId"`
	Delta      int32     `json:"delta"`
	Before     int32     `json:"before"`
	After      int32     `json:"after"`
	Reason     string    `json:"reason,omitempty"`
}

// CurrencyEvent records a currency credit or debit with reconciliation balances.
type CurrencyEvent struct {
	Time      time.Time `json:"time"`
	Category  Category  `json:"category"`
	ServerID  string    `json:"serverId,omitempty"`
	AccountID int64     `json:"accountId,omitempty"`
	CharID    int64     `json:"charId"`
	TxID      string    `json:"txId,omitempty"`
	TraceID   string    `json:"traceId,omitempty"`
	Currency  string    `json:"currency"`
	Delta     int64     `json:"delta"`
	Before    int64     `json:"before"`
	After     int64     `json:"after"`
	Reason    string    `json:"reason,omitempty"`
}

// BehaviorEvent records gameplay analytics telemetry (login, quest, kill, trade, etc.).
type BehaviorEvent struct {
	Time      time.Time      `json:"time"`
	Category  Category       `json:"category"`
	ServerID  string         `json:"serverId,omitempty"`
	AccountID int64          `json:"accountId,omitempty"`
	CharID    int64          `json:"charId,omitempty"`
	TraceID   string         `json:"traceId,omitempty"`
	Event     string         `json:"event"`
	Detail    string         `json:"detail,omitempty"`
	Extra     map[string]any `json:"extra,omitempty"`
}

// Logger writes JSONL event records to per-category rotated log files.
// Immutable after construction (zero user-space mutexes).
type Logger struct {
	dir      string
	writers  map[Category]*lumberjack.Logger
	mirror   *slog.Logger
	auditSeq atomic.Int64
}

var defaultLogger atomic.Pointer[Logger]

// Default returns the process-wide event Logger (returns a no-op Logger if unset).
func Default() *Logger {
	if l := defaultLogger.Load(); l != nil {
		return l
	}
	return nopLogger
}

// SetDefault installs the process-wide event Logger.
func SetDefault(l *Logger) {
	defaultLogger.Store(l)
}

var nopLogger = &Logger{}

// OpenFromConfig creates a rotated JSONL event Logger from layered [eventlog] configuration.
func OpenFromConfig(mirror *slog.Logger) (*Logger, error) {
	cfg := config.EventLog()
	return New(Options{
		Dir:        cfg.Dir,
		MaxSizeMB:  cfg.MaxSizeMB,
		MaxBackups: cfg.MaxBackups,
		MaxAgeDays: cfg.MaxAgeDays,
		Mirror:     mirror,
	})
}

// New creates a rotated JSONL event Logger writing into opts.Dir/<category>.log.
func New(opts Options) (*Logger, error) {
	if opts.Dir == "" {
		return &Logger{mirror: opts.Mirror}, nil
	}
	if err := os.MkdirAll(opts.Dir, 0o755); err != nil {
		return nil, err
	}
	maxSize := opts.MaxSizeMB
	if maxSize <= 0 {
		maxSize = 100
	}
	maxBackups := opts.MaxBackups
	if maxBackups <= 0 {
		maxBackups = 30
	}
	maxAge := opts.MaxAgeDays
	if maxAge <= 0 {
		maxAge = 30
	}
	writers := make(map[Category]*lumberjack.Logger, len(allCategories))
	for _, cat := range allCategories {
		writers[cat] = &lumberjack.Logger{
			Filename:   filepath.Join(opts.Dir, string(cat)+".log"),
			MaxSize:    maxSize,
			MaxBackups: maxBackups,
			MaxAge:     maxAge,
			LocalTime:  false,
			Compress:   false,
		}
	}
	return &Logger{
		dir:     opts.Dir,
		writers: writers,
		mirror:  opts.Mirror,
	}, nil
}

// Close flushes and closes all underlying rotated log files.
func (l *Logger) Close() error {
	if l == nil {
		return nil
	}
	var firstErr error
	for _, w := range l.writers {
		if err := w.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (l *Logger) writeJSONL(cat Category, v any) {
	if l == nil || len(l.writers) == 0 {
		return
	}
	w := l.writers[cat]
	if w == nil {
		return
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return
	}
	raw = append(raw, '\n')
	_, _ = w.Write(raw)
}

// Audit appends a GM/Ops audit event to audit.log (JSONL) and optionally mirrors summary fields to slog.
func (l *Logger) Audit(ev AuditEvent) AuditEvent {
	if ev.Operator == "" {
		ev.Operator = "anonymous_" + ev.Role
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now().UTC()
	}
	ev.Category = CategoryAudit
	if l != nil {
		ev.ID = l.auditSeq.Add(1)
		l.writeJSONL(CategoryAudit, ev)
		if l.mirror != nil {
			l.mirror.Info("admin audit",
				"id", ev.ID,
				"role", ev.Role,
				"operator", ev.Operator,
				"action", ev.Action,
				"target", ev.Target,
				"ok", ev.OK,
			)
		}
	}
	return ev
}

// Item appends an item add/remove event with before/after balances to item.log (JSONL).
func (l *Logger) Item(ev ItemEvent) {
	if l == nil || len(l.writers) == 0 {
		return
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now().UTC()
	}
	ev.Category = CategoryItem
	l.writeJSONL(CategoryItem, ev)
}

// Currency appends a currency credit/debit event with before/after balances to currency.log (JSONL).
func (l *Logger) Currency(ev CurrencyEvent) {
	if l == nil || len(l.writers) == 0 {
		return
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now().UTC()
	}
	ev.Category = CategoryCurrency
	l.writeJSONL(CategoryCurrency, ev)
}

// Behavior appends a player behavior telemetry event to behavior.log (JSONL).
func (l *Logger) Behavior(ev BehaviorEvent) {
	if l == nil || len(l.writers) == 0 {
		return
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now().UTC()
	}
	ev.Category = CategoryBehavior
	l.writeJSONL(CategoryBehavior, ev)
}

const maxAuditTailBytes = 256 << 10 // read at most the last 256 KiB of audit.log

// BehaviorFilter controls tail-reading behavior.log for anti-cheat and gameplay analytics queries.
type BehaviorFilter struct {
	Event  string
	CharID int64
	Limit  int
}

// ReadBehaviorFiltered reads recent behavior events (newest first) matching optional event/charId filters.
func (l *Logger) ReadBehaviorFiltered(filter BehaviorFilter) []BehaviorEvent {
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if l == nil || l.dir == "" {
		return []BehaviorEvent{}
	}
	path := filepath.Join(l.dir, string(CategoryBehavior)+".log")
	f, err := os.Open(path)
	if err != nil {
		return []BehaviorEvent{}
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return []BehaviorEvent{}
	}
	size := info.Size()
	start := int64(0)
	if size > maxAuditTailBytes {
		start = size - maxAuditTailBytes
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return []BehaviorEvent{}
	}
	buf, err := io.ReadAll(f)
	if err != nil {
		return []BehaviorEvent{}
	}
	lines := bytes.Split(buf, []byte{'\n'})
	if start > 0 && len(lines) > 0 {
		lines = lines[1:]
	}
	out := make([]BehaviorEvent, 0, limit)
	for i := len(lines) - 1; i >= 0 && len(out) < limit; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 {
			continue
		}
		var ev BehaviorEvent
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		if filter.Event != "" && ev.Event != filter.Event {
			continue
		}
		if filter.CharID > 0 && ev.CharID != filter.CharID {
			continue
		}
		out = append(out, ev)
	}
	return out
}

// ReadAuditFiltered reads recent audit events (newest first) matching optional role/operator/action/target filters.
func (l *Logger) ReadAuditFiltered(filter AuditFilter) []AuditEvent {
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if l == nil || l.dir == "" {
		return []AuditEvent{}
	}
	path := filepath.Join(l.dir, string(CategoryAudit)+".log")
	f, err := os.Open(path)
	if err != nil {
		return []AuditEvent{}
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return []AuditEvent{}
	}
	size := info.Size()
	start := int64(0)
	if size > maxAuditTailBytes {
		start = size - maxAuditTailBytes
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return []AuditEvent{}
	}
	buf, err := io.ReadAll(f)
	if err != nil {
		return []AuditEvent{}
	}
	lines := bytes.Split(buf, []byte{'\n'})
	// If we seeked into the middle of the file, drop the potentially truncated first line.
	if start > 0 && len(lines) > 0 {
		lines = lines[1:]
	}
	out := make([]AuditEvent, 0, limit)
	for i := len(lines) - 1; i >= 0 && len(out) < limit; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 {
			continue
		}
		var ev AuditEvent
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		if filter.Role != "" && ev.Role != filter.Role {
			continue
		}
		if filter.Operator != "" && ev.Operator != filter.Operator {
			continue
		}
		if filter.Action != "" && ev.Action != filter.Action {
			continue
		}
		if filter.Target != "" && ev.Target != filter.Target {
			continue
		}
		out = append(out, ev)
	}
	return out
}
