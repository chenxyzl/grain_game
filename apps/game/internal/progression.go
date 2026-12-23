package internal

import (
	"context"
	"errors"
	"sync"
	"time"

	pbi "grain_game/proto/gen/inner"
)

var (
	ErrInsufficientFunds    = errors.New("insufficient currency balance")
	ErrInvalidAmount        = errors.New("amount must be positive")
	ErrMountNotOwned        = errors.New("mount not owned")
	ErrAchievementNotFound  = errors.New("achievement not defined")
	ErrAchievementUnlocked  = errors.New("achievement already unlocked")
)

type CurrencyType string

const (
	CurrencyGold CurrencyType = "gold"
	CurrencyGems CurrencyType = "gems"
)

// Wallet maintains multi-currency balances with idempotent transaction deduplication.
type Wallet struct {
	mu       sync.Mutex
	balances map[CurrencyType]int64
	seenTx   map[string]bool
}

func NewWallet() *Wallet {
	return &Wallet{
		balances: make(map[CurrencyType]int64),
		seenTx:   make(map[string]bool),
	}
}

func (w *Wallet) Balance(c CurrencyType) int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.balances[c]
}

// Credit adds amount once per txID (idempotent on duplicate txID).
func (w *Wallet) Credit(txID string, c CurrencyType, amount int64) (int64, error) {
	if amount <= 0 {
		return 0, ErrInvalidAmount
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if txID != "" && w.seenTx[txID] {
		return w.balances[c], nil
	}
	if txID != "" {
		w.seenTx[txID] = true
	}
	w.balances[c] += amount
	return w.balances[c], nil
}

// Debit subtracts amount once per txID, rejecting overdrafts atomically.
func (w *Wallet) Debit(txID string, c CurrencyType, amount int64) (int64, error) {
	if amount <= 0 {
		return 0, ErrInvalidAmount
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if txID != "" && w.seenTx[txID] {
		return w.balances[c], nil
	}
	if w.balances[c] < amount {
		return w.balances[c], ErrInsufficientFunds
	}
	if txID != "" {
		w.seenTx[txID] = true
	}
	w.balances[c] -= amount
	return w.balances[c], nil
}

// ExportState returns a thread-safe copy of balances and seen transaction IDs for persistence.
func (w *Wallet) ExportState() (gold int64, gems int64, seenTx map[string]bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	seen := make(map[string]bool, len(w.seenTx))
	for k, v := range w.seenTx {
		if v {
			seen[k] = true
		}
	}
	return w.balances[CurrencyGold], w.balances[CurrencyGems], seen
}

// RestoreState replaces balances and seen transaction IDs from a persisted character model.
func (w *Wallet) RestoreState(gold, gems int64, seenTx map[string]bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.balances = map[CurrencyType]int64{
		CurrencyGold: gold,
		CurrencyGems: gems,
	}
	w.seenTx = make(map[string]bool, len(seenTx))
	for k, v := range seenTx {
		if v {
			w.seenTx[k] = true
		}
	}
}

type MountDef struct {
	MountID      uint32
	Name         string
	SpeedBonusCm uint32
}

// MountManager manages unlocked mounts and active mounted speed bonus synchronization.
type MountManager struct {
	mu      sync.Mutex
	defs    map[uint32]MountDef
	owned   map[uint32]bool
	mounted uint32
}

func NewMountManager(defs map[uint32]MountDef) *MountManager {
	return &MountManager{defs: defs, owned: make(map[uint32]bool)}
}

func (m *MountManager) Unlock(mountID uint32) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.defs[mountID]; !ok {
		return ErrMountNotOwned
	}
	m.owned[mountID] = true
	return nil
}

func (m *MountManager) MountAndSync(ctx context.Context, mountID uint32, base AttrProfile, syncer *AttrSyncer, push func(context.Context, *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error)) (*pbi.AttrSyncReply, error) {
	m.mu.Lock()
	if !m.owned[mountID] {
		m.mu.Unlock()
		return nil, ErrMountNotOwned
	}
	def := m.defs[mountID]
	m.mounted = mountID
	m.mu.Unlock()

	p := base
	p.SpeedCm += def.SpeedBonusCm
	p.MountID = mountID
	syncer.Update(p)
	return syncer.SyncWithRetry(ctx, 3, time.Millisecond, push)
}

func (m *MountManager) DismountAndSync(ctx context.Context, base AttrProfile, syncer *AttrSyncer, push func(context.Context, *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error)) (*pbi.AttrSyncReply, error) {
	m.mu.Lock()
	m.mounted = 0
	m.mu.Unlock()

	p := base
	p.MountID = 0
	syncer.Update(p)
	return syncer.SyncWithRetry(ctx, 3, time.Millisecond, push)
}

func (m *MountManager) ActiveMount() uint32 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.mounted
}

// ExportState returns unlocked mount IDs and the currently active mount ID.
func (m *MountManager) ExportState() (owned map[uint32]bool, active uint32) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[uint32]bool, len(m.owned))
	for id, ok := range m.owned {
		if ok {
			out[id] = true
		}
	}
	return out, m.mounted
}

// RestoreState restores unlocked mounts and the currently active mount from persistence.
func (m *MountManager) RestoreState(owned map[uint32]bool, active uint32) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.owned = make(map[uint32]bool, len(owned))
	for id, ok := range owned {
		if ok {
			m.owned[id] = true
		}
	}
	if active != 0 && m.owned[active] {
		m.mounted = active
	} else {
		m.mounted = 0
	}
}

type AchievementDef struct {
	ID         string
	Title      string
	RewardGold int64
}

// AchievementTracker guarantees each achievement unlocks and grants rewards at most once.
type AchievementTracker struct {
	mu       sync.Mutex
	defs     map[string]AchievementDef
	unlocked map[string]time.Time
}

func NewAchievementTracker(defs map[string]AchievementDef) *AchievementTracker {
	return &AchievementTracker{defs: defs, unlocked: make(map[string]time.Time)}
}

func (a *AchievementTracker) Unlock(id string, wallet *Wallet, now time.Time) (bool, error) {
	a.mu.Lock()
	def, ok := a.defs[id]
	if !ok {
		a.mu.Unlock()
		return false, ErrAchievementNotFound
	}
	if _, already := a.unlocked[id]; already {
		a.mu.Unlock()
		return false, ErrAchievementUnlocked
	}
	a.unlocked[id] = now
	a.mu.Unlock()

	if def.RewardGold > 0 && wallet != nil {
		_, _ = wallet.Credit("ach:"+id, CurrencyGold, def.RewardGold)
	}
	return true, nil
}

// ExportState returns unlocked achievement IDs mapped to their unlock Unix timestamp.
func (a *AchievementTracker) ExportState() map[string]int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make(map[string]int64, len(a.unlocked))
	for id, ts := range a.unlocked {
		out[id] = ts.UTC().Unix()
	}
	return out
}

// RestoreState restores unlocked achievements from persistence.
func (a *AchievementTracker) RestoreState(unlocked map[string]int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.unlocked = make(map[string]time.Time, len(unlocked))
	for id, ts := range unlocked {
		a.unlocked[id] = time.Unix(ts, 0).UTC()
	}
}
