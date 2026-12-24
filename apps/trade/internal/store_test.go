package trade

import (
	"context"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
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
	svc1.InitAccount(1001, 100, Item{UID: "sword_1", TemplateID: 101}, Item{UID: "ring_1", TemplateID: 401})
	svc1.InitAccount(2002, 500)

	listing, err := svc1.ListAuction(1001, "sword_1", 250)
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
	openListing, err := svc1.ListAuction(1001, "ring_1", 120)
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
	nextListing, err := svc2.ListAuction(1001, "ring_1", 150)
	if err != nil {
		t.Fatal(err)
	}
	if nextListing.ListingID == listing.ListingID || nextListing.ListingID == openListing.ListingID {
		t.Fatalf("listing ID collided after restart: %s", nextListing.ListingID)
	}
}
