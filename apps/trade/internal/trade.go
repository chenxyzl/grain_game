// Package trade 实现玩家面对面担保交易（TradeSession / TradeSessionActor）与分片拍卖行
// （AuctionShard / AuctionShardActor），严格保证全服货币与物品守恒不变量，全程无锁。
package trade

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/chenxyzl/gsgen/gsmodel"
	"grain_game/apps/shared/economy"
	"grain_game/apps/shared/identity"
	model "grain_game/apps/trade/internal/trade_model"
)

const (
	ledgerBizDirectTrade   = "direct_trade"
	ledgerBizAuctionBuyout = "auction_buyout"
	storeOpTimeout         = 3 * time.Second
	actorLoadTimeout       = 5 * time.Second
	actorFlushTimeout      = 3 * time.Second
	tradeSessionPrefix     = "ts:"
	tradeSessionSep        = "_"
	auctionIDMarker        = "auc_"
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

func defaultClock(now func() time.Time) func() time.Time {
	if now != nil {
		return now
	}
	return func() time.Time { return time.Now().UTC() }
}

func tradeItemToDoc(it Item) *model.TradeItemDoc {
	d := new(model.TradeItemDoc)
	d.SetUid(int64(it.UID))
	d.SetTemplateId(it.TemplateID)
	return d
}

func ensureAccountItems(doc *model.AccountLedgerDoc) *gsmodel.DMap[int64, *model.TradeItemDoc] {
	dm := doc.GetItems()
	if dm == nil {
		dm = gsmodel.NewDMap[int64, *model.TradeItemDoc]()
		doc.SetItems(dm)
	}
	return dm
}

// accountBook 是 AuctionShard 与 TradeSession 各自私有的无锁账户托管账本基类，
// 直接以 gsgen *model.AccountLedgerDoc 作为唯一权威内存源。
type accountBook struct {
	accountDocs map[identity.CharacterID]*model.AccountLedgerDoc
	store       TradeStore
	ledger      *economy.LedgerService
}

func newAccountBook() accountBook {
	return accountBook{
		accountDocs: make(map[identity.CharacterID]*model.AccountLedgerDoc),
	}
}

// SetLedger attaches an optional double-entry economy.LedgerService to record every gold transfer
// atomically for cross-service Outbox & daily circulation reconciliation (lock-free, Actor-private).
func (b *accountBook) SetLedger(ledger *economy.LedgerService) {
	b.ledger = ledger
}

func (b *accountBook) recordGoldTransfer(bizType, txID string, from, to identity.CharacterID, amount int64) {
	if b.ledger == nil || amount <= 0 || from == to {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), storeOpTimeout)
	defer cancel()
	_ = b.ledger.Commit(ctx, &economy.LedgerTx{
		TxID:    txID,
		BizType: bizType,
		Entries: []economy.LedgerLine{
			{Account: economy.AccountPrefixPlayer + strconv.FormatInt(int64(from), 10), Currency: economy.CurrencyGold, Delta: -amount},
			{Account: economy.AccountPrefixPlayer + strconv.FormatInt(int64(to), 10), Currency: economy.CurrencyGold, Delta: amount},
		},
	}, nil)
}

func (b *accountBook) getOrLoadAccount(id identity.CharacterID) (*model.AccountLedgerDoc, bool) {
	if doc, ok := b.accountDocs[id]; ok {
		return doc, true
	}
	if b.store == nil || id <= 0 {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), storeOpTimeout)
	defer cancel()
	doc, err := b.store.LoadAccountByID(ctx, int64(id))
	if err != nil || doc == nil {
		return nil, false
	}
	b.accountDocs[id] = doc
	return doc, true
}

func (b *accountBook) persistAccount(doc *model.AccountLedgerDoc, isNew bool) {
	if b.store == nil || doc == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), storeOpTimeout)
	defer cancel()
	if isNew {
		_ = b.store.InsertAccount(ctx, doc)
		return
	}
	_ = b.store.SaveAccountDirty(ctx, doc)
}

func (b *accountBook) InitAccount(id identity.CharacterID, gold int64, items ...Item) {
	doc, exists := b.accountDocs[id]
	isNew := !exists
	if isNew {
		doc = new(model.AccountLedgerDoc)
		doc.SetId(int64(id))
		b.accountDocs[id] = doc
	}
	doc.SetGold(gold)
	dm := gsmodel.NewDMap[int64, *model.TradeItemDoc]()
	for _, it := range items {
		dm.Set(int64(it.UID), tradeItemToDoc(it))
	}
	doc.SetItems(dm)
	b.persistAccount(doc, isNew)
}

func (b *accountBook) AccountState(id identity.CharacterID) (gold int64, itemCount int) {
	doc := b.accountDocs[id]
	if doc == nil {
		return 0, 0
	}
	if dm := doc.GetItems(); dm != nil {
		itemCount = dm.Len()
	}
	return doc.GetGold(), itemCount
}

func (b *accountBook) flushAccounts(ctx context.Context) error {
	if b.store == nil {
		return nil
	}
	var firstErr error
	for _, doc := range b.accountDocs {
		if doc.IsDirty() {
			if err := b.store.SaveAccountDirty(ctx, doc); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}
