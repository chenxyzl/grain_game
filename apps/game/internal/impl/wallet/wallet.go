package wallet

import (
	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/eventlog"
)

var _ iface.IWallet = (*Wallet)(nil)

// Wallet manages multi-currency balances and idempotent tx deduplication on its auto-bound *player_model.CharWallet.
// Lock-free inside PlayerActor.
type Wallet struct {
	iface.BasePlayerModule[model.CharWallet]
}

func (m *Wallet) OnLoad(isNew bool) {
	if isNew {
		_, _ = m.Credit("starter_gold", iface.CurrencyGold, 200)
	}
}

func (m *Wallet) Balance(c iface.CurrencyType) int64 {
	d := m.Data()
	switch c {
	case iface.CurrencyGold:
		return d.GetGold()
	case iface.CurrencyGems:
		return d.GetGems()
	default:
		return 0
	}
}

func (m *Wallet) setBalance(c iface.CurrencyType, v int64) {
	d := m.Data()
	switch c {
	case iface.CurrencyGold:
		d.SetGold(v)
	case iface.CurrencyGems:
		d.SetGems(v)
	}
}

func (m *Wallet) emitCurrencyLog(txID string, c iface.CurrencyType, delta, before, after int64) {
	ent := m.GetEntity()
	eventlog.Default().Currency(eventlog.CurrencyEvent{
		ServerID:  ent.ServerID(),
		AccountID: int64(ent.AccountID()),
		CharID:    int64(ent.CharID()),
		TxID:      txID,
		Currency:  string(c),
		Delta:     delta,
		Before:    before,
		After:     after,
	})
	m.Emit(iface.EventCurrencyChanged{
		TxID:     txID,
		Currency: c,
		Delta:    delta,
		Before:   before,
		After:    after,
	})
}

func (m *Wallet) HasTx(txID string) bool {
	if txID == "" {
		return false
	}
	return m.Data().GetSeenTx().Get(iface.EncodeBsonKey(txID))
}

func (m *Wallet) Credit(txID string, c iface.CurrencyType, amount int64) (int64, error) {
	if amount <= 0 {
		return 0, iface.ErrInvalidAmount
	}
	if txID != "" {
		key := iface.EncodeBsonKey(txID)
		tx := m.Data().GetSeenTx()
		if tx.Get(key) {
			return m.Balance(c), nil
		}
		tx.Set(key, true)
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
		if m.Data().GetSeenTx().Get(key) {
			return m.Balance(c), nil
		}
	}
	cur := m.Balance(c)
	if cur < amount {
		return cur, iface.ErrInsufficientFunds
	}
	if txID != "" {
		m.Data().GetSeenTx().Set(iface.EncodeBsonKey(txID), true)
	}
	next := cur - amount
	m.setBalance(c, next)
	m.emitCurrencyLog(txID, c, -amount, cur, next)
	return next, nil
}
