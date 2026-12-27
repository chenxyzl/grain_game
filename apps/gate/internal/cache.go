package internal

import (
	"sort"
	"sync"
	"time"

	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

type replica struct {
	started int64
	cursor  *pbi.RegionCursor
	seen    time.Time
	members map[world.ID]bool
}

// areaCache 是 Gate 本地维护的全服 AOI 空间投影缓存，接收来自各 World Region/MeshCell 的增量/全量批次。
// 由于会被网络广播写入与多条连接 watch 协程并发读取，属于跨连接共享基础设施，按需使用 RWMutex 保护。
type areaCache struct {
	mu      sync.RWMutex
	regions map[string]*replica
	owner   map[world.ID]string
	grid    world.Grid
	bodies  map[world.ID]*pbi.SpatialBody
}

func position(b *pbi.SpatialBody) world.Point { return world.Point{X: b.X, Y: b.Y} }

func replicaKey(batch *pbi.RegionBatch) string {
	if batch.CellId != "" {
		return world.CanonicalMeshCellKey(batch.CellId)
	}
	return world.CanonicalRegionKey(world.Point{X: batch.X, Y: batch.Y})
}

func (c *areaCache) remove(key string, id world.ID) {
	if old := c.bodies[id]; old != nil && c.owner[id] == key {
		c.grid.Remove(world.Entity{ID: id, Position: position(old)})
		delete(c.bodies, id)
		delete(c.owner, id)
	}
}

// accept 合并来自单个 Region 或 Dynamic MeshCell 的状态批次：按 Started/Generation/Version 校验连续性防乱序，
// 跨区/跨网格实体冲突时按 Epoch 优先（同 Epoch 比 Updated）丢弃旧区过时快照，避免客户端跨界闪回。
func (c *areaCache) accept(batch *pbi.RegionBatch, now time.Time) {
	d := batch.Delta
	if d == nil || d.Cursor == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.grid == nil {
		c.grid = make(world.Grid)
		c.regions = make(map[string]*replica)
		c.owner = make(map[world.ID]string)
		c.bodies = make(map[world.ID]*pbi.SpatialBody)
	}
	rKey := replicaKey(batch)
	legacyRegion := world.Point{X: batch.X, Y: batch.Y}
	isMeshCell := batch.CellId != ""
	r := c.regions[rKey]
	if r != nil && (batch.Started < r.started || batch.Started == r.started && d.Cursor.Version < r.cursor.Version) {
		return
	}
	if d.Full {
		if r != nil {
			for id := range r.members {
				c.remove(rKey, id)
			}
		}
		r = &replica{started: batch.Started, members: make(map[world.ID]bool)}
		c.regions[rKey] = r
	} else if r == nil || batch.Started != r.started || r.cursor.Generation != d.Cursor.Generation || batch.BaseVersion != r.cursor.Version {
		return
	}
	r.cursor = d.Cursor
	r.seen = now
	for _, b := range d.Removed {
		id := world.ID{Number: b.Uid, NPC: b.Npc}
		delete(r.members, id)
		c.remove(rKey, id)
	}
	for _, b := range d.Changed {
		id := world.ID{Number: b.Uid, NPC: b.Npc}
		// Legacy fixed-region batches only accept bodies inside their own 256m Region coordinate;
		// Dynamic Server Meshing cells may legitimately span multiple 256m Regions.
		if !isMeshCell && position(b).Region() != legacyRegion {
			continue
		}
		if old := c.bodies[id]; old != nil {
			if old.Epoch > b.Epoch || (old.Epoch == b.Epoch && old.Updated > b.Updated) {
				continue
			}
			c.grid.Remove(world.Entity{ID: id, Position: position(old)})
		}
		r.members[id] = true
		c.owner[id] = rKey
		c.grid.Place(&world.Entity{ID: id}, position(b))
		c.bodies[id] = b
	}
}

// expire 清理超过 6 秒未收到心跳批次的失联 Region/MeshCell 投影，避免宕机 World 残留幽灵实体。
func (c *areaCache) expire(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, r := range c.regions {
		if now.Sub(r.seen) > 6*time.Second {
			for id := range r.members {
				c.remove(k, id)
			}
			delete(c.regions, k)
		}
	}
}
func (c *areaCache) nearby(uid uint64) ([]*ret.Move_Nearby, bool) {
	_, rows, ok := c.nearbyWithOrigin(uid, aoiDefaultNearbyRadius, defaultAOIMaxVisible)
	return rows, ok
}

// nearbyWithOrigin returns the observer's current world position and up to maxVisible neighbor
// entities within maxRadiusCm, sorted nearest-first for 3-tier LOD scheduling.
func (c *areaCache) nearbyWithOrigin(uid uint64, maxRadiusCm int32, maxVisible int) (world.Point, []*ret.Move_Nearby, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	self := world.ID{Number: uid}
	b := c.bodies[self]
	if b == nil {
		return world.Point{}, nil, false
	}
	at := position(b)
	if maxRadiusCm <= 0 {
		maxRadiusCm = aoiMaxViewRadiusCm
	}
	if maxVisible <= 0 {
		maxVisible = defaultAOIMaxVisible
	}
	type rankedBody struct {
		id     world.ID
		body   *pbi.SpatialBody
		distSq int64
	}
	maxSq := int64(maxRadiusCm) * int64(maxRadiusCm)
	candidates := make([]rankedBody, 0, 32)
	c.grid.Visit(at, at, maxRadiusCm, func(id world.ID) bool {
		if id == self {
			return true
		}
		q := c.bodies[id]
		if q == nil {
			return true
		}
		dx := int64(q.X - at.X)
		dy := int64(q.Y - at.Y)
		d2 := dx*dx + dy*dy
		if d2 <= maxSq {
			candidates = append(candidates, rankedBody{id: id, body: q, distSq: d2})
		}
		return true
	})
	if len(candidates) > maxVisible {
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].distSq != candidates[j].distSq {
				return candidates[i].distSq < candidates[j].distSq
			}
			return candidates[i].id.Number < candidates[j].id.Number
		})
		candidates = candidates[:maxVisible]
	}
	rows := make([]*ret.Move_Nearby, 0, len(candidates))
	for _, item := range candidates {
		q := item.body
		rows = append(rows, &ret.Move_Nearby{
			Id: item.id.Number, Npc: item.id.NPC, X: q.X, Y: q.Y, Revision: q.Revision, SpeedCm: q.Speed,
			WeaponModel: q.WeaponModel, Faction: q.Faction, Hp: q.Hp, MaxHp: q.MaxHp, MountId: q.MountId,
			Z: q.Z, Yaw: q.Yaw, ActionMask: q.ActionMask, DefenseMask: q.DefenseMask,
			Poise: q.Poise, MaxPoise: q.MaxPoise, Stamina: q.Stamina, MaxStamina: q.MaxStamina,
		})
	}
	return at, rows, true
}
