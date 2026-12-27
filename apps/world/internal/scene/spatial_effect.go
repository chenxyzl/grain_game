package scene

import (
	"errors"
	"math"
	"time"

	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/world"
)

var (
	errSpatialCrossInstance = errors.New("spatial effect instance mismatch")
	errSpatialCancelled     = errors.New("spatial effect cancelled")
	errSpatialStaleHandoff  = errors.New("stale spatial effect handoff version")
)

// RegionProjectile 代表由单一 RegionActor 权威推进的跨区飞行弹道。
// 跨区交接携带 TransferVersion（防重复接收）与 HitSet（防跨节点重复扣血），严格按 InstanceKey 隔离副本。
type RegionProjectile struct {
	ID              string
	InstanceKey     string // "worldID:sceneID" 严格防串副本
	OwnerID         world.ID
	Faction         uint32
	Pos             world.Point
	VelX            float64
	VelY            float64
	HitRadiusCm     int32
	PierceLeft      int
	Interceptable   bool
	FinisherTag     combat.GameplayTag
	TransferVersion uint64
	HitSet          map[world.ID]bool
	ExpiresAt       time.Time
}

// RegionGroundZone 代表由单一 RegionActor 持有的地面法阵（支持 GW2 领域标签与常世净化）。
type RegionGroundZone struct {
	ID          string
	InstanceKey string
	OwnerID     world.ID
	Faction     uint32
	Center      world.Point
	RadiusCm    int32
	FieldTags   []combat.GameplayTag
	ExpiresAt   time.Time
}

// RegionObstacle 代表可被打破的限时实体墙（冰墙/盾墙），直接接入 Scene.free() 阻挡移动与弹道。
type RegionObstacle struct {
	ID          string
	InstanceKey string
	OwnerID     world.ID
	Center      world.Point
	RadiusCm    int32
	HP          int32
	MaxHP       int32
	ExpiresAt   time.Time
}

// RegionSpatialEffectManager 归属单一 RegionActor / Scene 无锁持有，统一管理跨区弹道、地面法阵与限时实体墙。
type RegionSpatialEffectManager struct {
	instanceKey     string
	projectiles     map[string]*RegionProjectile
	handoffVersions map[string]uint64
	cancelled       map[string]bool
	zones           map[string]*RegionGroundZone
	obstacles       map[string]*RegionObstacle
}

func NewRegionSpatialEffectManager(instanceKey string) *RegionSpatialEffectManager {
	return &RegionSpatialEffectManager{
		instanceKey:     instanceKey,
		projectiles:     make(map[string]*RegionProjectile),
		handoffVersions: make(map[string]uint64),
		cancelled:       make(map[string]bool),
		zones:           make(map[string]*RegionGroundZone),
		obstacles:       make(map[string]*RegionObstacle),
	}
}

func (m *RegionSpatialEffectManager) SetInstanceKey(key string) {
	m.instanceKey = key
}

// SpawnProjectile 在本区生成一条权威弹道。
func (m *RegionSpatialEffectManager) SpawnProjectile(p *RegionProjectile) error {
	if p == nil || p.ID == "" {
		return errors.New("invalid projectile")
	}
	if m.instanceKey != "" && p.InstanceKey != "" && p.InstanceKey != m.instanceKey {
		return errSpatialCrossInstance
	}
	if m.cancelled[p.ID] {
		return errSpatialCancelled
	}
	cp := cloneRegionProjectile(p)
	m.projectiles[cp.ID] = cp
	if cp.TransferVersion > m.handoffVersions[cp.ID] {
		m.handoffVersions[cp.ID] = cp.TransferVersion
	}
	return nil
}

// ExportProjectileForHandoff 跨区交接导出：递增 TransferVersion 并在源区原子移交所有权。
func (m *RegionSpatialEffectManager) ExportProjectileForHandoff(id string) (*RegionProjectile, bool) {
	p, ok := m.projectiles[id]
	if !ok || m.cancelled[id] {
		return nil, false
	}
	cp := cloneRegionProjectile(p)
	cp.TransferVersion++
	delete(m.projectiles, id)
	return cp, true
}

// ImportProjectileFromHandoff 目标区接收跨区弹道：严格校验副本隔离、取消墓碑与单调迁移版本防重。
func (m *RegionSpatialEffectManager) ImportProjectileFromHandoff(p *RegionProjectile) error {
	if p == nil || p.ID == "" {
		return errors.New("invalid projectile handoff")
	}
	if m.instanceKey != "" && p.InstanceKey != "" && p.InstanceKey != m.instanceKey {
		return errSpatialCrossInstance
	}
	if m.cancelled[p.ID] {
		return errSpatialCancelled
	}
	if prev, ok := m.handoffVersions[p.ID]; ok && p.TransferVersion <= prev {
		return errSpatialStaleHandoff
	}
	cp := cloneRegionProjectile(p)
	m.projectiles[cp.ID] = cp
	m.handoffVersions[cp.ID] = cp.TransferVersion
	return nil
}

// CancelProjectile 取消弹道并写入墓碑防止延迟重试复活。
func (m *RegionSpatialEffectManager) CancelProjectile(id string) {
	m.cancelled[id] = true
	delete(m.projectiles, id)
}

// RecordProjectileHit 记录命中，返回 true 表示首次命中（跨区 HitSet 保证绝不重复扣血）。
func (m *RegionSpatialEffectManager) RecordProjectileHit(projID string, targetID world.ID) (firstHit bool, destroyed bool) {
	p, ok := m.projectiles[projID]
	if !ok {
		return false, false
	}
	if p.HitSet[targetID] {
		return false, false
	}
	p.HitSet[targetID] = true
	if p.PierceLeft <= 0 {
		delete(m.projectiles, projID)
		return true, true
	}
	p.PierceLeft--
	return true, false
}

// InterceptProjectiles 摧毁或反向反弹指定圆形区域内的可拦截敌方弹道。
func (m *RegionSpatialEffectManager) InterceptProjectiles(actorID world.ID, actorFaction uint32, center world.Point, radiusCm int32, reflect bool, now time.Time) int {
	affected := 0
	for id, p := range m.projectiles {
		if !p.Interceptable {
			continue
		}
		if p.OwnerID == actorID || (actorFaction != 0 && p.Faction == actorFaction) {
			continue
		}
		if math.Hypot(float64(p.Pos.X-center.X), float64(p.Pos.Y-center.Y)) > float64(radiusCm) {
			continue
		}
		affected++
		if reflect {
			p.OwnerID = actorID
			p.Faction = actorFaction
			p.VelX = -p.VelX
			p.VelY = -p.VelY
			clear(p.HitSet)
			if p.ExpiresAt.Before(now.Add(combat.DefaultReflectMinDuration)) {
				p.ExpiresAt = now.Add(combat.DefaultReflectMinDuration)
			}
		} else {
			m.CancelProjectile(id)
		}
	}
	return affected
}

// SpawnZone 在本区创建地面法阵（支持 GW2 领域标签与常世净化）。
func (m *RegionSpatialEffectManager) SpawnZone(z *RegionGroundZone) error {
	if z == nil || z.ID == "" {
		return errors.New("invalid ground zone")
	}
	if m.instanceKey != "" && z.InstanceKey != "" && z.InstanceKey != m.instanceKey {
		return errSpatialCrossInstance
	}
	cp := *z
	cp.FieldTags = append([]combat.GameplayTag(nil), z.FieldTags...)
	m.zones[cp.ID] = &cp
	return nil
}

// PurgeZonesByTag 净化指定范围内携带匹配标签（如 zone.corrupt）的地面法阵。
func (m *RegionSpatialEffectManager) PurgeZonesByTag(center world.Point, radiusCm int32, tag combat.GameplayTag) int {
	purged := 0
	for id, z := range m.zones {
		matched := false
		for _, ft := range z.FieldTags {
			if ft.Matches(tag) {
				matched = true
				break
			}
		}
		if matched && math.Hypot(float64(z.Center.X-center.X), float64(z.Center.Y-center.Y)) <= float64(radiusCm+z.RadiusCm) {
			delete(m.zones, id)
			purged++
		}
	}
	return purged
}

// SpawnObstacle 创建可破坏的限时实体墙（冰墙/盾墙），自动介入 Scene.free() 碰撞阻挡。
func (m *RegionSpatialEffectManager) SpawnObstacle(o *RegionObstacle) error {
	if o == nil || o.ID == "" {
		return errors.New("invalid obstacle")
	}
	if m.instanceKey != "" && o.InstanceKey != "" && o.InstanceKey != m.instanceKey {
		return errSpatialCrossInstance
	}
	cp := *o
	if cp.MaxHP <= 0 {
		cp.MaxHP = combat.DefaultObstacleMaxHP
	}
	if cp.HP <= 0 {
		cp.HP = cp.MaxHP
	}
	m.obstacles[cp.ID] = &cp
	return nil
}

// DamageObstacle 攻击限时实体墙，HP 归零自动移除释放通行。
func (m *RegionSpatialEffectManager) DamageObstacle(id string, dmg int32) (destroyed bool) {
	o, ok := m.obstacles[id]
	if !ok || dmg <= 0 {
		return false
	}
	o.HP -= dmg
	if o.HP <= 0 {
		delete(m.obstacles, id)
		return true
	}
	return false
}

// ObstacleSegmentBlocked 检测移动线段 (a -> b) 是否与任意活跃实体墙碰撞。
func (m *RegionSpatialEffectManager) ObstacleSegmentBlocked(a, b world.Point, entityRadius int32) bool {
	if m == nil || len(m.obstacles) == 0 {
		return false
	}
	dx := float64(b.X - a.X)
	dy := float64(b.Y - a.Y)
	d2 := dx*dx + dy*dy
	for _, o := range m.obstacles {
		if o.HP <= 0 {
			continue
		}
		x := float64(o.Center.X - a.X)
		y := float64(o.Center.Y - a.Y)
		t := 0.0
		if d2 > 0 {
			t = max(0, min(1, (x*dx+y*dy)/d2))
		}
		px := x - t*dx
		py := y - t*dy
		limit := float64(o.RadiusCm + entityRadius)
		if px*px+py*py < limit*limit {
			return true
		}
	}
	return false
}

// TickPrune 清理所有已到期的弹道、地面法阵与限时实体墙。
func (m *RegionSpatialEffectManager) TickPrune(now time.Time) {
	if m == nil {
		return
	}
	for id, p := range m.projectiles {
		if !p.ExpiresAt.IsZero() && !now.Before(p.ExpiresAt) {
			delete(m.projectiles, id)
		}
	}
	for id, z := range m.zones {
		if !z.ExpiresAt.IsZero() && !now.Before(z.ExpiresAt) {
			delete(m.zones, id)
		}
	}
	for id, o := range m.obstacles {
		if o.HP <= 0 || (!o.ExpiresAt.IsZero() && !now.Before(o.ExpiresAt)) {
			delete(m.obstacles, id)
		}
	}
}

func (m *RegionSpatialEffectManager) ActiveProjectile(id string) (*RegionProjectile, bool) {
	p, ok := m.projectiles[id]
	return p, ok
}

func (m *RegionSpatialEffectManager) ActiveZoneCount() int     { return len(m.zones) }
func (m *RegionSpatialEffectManager) ActiveObstacleCount() int { return len(m.obstacles) }

func cloneRegionProjectile(p *RegionProjectile) *RegionProjectile {
	cp := *p
	cp.HitSet = make(map[world.ID]bool, len(p.HitSet))
	for k, v := range p.HitSet {
		cp.HitSet[k] = v
	}
	return &cp
}
