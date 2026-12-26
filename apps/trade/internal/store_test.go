package trade

import (
	"context"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"grain_game/apps/shared/identity"
	"grain_game/apps/trade/internal/mock"
)

func TestTradePersistenceRestartAndIncrementalDelta(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	store := mock.NewMemoryTradeStore()

	shard1 := NewAuctionShard("s1", 2, func() time.Time { return now })
	if err := shard1.AttachStore(ctx, store); err != nil {
		t.Fatal(err)
	}
	const (
		swordUID identity.ItemUID = 2000000000001
		ringUID  identity.ItemUID = 2000000000002
	)
	shard1.InitAccount(1001, 100, Item{UID: swordUID, TemplateID: 101}, Item{UID: ringUID, TemplateID: 401})
	shard1.InitAccount(2002, 500)

	listing, err := shard1.ListAuction(1001, swordUID, 250)
	if err != nil {
		t.Fatal(err)
	}
	if err := shard1.Buyout(2002, listing.ListingID); err != nil {
		t.Fatal(err)
	}
	lSet, _ := store.LastListingDelta["$set"].(bson.M)
	if lSet == nil || lSet["status"] != string(ListingSold) || lSet["buyer"] != int64(2002) {
		t.Fatalf("expected incremental listing delta, got %#v", store.LastListingDelta)
	}

	// List a second item and leave it open across restart.
	openListing, err := shard1.ListAuction(1001, ringUID, 120)
	if err != nil {
		t.Fatal(err)
	}

	// Unrelated shard 5 must NOT hydrate shard 2's listings.
	shardOther := NewAuctionShard("s1", 5, func() time.Time { return now })
	if err := shardOther.AttachStore(ctx, store); err != nil {
		t.Fatal(err)
	}
	if err := shardOther.CancelListing(1001, openListing.ListingID); err != ErrListingNotFound {
		t.Fatalf("shard 5 must not hydrate shard 2 listing %s, got %v", openListing.ListingID, err)
	}

	// Restart shard 2 into a brand-new AuctionShard hydrated from store.
	shard2 := NewAuctionShard("s1", 2, func() time.Time { return now.Add(time.Minute) })
	if err := shard2.AttachStore(ctx, store); err != nil {
		t.Fatal(err)
	}
	// Cancel open listing after restart & verify non-colliding listing IDs.
	if err := shard2.CancelListing(1001, openListing.ListingID); err != nil {
		t.Fatal(err)
	}
	gold1, items1 := shard2.AccountState(1001)
	if gold1 != 350 || items1 != 1 {
		t.Fatalf("seller state mismatch after restart + cancel: (%d,%d)", gold1, items1)
	}
	nextListing, err := shard2.ListAuction(1001, ringUID, 150)
	if err != nil {
		t.Fatal(err)
	}
	if nextListing.ListingID == listing.ListingID || nextListing.ListingID == openListing.ListingID {
		t.Fatalf("listing ID collided after restart: %s", nextListing.ListingID)
	}

	// Verify TradeSession Actor hydrates ONLY participating accounts and persists direct trade.
	ts := NewTradeSession()
	if err := ts.AttachStore(ctx, store, 1001, 2002); err != nil {
		t.Fatal(err)
	}
	if err := ts.DirectTrade(1001, 2002, nil, 50, nil, 0); err != nil {
		t.Fatalf("direct trade after restart failed: %v", err)
	}
	gA, _ := ts.AccountState(1001)
	gB, _ := ts.AccountState(2002)
	if gA != 300 || gB != 300 {
		t.Fatalf("unexpected direct trade balances: A=%d B=%d", gA, gB)
	}

	// Verify Trade scope freeze + ForceCancelSellerListings for soft-merge transfer.
	shard2.SetScopeFrozen(true)
	if !shard2.IsScopeFrozen() || !shard2.HasOpenListings(1001) {
		t.Fatal("expected frozen scope with open listing")
	}
	if err := shard2.Buyout(2002, nextListing.ListingID); err != ErrScopeFrozen {
		t.Fatalf("expected ErrScopeFrozen on buyout while frozen, got %v", err)
	}
	canceled, err := shard2.ForceCancelSellerListings(1001)
	if err != nil || len(canceled) != 1 || shard2.HasOpenListings(1001) {
		t.Fatalf("expected ForceCancelSellerListings to cancel 1 listing, got len=%d err=%v", len(canceled), err)
	}
	if again, err := shard2.ForceCancelSellerListings(1001); err != nil || len(again) != 0 {
		t.Fatalf("expected idempotent 0 on second ForceCancelSellerListings, got %d %v", len(again), err)
	}
}
