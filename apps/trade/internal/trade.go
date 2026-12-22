// Package trade implements player-to-player escrow trades and an atomic auction house
// with strict currency and item conservation invariants.
package trade

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"grain_game/apps/shared/identity"
)

var (
	ErrAccountNotFound   = errors.New("ledger account not found")
	ErrInsufficientGold  = errors.New("insufficient gold")
	ErrItemNotOwned      = errors.New("item not owned by seller")
	ErrListingNotFound   = errors.New("auction listing not found")
	ErrListingNotOpen    = errors.New("auction listing is not open")
	ErrForbidden         = errors.New("operation forbidden")
	ErrSimulatedDelivery = errors.New("simulated post-debit delivery failure")
)

type ListingStatus string

const (
	ListingOpen     ListingStatus = "open"
	ListingSold     ListingStatus = "sold"
	ListingCanceled ListingStatus = "canceled"
)

type Item struct {
	UID        string
	TemplateID uint64
}

type AccountLedger struct {
	Gold  int64
	Items map[string]Item
}

type Listing struct {
	ListingID string
	Seller    identity.CharacterID
	Item      Item
	PriceGold int64
	Status    ListingStatus
	Buyer     identity.CharacterID
	CreatedAt time.Time
}

// TradeService enforces atomic item + currency conservation across direct trades and auctions.
type TradeService struct {
	mu       sync.Mutex
	accounts map[identity.CharacterID]*AccountLedger
	listings map[string]*Listing
	seq      atomic.Uint64
	now      func() time.Time
	// Optional fault hook invoked after debiting buyer to verify atomic rollback & refund.
	failBuyoutDelivery func(listingID string) error
}

func NewTradeService(now func() time.Time) *TradeService {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &TradeService{
		accounts: make(map[identity.CharacterID]*AccountLedger),
		listings: make(map[string]*Listing),
		now:      now,
	}
}

func (t *TradeService) InitAccount(id identity.CharacterID, gold int64, items ...Item) {
	t.mu.Lock()
	defer t.mu.Unlock()
	m := make(map[string]Item, len(items))
	for _, it := range items {
		m[it.UID] = it
	}
	t.accounts[id] = &AccountLedger{Gold: gold, Items: m}
}

// DirectTrade atomically swaps items and gold between party A and party B (or leaves both unchanged on error).
func (t *TradeService) DirectTrade(a, b identity.CharacterID, aItems []string, aGold int64, bItems []string, bGold int64) error {
	if a == b || aGold < 0 || bGold < 0 {
		return ErrForbidden
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	la, okA := t.accounts[a]
	lb, okB := t.accounts[b]
	if !okA || !okB {
		return ErrAccountNotFound
	}
	if la.Gold < aGold || lb.Gold < bGold {
		return ErrInsufficientGold
	}
	for _, uid := range aItems {
		if _, ok := la.Items[uid]; !ok {
			return ErrItemNotOwned
		}
	}
	for _, uid := range bItems {
		if _, ok := lb.Items[uid]; !ok {
			return ErrItemNotOwned
		}
	}
	// Atomic commit
	la.Gold = la.Gold - aGold + bGold
	lb.Gold = lb.Gold - bGold + aGold
	for _, uid := range aItems {
		lb.Items[uid] = la.Items[uid]
		delete(la.Items, uid)
	}
	for _, uid := range bItems {
		la.Items[uid] = lb.Items[uid]
		delete(lb.Items, uid)
	}
	return nil
}

// ListAuction escrows seller's item into an open auction listing.
func (t *TradeService) ListAuction(seller identity.CharacterID, itemUID string, priceGold int64) (*Listing, error) {
	if priceGold <= 0 {
		return nil, ErrForbidden
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	acc, ok := t.accounts[seller]
	if !ok {
		return nil, ErrAccountNotFound
	}
	item, ok := acc.Items[itemUID]
	if !ok {
		return nil, ErrItemNotOwned
	}
	delete(acc.Items, itemUID) // Escrow item!
	id := fmt.Sprintf("auc_%d", t.seq.Add(1))
	l := &Listing{
		ListingID: id,
		Seller:    seller,
		Item:      item,
		PriceGold: priceGold,
		Status:    ListingOpen,
		CreatedAt: t.now(),
	}
	t.listings[id] = l
	cp := *l
	return &cp, nil
}

// CancelListing returns the escrowed item to seller if still open.
func (t *TradeService) CancelListing(seller identity.CharacterID, listingID string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	l, ok := t.listings[listingID]
	if !ok {
		return ErrListingNotFound
	}
	if l.Seller != seller {
		return ErrForbidden
	}
	if l.Status != ListingOpen {
		return ErrListingNotOpen
	}
	l.Status = ListingCanceled
	t.accounts[seller].Items[l.Item.UID] = l.Item
	return nil
}

// Buyout executes a concurrency-safe atomic purchase with automatic refund on failure.
func (t *TradeService) Buyout(buyer identity.CharacterID, listingID string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	l, ok := t.listings[listingID]
	if !ok {
		return ErrListingNotFound
	}
	if l.Status != ListingOpen {
		return ErrListingNotOpen
	}
	if l.Seller == buyer {
		return ErrForbidden
	}
	buyerAcc, okB := t.accounts[buyer]
	sellerAcc, okS := t.accounts[l.Seller]
	if !okB || !okS {
		return ErrAccountNotFound
	}
	if buyerAcc.Gold < l.PriceGold {
		return ErrInsufficientGold
	}
	// Debit buyer first
	buyerAcc.Gold -= l.PriceGold
	if t.failBuyoutDelivery != nil {
		if err := t.failBuyoutDelivery(listingID); err != nil {
			// Atomic rollback & refund! Listing remains open and item stays safely escrowed.
			buyerAcc.Gold += l.PriceGold
			return err
		}
	}
	sellerAcc.Gold += l.PriceGold
	buyerAcc.Items[l.Item.UID] = l.Item
	l.Status = ListingSold
	l.Buyer = buyer
	return nil
}

// TotalEconomy sums all gold and counts all unique items across accounts + open auction escrows.
func (t *TradeService) TotalEconomy() (totalGold int64, totalItems int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, acc := range t.accounts {
		totalGold += acc.Gold
		totalItems += len(acc.Items)
	}
	for _, l := range t.listings {
		if l.Status == ListingOpen {
			totalItems++
		}
	}
	return totalGold, totalItems
}

func (t *TradeService) AccountState(id identity.CharacterID) (gold int64, itemCount int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	acc := t.accounts[id]
	if acc == nil {
		return 0, 0
	}
	return acc.Gold, len(acc.Items)
}
