package wallet

import (
	"github.com/chenxyzl/gsgen/gsmodel"
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/eventlog"
)

var _ iface.IWallet = (*Wallet)(nil)

// Wallet manages multi-currency balances and idempotent tx deduplication directly on *player_model.Character.
// Lock-free inside PlayerActor.
type Wallet struct {
	iface.BasePlayerModule
}

func (m *Wallet) OnLoad(isNew bool) {
	if isNew {
		_, _ = m.Credit("starter_gold", iface.CurrencyGold, 200)
	}
}

func (m *Wallet) Balance(c iface.CurrencyType) int64 {
	ch := m.GetEntity().Character()
	if ch == nil {
		return 0
	}
	switch c {
	case iface.CurrencyGold:
		return ch.GetGold()
	case iface.CurrencyGems:
		return ch.GetGems()
	default:
		return 0
	}
}

func (m *Wallet) setBalance(c iface.CurrencyType, v int64) {
	ch := m.GetEntity().Character()
	if ch == nil {
		return
	}
	switch c {
	case iface.CurrencyGold:
		ch.SetGold(v)
	case iface.CurrencyGems:
		ch.SetGems(v)
	}
}

func (m *Wallet) seenTxMap(create bool) *gsmodel.DMap[string, bool] {
	ch := m.GetEntity().Character()
	if ch == nil {
		return nil
	}
	tx := ch.GetSeenWalletTx()
	if tx == nil && create {
		tx = gsmodel.NewDMap[string, bool]()
		ch.SetSeenWalletTx(tx)
	}
	return tx
}

func (m *Wallet) emitCurrencyLog(txID string, c iface.CurrencyType, delta, before, after int64) {
	ch := m.GetEntity().Character()
	if ch == nil {
		return
	}
	eventlog.Default().Currency(eventlog.CurrencyEvent{
		ServerID:  ch.GetServerId(),
		AccountID: ch.GetOwner(),
		CharID:    ch.GetId(),
		TxID:      txID,
		Currency:  string(c),
		Delta:     delta,
		Before:    before,
		After:     after,
	})
}

func (m *Wallet) Credit(txID string, c iface.CurrencyType, amount int64) (int64, error) {
	if amount <= 0 {
		return 0, iface.ErrInvalidAmount
	}
	if txID != "" {
		key := iface.EncodeBsonKey(txID)
		if tx := m.seenTxMap(false); tx != nil && tx.Get(key) {
			return m.Balance(c), nil
		}
		m.seenTxMap(true).Set(key, true)
	}
	before := m.Balance(c)
	next := before + amount
	m.setBalance(c, next)
	m.emitCurrencyLog(txID, c, amount, before, next)
	return next, nil
}

func (m *Wallet) Debit(txID string, c iface.CurrencyType, amount int64) (int64, error) {
	if amount <= 0 {
		return 0, iface.ErrInvalidAmount
	}
	if txID != "" {
		key := iface.EncodeBsonKey(txID)
		if tx := m.seenTxMap(false); tx != nil && tx.Get(key) {
			return m.Balance(c), nil
		}
	}
	cur := m.Balance(c)
	if cur < amount {
		return cur, iface.ErrInsufficientFunds
	}
	if txID != "" {
		m.seenTxMap(true).Set(iface.EncodeBsonKey(txID), true)
	}
	next := cur - amount
	m.setBalance(c, next)
	m.emitCurrencyLog(txID, c, -amount, cur, next)
	return next, nil
}
