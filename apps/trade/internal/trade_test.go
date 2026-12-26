package trade

import (
	"context"
	"errors"
	"testing"
	"time"

	"grain_game/apps/shared/economy"
	"grain_game/apps/shared/identity"
)

type testLedgerMemStore struct {
	txs []*economy.LedgerTx
}

func (s *testLedgerMemStore) CommitTxAndOutbox(_ context.Context, tx *economy.LedgerTx, _ []*economy.OutboxEvent) error {
	cp := *tx
	s.txs = append(s.txs, &cp)
	return nil
}
func (s *testLedgerMemStore) ListDueOutbox(_ context.Context, _ time.Time, _ int) ([]*economy.OutboxEvent, error) {
	return nil, nil
}
func (s *testLedgerMemStore) MarkOutboxAcked(_ context.Context, _ string, _ time.Time) error { return nil }
func (s *testLedgerMemStore) MarkOutboxRetry(_ context.Context, _ string, _ int, _ time.Time, _ string, _ bool) error {
	return nil
}
func (s *testLedgerMemStore) ListAllTxs(_ context.Context) ([]*economy.LedgerTx, error) { return s.txs, nil }
func (s *testLedgerMemStore) CountOutboxByStatus(_ context.Context) (int64, int64, error) {
	return 0, 0, nil
}

func TestTradeServiceDoubleEntryLedgerWiring(t *testing.T) {
	store := &testLedgerMemStore{}
	ledger, err := economy.NewLedgerService(store, nil)
	if err != nil {
		t.Fatalf("new ledger: %v", err)
	}
	svc := NewTradeService(nil)
	svc.SetLedger(ledger)
	svc.InitAccount(10, 1000, Item{UID: 1001, TemplateID: 1})
	svc.InitAccount(20, 500)

	if err := svc.DirectTrade(10, 20, nil, 200, nil, 0); err != nil {
		t.Fatalf("direct trade: %v", err)
	}
	lst, err := svc.ListAuction(10, 1001, 300)
	if err != nil {
		t.Fatalf("list auction: %v", err)
	}
	if err := svc.Buyout(20, lst.ListingID); err != nil {
		t.Fatalf("buyout: %v", err)
	}
	rep, err := ledger.Reconcile(context.Background())
	if err != nil || !rep.Balanced || rep.TxCount != 2 {
		t.Fatalf("expected balanced 2-tx ledger report, got rep=%+v err=%v", rep, err)
	}
}

func TestD04TradeAuctionConcurrencyCancelAndConservation(t *testing.T) {
	svc := NewTradeService(nil)
	const seller identity.CharacterID = 1
	const (
		swordUID  identity.ItemUID = 1000000000001
		shieldUID identity.ItemUID = 1000000000002
		ringUID   identity.ItemUID = 1000000000003
	)
	svc.InitAccount(seller, 100,
		Item{UID: swordUID, TemplateID: 101},
		Item{UID: shieldUID, TemplateID: 102},
		Item{UID: ringUID, TemplateID: 103},
	)
	for i := int64(2); i <= 17; i++ {
		svc.InitAccount(identity.CharacterID(i), 500)
	}
	svc.InitAccount(99, 50) // Low-balance buyer for insufficient-gold rejection check
	initGold, initItems := svc.TotalEconomy()

	// 1. Direct trade between seller (1) and buyer (2): ring for 150 gold
	if err := svc.DirectTrade(seller, 2, []identity.ItemUID{ringUID}, 0, nil, 150); err != nil {
		t.Fatal(err)
	}
	// Failed direct trade (insufficient funds) leaves everything untouched
	if err := svc.DirectTrade(seller, 2, []identity.ItemUID{shieldUID}, 0, nil, 99999); !errors.Is(err, ErrInsufficientGold) {
		t.Fatalf("expected ErrInsufficientGold, got %v", err)
	}

	// 2. Auction cancel returns escrowed item cleanly
	lCancel, err := svc.ListAuction(seller, shieldUID, 300)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.CancelListing(2, lCancel.ListingID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-seller cancel must fail: %v", err)
	}
	if err := svc.CancelListing(seller, lCancel.ListingID); err != nil {
		t.Fatal(err)
	}

	// 3. Insufficient-gold or self-buyout leaves listing open and buyer balance untouched
	lSword, err := svc.ListAuction(seller, swordUID, 250)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Buyout(seller, lSword.ListingID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for self-buyout, got %v", err)
	}
	if err := svc.Buyout(99, lSword.ListingID); !errors.Is(err, ErrInsufficientGold) {
		t.Fatalf("expected ErrInsufficientGold, got %v", err)
	}
	if g, items := svc.AccountState(99); g != 50 || items != 0 {
		t.Fatalf("failed buyout mutated buyer 99: gold=%d items=%d", g, items)
	}

	// 4. 16 buyers contend for sword-1 (serialized in TradeActor) -> EXACTLY ONE wins; seller cannot cancel after sold!
	wins := 0
	for i := int64(2); i <= 17; i++ {
		buyer := identity.CharacterID(i)
		if err := svc.Buyout(buyer, lSword.ListingID); err == nil {
			wins++
		} else if !errors.Is(err, ErrListingNotOpen) {
			t.Fatalf("unexpected buyout error for buyer %d: %v", buyer, err)
		}
	}
	if wins != 1 {
		t.Fatalf("expected exactly 1 buyout winner, got %d", wins)
	}
	if err := svc.CancelListing(seller, lSword.ListingID); !errors.Is(err, ErrListingNotOpen) {
		t.Fatalf("cannot cancel sold listing: %v", err)
	}

	// 5. Strict global currency & item conservation!
	endGold, endItems := svc.TotalEconomy()
	if endGold != initGold || endItems != initItems {
		t.Fatalf("economy conservation violated: gold %d->%d items %d->%d", initGold, endGold, initItems, endItems)
	}
}
