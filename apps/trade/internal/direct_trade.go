package trade

import (
	"context"
	"fmt"

	"grain_game/apps/shared/identity"
)

// TradeSession 是 TradeSessionActor 独占的无锁面对面担保交易聚合状态，
// 仅承载双方账户的原子物品/金币互换，不携带拍卖行挂单或分片状态。
type TradeSession struct {
	accountBook
	seq uint64
}

func NewTradeSession() *TradeSession {
	return &TradeSession{
		accountBook: newAccountBook(),
	}
}

// AttachStore binds store and lazily hydrates only the two participating trade accounts.
func (s *TradeSession) AttachStore(ctx context.Context, store TradeStore, charA, charB identity.CharacterID) error {
	s.store = store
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
			s.accountDocs[cid] = doc
		}
	}
	return nil
}

func (s *TradeSession) Flush(ctx context.Context) error {
	return s.flushAccounts(ctx)
}

// DirectTrade atomically swaps items and gold between party A and party B (or leaves both unchanged on error).
func (s *TradeSession) DirectTrade(a, b identity.CharacterID, aItems []identity.ItemUID, aGold int64, bItems []identity.ItemUID, bGold int64) error {
	if a == b || aGold < 0 || bGold < 0 {
		return ErrForbidden
	}
	docA, okA := s.getOrLoadAccount(a)
	docB, okB := s.getOrLoadAccount(b)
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
	s.persistAccount(docA, false)
	s.persistAccount(docB, false)
	if aGold != bGold {
		s.seq++
		txID := fmt.Sprintf("dt_%d_%d_%d", a, b, s.seq)
		if aGold > bGold {
			s.recordGoldTransfer(ledgerBizDirectTrade, txID, a, b, aGold-bGold)
		} else {
			s.recordGoldTransfer(ledgerBizDirectTrade, txID, b, a, bGold-aGold)
		}
	}
	return nil
}

func (s *TradeSession) TotalEconomy() (totalGold int64, totalItems int) {
	for _, doc := range s.accountDocs {
		totalGold += doc.GetGold()
		if dm := doc.GetItems(); dm != nil {
			totalItems += dm.Len()
		}
	}
	return totalGold, totalItems
}
