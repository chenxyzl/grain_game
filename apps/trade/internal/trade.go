// Package trade 实现玩家面对面担保交易与拍卖行系统，严格保证全服货币与物品守恒不变量。
package trade

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/chenxyzl/gsgen/gsmodel"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/economy"
	"grain_game/apps/shared/identity"
	model "grain_game/apps/trade/internal/trade_model"
)

const (
	ledgerBizDirectTrade   = "direct_trade"
	ledgerBizAuctionBuyout = "auction_buyout"
	ledgerCommitTimeout    = 3 * time.Second
)

var (
	ErrAccountNotFound  = errors.New("ledger account not found")
	ErrInsufficientGold = errors.New("insufficient gold")
	ErrItemNotOwned     = errors.New("item not owned by seller")
	ErrListingNotFound  = errors.New("auction listing not found")
	ErrListingNotOpen   = errors.New("auction listing is not open")
	ErrForbidden        = errors.New("operation forbidden")
	ErrScopeFrozen      = errors.New("auction scope is frozen for server migration")
)

type ListingStatus string

const (
	ListingOpen     ListingStatus = "open"
	ListingSold     ListingStatus = "sold"
	ListingCanceled ListingStatus = "canceled"
)

type Item struct {
	UID        identity.ItemUID
	TemplateID uint64
}

// Listing is an immutable read-only snapshot projected from *model.ListingDoc.
type Listing struct {
	ListingID string
	Seller    identity.CharacterID
	Item      Item
	PriceGold int64
	Status    ListingStatus
	Buyer     identity.CharacterID
	CreatedAt time.Time
}

// TradeService 在所属 TradeActor 内串行执行直连交易、挂单、一口价抢购与撤单（全程无锁）：
// 遵循 PlayerActor 单一内存模型模式，直接以 gsgen *model.AccountLedgerDoc 与 *model.ListingDoc
// 作为唯一权威内存源，变更自动标脏并经 MongoDB 增量落盘。
type TradeService struct {
	accountDocs map[identity.CharacterID]*model.AccountLedgerDoc
	listingDocs map[string]*model.ListingDoc
	store       TradeStore
	ledger      *economy.LedgerService
	scopeID     string
	shard       int
	scopeFrozen bool
	seq         uint64
	now         func() time.Time
}

// SetLedger attaches an optional double-entry economy.LedgerService to record every gold transfer
// atomically for cross-service Outbox & daily circulation reconciliation (lock-free, Actor-private).
func (t *TradeService) SetLedger(ledger *economy.LedgerService) {
	t.ledger = ledger
}

func (t *TradeService) recordGoldTransfer(bizType, txID string, from, to identity.CharacterID, amount int64) {
	if t.ledger == nil || amount <= 0 || from == to {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), ledgerCommitTimeout)
	defer cancel()
	_ = t.ledger.Commit(ctx, &economy.LedgerTx{
		TxID:    txID,
		BizType: bizType,
		Entries: []economy.LedgerLine{
			{Account: economy.AccountPrefixPlayer + strconv.FormatInt(int64(from), 10), Currency: economy.CurrencyGold, Delta: -amount},
			{Account: economy.AccountPrefixPlayer + strconv.FormatInt(int64(to), 10), Currency: economy.CurrencyGold, Delta: amount},
		},
	}, nil)
}

// SetScopeFrozen freezes or unfreezes new listings and buyouts in this auction scope
// (used during batch soft-merge to prevent concurrent escrow mutations).
func (t *TradeService) SetScopeFrozen(frozen bool) {
	t.scopeFrozen = frozen
}

// IsScopeFrozen reports whether this auction scope is currently frozen for migration.
func (t *TradeService) IsScopeFrozen() bool {
	return t.scopeFrozen
}

// HasOpenListings reports whether seller currently has any open escrowed auction listings.
func (t *TradeService) HasOpenListings(seller identity.CharacterID) bool {
	for _, doc := range t.listingDocs {
		if identity.CharacterID(doc.GetSeller()) == seller && ListingStatus(doc.GetStatus()) == ListingOpen {
			return true
		}
	}
	return false
}

// ForceCancelSellerListings cancels all open auction listings belonging to seller,
// returning escrowed items to seller's ledger (idempotent on retry).
func (t *TradeService) ForceCancelSellerListings(seller identity.CharacterID) ([]Listing, error) {
	var openIDs []string
	for id, doc := range t.listingDocs {
		if identity.CharacterID(doc.GetSeller()) == seller && ListingStatus(doc.GetStatus()) == ListingOpen {
			openIDs = append(openIDs, id)
		}
	}
	if len(openIDs) == 0 {
		return nil, nil
	}
	canceled := make([]Listing, 0, len(openIDs))
	for _, id := range openIDs {
		snap := *listingSnapshot(t.listingDocs[id])
		if err := t.CancelListing(seller, id); err != nil {
			return canceled, err
		}
		snap.Status = ListingCanceled
		canceled = append(canceled, snap)
	}
	return canceled, nil
}

func NewTradeService(now func() time.Time) *TradeService {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &TradeService{
		accountDocs: make(map[identity.CharacterID]*model.AccountLedgerDoc),
		listingDocs: make(map[string]*model.ListingDoc),
		now:         now,
	}
}

// SetShardScope binds this TradeService instance to a dedicated (scopeID, shard) auction partition
// so newly created listing IDs encode their shard route ("<scope>|s<N>|auc_<seq>").
func (t *TradeService) SetShardScope(scopeID string, shard int) {
	t.scopeID = strings.TrimSpace(scopeID)
	t.shard = shard
}

func (t *TradeService) trackListingSeq(id string) {
	seqPart := id
	if idx := strings.LastIndex(id, "auc_"); idx >= 0 {
		seqPart = id[idx+len("auc_"):]
		if n, err := strconv.ParseUint(seqPart, 10, 64); err == nil && n > t.seq {
			t.seq = n
		}
	}
}

// AttachStoreForAuctionShard hydrates only the listings owned by this (scopeID, shard) auction partition.
func (t *TradeService) AttachStoreForAuctionShard(ctx context.Context, store TradeStore, scopeID string, shard int) error {
	t.store = store
	t.SetShardScope(scopeID, shard)
	if store == nil {
		return nil
	}
	prefix := common.FormatAuctionListingID(scopeID, shard, 0)
	prefix = strings.TrimSuffix(prefix, "0")
	listings, err := store.LoadListingsByPrefix(ctx, prefix)
	if err != nil {
		return err
	}
	for _, doc := range listings {
		t.listingDocs[doc.GetId()] = doc
		t.trackListingSeq(doc.GetId())
	}
	return nil
}

// AttachStoreForTradeSession binds store and lazily hydrates only the two participating trade accounts.
func (t *TradeService) AttachStoreForTradeSession(ctx context.Context, store TradeStore, charA, charB identity.CharacterID) error {
	t.store = store
	if store == nil {
		return nil
	}
	for _, cid := range []identity.CharacterID{charA, charB} {
		if cid <= 0 {
			continue
		}
		doc, err := store.LoadAccountByID(ctx, int64(cid))
		if err != nil {
			return err
		}
		if doc != nil {
			t.accountDocs[cid] = doc
		}
	}
	return nil
}

func (t *TradeService) getOrLoadAccount(id identity.CharacterID) (*model.AccountLedgerDoc, bool) {
	if doc, ok := t.accountDocs[id]; ok {
		return doc, true
	}
	if t.store == nil || id <= 0 {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	doc, err := t.store.LoadAccountByID(ctx, int64(id))
	if err != nil || doc == nil {
		return nil, false
	}
	t.accountDocs[id] = doc
	return doc, true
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
		t.accountDocs[identity.CharacterID(doc.GetId())] = doc
	}
	for _, doc := range listings {
		id := doc.GetId()
		t.listingDocs[id] = doc
		t.trackListingSeq(id)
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
	d.SetUid(int64(it.UID))
	d.SetTemplateId(it.TemplateID)
	return d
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

func ensureAccountItems(doc *model.AccountLedgerDoc) *gsmodel.DMap[int64, *model.TradeItemDoc] {
	dm := doc.GetItems()
	if dm == nil {
		dm = gsmodel.NewDMap[int64, *model.TradeItemDoc]()
		doc.SetItems(dm)
	}
	return dm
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
	doc, exists := t.accountDocs[id]
	isNew := !exists
	if isNew {
		doc = new(model.AccountLedgerDoc)
		doc.SetId(int64(id))
		t.accountDocs[id] = doc
	}
	doc.SetGold(gold)
	dm := gsmodel.NewDMap[int64, *model.TradeItemDoc]()
	for _, it := range items {
		dm.Set(int64(it.UID), tradeItemToDoc(it))
	}
	doc.SetItems(dm)
	t.persistAccount(doc, isNew)
}

// DirectTrade atomically swaps items and gold between party A and party B (or leaves both unchanged on error).
func (t *TradeService) DirectTrade(a, b identity.CharacterID, aItems []identity.ItemUID, aGold int64, bItems []identity.ItemUID, bGold int64) error {
	if a == b || aGold < 0 || bGold < 0 {
		return ErrForbidden
	}
	docA, okA := t.getOrLoadAccount(a)
	docB, okB := t.getOrLoadAccount(b)
	if !okA || !okB {
		return ErrAccountNotFound
	}
	if docA.GetGold() < aGold || docB.GetGold() < bGold {
		return ErrInsufficientGold
	}
	itemsA := docA.GetItems()
	itemsB := docB.GetItems()
	aSnapshots := make([]Item, 0, len(aItems))
	for _, uid := range aItems {
		if itemsA == nil {
			return ErrItemNotOwned
		}
		it := itemsA.Get(int64(uid))
		if it == nil {
			return ErrItemNotOwned
		}
		aSnapshots = append(aSnapshots, Item{UID: identity.ItemUID(it.GetUid()), TemplateID: it.GetTemplateId()})
	}
	bSnapshots := make([]Item, 0, len(bItems))
	for _, uid := range bItems {
		if itemsB == nil {
			return ErrItemNotOwned
		}
		it := itemsB.Get(int64(uid))
		if it == nil {
			return ErrItemNotOwned
		}
		bSnapshots = append(bSnapshots, Item{UID: identity.ItemUID(it.GetUid()), TemplateID: it.GetTemplateId()})
	}

	// Atomic commit directly on gsgen documents
	docA.SetGold(docA.GetGold() - aGold + bGold)
	docB.SetGold(docB.GetGold() - bGold + aGold)
	if len(aSnapshots) > 0 || len(bSnapshots) > 0 {
		itemsA = ensureAccountItems(docA)
		itemsB = ensureAccountItems(docB)
		for _, it := range aSnapshots {
			itemsA.Remove(int64(it.UID))
			itemsB.Set(int64(it.UID), tradeItemToDoc(it))
		}
		for _, it := range bSnapshots {
			itemsB.Remove(int64(it.UID))
			itemsA.Set(int64(it.UID), tradeItemToDoc(it))
		}
	}
	t.persistAccount(docA, false)
	t.persistAccount(docB, false)
	if aGold != bGold {
		t.seq++
		txID := fmt.Sprintf("dt_%d_%d_%d", a, b, t.seq)
		if aGold > bGold {
			t.recordGoldTransfer(ledgerBizDirectTrade, txID, a, b, aGold-bGold)
		} else {
			t.recordGoldTransfer(ledgerBizDirectTrade, txID, b, a, bGold-aGold)
		}
	}
	return nil
}

// ListAuction escrows seller's item into an open auction listing.
func (t *TradeService) ListAuction(seller identity.CharacterID, itemUID identity.ItemUID, priceGold int64) (*Listing, error) {
	if t.scopeFrozen {
		return nil, ErrScopeFrozen
	}
	if itemUID <= 0 || priceGold <= 0 {
		return nil, ErrForbidden
	}
	docAcc, ok := t.getOrLoadAccount(seller)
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
	items.Remove(int64(itemUID)) // Escrow item
	t.persistAccount(docAcc, false)

	t.seq++
	id := fmt.Sprintf("auc_%d", t.seq)
	if t.scopeID != "" {
		id = common.FormatAuctionListingID(t.scopeID, t.shard, t.seq)
	}
	lDoc := new(model.ListingDoc)
	lDoc.SetId(id)
	lDoc.SetSeller(int64(seller))
	lDoc.SetItemUid(int64(item.UID))
	lDoc.SetItemTemplateId(item.TemplateID)
	lDoc.SetPriceGold(priceGold)
	lDoc.SetStatus(string(ListingOpen))
	lDoc.SetCreatedAt(t.now().Unix())
	t.listingDocs[id] = lDoc
	t.persistListing(lDoc, true)
	return listingSnapshot(lDoc), nil
}

// CancelListing returns the escrowed item to seller if still open.
func (t *TradeService) CancelListing(seller identity.CharacterID, listingID string) error {
	lDoc, ok := t.listingDocs[listingID]
	if !ok {
		return ErrListingNotFound
	}
	if identity.CharacterID(lDoc.GetSeller()) != seller {
		return ErrForbidden
	}
	if ListingStatus(lDoc.GetStatus()) != ListingOpen {
		return ErrListingNotOpen
	}
	docAcc, ok := t.getOrLoadAccount(seller)
	if !ok {
		return ErrAccountNotFound
	}
	lDoc.SetStatus(string(ListingCanceled))
	ensureAccountItems(docAcc).Set(lDoc.GetItemUid(), tradeItemToDoc(Item{
		UID:        identity.ItemUID(lDoc.GetItemUid()),
		TemplateID: lDoc.GetItemTemplateId(),
	}))
	t.persistAccount(docAcc, false)
	t.persistListing(lDoc, false)
	return nil
}

// Buyout executes an atomic auction purchase (serialized in TradeActor).
func (t *TradeService) Buyout(buyer identity.CharacterID, listingID string) error {
	if t.scopeFrozen {
		return ErrScopeFrozen
	}
	lDoc, ok := t.listingDocs[listingID]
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
	docBuyer, okB := t.getOrLoadAccount(buyer)
	docSeller, okS := t.getOrLoadAccount(seller)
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
	t.persistAccount(docBuyer, false)
	t.persistAccount(docSeller, false)
	t.persistListing(lDoc, false)
	t.recordGoldTransfer(ledgerBizAuctionBuyout, "buyout_"+listingID, buyer, seller, price)
	return nil
}

// TotalEconomy sums all gold and counts all unique items across accounts + open auction escrows.
func (t *TradeService) TotalEconomy() (totalGold int64, totalItems int) {
	for _, doc := range t.accountDocs {
		totalGold += doc.GetGold()
		if dm := doc.GetItems(); dm != nil {
			totalItems += dm.Len()
		}
	}
	for _, lDoc := range t.listingDocs {
		if ListingStatus(lDoc.GetStatus()) == ListingOpen {
			totalItems++
		}
	}
	return totalGold, totalItems
}

func (t *TradeService) AccountState(id identity.CharacterID) (gold int64, itemCount int) {
	doc := t.accountDocs[id]
	if doc == nil {
		return 0, 0
	}
	if dm := doc.GetItems(); dm != nil {
		itemCount = dm.Len()
	}
	return doc.GetGold(), itemCount
}
