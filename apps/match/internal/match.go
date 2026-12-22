// Package match implements dungeon and arena matchmaking, timeout/cancel/disconnect
// handling, isolated SceneInstance provisioning, settlement, and recycling.
package match

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/world"
)

var (
	ErrAlreadyQueued    = errors.New("character already queued")
	ErrNotQueued        = errors.New("character not queued")
	ErrMatchNotFound    = errors.New("match not found")
	ErrAlreadySettled   = errors.New("match already settled")
)

type Mode string

const (
	ModeDungeon Mode = "dungeon"
	ModeArena   Mode = "arena"
)

type QueueTicket struct {
	CharacterID identity.CharacterID
	Mode        Mode
	MapID       string
	EnqueuedAt  time.Time
	ExpiresAt   time.Time
}

type MatchStatus string

const (
	MatchActive   MatchStatus = "active"
	MatchSettled  MatchStatus = "settled"
	MatchCanceled MatchStatus = "canceled"
)

type MatchRecord struct {
	MatchID   string
	Mode      Mode
	WorldID   string
	SceneID   string
	Players   []identity.CharacterID
	Status    MatchStatus
	Winner    identity.CharacterID
	CreatedAt time.Time
	SettledAt *time.Time
}

type MatchService struct {
	mu           sync.Mutex
	instances    *world.InstanceManager
	worldID      string
	modeSize     map[Mode]int
	queueTimeout time.Duration
	queues       map[Mode][]*QueueTicket
	charTicket   map[identity.CharacterID]*QueueTicket
	matches      map[string]*MatchRecord
	charMatch    map[identity.CharacterID]string
	seq          atomic.Uint64
	now          func() time.Time
}

func NewMatchService(instances *world.InstanceManager, worldID string, queueTimeout time.Duration, now func() time.Time) *MatchService {
	if queueTimeout <= 0 {
		queueTimeout = 30 * time.Second
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &MatchService{
		instances:    instances,
		worldID:      worldID,
		modeSize:     map[Mode]int{ModeDungeon: 2, ModeArena: 2},
		queueTimeout: queueTimeout,
		queues:       make(map[Mode][]*QueueTicket),
		charTicket:   make(map[identity.CharacterID]*QueueTicket),
		matches:      make(map[string]*MatchRecord),
		charMatch:    make(map[identity.CharacterID]string),
		now:          now,
	}
}

func (m *MatchService) Enqueue(charID identity.CharacterID, mode Mode, mapID string) (*MatchRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.charTicket[charID]; exists {
		return nil, ErrAlreadyQueued
	}
	now := m.now()
	t := &QueueTicket{
		CharacterID: charID,
		Mode:        mode,
		MapID:       mapID,
		EnqueuedAt:  now,
		ExpiresAt:   now.Add(m.queueTimeout),
	}
	m.queues[mode] = append(m.queues[mode], t)
	m.charTicket[charID] = t

	need := m.modeSize[mode]
	if need <= 0 {
		need = 2
	}
	if len(m.queues[mode]) < need {
		return nil, nil
	}
	batch := m.queues[mode][:need]
	m.queues[mode] = m.queues[mode][need:]
	players := make([]identity.CharacterID, 0, len(batch))
	for _, item := range batch {
		delete(m.charTicket, item.CharacterID)
		players = append(players, item.CharacterID)
	}
	inst, err := m.instances.CreateInstance(m.worldID, mapID, "")
	if err != nil {
		return nil, err
	}
	matchID := fmt.Sprintf("match_%d", m.seq.Add(1))
	for i, cid := range players {
		_ = inst.Enter(world.ID{Number: uint64(cid)}, world.Point{X: int32(i * 200), Y: 0}, now)
		m.charMatch[cid] = matchID
	}
	rec := &MatchRecord{
		MatchID:   matchID,
		Mode:      mode,
		WorldID:   m.worldID,
		SceneID:   inst.SceneID,
		Players:   players,
		Status:    MatchActive,
		CreatedAt: now,
	}
	m.matches[matchID] = rec
	cp := *rec
	return &cp, nil
}

func (m *MatchService) CancelQueue(charID identity.CharacterID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.charTicket[charID]
	if !ok {
		return ErrNotQueued
	}
	delete(m.charTicket, charID)
	q := m.queues[t.Mode]
	kept := q[:0]
	for _, item := range q {
		if item.CharacterID != charID {
			kept = append(kept, item)
		}
	}
	m.queues[t.Mode] = kept
	return nil
}

func (m *MatchService) SweepTimeouts() []identity.CharacterID {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	var expired []identity.CharacterID
	for mode, q := range m.queues {
		kept := q[:0]
		for _, item := range q {
			if !now.Before(item.ExpiresAt) {
				delete(m.charTicket, item.CharacterID)
				expired = append(expired, item.CharacterID)
			} else {
				kept = append(kept, item)
			}
		}
		m.queues[mode] = kept
	}
	return expired
}

// OnDisconnect removes a disconnected character from any queue or leaves their active match instance;
// if all players leave an active match, cancels and recycles the instance cleanly.
func (m *MatchService) OnDisconnect(charID identity.CharacterID) {
	m.mu.Lock()
	if t, queued := m.charTicket[charID]; queued {
		delete(m.charTicket, charID)
		q := m.queues[t.Mode]
		kept := q[:0]
		for _, item := range q {
			if item.CharacterID != charID {
				kept = append(kept, item)
			}
		}
		m.queues[t.Mode] = kept
		m.mu.Unlock()
		return
	}
	mid, inMatch := m.charMatch[charID]
	if !inMatch {
		m.mu.Unlock()
		return
	}
	delete(m.charMatch, charID)
	rec := m.matches[mid]
	remaining := 0
	for _, cid := range rec.Players {
		if m.charMatch[cid] == mid {
			remaining++
		}
	}
	sceneID := rec.SceneID
	if inst, ok := m.instances.GetInstance(m.worldID, sceneID); ok {
		inst.Leave(world.ID{Number: uint64(charID)}, m.now())
	}
	shouldRecycle := remaining == 0 && rec.Status == MatchActive
	if shouldRecycle {
		rec.Status = MatchCanceled
	}
	m.mu.Unlock()

	if shouldRecycle {
		_ = m.instances.RecycleInstance(m.worldID, sceneID)
	}
}

// SettleMatch marks a match settled (once only), cleans up player bindings, and recycles its SceneInstance.
func (m *MatchService) SettleMatch(matchID string, winner identity.CharacterID) (*MatchRecord, error) {
	m.mu.Lock()
	rec, ok := m.matches[matchID]
	if !ok {
		m.mu.Unlock()
		return nil, ErrMatchNotFound
	}
	if rec.Status != MatchActive {
		m.mu.Unlock()
		return nil, ErrAlreadySettled
	}
	now := m.now()
	rec.Status = MatchSettled
	rec.Winner = winner
	rec.SettledAt = &now
	for _, cid := range rec.Players {
		delete(m.charMatch, cid)
	}
	sceneID := rec.SceneID
	cp := *rec
	m.mu.Unlock()

	_ = m.instances.RecycleInstance(m.worldID, sceneID)
	return &cp, nil
}
