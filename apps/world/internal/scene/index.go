package scene

import (
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"time"
)

func (s *Scene) drop(id world.ID) {
	p := s.players[id]
	if p == nil {
		return
	}
	if !id.NPC {
		s.change(p.Position.Cell(), -1)
		s.density(p.Position, -1)
	}
	s.grid.Remove(p.Entity)
	delete(s.players, id)
}
func (s *Scene) put(b *pbi.SpatialBody) {
	id := identity(b)
	p := s.players[id]
	if p == nil {
		p = &avatar{Entity: world.Entity{ID: id}}
		s.players[id] = p
	}
	s.place(p, point{X: b.X, Y: b.Y})
	p.Epoch = b.Epoch
	p.speed = b.Speed
	p.revision = b.Revision
	p.credit = b.Credit
	p.last = time.Unix(0, b.Updated)
	p.weaponModel = b.WeaponModel
	p.faction = b.Faction
	p.hp = b.Hp
	p.maxHP = b.MaxHp
	p.mountID = b.MountId
}
// spatial 懒加载并维护 Region 本地空间网格索引，并每秒顺带清理超过租约时间未活跃的幽灵/超时实体。
func (a *regionActor) spatial(now time.Time) *Scene {
	if a.index == nil {
		a.index = New()
		a.index.capacity = a.capacity
		a.index.policy = a.policy
		for _, b := range a.bodies {
			a.index.put(b)
		}
	}
	if !now.Before(a.sweep) {
		a.sweep = now.Add(time.Second)
		for id, b := range a.bodies {
			if now.Sub(time.Unix(0, b.Updated)) >= lease {
				a.index.drop(id)
				a.log.record(b, nil)
				delete(a.bodies, id)
			}
		}
	}
	return a.index
}
func (a *regionActor) updateZones(s *Scene, from, to point) {
	var zones []*pbi.SpatialZone
	for _, z := range a.zones {
		k := point{X: z.X, Y: z.Y}
		if z.Disk && (inside(from, k) || inside(to, k)) || !z.Disk && (from.Cell() == k || to.Cell() == k) {
			continue
		}
		zones = append(zones, z)
	}
	for i, p := range []point{from, to} {
		k := p.Cell()
		if (i == 0 || k != from.Cell()) && s.cells[k].closed {
			zones = append(zones, &pbi.SpatialZone{X: k.X, Y: k.Y})
		}
		disks(p, func(c point) {
			if (i == 0 || !inside(from, c)) && s.hot[c].closed {
				zones = append(zones, &pbi.SpatialZone{X: c.X, Y: c.Y, Disk: true})
			}
		})
	}
	a.zones = zones
}
