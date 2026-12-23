package internal

import (
	"context"
	"errors"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
	pbi "grain_game/proto/gen/inner"
)

// AttrProfile represents a character's authoritative derived combat/spatial stats owned by Game/Player.
type AttrProfile struct {
	MaxHP         int32
	Attack        int32
	Defense       int32
	SpeedCm       uint32
	AttackSpeedMs uint32
	RadiusCm      uint32
	WeaponModel   uint32
	Faction       uint32
	MountID       uint32
	CurrentHP     int32
	HasCurrentHP  bool
}

// DefaultAttrProfile returns baseline character attributes.
func DefaultAttrProfile() AttrProfile {
	return AttrProfile{
		MaxHP:         1000,
		Attack:        50,
		Defense:       20,
		SpeedCm:       600,
		AttackSpeedMs: 1000,
		RadiusCm:      40,
		WeaponModel:   1,
		Faction:       1,
	}
}

// AttrSyncer maintains monotonically versioned attribute snapshots for a character
// and handles versioned retries and full-snapshot pulls after Avatar rebuilds.
type AttrSyncer struct {
	mu       sync.RWMutex
	uid      uint64
	revision uint64
	profile  AttrProfile
	synced   uint64
}

func NewAttrSyncer(uid uint64, base AttrProfile) *AttrSyncer {
	return &AttrSyncer{
		uid:      uid,
		revision: 1,
		profile:  base,
	}
}

// Update replaces the authoritative profile, increments revision, and returns the new full snapshot.
func (s *AttrSyncer) Update(next AttrProfile) *pbi.AttrSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revision++
	s.profile = next
	return s.snapshotLocked()
}

// Snapshot returns a copy of the latest full attribute snapshot (used for Avatar rebuild pull).
func (s *AttrSyncer) Snapshot() *pbi.AttrSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshotLocked()
}

func (s *AttrSyncer) snapshotLocked() *pbi.AttrSnapshot {
	return &pbi.AttrSnapshot{
		Uid:           s.uid,
		Revision:      s.revision,
		MaxHp:         s.profile.MaxHP,
		Attack:        s.profile.Attack,
		Defense:       s.profile.Defense,
		SpeedCm:       s.profile.SpeedCm,
		AttackSpeedMs: s.profile.AttackSpeedMs,
		RadiusCm:      s.profile.RadiusCm,
		WeaponModel:   s.profile.WeaponModel,
		Faction:       s.profile.Faction,
		MountId:       s.profile.MountID,
		CurrentHp:     s.profile.CurrentHP,
		HasCurrentHp:  s.profile.HasCurrentHP,
	}
}

// SyncWithRetry pushes the latest snapshot to Avatar with bounded retries.
// If a newer revision is produced while retrying, the retry loop automatically
// sends the newest snapshot so stale versions are never re-sent.
func (s *AttrSyncer) SyncWithRetry(ctx context.Context, maxAttempts int, backoff time.Duration, push func(context.Context, *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error)) (*pbi.AttrSyncReply, error) {
	if maxAttempts < 1 {
		maxAttempts = 3
	}
	var lastErr error
	for attempt := range maxAttempts {
		if attempt > 0 && backoff > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff * time.Duration(attempt)):
			}
		}
		snap := proto.CloneOf(s.Snapshot())
		rep, err := push(ctx, snap)
		if err != nil {
			lastErr = err
			continue
		}
		if rep == nil {
			lastErr = errors.New("empty attr sync reply")
			continue
		}
		s.mu.Lock()
		if rep.Revision > s.synced {
			s.synced = rep.Revision
		}
		curRev := s.revision
		s.mu.Unlock()
		if rep.Revision >= curRev {
			return rep, nil
		}
		lastErr = errors.New("avatar revision behind player revision")
	}
	return nil, lastErr
}

func (s *AttrSyncer) SyncedRevision() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.synced
}
