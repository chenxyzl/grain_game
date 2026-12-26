package scene

import "grain_game/apps/shared/world"

type occupancy struct {
	count  int
	closed bool
}

func (s *Scene) change(cell point, delta int) {
	adjust(s.cells, cell, delta, s.capAt(point{X: cell.X * 3200, Y: cell.Y * 3200}))
}
// place 更新实体在格子与重叠密度盘中的人数计数（NPC 不占用玩家限入名额）并刷新空间网格位置。
func (s *Scene) place(p *avatar, to point) {
	if !p.ID.NPC {
		if p.Epoch != 0 {
			disks(p.Position, func(c point) {
				if !inside(to, c) {
					adjust(s.hot, c, -1, s.capAt(c))
				}
			})
		}
		disks(to, func(c point) {
			if p.Epoch == 0 || !inside(p.Position, c) {
				adjust(s.hot, c, 1, s.capAt(c))
			}
		})
		if p.Epoch == 0 {
			s.change(to.Cell(), 1)
		} else if p.Position.Cell() != to.Cell() {
			s.change(p.Position.Cell(), -1)
			s.change(to.Cell(), 1)
		}
	}
	s.grid.Place(&p.Entity, to)
	if s.soa != nil {
		var flags world.EntityFlags
		if p.ID.NPC {
			flags |= world.EntityFlagNPC
		}
		s.soa.Upsert(p.ID, to.X, to.Y, 0, 0, p.hp, p.maxHP, p.speed, p.Epoch, flags)
	}
}
// spawn 在原点及周围 8 个邻接格内按 1 米步长搜寻首个未封锁且无碰撞的出生空位（玩家出生安全兜底）。
func (s *Scene) spawn(id world.ID) *avatar {
	// Spread overflow to the eight adjacent cells.
	for _, offset := range []point{{}, {X: 3200}, {Y: 3200}, {X: 3200, Y: 3200}, {X: -3200}, {Y: -3200}, {X: -3200, Y: -3200}, {X: 3200, Y: -3200}, {X: -3200, Y: 3200}} {
		if !id.NPC && s.cells[offset.Cell()].closed {
			continue
		}
		for i := range 1024 {
			at := point{X: offset.X + int32(i%32)*100, Y: offset.Y + int32(i/32)*100}
			if (id.NPC || !s.heated(at)) && s.free(id, at, at) {
				p := &avatar{Entity: world.Entity{ID: id}}
				s.place(p, at)
				s.players[id] = p
				return p
			}
		}
	}
	return nil
}
