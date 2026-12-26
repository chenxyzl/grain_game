package trade

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"grain_game/apps/shared/common"
	"grain_game/apps/shared/identity"
	model "grain_game/apps/trade/internal/trade_model"
)

// AuctionShard 是 AuctionShardActor 独占的无锁分片拍卖行聚合状态，
// 仅承载本 (scopeID, shard) 分区的挂单托管、撤单、一口价抢购与跨服合服冻结。
type AuctionShard struct {
	accountBook
	listingDocs map[string]*model.ListingDoc
	scopeID     string
	shard       int
	scopeFrozen bool
	seq         uint64
	now         func() time.Time
}

func NewAuctionShard(scopeID string, shard int, now func() time.Time) *AuctionShard {
	return &AuctionShard{
		accountBook: newAccountBook(),
		listingDocs: make(map[string]*model.ListingDoc),
		scopeID:     strings.TrimSpace(scopeID),
		shard:       shard,
		now:         defaultClock(now),
	}
}

func listingSnapshot(doc *model.ListingDoc) *Listing {
	return &Listing{
		ListingID: doc.GetId(),
		Seller:    identity.CharacterID(doc.GetSeller()),
		Item:      Item{UID: identity.ItemUID(doc.GetItemUid()), TemplateID: doc.GetItemTemplateId()},
		PriceGold: doc.GetPriceGold(),
		Status:    ListingStatus(doc.GetStatus()),
		Buyer:     identity.CharacterID(doc.GetBuyer()),
		CreatedAt: time.Unix(doc.GetCreatedAt(), 0).UTC(),
	}
}

func (a *AuctionShard) trackListingSeq(id string) {
	if idx := strings.LastIndex(id, auctionIDMarker); idx >= 0 {
		seqPart := id[idx+len(auctionIDMarker):]
		if n, err := strconv.ParseUint(seqPart, 10, 64); err == nil && n > a.seq {
			a.seq = n
		}
	}
}

// AttachStore hydrates only the listings owned by this (scopeID, shard) auction partition.
func (a *AuctionShard) AttachStore(ctx context.Context, store TradeStore) error {
	a.store = store
	if store == nil {
		return nil
	}
	prefix := ""
	if a.scopeID != "" {
		prefix = strings.TrimSuffix(common.FormatAuctionListingID(a.scopeID, a.shard, 0), "0")
	}
	listings, err := store.LoadListingsByPrefix(ctx, prefix)
	if err != nil {
		return err
	}
	for _, doc := range listings {
		a.listingDocs[doc.GetId()] = doc
		a.trackListingSeq(doc.GetId())
	}
	return nil
}

func (a *AuctionShard) persistListing(doc *model.ListingDoc, isNew bool) {
	if a.store == nil || doc == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), storeOpTimeout)
	defer cancel()
	if isNew {
		_ = a.store.InsertListing(ctx, doc)
		return
	}
	_ = a.store.SaveListingDirty(ctx, doc)
}

// Flush persists any remaining dirty accounts and auction listings (called on Actor PreStop).
func (a *AuctionShard) Flush(ctx context.Context) error {
	firstErr := a.flushAccounts(ctx)
	if a.store == nil {
		return firstErr
	}
	for _, doc := range a.listingDocs {
		if doc.IsDirty() {
			if err := a.store.SaveListingDirty(ctx, doc); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// SetScopeFrozen freezes or unfreezes new listings and buyouts in this auction scope.
func (a *AuctionShard) SetScopeFrozen(frozen bool) {
	a.scopeFrozen = frozen
}

func (a *AuctionShard) IsScopeFrozen() bool {
	return a.scopeFrozen
}

func (a *AuctionShard) HasOpenListings(seller identity.CharacterID) bool {
	for _, doc := range a.listingDocs {
		if identity.CharacterID(doc.GetSeller()) == seller && ListingStatus(doc.GetStatus()) == ListingOpen {
			return true
		}
	}
	return false
}

// ForceCancelSellerListings cancels all open auction listings belonging to seller (idempotent).
func (a *AuctionShard) ForceCancelSellerListings(seller identity.CharacterID) ([]Listing, error) {
	var openIDs []string
	for id, doc := range a.listingDocs {
		if identity.CharacterID(doc.GetSeller()) == seller && ListingStatus(doc.GetStatus()) == ListingOpen {
			openIDs = append(openIDs, id)
		}
	}
	if len(openIDs) == 0 {
		return nil, nil
	}
	canceled := make([]Listing, 0, len(openIDs))
	for _, id := range openIDs {
		snap := *listingSnapshot(a.listingDocs[id])
		if err := a.CancelListing(seller, id); err != nil {
			return canceled, err
		}
		snap.Status = ListingCanceled
		canceled = append(canceled, snap)
	}
	return canceled, nil
}

// ListAuction escrows seller's item into an open auction listing.
func (a *AuctionShard) ListAuction(seller identity.CharacterID, itemUID identity.ItemUID, priceGold int64) (*Listing, error) {
	if a.scopeFrozen {
		return nil, ErrScopeFrozen
	}
	if itemUID <= 0 || priceGold <= 0 {
		return nil, ErrForbidden
	}
	docAcc, ok := a.getOrLoadAccount(seller)
	if !ok {
		return nil, ErrAccountNotFound
	}
	items := docAcc.GetItems()
	if items == nil {
		return nil, ErrItemNotOwned
	}
	itemDoc := items.Get(int64(itemUID))
	if itemDoc == nil {
		return nil, ErrItemNotOwned
	}
	item := Item{UID: identity.ItemUID(itemDoc.GetUid()), TemplateID: itemDoc.GetTemplateId()}
	items.Remove(int64(itemUID))
	a.persistAccount(docAcc, false)

	a.seq++
	id := fmt.Sprintf("%s%d", auctionIDMarker, a.seq)
	if a.scopeID != "" {
		id = common.FormatAuctionListingID(a.scopeID, a.shard, a.seq)
	}
	lDoc := new(model.ListingDoc)
	lDoc.SetId(id)
	lDoc.SetSeller(int64(seller))
	lDoc.SetItemUid(int64(item.UID))
	lDoc.SetItemTemplateId(item.TemplateID)
	lDoc.SetPriceGold(priceGold)
	lDoc.SetStatus(string(ListingOpen))
	lDoc.SetCreatedAt(a.now().Unix())
	a.listingDocs[id] = lDoc
	a.persistListing(lDoc, true)
	return listingSnapshot(lDoc), nil
}

// CancelListing returns the escrowed item to seller if still open.
func (a *AuctionShard) CancelListing(seller identity.CharacterID, listingID string) error {
	lDoc, ok := a.listingDocs[listingID]
	if !ok {
		return ErrListingNotFound
	}
	if identity.CharacterID(lDoc.GetSeller()) != seller {
		return ErrForbidden
	}
	if ListingStatus(lDoc.GetStatus()) != ListingOpen {
		return ErrListingNotOpen
	}
	docAcc, ok := a.getOrLoadAccount(seller)
	if !ok {
		return ErrAccountNotFound
	}
	lDoc.SetStatus(string(ListingCanceled))
	ensureAccountItems(docAcc).Set(lDoc.GetItemUid(), tradeItemToDoc(Item{
		UID:        identity.ItemUID(lDoc.GetItemUid()),
		TemplateID: lDoc.GetItemTemplateId(),
	}))
	a.persistAccount(docAcc, false)
	a.persistListing(lDoc, false)
	return nil
}

// Buyout executes an atomic auction purchase serialized in AuctionShardActor.
func (a *AuctionShard) Buyout(buyer identity.CharacterID, listingID string) error {
	if a.scopeFrozen {
		return ErrScopeFrozen
	}
	lDoc, ok := a.listingDocs[listingID]
	if !ok {
		return ErrListingNotFound
	}
	if ListingStatus(lDoc.GetStatus()) != ListingOpen {
		return ErrListingNotOpen
	}
	seller := identity.CharacterID(lDoc.GetSeller())
	if seller == buyer {
		return ErrForbidden
	}
	docBuyer, okB := a.getOrLoadAccount(buyer)
	docSeller, okS := a.getOrLoadAccount(seller)
	if !okB || !okS {
		return ErrAccountNotFound
	}
	price := lDoc.GetPriceGold()
	if docBuyer.GetGold() < price {
		return ErrInsufficientGold
	}
	docBuyer.SetGold(docBuyer.GetGold() - price)
	docSeller.SetGold(docSeller.GetGold() + price)
	ensureAccountItems(docBuyer).Set(lDoc.GetItemUid(), tradeItemToDoc(Item{
		UID:        identity.ItemUID(lDoc.GetItemUid()),
		TemplateID: lDoc.GetItemTemplateId(),
	}))
	lDoc.SetStatus(string(ListingSold))
	lDoc.SetBuyer(int64(buyer))
	a.persistAccount(docBuyer, false)
	a.persistAccount(docSeller, false)
	a.persistListing(lDoc, false)
	a.recordGoldTransfer(ledgerBizAuctionBuyout, "buyout_"+listingID, buyer, seller, price)
	return nil
}

// TotalEconomy sums all gold and unique items across loaded accounts + open auction escrows.
func (a *AuctionShard) TotalEconomy() (totalGold int64, totalItems int) {
	for _, doc := range a.accountDocs {
		totalGold += doc.GetGold()
		if dm := doc.GetItems(); dm != nil {
			totalItems += dm.Len()
		}
	}
	for _, lDoc := range a.listingDocs {
		if ListingStatus(lDoc.GetStatus()) == ListingOpen {
			totalItems++
		}
	}
	return totalGold, totalItems
}
