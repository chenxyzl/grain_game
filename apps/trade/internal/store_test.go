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

	svc1 := NewTradeService(func() time.Time { return now })
	if err := svc1.AttachStore(ctx, store); err != nil {
		t.Fatal(err)
	}
	const (
		swordUID identity.ItemUID = 2000000000001
		ringUID  identity.ItemUID = 2000000000002
	)
	svc1.InitAccount(1001, 100, Item{UID: swordUID, TemplateID: 101}, Item{UID: ringUID, TemplateID: 401})
	svc1.InitAccount(2002, 500)

	listing, err := svc1.ListAuction(1001, swordUID, 250)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc1.Buyout(2002, listing.ListingID); err != nil {
		t.Fatal(err)
	}
	lSet, _ := store.LastListingDelta["$set"].(bson.M)
	if lSet == nil || lSet["status"] != string(ListingSold) || lSet["buyer"] != int64(2002) {
		t.Fatalf("expected incremental listing delta, got %#v", store.LastListingDelta)
	}

	// List a second item and leave it open across restart.
	openListing, err := svc1.ListAuction(1001, ringUID, 120)
	if err != nil {
		t.Fatal(err)
	}

	// Restart into a brand-new TradeService hydrated from store.
	svc2 := NewTradeService(func() time.Time { return now.Add(time.Minute) })
	if err := svc2.AttachStore(ctx, store); err != nil {
		t.Fatal(err)
	}
	gold1, items1 := svc2.AccountState(1001)
	gold2, items2 := svc2.AccountState(2002)
	if gold1 != 350 || items1 != 0 || gold2 != 250 || items2 != 1 {
		t.Fatalf("trade state mismatch after restart: p1=(%d,%d) p2=(%d,%d)", gold1, items1, gold2, items2)
	}
	totGold, totItems := svc2.TotalEconomy()
	if totGold != 600 || totItems != 2 {
		t.Fatalf("economy conservation violated after restart: gold=%d items=%d", totGold, totItems)
	}

	// Open listing can still be canceled after restart and new listings get non-colliding IDs.
	if err := svc2.CancelListing(1001, openListing.ListingID); err != nil {
		t.Fatal(err)
	}
	nextListing, err := svc2.ListAuction(1001, ringUID, 150)
	if err != nil {
		t.Fatal(err)
	}
	if nextListing.ListingID == listing.ListingID || nextListing.ListingID == openListing.ListingID {
		t.Fatalf("listing ID collided after restart: %s", nextListing.ListingID)
	}

	// Verify sharded AuctionShardActor encodes scope+shard into listing ID and hydrates ONLY its shard.
	shardStore := mock.NewMemoryTradeStore()
	shardA := NewTradeService(func() time.Time { return now })
	if err := shardA.AttachStoreForAuctionShard(ctx, shardStore, "s1", 2); err != nil {
		t.Fatal(err)
	}
	shardA.InitAccount(1001, 500, Item{UID: 90001, TemplateID: 1010001})
	lA, err := shardA.ListAuction(1001, 90001, 200)
	if err != nil {
		t.Fatal(err)
	}
	shardB := NewTradeService(func() time.Time { return now })
	if err := shardB.AttachStoreForAuctionShard(ctx, shardStore, "s1", 5); err != nil {
		t.Fatal(err)
	}
	if err := shardB.CancelListing(1001, lA.ListingID); err != ErrListingNotFound {
		t.Fatalf("shard 5 must not hydrate shard 2 listing %s, got %v", lA.ListingID, err)
	}
	shardAReloaded := NewTradeService(func() time.Time { return now })
	if err := shardAReloaded.AttachStoreForAuctionShard(ctx, shardStore, "s1", 2); err != nil {
		t.Fatal(err)
	}
	if err := shardAReloaded.CancelListing(1001, lA.ListingID); err != nil {
		t.Fatalf("reloaded shard 2 should cancel its own listing %s, got %v", lA.ListingID, err)
	}

	// Verify Trade scope freeze + ForceCancelSellerListings for soft-merge transfer.
	lB, err := shardAReloaded.ListAuction(1001, 90001, 250)
	if err != nil {
		t.Fatal(err)
	}
	shardAReloaded.SetScopeFrozen(true)
	if !shardAReloaded.IsScopeFrozen() || !shardAReloaded.HasOpenListings(1001) {
		t.Fatal("expected frozen scope with open listing")
	}
	if err := shardAReloaded.Buyout(2002, lB.ListingID); err != ErrScopeFrozen {
		t.Fatalf("expected ErrScopeFrozen on buyout while frozen, got %v", err)
	}
	canceled, err := shardAReloaded.ForceCancelSellerListings(1001)
	if err != nil || len(canceled) != 1 || shardAReloaded.HasOpenListings(1001) {
		t.Fatalf("expected ForceCancelSellerListings to cancel 1 listing, got len=%d err=%v", len(canceled), err)
	}
	if again, err := shardAReloaded.ForceCancelSellerListings(1001); err != nil || len(again) != 0 {
		t.Fatalf("expected idempotent 0 on second ForceCancelSellerListings, got %d %v", len(again), err)
	}
}
