// Package scene simulates movement against a consistent neighborhood snapshot.
package scene

import (
	"errors"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/world"

	"math"

	"time"

	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

const (
	Radius         = 40 // centimetres
	limit          = 51200
	lease          = 60 * time.Second
	nearbyRadiusCm = int32(1000)
)

type point = world.Point
type avatar struct {
	world.Entity
	revision     uint64
	speed        uint32
	last         time.Time
	credit       float64
	lastInputSeq uint64
	weaponModel  uint32
	faction      uint32
	hp           int32
	maxHP        int32
	mountID      uint32
	z            int32
	yaw          float32
	actionMask   uint64
	defenseMask  uint64
	poise        int32
	maxPoise     int32
	stamina      int32
	maxStamina   int32
}
type Scene struct {
	capacity int
	cells    map[point]occupancy
	policy
	hot     map[point]occupancy
	grid    world.Grid
	soa     *world.SoASpace // E05: Cache-friendly Structure-of-Arrays + intrusive flat spatial hash
	players        map[world.ID]*avatar
	ghosts         map[world.ID]bool // Read-only remote ghost entities replicated from neighbor regions/cells
	statics        *world.StaticMap
	spatialEffects *RegionSpatialEffectManager
	isInstance     bool // 副本/团本实例场景标志：为 true 时玩家间全面无碰撞（保留静态墙体与机关/动态障碍碰撞）
}

// SetInstanceMode 标记当前场景是否为副本/团本实例（副本内玩家间无碰撞）。
func (s *Scene) SetInstanceMode(isInstance bool) { s.isInstance = isInstance }

// IsInstanceMode 返回当前场景是否为副本/团本实例。
func (s *Scene) IsInstanceMode() bool { return s.isInstance }

func (s *Scene) skipPlayerCollision(uid world.ID, at point) bool {
	if uid.NPC {
		return false
	}
	// 规则：副本（isInstance）与安全区域（safe）的玩家间无碰撞；
	// 野外战斗区与帮会战/阵营战场保留玩家碰撞体用于战术堵门。
	return s.isInstance || (s.policy.cityNoPlayerCollision && s.safe(at))
}

func New() *Scene {
	return &Scene{
		hot:            make(map[point]occupancy),
		capacity:       128,
		cells:          make(map[point]occupancy),
		grid:           make(world.Grid),
		soa:            world.NewSoASpace(64),
		players:        make(map[world.ID]*avatar),
		ghosts:         make(map[world.ID]bool),
		spatialEffects: NewRegionSpatialEffectManager(""),
	}
}

// SpatialEffects returns the lock-free per-region spatial effect manager (projectiles, zones, dynamic obstacles).
func (s *Scene) SpatialEffects() *RegionSpatialEffectManager {
	if s.spatialEffects == nil {
		s.spatialEffects = NewRegionSpatialEffectManager("")
	}
	return s.spatialEffects
}

// SetStatics attaches static terrain/tree/building colliders to the Scene.
func (s *Scene) SetStatics(m *world.StaticMap) { s.statics = m }

// Test the closest point on the entire segment, including both endpoints.
// Exact contact is allowed, so adjacent players can move apart.
// In non-combat capital cities with cityNoPlayerCollision enabled, player-vs-player dynamic
// collision is disabled to boost crowd capacity and prevent doorway griefing while keeping static colliders intact.
func (s *Scene) free(uid world.ID, a, b point) bool {
	return s.freeWithOptions(uid, a, b, false)
}

func (s *Scene) freeWithOptions(uid world.ID, a, b point, noUnitCollision bool) bool {
	st := s.statics
	if st == nil {
		st = s.policy.statics
	}
	if st != nil && st.SegmentBlocked(a, b, Radius) {
		return false
	}
	if s.spatialEffects != nil && s.spatialEffects.ObstacleSegmentBlocked(a, b, Radius) {
		return false
	}
	if noUnitCollision {
		return true
	}
	skipPvP := s.skipPlayerCollision(uid, b)
	if s.soa != nil {
		return !s.soa.SegmentBlocked(uid, a.X, a.Y, b.X, b.Y, 2*Radius, skipPvP)
	}
	dx, dy := float64(b.X-a.X), float64(b.Y-a.Y)
	d2 := dx*dx + dy*dy
	free := true
	s.grid.Visit(a, b, 2*Radius, func(id world.ID) bool {
		if id == uid {
			return true
		}
		if skipPvP && !id.NPC {
			return true
		}
		p := s.players[id]
		x, y := float64(p.Position.X-a.X), float64(p.Position.Y-a.Y)
		t := 0.0
		if d2 > 0 {
			t = max(0, min(1, (x*dx+y*dy)/d2))
		}
		x -= t * dx
		y -= t * dy
		if x*x+y*y < 4*Radius*Radius {
			free = false
		}
		return free
	})
	return free
}

func (s *Scene) move(r *pbi.SceneMove, now time.Time) (*ret.Move_Reply, error) {
	if !valid(r) {
		return nil, errors.New("invalid movement snapshot")
	}
	s.expire(now)
	return s.advance(r, now)
}
func (s *Scene) expire(now time.Time) {
	if s.spatialEffects != nil {
		s.spatialEffects.TickPrune(now)
	}
	for id, p := range s.players {
		if s.ghosts[id] {
			continue
		}
		if now.Sub(p.last) >= lease {
			if !id.NPC {
				s.change(p.Position.Cell(), -1)
				s.density(p.Position, -1)
			}
			s.grid.Remove(p.Entity)
			if s.soa != nil {
				s.soa.Remove(id)
			}
			delete(s.players, id)
		}
	}
}
func (s *Scene) advance(r *pbi.SceneMove, now time.Time) (*ret.Move_Reply, error) {
	uid := world.ID{Number: r.Uid, NPC: r.Npc}
	p := s.players[uid]
	if p == nil {
		if r.HasSpawn {
			p = s.spawnAt(uid, point{X: r.SpawnX, Y: r.SpawnY})
		}
		if p == nil {
			p = s.spawn(uid)
		}
		if p == nil {
			return nil, errors.New("spawn area full")
		}
		p.last = now
	}
	if r.Revision > p.revision {
		p.speed = r.SpeedCm
		p.revision = r.Revision
		p.weaponModel = r.WeaponModel
		p.mountID = r.MountId
	} else if r.WeaponModel > 0 && p.weaponModel == 0 {
		p.weaponModel = r.WeaponModel
	}
	if r.MountId != 0 || r.Revision >= p.revision {
		p.mountID = r.MountId
	}
	if r.Faction > 0 {
		p.faction = r.Faction
	} else if p.faction == 0 {
		if uid.NPC {
			p.faction = 3
		} else {
			p.faction = 1
		}
	}
	if r.MaxHp > 0 {
		p.maxHP = r.MaxHp
		p.hp = r.Hp
	} else if p.maxHP == 0 {
		if uid.NPC {
			p.maxHP = 240
			p.hp = 240
		} else {
			p.maxHP = 1000
			p.hp = 1000
		}
	}
	p.z = r.Z
	p.yaw = r.Yaw
	p.actionMask = r.ActionMask
	p.defenseMask = r.DefenseMask
	if r.MaxPoise > 0 {
		p.poise = r.Poise
		p.maxPoise = r.MaxPoise
	}
	if r.MaxStamina > 0 {
		p.stamina = r.Stamina
		p.maxStamina = r.MaxStamina
	}
	bound := s.half
	if bound == 0 {
		bound = limit
	}
	speed := float64(p.speed)
	p.credit = min(speed/4, p.credit+max(0, now.Sub(p.last).Seconds())*speed)
	p.last = now
	d := r.Input
	if d.InputSeq > 0 {
		if d.InputSeq <= p.lastInputSeq {
			// Ignore duplicate/reordered input sequence without double-moving.
			region := p.Position.Region()
			hot := s.heated(p.Position)
			return &ret.Move_Reply{
				WorldHalfCm: uint32(bound), Isolated: s.cells[p.Position.Cell()].closed || hot,
				Hotspot: hot, NonCombat: s.safe(p.Position), Capacity: uint32(s.capAt(p.Position)),
				RegionX: region.X, RegionY: region.Y, Epoch: p.Epoch, Nearby: s.nearby(p),
				X: p.Position.X, Y: p.Position.Y, Radius: Radius, AckSeq: p.lastInputSeq,
			}, nil
		}
		p.lastInputSeq = d.InputSeq
	}
	cost := math.Hypot(float64(d.Dx), float64(d.Dy))
	blocked := cost > p.credit
	denied := false
	if !blocked {
		to := point{X: p.Position.X + d.Dx, Y: p.Position.Y + d.Dy}
		denied = !uid.NPC && (to.Cell() != p.Position.Cell() && s.cells[to.Cell()].closed || !s.heated(p.Position) && s.heated(to))
		blocked = denied || to.X < -bound || to.Y < -bound || to.X > bound || to.Y > bound || !s.freeWithOptions(uid, p.Position, to, r.NoUnitCollision)
		if denied {
			metrics.EntryDenied.Inc()
		}
		if !blocked {
			prevRegion := p.Position.Region()
			s.place(p, to)
			if p.Position.Region() != prevRegion {
				metrics.Migrations.Inc()
			}
			p.credit -= cost
		}
	}
	region := p.Position.Region()
	hot := s.heated(p.Position)
	if hot {
		metrics.Hotspots.Inc()
	}
	return &ret.Move_Reply{WorldHalfCm: uint32(bound), EntryDenied: denied, Isolated: s.cells[p.Position.Cell()].closed || hot, Hotspot: hot, NonCombat: s.safe(p.Position), Capacity: uint32(s.capAt(p.Position)), RegionX: region.X, RegionY: region.Y, Epoch: p.Epoch, Nearby: s.nearby(p), X: p.Position.X, Y: p.Position.Y, Blocked: blocked, Radius: Radius, AckSeq: p.lastInputSeq}, nil
}

func (s *Scene) nearby(p *avatar) []*ret.Move_Nearby {
	var near world.Nearest
	if s.soa != nil {
		s.soa.QueryRadius(p.Position.X, p.Position.Y, nearbyRadiusCm, func(slot int32) bool {
			id := s.soa.IDs[slot]
			if p.ID != id {
				near.Consider(id, p.Position, point{X: s.soa.PosX[slot], Y: s.soa.PosY[slot]})
			}
			return true
		})
	} else {
		s.grid.Visit(p.Position, p.Position, nearbyRadiusCm, func(id world.ID) bool {
			if p.ID != id {
				near.Consider(id, p.Position, s.players[id].Position)
			}
			return true
		})
	}
	result := make([]*ret.Move_Nearby, 0, len(near.IDs()))
	for _, id := range near.IDs() {
		q := s.players[id]
		result = append(result, &ret.Move_Nearby{
			SpeedCm:     q.speed,
			Revision:    q.revision,
			Id:          id.Number,
			Npc:         id.NPC,
			X:           q.Position.X,
			Y:           q.Position.Y,
			WeaponModel: q.weaponModel,
			Faction:     q.faction,
			Hp:          q.hp,
			MaxHp:       q.maxHP,
			MountId:     q.mountID,
			Z:           q.z,
			Yaw:         q.yaw,
			ActionMask:  q.actionMask,
			DefenseMask: q.defenseMask,
			Poise:       q.poise,
			MaxPoise:    q.maxPoise,
			Stamina:     q.stamina,
			MaxStamina:  q.maxStamina,
		})
	}
	return result
}

// canSpawnAt 判断目标点是否在地图边界内、未被热点/满员封锁且无静态与动态碰撞。
func (s *Scene) canSpawnAt(uid world.ID, at point) bool {
	bound := s.half
	if bound == 0 {
		bound = limit
	}
	if at.X < -bound || at.X > bound || at.Y < -bound || at.Y > bound {
		return false
	}
	if !uid.NPC && (s.cells[at.Cell()].closed || s.heated(at)) {
		return false
	}
	return s.free(uid, at, at)
}

// findNearbySpawn 优先在存档原坐标出生；若原坐标被占，则在 ±100/200/300cm 八方向内就近寻找空位。
func (s *Scene) findNearbySpawn(uid world.ID, at point) (point, bool) {
	if s.canSpawnAt(uid, at) {
		return at, true
	}
	for _, dist := range []int32{100, 200, 300} {
		for _, off := range []point{
			{X: dist}, {X: -dist}, {Y: dist}, {Y: -dist},
			{X: dist, Y: dist}, {X: -dist, Y: dist}, {X: dist, Y: -dist}, {X: -dist, Y: -dist},
		} {
			cand := point{X: at.X + off.X, Y: at.Y + off.Y}
			if s.canSpawnAt(uid, cand) {
				return cand, true
			}
		}
	}
	return point{}, false
}

// spawnAt 尝试将实体直接落在存档坐标处；若不可落脚则返回 nil，由调用方安全回退至原点出生逻辑。
func (s *Scene) spawnAt(uid world.ID, at point) *avatar {
	if !s.canSpawnAt(uid, at) {
		return nil
	}
	p := &avatar{Entity: world.Entity{ID: uid}}
	s.place(p, at)
	s.players[uid] = p
	return p
}
