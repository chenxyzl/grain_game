// Package economy implements E05 double-entry AssetLedger, transactional Outbox reliable delivery,
// and daily circulation reconciliation audit for cross-service economic integrity (zero business locks).
package economy

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const (
	// Canonical system account prefixes for double-entry conservation.
	AccountPrefixPlayer = "player:"
	AccountPrefixEscrow = "escrow:"
	AccountSystemFaucet = "system:faucet"
	AccountSystemSink   = "system:sink"

	CurrencyGold    = "gold"
	CurrencyDiamond = "diamond"

	OutboxStatusPending    OutboxStatus = "pending"
	OutboxStatusAcked      OutboxStatus = "acked"
	OutboxStatusDeadLetter OutboxStatus = "dead_letter"

	DefaultOutboxMaxAttempts  = 8
	DefaultOutboxBaseBackoff  = 500 * time.Millisecond
	DefaultOutboxMaxBackoff   = 60 * time.Second
	DefaultOutboxBatchSize    = 64
)

var (
	ErrEmptyTxID          = errors.New("economy: tx_id required")
	ErrEmptyEntries       = errors.New("economy: at least two ledger entries required")
	ErrUnbalancedLedger   = errors.New("economy: double-entry ledger sum must equal zero per currency")
	ErrDuplicateTx        = errors.New("economy: duplicate ledger tx_id")
	ErrOutboxEventMissing = errors.New("economy: outbox event not found")
)

type OutboxStatus string

// LedgerLine represents one debit (<0) or credit (>0) leg of an atomic double-entry transaction.
type LedgerLine struct {
	Account  string `bson:"account" json:"account"`
	Currency string `bson:"currency" json:"currency"`
	Delta    int64  `bson:"delta" json:"delta"`
}

// LedgerTx is an immutable double-entry transaction record stored atomically alongside optional OutboxEvent(s).
type LedgerTx struct {
	TxID      string       `bson:"_id" json:"txId"`
	BizType   string       `bson:"bizType" json:"bizType"` // e.g. "auction_buyout", "mail_attach_gold", "direct_trade"
	Entries   []LedgerLine `bson:"entries" json:"entries"`
	CreatedAt time.Time    `bson:"createdAt" json:"createdAt"`
}

// OutboxEvent is a transactional outbox message delivered asynchronously with at-least-once semantics
// and consumer-side IdempotencyKey deduplication.
type OutboxEvent struct {
	EventID        string       `bson:"_id" json:"eventId"`
	TxID           string       `bson:"txId" json:"txId"`
	Topic          string       `bson:"topic" json:"topic"`
	IdempotencyKey string       `bson:"idempotencyKey" json:"idempotencyKey"`
	Payload        []byte       `bson:"payload" json:"payload"`
	Status         OutboxStatus `bson:"status" json:"status"`
	Attempts       int          `bson:"attempts" json:"attempts"`
	NextRetryAt    time.Time    `bson:"nextRetryAt" json:"nextRetryAt"`
	LastError      string       `bson:"lastError,omitempty" json:"lastError,omitempty"`
	CreatedAt      time.Time    `bson:"createdAt" json:"createdAt"`
	AckedAt        time.Time    `bson:"ackedAt,omitempty" json:"ackedAt,omitempty"`
}

// ReconcileCurrencyReport summarizes global conservation invariants for one currency.
type ReconcileCurrencyReport struct {
	Currency         string `json:"currency"`
	PlayerAndEscrow  int64  `json:"playerAndEscrow"`
	SystemFaucetNet  int64  `json:"systemFaucetNet"` // Total minted (negative balance on system:faucet -> positive minted)
	SystemSinkTotal  int64  `json:"systemSinkTotal"` // Total burned/taxed (positive balance on system:sink)
	ExpectedNet      int64  `json:"expectedNet"`     // SystemFaucetNet - SystemSinkTotal
	Discrepancy      int64  `json:"discrepancy"`     // PlayerAndEscrow - ExpectedNet (must be 0!)
	Balanced         bool   `json:"balanced"`
}

// ReconcileReport is the daily/on-demand full-ledger economy audit output.
type ReconcileReport struct {
	AuditedAt         time.Time                          `json:"auditedAt"`
	TxCount           int64                              `json:"txCount"`
	PendingOutbox     int64                              `json:"pendingOutbox"`
	DeadLetterOutbox  int64                              `json:"deadLetterOutbox"`
	Balanced          bool                               `json:"balanced"`
	Currencies        map[string]ReconcileCurrencyReport `json:"currencies"`
}

// Store persists LedgerTx and OutboxEvent atomically (MongoDB multi-document transaction in production).
type Store interface {
	CommitTxAndOutbox(ctx context.Context, tx *LedgerTx, events []*OutboxEvent) error
	ListDueOutbox(ctx context.Context, now time.Time, limit int) ([]*OutboxEvent, error)
	MarkOutboxAcked(ctx context.Context, eventID string, ackedAt time.Time) error
	MarkOutboxRetry(ctx context.Context, eventID string, attempts int, nextRetryAt time.Time, lastErr string, deadLetter bool) error
	ListAllTxs(ctx context.Context) ([]*LedgerTx, error)
	CountOutboxByStatus(ctx context.Context) (pending, deadLetter int64, err error)
}

// ValidateLedgerTx enforces strict double-entry conservation (sum of deltas == 0 per currency).
func ValidateLedgerTx(tx *LedgerTx) error {
	if tx == nil || tx.TxID == "" {
		return ErrEmptyTxID
	}
	if len(tx.Entries) < 2 {
		return ErrEmptyEntries
	}
	sums := make(map[string]int64, 2)
	for _, line := range tx.Entries {
		if line.Account == "" || line.Currency == "" || line.Delta == 0 {
			return fmt.Errorf("%w: invalid entry %+v", ErrUnbalancedLedger, line)
		}
		sums[line.Currency] += line.Delta
	}
	for cur, total := range sums {
		if total != 0 {
			return fmt.Errorf("%w: currency=%s sum=%d", ErrUnbalancedLedger, cur, total)
		}
	}
	return nil
}

// LedgerService coordinates double-entry transaction commits, outbox reliable delivery, and reconciliation.
// Lock-free: driven sequentially by its owning Actor and Actor timer.
type LedgerService struct {
	store       Store
	maxAttempts int
	baseBackoff time.Duration
	maxBackoff  time.Duration
	now         func() time.Time
}

func NewLedgerService(store Store, now func() time.Time) (*LedgerService, error) {
	if store == nil {
		return nil, errors.New("economy: store required")
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &LedgerService{
		store:       store,
		maxAttempts: DefaultOutboxMaxAttempts,
		baseBackoff: DefaultOutboxBaseBackoff,
		maxBackoff:  DefaultOutboxMaxBackoff,
		now:         now,
	}, nil
}

// Commit validates zero-sum conservation and atomically commits the ledger transaction and outbox events.
func (s *LedgerService) Commit(ctx context.Context, tx *LedgerTx, events []*OutboxEvent) error {
	if err := ValidateLedgerTx(tx); err != nil {
		return err
	}
	now := s.now()
	if tx.CreatedAt.IsZero() {
		tx.CreatedAt = now
	}
	for i, ev := range events {
		if ev.EventID == "" {
			ev.EventID = fmt.Sprintf("%s:ev:%d", tx.TxID, i)
		}
		ev.TxID = tx.TxID
		if ev.IdempotencyKey == "" {
			ev.IdempotencyKey = ev.EventID
		}
		ev.Status = OutboxStatusPending
		if ev.CreatedAt.IsZero() {
			ev.CreatedAt = now
		}
		if ev.NextRetryAt.IsZero() {
			ev.NextRetryAt = now
		}
	}
	return s.store.CommitTxAndOutbox(ctx, tx, events)
}

// DeliverFn executes a single outbox event delivery to a downstream actor/service.
type DeliverFn func(ctx context.Context, ev *OutboxEvent) error

// PumpOutbox processes up to batchSize due outbox events using exponential backoff and dead-letter escalation.
func (s *LedgerService) PumpOutbox(ctx context.Context, batchSize int, deliver DeliverFn) (acked, retried, deadLettered int, err error) {
	if deliver == nil {
		return 0, 0, 0, errors.New("economy: deliver callback required")
	}
	if batchSize <= 0 {
		batchSize = DefaultOutboxBatchSize
	}
	now := s.now()
	due, err := s.store.ListDueOutbox(ctx, now, batchSize)
	if err != nil {
		return 0, 0, 0, err
	}
	for _, ev := range due {
		if dErr := deliver(ctx, ev); dErr == nil {
			if mErr := s.store.MarkOutboxAcked(ctx, ev.EventID, now); mErr != nil {
				return acked, retried, deadLettered, mErr
			}
			acked++
			continue
		} else {
			nextAttempts := ev.Attempts + 1
			isDead := nextAttempts >= s.maxAttempts
			backoff := s.baseBackoff << min(nextAttempts-1, 10)
			if backoff > s.maxBackoff {
				backoff = s.maxBackoff
			}
			if mErr := s.store.MarkOutboxRetry(ctx, ev.EventID, nextAttempts, now.Add(backoff), dErr.Error(), isDead); mErr != nil {
				return acked, retried, deadLettered, mErr
			}
			if isDead {
				deadLettered++
			} else {
				retried++
			}
		}
	}
	return acked, retried, deadLettered, nil
}

// Reconcile audits every recorded double-entry transaction across all currencies and reports any discrepancy.
func (s *LedgerService) Reconcile(ctx context.Context) (*ReconcileReport, error) {
	txs, err := s.store.ListAllTxs(ctx)
	if err != nil {
		return nil, err
	}
	pending, dead, err := s.store.CountOutboxByStatus(ctx)
	if err != nil {
		return nil, err
	}
	report := &ReconcileReport{
		AuditedAt:        s.now(),
		TxCount:          int64(len(txs)),
		PendingOutbox:    pending,
		DeadLetterOutbox: dead,
		Balanced:         true,
		Currencies:       make(map[string]ReconcileCurrencyReport),
	}

	type curAccum struct {
		playerAndEscrow int64
		faucetNet       int64
		sinkTotal       int64
	}
	accums := make(map[string]*curAccum)
	for _, tx := range txs {
		for _, line := range tx.Entries {
			a := accums[line.Currency]
			if a == nil {
				a = &curAccum{}
				accums[line.Currency] = a
			}
			switch line.Account {
			case AccountSystemFaucet:
				// Minted currency debits system:faucet (-X), so minted amount is -Delta.
				a.faucetNet -= line.Delta
			case AccountSystemSink:
				// Burned/taxed currency credits system:sink (+X).
				a.sinkTotal += line.Delta
			default:
				a.playerAndEscrow += line.Delta
			}
		}
	}
	for cur, a := range accums {
		expected := a.faucetNet - a.sinkTotal
		disc := a.playerAndEscrow - expected
		bal := disc == 0
		if !bal {
			report.Balanced = false
		}
		report.Currencies[cur] = ReconcileCurrencyReport{
			Currency:        cur,
			PlayerAndEscrow: a.playerAndEscrow,
			SystemFaucetNet: a.faucetNet,
			SystemSinkTotal: a.sinkTotal,
			ExpectedNet:     expected,
			Discrepancy:     disc,
			Balanced:        bal,
		}
	}
	return report, nil
}
