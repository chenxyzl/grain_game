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
	if s.ghosts[id] {
		s.grid.Remove(p.Entity)
		if s.soa != nil {
			s.soa.Remove(id)
		}
		delete(s.players, id)
		delete(s.ghosts, id)
		return
	}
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
func (s *Scene) put(b *pbi.SpatialBody) {
	if b == nil {
		return
	}
	id := identity(b)
	if s.ghosts[id] {
		// Promote from read-only ghost to authoritative entity cleanly.
		s.drop(id)
	}
	p := s.players[id]
	if p == nil {
		p = &avatar{Entity: world.Entity{ID: id}}
		s.players[id] = p
	}
	p.speed = b.Speed
	p.revision = b.Revision
	p.credit = b.Credit
	p.last = time.Unix(0, b.Updated)
	p.weaponModel = b.WeaponModel
	p.faction = b.Faction
	p.hp = b.Hp
	p.maxHP = b.MaxHp
	p.mountID = b.MountId
	p.z = b.Z
	p.yaw = b.Yaw
	p.actionMask = b.ActionMask
	p.defenseMask = b.DefenseMask
	p.poise = b.Poise
	p.maxPoise = b.MaxPoise
	p.stamina = b.Stamina
	p.maxStamina = b.MaxStamina
	s.place(p, point{X: b.X, Y: b.Y})
	p.Epoch = b.Epoch
	if s.soa != nil {
		var flags world.EntityFlags
		if id.NPC {
			flags |= world.EntityFlagNPC
		}
		s.soa.Upsert(id, b.X, b.Y, 0, 0, p.hp, p.maxHP, p.speed, p.Epoch, flags)
	}
}

// putGhost inserts or updates a read-only remote ghost entity in the spatial grid so local
// players can see and collide with border neighbors without affecting local cell admission counts.
func (s *Scene) putGhost(b *pbi.SpatialBody) {
	if b == nil {
		return
	}
	id := identity(b)
	if existing, ok := s.players[id]; ok && !s.ghosts[id] {
		// Never overwrite a local authoritative entity with a remote ghost.
		return
	} else if ok {
		s.grid.Remove(existing.Entity)
	}
	if s.ghosts == nil {
		s.ghosts = make(map[world.ID]bool)
	}
	p := &avatar{
		Entity:      world.Entity{ID: id},
		revision:    b.Revision,
		speed:       b.Speed,
		last:        time.Unix(0, b.Updated),
		credit:      b.Credit,
		weaponModel: b.WeaponModel,
		faction:     b.Faction,
		hp:          b.Hp,
		maxHP:       b.MaxHp,
		mountID:     b.MountId,
		z:           b.Z,
		yaw:         b.Yaw,
		actionMask:  b.ActionMask,
		defenseMask: b.DefenseMask,
		poise:       b.Poise,
		maxPoise:    b.MaxPoise,
		stamina:     b.Stamina,
		maxStamina:  b.MaxStamina,
	}
	s.grid.Place(&p.Entity, point{X: b.X, Y: b.Y})
	p.Epoch = b.Epoch
	if s.soa != nil {
		flags := world.EntityFlagGhost
		if id.NPC {
			flags |= world.EntityFlagNPC
		}
		s.soa.Upsert(id, b.X, b.Y, 0, 0, b.Hp, b.MaxHp, b.Speed, b.Epoch, flags)
	}
	s.players[id] = p
	s.ghosts[id] = true
}

// dropGhost removes a read-only remote ghost entity from the spatial grid without touching authoritative bodies.
func (s *Scene) dropGhost(id world.ID) {
	if !s.ghosts[id] {
		return
	}
	s.drop(id)
}

// spatial 懒加载并维护 Region 本地空间网格索引，并每秒顺带清理超过租约时间未活跃的权威/幽灵实体。
func (a *regionActor) spatial(now time.Time) *Scene {
	if a.index == nil {
		a.index = New()
		a.index.capacity = a.capacity
		a.index.policy = a.policy
		for _, b := range a.bodies {
			a.index.put(b)
		}
		for _, g := range a.remoteGhosts {
			if g != nil && g.body != nil {
				a.index.putGhost(g.body)
			}
		}
	}
	if !now.Before(a.sweep) {
		a.sweep = now.Add(time.Second)
		for id, b := range a.bodies {
			if now.Sub(time.Unix(0, b.Updated)) >= lease {
				a.index.drop(id)
				a.log.record(b, nil)
				delete(a.bodies, id)
				a.revokeEntityGhosts(id)
			}
		}
		a.sweepRemoteGhosts(now)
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
