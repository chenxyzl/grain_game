package trade

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"grain_game/apps/shared/identity"
)

func TestD04TradeAuctionConcurrencyCancelRefundAndConservation(t *testing.T) {
	svc := NewTradeService(nil)
	const seller identity.CharacterID = 1
	svc.InitAccount(seller, 100,
		Item{UID: "sword-1", TemplateID: 101},
		Item{UID: "shield-1", TemplateID: 102},
		Item{UID: "ring-1", TemplateID: 103},
	)
	for i := int64(2); i <= 17; i++ {
		svc.InitAccount(identity.CharacterID(i), 500)
	}
	initGold, initItems := svc.TotalEconomy()

	// 1. Direct trade between seller (1) and buyer (2): ring-1 for 150 gold
	if err := svc.DirectTrade(seller, 2, []string{"ring-1"}, 0, nil, 150); err != nil {
		t.Fatal(err)
	}
	// Failed direct trade (insufficient funds) leaves everything untouched
	if err := svc.DirectTrade(seller, 2, []string{"shield-1"}, 0, nil, 99999); !errors.Is(err, ErrInsufficientGold) {
		t.Fatalf("expected ErrInsufficientGold, got %v", err)
	}

	// 2. Auction cancel returns escrowed item cleanly
	lCancel, err := svc.ListAuction(seller, "shield-1", 300)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.CancelListing(2, lCancel.ListingID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-seller cancel must fail: %v", err)
	}
	if err := svc.CancelListing(seller, lCancel.ListingID); err != nil {
		t.Fatal(err)
	}

	// 3. Failed buyout delivery refunds buyer atomically and keeps listing open
	lSword, err := svc.ListAuction(seller, "sword-1", 250)
	if err != nil {
		t.Fatal(err)
	}
	svc.failBuyoutDelivery = func(string) error { return ErrSimulatedDelivery }
	if err := svc.Buyout(3, lSword.ListingID); !errors.Is(err, ErrSimulatedDelivery) {
		t.Fatalf("expected simulated failure, got %v", err)
	}
	if g, items := svc.AccountState(3); g != 500 || items != 0 {
		t.Fatalf("failed buyout did not refund buyer 3: gold=%d items=%d", g, items)
	}
	svc.failBuyoutDelivery = nil

	// 4. 16 concurrent buyers race for sword-1 -> EXACTLY ONE wins; seller cannot cancel after sold!
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := int64(2); i <= 17; i++ {
		wg.Add(1)
		go func(buyer identity.CharacterID) {
			defer wg.Done()
			if err := svc.Buyout(buyer, lSword.ListingID); err == nil {
				wins.Add(1)
			}
		}(identity.CharacterID(i))
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("expected exactly 1 buyout winner, got %d", wins.Load())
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
