// Package trade implements player-to-player escrow trades and an atomic auction house
// with strict currency and item conservation invariants.
package trade

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/chenxyzl/gsgen/gsmodel"
	"grain_game/apps/shared/identity"
	model "grain_game/apps/trade/internal/trade_model"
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

// TradeService enforces atomic item + currency conservation across direct trades and auctions
// serially inside its owning TradeActor (lock-free).
type TradeService struct {
	accounts    map[identity.CharacterID]*AccountLedger
	accountDocs map[identity.CharacterID]*model.AccountLedgerDoc
	listings    map[string]*Listing
	listingDocs map[string]*model.ListingDoc
	store       TradeStore
	seq         uint64
	now         func() time.Time
	// Optional fault hook invoked after debiting buyer to verify atomic rollback & refund.
	failBuyoutDelivery func(listingID string) error
}

func NewTradeService(now func() time.Time) *TradeService {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &TradeService{
		accounts:    make(map[identity.CharacterID]*AccountLedger),
		accountDocs: make(map[identity.CharacterID]*model.AccountLedgerDoc),
		listings:    make(map[string]*Listing),
		listingDocs: make(map[string]*model.ListingDoc),
		now:         now,
	}
}

// AttachStore binds a TradeStore and hydrates all persisted account ledgers and auction listings.
func (t *TradeService) AttachStore(ctx context.Context, store TradeStore) error {
	t.store = store
	if store == nil {
		return nil
	}
	accs, listings, err := store.LoadAll(ctx)
	if err != nil {
		return err
	}
	for _, doc := range accs {
		cid := identity.CharacterID(doc.GetId())
		items := make(map[string]Item)
		if dm := doc.GetItems(); dm != nil {
			dm.Range(func(uid string, it *model.TradeItemDoc) bool {
				if it != nil {
					items[uid] = Item{UID: it.GetUid(), TemplateID: it.GetTemplateId()}
				}
				return true
			})
		}
		t.accounts[cid] = &AccountLedger{Gold: doc.GetGold(), Items: items}
		t.accountDocs[cid] = doc
	}
	for _, doc := range listings {
		l := &Listing{
			ListingID: doc.GetId(),
			Seller:    identity.CharacterID(doc.GetSeller()),
			Item:      Item{UID: doc.GetItemUid(), TemplateID: doc.GetItemTemplateId()},
			PriceGold: doc.GetPriceGold(),
			Status:    ListingStatus(doc.GetStatus()),
			Buyer:     identity.CharacterID(doc.GetBuyer()),
			CreatedAt: time.Unix(doc.GetCreatedAt(), 0).UTC(),
		}
		t.listings[l.ListingID] = l
		t.listingDocs[l.ListingID] = doc
		if strings.HasPrefix(l.ListingID, "auc_") {
			if n, err := strconv.ParseUint(strings.TrimPrefix(l.ListingID, "auc_"), 10, 64); err == nil && n > t.seq {
				t.seq = n
			}
		}
	}
	return nil
}

// Flush saves any remaining dirty trade documents (called on Actor PreStop).
func (t *TradeService) Flush(ctx context.Context) error {
	if t.store == nil {
		return nil
	}
	var firstErr error
	for _, doc := range t.accountDocs {
		if doc.IsDirty() {
			if err := t.store.SaveAccountDirty(ctx, doc); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	for _, doc := range t.listingDocs {
		if doc.IsDirty() {
			if err := t.store.SaveListingDirty(ctx, doc); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func tradeItemToDoc(it Item) *model.TradeItemDoc {
	d := new(model.TradeItemDoc)
	d.SetUid(it.UID)
	d.SetTemplateId(it.TemplateID)
	return d
}

func (t *TradeService) ensureAccountDoc(id identity.CharacterID, acc *AccountLedger) (*model.AccountLedgerDoc, bool) {
	if doc, ok := t.accountDocs[id]; ok {
		return doc, false
	}
	doc := new(model.AccountLedgerDoc)
	doc.SetId(int64(id))
	doc.SetGold(acc.Gold)
	dm := gsmodel.NewDMap[string, *model.TradeItemDoc]()
	for uid, it := range acc.Items {
		dm.Set(uid, tradeItemToDoc(it))
	}
	doc.SetItems(dm)
	t.accountDocs[id] = doc
	return doc, true
}

func (t *TradeService) persistAccount(doc *model.AccountLedgerDoc, isNew bool) {
	if t.store == nil || doc == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if isNew {
		_ = t.store.InsertAccount(ctx, doc)
		return
	}
	_ = t.store.SaveAccountDirty(ctx, doc)
}

func (t *TradeService) persistListing(doc *model.ListingDoc, isNew bool) {
	if t.store == nil || doc == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if isNew {
		_ = t.store.InsertListing(ctx, doc)
		return
	}
	_ = t.store.SaveListingDirty(ctx, doc)
}

func (t *TradeService) InitAccount(id identity.CharacterID, gold int64, items ...Item) {
	m := make(map[string]Item, len(items))
	for _, it := range items {
		m[it.UID] = it
	}
	acc := &AccountLedger{Gold: gold, Items: m}
	t.accounts[id] = acc
	if doc, ok := t.accountDocs[id]; ok {
		doc.SetGold(gold)
		dm := gsmodel.NewDMap[string, *model.TradeItemDoc]()
		for uid, it := range m {
			dm.Set(uid, tradeItemToDoc(it))
		}
		doc.SetItems(dm)
		t.persistAccount(doc, false)
		return
	}
	doc, isNew := t.ensureAccountDoc(id, acc)
	t.persistAccount(doc, isNew)
}

// DirectTrade atomically swaps items and gold between party A and party B (or leaves both unchanged on error).
func (t *TradeService) DirectTrade(a, b identity.CharacterID, aItems []string, aGold int64, bItems []string, bGold int64) error {
	if a == b || aGold < 0 || bGold < 0 {
		return ErrForbidden
	}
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
	docA, isNewA := t.ensureAccountDoc(a, la)
	docB, isNewB := t.ensureAccountDoc(b, lb)
	if !isNewA {
		docA.SetGold(la.Gold)
		if docA.GetItems() == nil {
			docA.SetItems(gsmodel.NewDMap[string, *model.TradeItemDoc]())
		}
	}
	if !isNewB {
		docB.SetGold(lb.Gold)
		if docB.GetItems() == nil {
			docB.SetItems(gsmodel.NewDMap[string, *model.TradeItemDoc]())
		}
	}
	for _, uid := range aItems {
		it := la.Items[uid]
		lb.Items[uid] = it
		delete(la.Items, uid)
		if !isNewA {
			docA.GetItems().Remove(uid)
		}
		if !isNewB {
			docB.GetItems().Set(uid, tradeItemToDoc(it))
		}
	}
	for _, uid := range bItems {
		it := lb.Items[uid]
		la.Items[uid] = it
		delete(lb.Items, uid)
		if !isNewB {
			docB.GetItems().Remove(uid)
		}
		if !isNewA {
			docA.GetItems().Set(uid, tradeItemToDoc(it))
		}
	}
	t.persistAccount(docA, isNewA)
	t.persistAccount(docB, isNewB)
	return nil
}

// ListAuction escrows seller's item into an open auction listing.
func (t *TradeService) ListAuction(seller identity.CharacterID, itemUID string, priceGold int64) (*Listing, error) {
	if priceGold <= 0 {
		return nil, ErrForbidden
	}
	acc, ok := t.accounts[seller]
	if !ok {
		return nil, ErrAccountNotFound
	}
	item, ok := acc.Items[itemUID]
	if !ok {
		return nil, ErrItemNotOwned
	}
	delete(acc.Items, itemUID) // Escrow item!
	docAcc, isNewAcc := t.ensureAccountDoc(seller, acc)
	if !isNewAcc && docAcc.GetItems() != nil {
		docAcc.GetItems().Remove(itemUID)
	}
	t.persistAccount(docAcc, isNewAcc)

	t.seq++
	id := fmt.Sprintf("auc_%d", t.seq)
	l := &Listing{
		ListingID: id,
		Seller:    seller,
		Item:      item,
		PriceGold: priceGold,
		Status:    ListingOpen,
		CreatedAt: t.now(),
	}
	t.listings[id] = l
	lDoc := new(model.ListingDoc)
	lDoc.SetId(l.ListingID)
	lDoc.SetSeller(int64(l.Seller))
	lDoc.SetItemUid(l.Item.UID)
	lDoc.SetItemTemplateId(l.Item.TemplateID)
	lDoc.SetPriceGold(l.PriceGold)
	lDoc.SetStatus(string(l.Status))
	lDoc.SetCreatedAt(l.CreatedAt.Unix())
	t.listingDocs[id] = lDoc
	t.persistListing(lDoc, true)
	cp := *l
	return &cp, nil
}

// CancelListing returns the escrowed item to seller if still open.
func (t *TradeService) CancelListing(seller identity.CharacterID, listingID string) error {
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
	docAcc, isNewAcc := t.ensureAccountDoc(seller, t.accounts[seller])
	if !isNewAcc {
		if docAcc.GetItems() == nil {
			docAcc.SetItems(gsmodel.NewDMap[string, *model.TradeItemDoc]())
		}
		docAcc.GetItems().Set(l.Item.UID, tradeItemToDoc(l.Item))
	}
	t.persistAccount(docAcc, isNewAcc)
	if lDoc := t.listingDocs[listingID]; lDoc != nil {
		lDoc.SetStatus(string(ListingCanceled))
		t.persistListing(lDoc, false)
	}
	return nil
}

// Buyout executes an atomic purchase with automatic refund on failure (serialized in TradeActor).
func (t *TradeService) Buyout(buyer identity.CharacterID, listingID string) error {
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
	buyerAcc.Gold -= l.PriceGold
	if t.failBuyoutDelivery != nil {
		if err := t.failBuyoutDelivery(listingID); err != nil {
			buyerAcc.Gold += l.PriceGold
			return err
		}
	}
	sellerAcc.Gold += l.PriceGold
	buyerAcc.Items[l.Item.UID] = l.Item
	l.Status = ListingSold
	l.Buyer = buyer
	docBuyer, isNewBuyer := t.ensureAccountDoc(buyer, buyerAcc)
	if !isNewBuyer {
		docBuyer.SetGold(buyerAcc.Gold)
		if docBuyer.GetItems() == nil {
			docBuyer.SetItems(gsmodel.NewDMap[string, *model.TradeItemDoc]())
		}
		docBuyer.GetItems().Set(l.Item.UID, tradeItemToDoc(l.Item))
	}
	t.persistAccount(docBuyer, isNewBuyer)
	docSeller, isNewSeller := t.ensureAccountDoc(l.Seller, sellerAcc)
	if !isNewSeller {
		docSeller.SetGold(sellerAcc.Gold)
	}
	t.persistAccount(docSeller, isNewSeller)
	if lDoc := t.listingDocs[listingID]; lDoc != nil {
		lDoc.SetStatus(string(ListingSold))
		lDoc.SetBuyer(int64(buyer))
		t.persistListing(lDoc, false)
	}
	return nil
}

// TotalEconomy sums all gold and counts all unique items across accounts + open auction escrows.
func (t *TradeService) TotalEconomy() (totalGold int64, totalItems int) {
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
	acc := t.accounts[id]
	if acc == nil {
		return 0, 0
	}
	return acc.Gold, len(acc.Items)
}
