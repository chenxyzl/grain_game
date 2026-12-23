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
