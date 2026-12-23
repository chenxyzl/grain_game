package internal

import (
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
type areaCache struct {
	mu      sync.RWMutex
	regions map[world.Point]*replica
	grid    world.Grid
	bodies  map[world.ID]*pbi.SpatialBody
}

func position(b *pbi.SpatialBody) world.Point { return world.Point{X: b.X, Y: b.Y} }
func (c *areaCache) remove(k world.Point, id world.ID) {
	if old := c.bodies[id]; old != nil && position(old).Region() == k {
		c.grid.Remove(world.Entity{ID: id, Position: position(old)})
		delete(c.bodies, id)
	}
}
func (c *areaCache) accept(batch *pbi.RegionBatch, now time.Time) {
	d := batch.Delta
	if d == nil || d.Cursor == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.grid == nil {
		c.grid = make(world.Grid)
		c.regions = make(map[world.Point]*replica)
		c.bodies = make(map[world.ID]*pbi.SpatialBody)
	}
	k := world.Point{X: batch.X, Y: batch.Y}
	r := c.regions[k]
	if r != nil && (batch.Started < r.started || batch.Started == r.started && d.Cursor.Version < r.cursor.Version) {
		return
	}
	if d.Full {
		if r != nil {
			for id := range r.members {
				c.remove(k, id)
			}
		}
		r = &replica{started: batch.Started, members: make(map[world.ID]bool)}
		c.regions[k] = r
	} else if r == nil || batch.Started != r.started || r.cursor.Generation != d.Cursor.Generation || batch.BaseVersion != r.cursor.Version {
		return
	}
	r.cursor = d.Cursor
	r.seen = now
	for _, b := range d.Removed {
		id := world.ID{Number: b.Uid, NPC: b.Npc}
		delete(r.members, id)
		c.remove(k, id)
	}
	for _, b := range d.Changed {
		id := world.ID{Number: b.Uid, NPC: b.Npc}
		if position(b).Region() != k {
			continue
		}
		if old := c.bodies[id]; old != nil {
			if old.Epoch > b.Epoch || (old.Epoch == b.Epoch && old.Updated > b.Updated) {
				continue
			}
			c.grid.Remove(world.Entity{ID: id, Position: position(old)})
		}
		r.members[id] = true
		c.grid.Place(&world.Entity{ID: id}, position(b))
		c.bodies[id] = b
	}
}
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
	c.mu.RLock()
	defer c.mu.RUnlock()
	self := world.ID{Number: uid}
	b := c.bodies[self]
	if b == nil {
		return nil, false
	}
	at := position(b)
	var near world.Nearest
	c.grid.Visit(at, at, 1000, func(id world.ID) bool {
		if id != self {
			near.Consider(id, at, position(c.bodies[id]))
		}
		return true
	})
	rows := make([]*ret.Move_Nearby, 0, len(near.IDs()))
	for _, id := range near.IDs() {
		q := c.bodies[id]
		rows = append(rows, &ret.Move_Nearby{
			Id: id.Number, Npc: id.NPC, X: q.X, Y: q.Y, Revision: q.Revision, SpeedCm: q.Speed,
			WeaponModel: q.WeaponModel, Faction: q.Faction, Hp: q.Hp, MaxHp: q.MaxHp, MountId: q.MountId,
		})
	}
	return rows, true
}
