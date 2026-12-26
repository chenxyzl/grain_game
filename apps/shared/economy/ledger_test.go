package economy

import (
	"context"
	"errors"
	"testing"
	"time"
)

type memLedgerStore struct {
	txs    map[string]*LedgerTx
	outbox map[string]*OutboxEvent
}

func newMemLedgerStore() *memLedgerStore {
	return &memLedgerStore{
		txs:    make(map[string]*LedgerTx),
		outbox: make(map[string]*OutboxEvent),
	}
}

func (m *memLedgerStore) CommitTxAndOutbox(_ context.Context, tx *LedgerTx, events []*OutboxEvent) error {
	if _, dup := m.txs[tx.TxID]; dup {
		return ErrDuplicateTx
	}
	cp := *tx
	cp.Entries = append([]LedgerLine(nil), tx.Entries...)
	m.txs[tx.TxID] = &cp
	for _, ev := range events {
		ecp := *ev
		m.outbox[ev.EventID] = &ecp
	}
	return nil
}

func (m *memLedgerStore) ListDueOutbox(_ context.Context, now time.Time, limit int) ([]*OutboxEvent, error) {
	var out []*OutboxEvent
	for _, ev := range m.outbox {
		if ev.Status == OutboxStatusPending && !ev.NextRetryAt.After(now) {
			cp := *ev
			out = append(out, &cp)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (m *memLedgerStore) MarkOutboxAcked(_ context.Context, eventID string, ackedAt time.Time) error {
	ev, ok := m.outbox[eventID]
	if !ok {
		return ErrOutboxEventMissing
	}
	ev.Status = OutboxStatusAcked
	ev.AckedAt = ackedAt
	ev.LastError = ""
	return nil
}

func (m *memLedgerStore) MarkOutboxRetry(_ context.Context, eventID string, attempts int, nextRetryAt time.Time, lastErr string, deadLetter bool) error {
	ev, ok := m.outbox[eventID]
	if !ok {
		return ErrOutboxEventMissing
	}
	ev.Attempts = attempts
	ev.NextRetryAt = nextRetryAt
	ev.LastError = lastErr
	if deadLetter {
		ev.Status = OutboxStatusDeadLetter
	}
	return nil
}

func (m *memLedgerStore) ListAllTxs(_ context.Context) ([]*LedgerTx, error) {
	out := make([]*LedgerTx, 0, len(m.txs))
	for _, tx := range m.txs {
		out = append(out, tx)
	}
	return out, nil
}

func (m *memLedgerStore) CountOutboxByStatus(_ context.Context) (pending, deadLetter int64, err error) {
	for _, ev := range m.outbox {
		switch ev.Status {
		case OutboxStatusPending:
			pending++
		case OutboxStatusDeadLetter:
			deadLetter++
		}
	}
	return pending, deadLetter, nil
}

func TestDoubleEntryConservationOutboxRetryAndReconcile(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	store := newMemLedgerStore()
	svc, err := NewLedgerService(store, func() time.Time { return now })
	if err != nil {
		t.Fatalf("new ledger service: %v", err)
	}
	ctx := context.Background()

	// 1. Unbalanced ledger tx MUST be rejected before touching storage.
	err = svc.Commit(ctx, &LedgerTx{
		TxID:    "tx-bad",
		BizType: "cheat",
		Entries: []LedgerLine{
			{Account: AccountPrefixPlayer + "101", Currency: CurrencyGold, Delta: 9999},
			{Account: AccountPrefixPlayer + "102", Currency: CurrencyGold, Delta: -100},
		},
	}, nil)
	if !errors.Is(err, ErrUnbalancedLedger) {
		t.Fatalf("expected ErrUnbalancedLedger, got %v", err)
	}

	// 2. Mint 1000 gold from system faucet to player 101.
	if err := svc.Commit(ctx, &LedgerTx{
		TxID:    "tx-mint-1",
		BizType: "quest_reward",
		Entries: []LedgerLine{
			{Account: AccountSystemFaucet, Currency: CurrencyGold, Delta: -1000},
			{Account: AccountPrefixPlayer + "101", Currency: CurrencyGold, Delta: 1000},
		},
	}, nil); err != nil {
		t.Fatalf("commit mint: %v", err)
	}

	// 3. Cross-service auction buyout: player 101 pays 500 (475 to player 202 + 25 tax to system sink) with Outbox event.
	if err := svc.Commit(ctx, &LedgerTx{
		TxID:    "tx-auction-1",
		BizType: "auction_buyout",
		Entries: []LedgerLine{
			{Account: AccountPrefixPlayer + "101", Currency: CurrencyGold, Delta: -500},
			{Account: AccountPrefixPlayer + "202", Currency: CurrencyGold, Delta: 475},
			{Account: AccountSystemSink, Currency: CurrencyGold, Delta: 25},
		},
	}, []*OutboxEvent{
		{Topic: "mail.deliver_gold", Payload: []byte(`{"to":202,"gold":475}`)},
	}); err != nil {
		t.Fatalf("commit auction tx: %v", err)
	}

	// Duplicate TxID must fail idempotently.
	if err := svc.Commit(ctx, &LedgerTx{
		TxID:    "tx-auction-1",
		BizType: "auction_buyout",
		Entries: []LedgerLine{
			{Account: AccountPrefixPlayer + "101", Currency: CurrencyGold, Delta: -500},
			{Account: AccountPrefixPlayer + "202", Currency: CurrencyGold, Delta: 500},
		},
	}, nil); !errors.Is(err, ErrDuplicateTx) {
		t.Fatalf("expected ErrDuplicateTx on replay, got %v", err)
	}

	// 4. First outbox delivery attempt fails transiently -> scheduled for exponential backoff retry.
	acked, retried, dead, err := svc.PumpOutbox(ctx, 10, func(_ context.Context, _ *OutboxEvent) error {
		return errors.New("mail service restarting")
	})
	if err != nil || acked != 0 || retried != 1 || dead != 0 {
		t.Fatalf("expected 1 retried outbox event, got acked=%d retried=%d dead=%d err=%v", acked, retried, dead, err)
	}

	// Immediate pump before backoff expires should skip it.
	acked, _, _, _ = svc.PumpOutbox(ctx, 10, func(_ context.Context, _ *OutboxEvent) error { return nil })
	if acked != 0 {
		t.Fatalf("expected event to wait for backoff window")
	}

	// Advance clock past backoff -> delivery succeeds and marks acked!
	now = now.Add(time.Second)
	acked, retried, dead, err = svc.PumpOutbox(ctx, 10, func(_ context.Context, ev *OutboxEvent) error {
		if ev.IdempotencyKey == "" || ev.Topic != "mail.deliver_gold" {
			t.Fatalf("unexpected outbox event: %+v", ev)
		}
		return nil
	})
	if err != nil || acked != 1 || retried != 0 || dead != 0 {
		t.Fatalf("expected 1 acked event after retry, got acked=%d retried=%d dead=%d err=%v", acked, retried, dead, err)
	}

	// 5. Daily reconciliation audit: minted=1000, sink=25 -> player+escrow must equal 975 with 0 discrepancy!
	rep, err := svc.Reconcile(ctx)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	goldRep := rep.Currencies[CurrencyGold]
	if !rep.Balanced || !goldRep.Balanced || goldRep.Discrepancy != 0 ||
		goldRep.SystemFaucetNet != 1000 || goldRep.SystemSinkTotal != 25 || goldRep.PlayerAndEscrow != 975 {
		t.Fatalf("unexpected reconcile report: %+v", rep)
	}
	if rep.PendingOutbox != 0 || rep.DeadLetterOutbox != 0 {
		t.Fatalf("expected 0 pending/dead outbox after ack, got %+v", rep)
	}
}
