package scene

import (
	"errors"
	"math"
	"sync"
	"time"

	"grain_game/apps/shared/world"
)

var (
	ErrInstanceMismatch = errors.New("projectile scene instance mismatch")
)

// Projectile represents a short-lived projectile or AoE volume owned by a Region.
type Projectile struct {
	ID             string
	WorldID        string
	SceneID        string
	Owner          world.ID
	Pos            world.Point
	VelX           int32 // cm/s
	VelY           int32 // cm/s
	RadiusCm       int32
	Damage         int32
	MaxHits        int // 0 = unlimited (piercing / AoE)
	ExpiresAt      time.Time
	MigrationEpoch uint64
	HitSet         map[world.ID]bool
	IsAoE          bool
}

func (p *Projectile) Clone() *Projectile {
	cp := *p
	cp.HitSet = make(map[world.ID]bool, len(p.HitSet))
	for k, v := range p.HitSet {
		cp.HitSet[k] = v
	}
	return &cp
}

type ProjectileTarget struct {
	ID      world.ID
	WorldID string
	SceneID string
	Pos     world.Point
	Radius  int32
	Dead    bool
}

type ProjectileHit struct {
	ProjectileID string
	TargetID     world.ID
	Damage       int32
}

// RegionProjectileManager simulates projectiles and AoE volumes for a single Region instance.
// It guarantees instance isolation, single-authority cross-region handoff, migration epoch
// deduplication on retries, hit-record preservation, lifetime expiry, and cancellation.
type RegionProjectileManager struct {
	mu       sync.Mutex
	addr     world.RegionAddress
	active   map[string]*Projectile
	seen     map[string]uint64 // projectile ID -> highest accepted MigrationEpoch
	canceled map[string]bool
}

func NewRegionProjectileManager(addr world.RegionAddress) *RegionProjectileManager {
	return &RegionProjectileManager{
		addr:     addr,
		active:   make(map[string]*Projectile),
		seen:     make(map[string]uint64),
		canceled: make(map[string]bool),
	}
}

func (m *RegionProjectileManager) Spawn(p *Projectile, now time.Time) error {
	if p == nil || p.ID == "" {
		return errors.New("invalid projectile")
	}
	if p.WorldID != m.addr.WorldID || p.SceneID != m.addr.SceneID {
		return ErrInstanceMismatch
	}
	if !now.Before(p.ExpiresAt) {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.canceled[p.ID] {
		return nil
	}
	cp := p.Clone()
	if cp.MigrationEpoch == 0 {
		cp.MigrationEpoch = 1
	}
	m.active[cp.ID] = cp
	m.seen[cp.ID] = cp.MigrationEpoch
	return nil
}

// AcceptHandoff receives a migrated projectile from a neighboring Region.
// Duplicate retries with MigrationEpoch <= seen[id] or canceled IDs are ignored idempotently.
func (m *RegionProjectileManager) AcceptHandoff(p *Projectile, now time.Time) (accepted bool, err error) {
	if p == nil || p.ID == "" {
		return false, errors.New("invalid projectile")
	}
	if p.WorldID != m.addr.WorldID || p.SceneID != m.addr.SceneID {
		return false, ErrInstanceMismatch
	}
	if !now.Before(p.ExpiresAt) {
		return false, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.canceled[p.ID] {
		return false, nil
	}
	if prevEpoch, ok := m.seen[p.ID]; ok && p.MigrationEpoch <= prevEpoch {
		return false, nil
	}
	cp := p.Clone()
	m.active[cp.ID] = cp
	m.seen[cp.ID] = cp.MigrationEpoch
	return true, nil
}

func (m *RegionProjectileManager) Cancel(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.canceled[id] = true
	delete(m.active, id)
}

func (m *RegionProjectileManager) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.active)
}

// Step advances active projectiles by dt, settles hits exclusively while owned by this Region,
// and hands off projectiles whose new position crosses into another Region.
func (m *RegionProjectileManager) Step(dt time.Duration, now time.Time, targets []ProjectileTarget, handoff func(dest world.Point, p *Projectile) error) []ProjectileHit {
	m.mu.Lock()
	defer m.mu.Unlock()
	var hits []ProjectileHit
	sec := dt.Seconds()
	for id, p := range m.active {
		if m.canceled[id] || !now.Before(p.ExpiresAt) {
			delete(m.active, id)
			continue
		}
		if !p.IsAoE && sec > 0 {
			p.Pos.X += int32(math.Round(float64(p.VelX) * sec))
			p.Pos.Y += int32(math.Round(float64(p.VelY) * sec))
		}
		// Cross-region check: hand off before settling hits so only one Region settles!
		destCoord := p.Pos.Region()
		if destCoord != m.addr.Coord {
			if handoff != nil {
				migrating := p.Clone()
				migrating.MigrationEpoch = p.MigrationEpoch + 1
				if err := handoff(destCoord, migrating); err == nil {
					delete(m.active, id)
				}
				// If handoff failed, retain p with original epoch so next Step retries cleanly.
			}
			continue
		}
		// Settle hits strictly within matching WorldID & SceneID and respecting HitSet dedupe.
		for _, tgt := range targets {
			if tgt.Dead || tgt.ID == p.Owner {
				continue
			}
			if tgt.WorldID != p.WorldID || tgt.SceneID != p.SceneID {
				continue
			}
			if p.HitSet[tgt.ID] {
				continue
			}
			dist := math.Hypot(float64(tgt.Pos.X-p.Pos.X), float64(tgt.Pos.Y-p.Pos.Y))
			if dist <= float64(p.RadiusCm+tgt.Radius) {
				p.HitSet[tgt.ID] = true
				hits = append(hits, ProjectileHit{
					ProjectileID: p.ID,
					TargetID:     tgt.ID,
					Damage:       p.Damage,
				})
				if p.MaxHits > 0 && len(p.HitSet) >= p.MaxHits {
					delete(m.active, id)
					break
				}
			}
		}
	}
	return hits
}
