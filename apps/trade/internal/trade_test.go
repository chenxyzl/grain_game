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

func TestTradeDoubleEntryLedgerWiring(t *testing.T) {
	store := &testLedgerMemStore{}
	ledger, err := economy.NewLedgerService(store, nil)
	if err != nil {
		t.Fatalf("new ledger: %v", err)
	}

	session := NewTradeSession()
	session.SetLedger(ledger)
	session.InitAccount(10, 1000, Item{UID: 1001, TemplateID: 1})
	session.InitAccount(20, 500)
	if err := session.DirectTrade(10, 20, nil, 200, nil, 0); err != nil {
		t.Fatalf("direct trade: %v", err)
	}

	shard := NewAuctionShard("s1", 0, nil)
	shard.SetLedger(ledger)
	shard.InitAccount(10, 800, Item{UID: 1001, TemplateID: 1})
	shard.InitAccount(20, 700)
	lst, err := shard.ListAuction(10, 1001, 300)
	if err != nil {
		t.Fatalf("list auction: %v", err)
	}
	if err := shard.Buyout(20, lst.ListingID); err != nil {
		t.Fatalf("buyout: %v", err)
	}
	rep, err := ledger.Reconcile(context.Background())
	if err != nil || !rep.Balanced || rep.TxCount != 2 {
		t.Fatalf("expected balanced 2-tx ledger report, got rep=%+v err=%v", rep, err)
	}
}

func TestD04TradeAuctionConcurrencyCancelAndConservation(t *testing.T) {
	const seller identity.CharacterID = 1
	const (
		swordUID  identity.ItemUID = 1000000000001
		shieldUID identity.ItemUID = 1000000000002
		ringUID   identity.ItemUID = 1000000000003
	)

	// 1. Direct trade session between seller (1) and buyer (2): ring for 150 gold
	session := NewTradeSession()
	session.InitAccount(seller, 100, Item{UID: ringUID, TemplateID: 103}, Item{UID: shieldUID, TemplateID: 102})
	session.InitAccount(2, 500)
	sInitGold, sInitItems := session.TotalEconomy()
	if err := session.DirectTrade(seller, 2, []identity.ItemUID{ringUID}, 0, nil, 150); err != nil {
		t.Fatal(err)
	}
	if err := session.DirectTrade(seller, 2, []identity.ItemUID{shieldUID}, 0, nil, 99999); !errors.Is(err, ErrInsufficientGold) {
		t.Fatalf("expected ErrInsufficientGold, got %v", err)
	}
	if g, it := session.TotalEconomy(); g != sInitGold || it != sInitItems {
		t.Fatalf("direct trade conservation violated: gold %d->%d items %d->%d", sInitGold, g, sInitItems, it)
	}

	// 2. Auction shard: cancel, self-buyout/insufficient-gold rejection, 16-buyer buyout contention
	shard := NewAuctionShard("s1", 0, nil)
	shard.InitAccount(seller, 250, Item{UID: swordUID, TemplateID: 101}, Item{UID: shieldUID, TemplateID: 102})
	for i := int64(2); i <= 17; i++ {
		shard.InitAccount(identity.CharacterID(i), 500)
	}
	shard.InitAccount(99, 50)
	initGold, initItems := shard.TotalEconomy()

	lCancel, err := shard.ListAuction(seller, shieldUID, 300)
	if err != nil {
		t.Fatal(err)
	}
	if err := shard.CancelListing(2, lCancel.ListingID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-seller cancel must fail: %v", err)
	}
	if err := shard.CancelListing(seller, lCancel.ListingID); err != nil {
		t.Fatal(err)
	}

	lSword, err := shard.ListAuction(seller, swordUID, 250)
	if err != nil {
		t.Fatal(err)
	}
	if err := shard.Buyout(seller, lSword.ListingID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for self-buyout, got %v", err)
	}
	if err := shard.Buyout(99, lSword.ListingID); !errors.Is(err, ErrInsufficientGold) {
		t.Fatalf("expected ErrInsufficientGold, got %v", err)
	}
	if g, items := shard.AccountState(99); g != 50 || items != 0 {
		t.Fatalf("failed buyout mutated buyer 99: gold=%d items=%d", g, items)
	}

	wins := 0
	for i := int64(2); i <= 17; i++ {
		buyer := identity.CharacterID(i)
		if err := shard.Buyout(buyer, lSword.ListingID); err == nil {
			wins++
		} else if !errors.Is(err, ErrListingNotOpen) {
			t.Fatalf("unexpected buyout error for buyer %d: %v", buyer, err)
		}
	}
	if wins != 1 {
		t.Fatalf("expected exactly 1 buyout winner, got %d", wins)
	}
	if err := shard.CancelListing(seller, lSword.ListingID); !errors.Is(err, ErrListingNotOpen) {
		t.Fatalf("cannot cancel sold listing: %v", err)
	}

	endGold, endItems := shard.TotalEconomy()
	if endGold != initGold || endItems != initItems {
		t.Fatalf("auction conservation violated: gold %d->%d items %d->%d", initGold, endGold, initItems, endItems)
	}
}
