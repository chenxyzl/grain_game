package scene

import (
	"crypto/rand"

	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
)

// journal 为每个 Region 实例维护定长环形变更历史（每次激活生成全新 generation）：
// 记录不可变的 before/after 快照对，确保实体移出邻区 halo 边界时也能准确向邻区和 Gate 下发移除事件。
const historySize = 512

type change struct{ before, after *pbi.SpatialBody }
type journal struct {
	generation string
	version    uint64
	changes    []change
}

func (j *journal) record(before, after *pbi.SpatialBody) {
	if before == nil && after == nil {
		return
	}
	if len(j.changes) < historySize {
		j.changes = append(j.changes, change{before, after})
	} else {
		j.changes[j.version%historySize] = change{before, after}
	}
	j.version++
}
func identity(b *pbi.SpatialBody) world.ID { return world.ID{Number: b.Uid, NPC: b.Npc} }

// visible 判断实体是否落入观察者 Region 本区及其外扩 100 米（10000cm）halo 可见带内。
func visible(b *pbi.SpatialBody, observer point) bool {
	if b == nil {
		return false
	}
	const side = 25600
	const halo = 10000
	x, y := b.X-observer.X*side, b.Y-observer.Y*side
	return x >= -halo && x < side+halo && y >= -halo && y < side+halo
}
func (a *regionActor) delta(c *pbi.RegionCursor) *pbi.RegionDelta {
	j := &a.log
	if j.generation == "" {
		j.generation = rand.Text()
	}
	observer := point{X: c.X, Y: c.Y}
	d := &pbi.RegionDelta{Cursor: &pbi.RegionCursor{X: c.X, Y: c.Y, Generation: j.generation, Version: j.version}}
	if c.Generation != j.generation || c.Version > j.version || j.version-c.Version > uint64(len(j.changes)) {
		d.Full = true
		for _, b := range a.bodies {
			if visible(b, observer) {
				d.Changed = append(d.Changed, b)
			}
		}
		return d
	}
	latest := make(map[world.ID]*pbi.SpatialBody)
	for n := c.Version; n < j.version; n++ {
		v := j.changes[n%historySize]
		if visible(v.after, observer) {
			latest[identity(v.after)] = v.after
		} else if visible(v.before, observer) {
			latest[identity(v.before)] = nil
		}
	}
	for id, b := range latest {
		if b == nil {
			d.Removed = append(d.Removed, &pbi.SpatialBody{Uid: id.Number, Npc: id.NPC})
		} else {
			d.Changed = append(d.Changed, b)
		}
	}
	return d
}

type mirror struct {
	cursor *pbi.RegionCursor
	bodies map[world.ID]*pbi.SpatialBody
}

func (m *mirror) merge(d *pbi.RegionDelta) bool {
	if d == nil || d.Cursor == nil {
		return false
	}
	if m.cursor != nil && m.cursor.Generation == d.Cursor.Generation && d.Cursor.Version < m.cursor.Version {
		return false
	}
	if d.Full {
		m.bodies = make(map[world.ID]*pbi.SpatialBody)
	} else if m.cursor == nil || m.cursor.Generation != d.Cursor.Generation {
		return false
	}
	for _, b := range d.Removed {
		delete(m.bodies, identity(b))
	}
	for _, b := range d.Changed {
		m.bodies[identity(b)] = b
	}
	m.cursor = d.Cursor
	return true
}
