package combat

import (
	"math"
	"slices"
	"time"

	"grain_game/apps/shared/world"
)

// TargetFilter 定义目标选择过滤条件（含默认 AOE 上限 10 人与 FF14 看眼朝向判定 Gaze）。
type TargetFilter struct {
	Relation                  TargetFilterRelation
	MaxTargets                int // <=0 时自动使用 DefaultAOEMaxTargets (10)
	SortBy                    TargetSortOrder
	IncludeSelf               bool
	RequireTags               []GameplayTag
	ExcludeTags               []GameplayTag
	RequireTargetFacingSource bool // FF14 Gaze 看眼判定：仅目标面向施法者 ±90° 时命中，背对躲避
}

// DeliveryDef 描述技能的投送载体配置（单目标 / 圆扇矩 AOE / 弹道 / 法阵 / 弹射链 / 路障）。
type DeliveryDef struct {
	Type              DeliveryType
	RadiusCm          int32         // Circle / Sector 半径 或 Projectile 命中半径 或 Obstacle 碰撞半径
	HalfAngleDeg      float64       // Sector 半角（度）
	LengthCm          int32         // Rect 长度 或 Projectile 最大射程
	WidthCm           int32         // Rect 宽度
	SpeedCmPerSec     int32         // Projectile 飞行速度
	PierceCount       int           // Projectile 最大穿透人数（0 = 命中即毁）
	Interceptable     bool          // Projectile 可被风墙/斩矢拦截或斗转星移反弹
	ProjectileTags    []GameplayTag // 弹道分类标签
	Duration          time.Duration // GroundZone / Obstacle 持续时长
	TickPeriod        time.Duration // GroundZone 周期触发间隔
	FieldTags         []GameplayTag // GroundZone 领域标签（field.fire / field.smoke / zone.corrupt）
	FinisherTag       GameplayTag   // GW2 终结技标签（finisher.projectile / finisher.blast / finisher.whirl）
	MaxJumps          int           // Chain 最大弹射次数
	JumpRangeCm       int32         // Chain 每次弹射搜索半径
	SplitDamage       bool          // 集合分摊：总伤害由命中人数均分
	ObstacleMaxHP     int32         // DeliveryObstacle 动态实体墙耐久
	Filter            TargetFilter
}

// TetherDef 定义 FF14 风格双端连线效果（拉远扯断 + T 穿线抢断接管）。
type TetherDef struct {
	TetherID           string
	BreakDistanceCm    int32 // 两端距离 >= BreakDistanceCm 时拉断
	Duration           time.Duration
	Interceptable      bool // 队友步行穿过连线线段时抢断接管锚点
	InterceptRadiusCm  int32
	OnBreakEffects     []EffectDef
	OnHoldExpireEffect []EffectDef
}

// SpatialProjectile 代表在世界空间飞行的权威弹道（支持拦截摧毁、斗转星移反弹与火圈附魔联携）。
type SpatialProjectile struct {
	ID              uint64
	OwnerID         world.ID
	Faction         uint32
	Pos             world.Point
	VelX            float64
	VelY            float64
	RemainingDistCm float64
	HitRadiusCm     int32
	PierceLeft      int
	Interceptable   bool
	FinisherTag     GameplayTag
	Tags            []GameplayTag
	Filter          TargetFilter
	HitEffects      []EffectDef
	HitSet          map[world.ID]bool
	AppliedZoneIDs  map[uint64]bool // 防止穿过同一火圈重复附魔
	ExpiresAt       time.Time
	TransferVersion uint64
}

// GroundZone 代表持久地面法阵/陷阱（支持周期结算、GW2 领域联携与仁王残心 ZonePurge 净化）。
type GroundZone struct {
	ID          uint64
	OwnerID     world.ID
	Faction     uint32
	Center      world.Point
	RadiusCm    int32
	FieldTags   []GameplayTag
	Filter      TargetFilter
	Effects     []EffectDef
	TickPeriod  time.Duration
	NextTickAt  time.Time
	ExpiresAt   time.Time
	AuraInstID  uint64               // 可选挂载的固定地面光环
	ReactionICD map[string]time.Time // GW2 Zone × Delivery 反应冷却
}

// DynamicObstacle 代表可被打破的限时实体墙（冰墙/盾墙，参与移动/弹道/LOS 阻挡）。
type DynamicObstacle struct {
	ID        uint64
	OwnerID   world.ID
	Center    world.Point
	RadiusCm  int32
	HP        int32
	MaxHP     int32
	ExpiresAt time.Time
}

// TetherInstance 代表连接两个单位的实时双端连线实例。
type TetherInstance struct {
	ID        uint64
	SourceID  world.ID
	TargetID  world.ID
	Def       TetherDef
	ExpiresAt time.Time
}

// DeliveryOutcome 汇报一次空间投送（AOE/Chain/Projectile/Zone/Obstacle）的执行结果。
type DeliveryOutcome struct {
	HitTargets    []world.ID
	TotalDamage   int32
	ProjectileID  uint64
	ZoneID        uint64
	ObstacleID    uint64
	ReactionsFire int
}

// SelectTargets 按形状、阵营关系、标签、Gaze 看眼朝向与默认 10 人上限筛选确定性目标列表。
func (c *Engine) SelectTargets(casterID world.ID, origin world.Point, aimYaw float64, def DeliveryDef) []*Unit {
	caster := c.units[casterID]
	var casterFaction uint32
	if caster != nil {
		casterFaction = caster.Faction
	}
	maxT := def.Filter.MaxTargets
	if maxT <= 0 {
		maxT = DefaultAOEMaxTargets
	}

	type candidate struct {
		unit *Unit
		dist float64
	}
	cands := make([]candidate, 0, maxT)

	for _, u := range c.units {
		if u == nil || u.Dead {
			continue
		}
		if u.ID == casterID && !def.Filter.IncludeSelf && def.Filter.Relation != FilterSelf {
			continue
		}
		if def.Filter.Relation == FilterSelf && u.ID != casterID {
			continue
		}
		if !c.matchesRelation(caster, casterFaction, u, def.Filter.Relation) {
			continue
		}
		if def.Filter.Relation == FilterEnemy && c.isUnitInSafeZone(u) {
			continue
		}
		if u.ID != casterID && def.Filter.Relation == FilterEnemy && u.State.HasDefense(DefenseUntargetable) {
			continue
		}
		if len(def.Filter.RequireTags) > 0 && !u.Tags.HasAny(def.Filter.RequireTags) {
			continue
		}
		if len(def.Filter.ExcludeTags) > 0 && u.Tags.HasAny(def.Filter.ExcludeTags) {
			continue
		}
		if def.Filter.RequireTargetFacingSource && !isTargetFacingPoint(u, origin) {
			// FF14 Gaze 看眼判定：目标背对施法者，无伤躲避！
			continue
		}
		dist, inside := pointInDeliveryShape(origin, aimYaw, u.Pos, def)
		if !inside {
			continue
		}
		cands = append(cands, candidate{unit: u, dist: dist})
	}

	slices.SortFunc(cands, func(a, b candidate) int {
		switch def.Filter.SortBy {
		case SortLowestHP:
			if a.unit.Stats.CurrentHP != b.unit.Stats.CurrentHP {
				if a.unit.Stats.CurrentHP < b.unit.Stats.CurrentHP {
					return -1
				}
				return 1
			}
		case SortHighestThreat:
			ta := c.UnitThreat(casterID, a.unit.ID)
			tb := c.UnitThreat(casterID, b.unit.ID)
			if ta != tb {
				if ta > tb {
					return -1
				}
				return 1
			}
		}
		if a.dist < b.dist {
			return -1
		}
		if a.dist > b.dist {
			return 1
		}
		if a.unit.ID.Number < b.unit.ID.Number {
			return -1
		}
		if a.unit.ID.Number > b.unit.ID.Number {
			return 1
		}
		return 0
	})

	if len(cands) > maxT {
		cands = cands[:maxT]
	}
	out := make([]*Unit, len(cands))
	for i := range cands {
		out[i] = cands[i].unit
	}
	return out
}

func (c *Engine) matchesRelation(caster *Unit, casterFaction uint32, target *Unit, rel TargetFilterRelation) bool {
	if target == nil {
		return false
	}
	switch rel {
	case FilterAny:
		return true
	case FilterSelf:
		return caster != nil && target.ID == caster.ID
	case FilterParty:
		if caster == nil {
			return false
		}
		if target.ID == caster.ID {
			return true
		}
		return c.arePartyMembers(caster.ID, target.ID)
	case FilterFriendly:
		if caster != nil && target.ID == caster.ID {
			return true
		}
		return casterFaction != 0 && target.Faction == casterFaction
	default: // FilterEnemy
		if caster != nil && target.ID == caster.ID {
			return false
		}
		if casterFaction != 0 && target.Faction != 0 && casterFaction == target.Faction {
			return false
		}
		return true
	}
}

func isTargetFacingPoint(target *Unit, sourcePos world.Point) bool {
	if target == nil {
		return false
	}
	dx := float64(sourcePos.X - target.Pos.X)
	dy := float64(sourcePos.Y - target.Pos.Y)
	l := math.Hypot(dx, dy)
	if l < 1e-6 {
		return true
	}
	dot := (dx/l)*math.Cos(target.Yaw) + (dy/l)*math.Sin(target.Yaw)
	return dot >= DefaultGazeFacingCosThresh
}

func pointInDeliveryShape(origin world.Point, aimYaw float64, pt world.Point, def DeliveryDef) (float64, bool) {
	dx := float64(pt.X - origin.X)
	dy := float64(pt.Y - origin.Y)
	dist := math.Hypot(dx, dy)
	switch def.Type {
	case DeliveryCircleAOE, DeliveryGroundZone:
		return dist, dist <= float64(def.RadiusCm)
	case DeliverySectorAOE:
		if dist > float64(def.RadiusCm) {
			return dist, false
		}
		if dist < 1e-6 {
			return 0, true
		}
		cosHalf := math.Cos(def.HalfAngleDeg * math.Pi / 180.0)
		dot := (dx/dist)*math.Cos(aimYaw) + (dy/dist)*math.Sin(aimYaw)
		return dist, dot >= cosHalf
	case DeliveryRectAOE:
		cosY := math.Cos(aimYaw)
		sinY := math.Sin(aimYaw)
		fwd := dx*cosY + dy*sinY
		side := math.Abs(-dx*sinY + dy*cosY)
		return dist, fwd >= 0 && fwd <= float64(def.LengthCm) && side <= float64(def.WidthCm)/2.0
	default:
		return dist, dist <= float64(def.RadiusCm)
	}
}

// ExecuteDelivery 执行统一投送：支持圆/扇/矩 AOE（含集合分摊 Split 与 GW2 领域联携）、链式弹射、弹道、地面法阵与限时实体墙。
func (c *Engine) ExecuteDelivery(
	casterID world.ID,
	origin world.Point,
	aimYaw float64,
	def DeliveryDef,
	hitEffects []EffectDef,
	now time.Time,
) (DeliveryOutcome, error) {
	caster, ok := c.units[casterID]
	if !ok {
		return DeliveryOutcome{}, ErrUnitNotFound
	}
	if caster.Dead {
		return DeliveryOutcome{}, ErrCasterDead
	}
	if def.Filter.Relation == FilterEnemy && c.isUnitInSafeZone(caster) {
		return DeliveryOutcome{}, ErrSafeZoneNoCombat
	}

	var res DeliveryOutcome
	switch def.Type {
	case DeliveryCircleAOE, DeliverySectorAOE, DeliveryRectAOE:
		// 检测 GW2 风格 Zone × Delivery 领域联携（如爆炸/旋风终结技落入烟雾圈/冰圈）
		extraEffects, areaTriggered := c.evaluateZoneDeliveryReactions(casterID, origin, def.RadiusCm, def.FinisherTag, now)
		res.ReactionsFire += areaTriggered

		targets := c.SelectTargets(casterID, origin, aimYaw, def)
		n := len(targets)
		if n == 0 {
			return res, nil
		}
		combined := hitEffects
		if len(extraEffects) > 0 {
			combined = append(append([]EffectDef(nil), hitEffects...), extraEffects...)
		}
		for _, tgt := range targets {
			res.HitTargets = append(res.HitTargets, tgt.ID)
			for _, ef := range combined {
				eff := ef
				if def.SplitDamage && n > 1 && eff.InstantOp != nil && eff.InstantOp.Kind == InstantOpDamage {
					op := *eff.InstantOp
					op.BaseValue = max(DefaultMinDamage, op.BaseValue/int32(n))
					op.ScaleBps = op.ScaleBps / int32(n)
					eff.InstantOp = &op
				}
				if out, err := c.ApplyEffectDef(casterID, tgt.ID, eff, now); err == nil {
					res.TotalDamage += out.Damage
				}
			}
		}
		return res, nil

	case DeliveryChain:
		maxJumps := def.MaxJumps
		if maxJumps <= 0 {
			maxJumps = DefaultChainMaxJumps
		}
		jumpRad := def.JumpRangeCm
		if jumpRad <= 0 {
			jumpRad = DefaultChainJumpRangeCm
		}
		visited := make(map[world.ID]bool, maxJumps)
		curOrigin := origin
		for range maxJumps {
			subDef := DeliveryDef{
				Type:     DeliveryCircleAOE,
				RadiusCm: jumpRad,
				Filter: TargetFilter{
					Relation:    def.Filter.Relation,
					MaxTargets:  DefaultAOEMaxTargets,
					SortBy:      SortNearest,
					RequireTags: def.Filter.RequireTags,
					ExcludeTags: def.Filter.ExcludeTags,
				},
			}
			cands := c.SelectTargets(casterID, curOrigin, aimYaw, subDef)
			var next *Unit
			for _, u := range cands {
				if !visited[u.ID] {
					next = u
					break
				}
			}
			if next == nil {
				break
			}
			visited[next.ID] = true
			res.HitTargets = append(res.HitTargets, next.ID)
			for _, ef := range hitEffects {
				if out, err := c.ApplyEffectDef(casterID, next.ID, ef, now); err == nil {
					res.TotalDamage += out.Damage
				}
			}
			curOrigin = next.Pos
		}
		return res, nil

	case DeliveryProjectile:
		c.nextSpatialID++
		hitRad := def.RadiusCm
		if hitRad <= 0 {
			hitRad = DefaultProjectileHitRadCm
		}
		spd := float64(def.SpeedCmPerSec)
		if spd <= 0 {
			spd = DefaultProjectileSpeedCmSec
		}
		dist := float64(def.LengthCm)
		if dist <= 0 {
			dist = DefaultProjectileRangeCm
		}
		dur := def.Duration
		if dur <= 0 {
			dur = time.Duration(dist/spd*float64(time.Second)) + DefaultProjectileExpireSlack
		}
		proj := &SpatialProjectile{
			ID:              c.nextSpatialID,
			OwnerID:         casterID,
			Faction:         caster.Faction,
			Pos:             origin,
			VelX:            math.Cos(aimYaw) * spd,
			VelY:            math.Sin(aimYaw) * spd,
			RemainingDistCm: dist,
			HitRadiusCm:     hitRad,
			PierceLeft:      def.PierceCount,
			Interceptable:   def.Interceptable,
			FinisherTag:     def.FinisherTag,
			Tags:            append([]GameplayTag(nil), def.ProjectileTags...),
			Filter:          def.Filter,
			HitEffects:      append([]EffectDef(nil), hitEffects...),
			HitSet:          make(map[world.ID]bool),
			AppliedZoneIDs:  make(map[uint64]bool),
			ExpiresAt:       now.Add(dur),
		}
		c.projectiles = append(c.projectiles, proj)
		res.ProjectileID = proj.ID
		return res, nil

	case DeliveryGroundZone:
		c.nextSpatialID++
		dur := def.Duration
		if dur <= 0 {
			dur = DefaultZoneDuration
		}
		tp := def.TickPeriod
		if tp <= 0 && len(hitEffects) > 0 {
			tp = DefaultZoneTickPeriod
		}
		zone := &GroundZone{
			ID:         c.nextSpatialID,
			OwnerID:    casterID,
			Faction:    caster.Faction,
			Center:     origin,
			RadiusCm:   def.RadiusCm,
			FieldTags:  append([]GameplayTag(nil), def.FieldTags...),
			Filter:     def.Filter,
			Effects:    append([]EffectDef(nil), hitEffects...),
			TickPeriod: tp,
			ExpiresAt:  now.Add(dur),
		}
		if tp > 0 {
			zone.NextTickAt = now
		}
		c.zones = append(c.zones, zone)
		res.ZoneID = zone.ID
		return res, nil

	case DeliveryObstacle:
		c.nextSpatialID++
		rad := def.RadiusCm
		if rad <= 0 {
			rad = DefaultObstacleBlockRadCm
		}
		hp := def.ObstacleMaxHP
		if hp <= 0 {
			hp = DefaultObstacleMaxHP
		}
		dur := def.Duration
		if dur <= 0 {
			dur = DefaultObstacleDuration
		}
		obs := &DynamicObstacle{
			ID:        c.nextSpatialID,
			OwnerID:   casterID,
			Center:    origin,
			RadiusCm:  rad,
			HP:        hp,
			MaxHP:     hp,
			ExpiresAt: now.Add(dur),
		}
		c.obstacles = append(c.obstacles, obs)
		res.ObstacleID = obs.ID
		return res, nil
	}

	return res, nil
}

// InterceptProjectiles 摧毁或反弹（斗转星移）指定圆形范围内所有可拦截的敌方弹道。
func (c *Engine) InterceptProjectiles(actorID world.ID, center world.Point, radiusCm int32, reflect bool, now time.Time) int {
	actor := c.units[actorID]
	var actorFaction uint32
	if actor != nil {
		actorFaction = actor.Faction
	}
	affected := 0
	kept := c.projectiles[:0]
	for _, p := range c.projectiles {
		if p == nil || !p.Interceptable {
			kept = append(kept, p)
			continue
		}
		if p.OwnerID == actorID || (actorFaction != 0 && p.Faction == actorFaction) {
			kept = append(kept, p)
			continue
		}
		if math.Hypot(float64(p.Pos.X-center.X), float64(p.Pos.Y-center.Y)) > float64(radiusCm) {
			kept = append(kept, p)
			continue
		}
		affected++
		if reflect {
			// 斗转星移：改写归属并反向弹回原施法者！
			p.OwnerID = actorID
			p.Faction = actorFaction
			p.VelX = -p.VelX
			p.VelY = -p.VelY
			clear(p.HitSet)
			p.RemainingDistCm = max(p.RemainingDistCm, DefaultReflectMinRangeCm)
			if p.ExpiresAt.Before(now.Add(DefaultReflectMinDuration)) {
				p.ExpiresAt = now.Add(DefaultReflectMinDuration)
			}
			kept = append(kept, p)
		}
		// reflect == false（风墙/斩矢）：直接从切片移除摧毁
	}
	c.projectiles = kept
	return affected
}

// PurgeGroundZones 净化指定范围内携带 tag（如 zone.corrupt 常世污染）的地面法阵。
func (c *Engine) PurgeGroundZones(center world.Point, radiusCm int32, tag GameplayTag) int {
	purged := 0
	kept := c.zones[:0]
	for _, z := range c.zones {
		if z == nil {
			continue
		}
		matched := false
		for _, ft := range z.FieldTags {
			if ft.Matches(tag) {
				matched = true
				break
			}
		}
		if matched && math.Hypot(float64(z.Center.X-center.X), float64(z.Center.Y-center.Y)) <= float64(radiusCm+z.RadiusCm) {
			purged++
			if z.AuraInstID != 0 {
				c.RemoveAura(z.AuraInstID, c.lastTickAt)
			}
			continue
		}
		kept = append(kept, z)
	}
	c.zones = kept
	return purged
}

// DamageObstacle 攻击动态实体墙（冰墙/盾墙），HP 归零立即销毁。
func (c *Engine) DamageObstacle(obstacleID uint64, dmg int32) (destroyed bool) {
	if dmg <= 0 {
		return false
	}
	for i, obs := range c.obstacles {
		if obs != nil && obs.ID == obstacleID {
			obs.HP -= dmg
			if obs.HP <= 0 {
				c.obstacles = append(c.obstacles[:i], c.obstacles[i+1:]...)
				return true
			}
			return false
		}
	}
	return false
}

// CreateTether 建立 FF14 风格双端连线（拉远扯断 + T 穿线抢断接管）。
func (c *Engine) CreateTether(sourceID, targetID world.ID, def TetherDef, now time.Time) uint64 {
	if def.Duration <= 0 {
		def.Duration = DefaultTetherDuration
	}
	if def.InterceptRadiusCm <= 0 {
		def.InterceptRadiusCm = DefaultTetherInterceptCm
	}
	c.nextSpatialID++
	c.tethers = append(c.tethers, &TetherInstance{
		ID:        c.nextSpatialID,
		SourceID:  sourceID,
		TargetID:  targetID,
		Def:       def,
		ExpiresAt: now.Add(def.Duration),
	})
	return c.nextSpatialID
}

// isDynamicObstacleBlocking 检测线段是否被任意活跃动态实体墙（冰墙/盾墙）阻挡。
func (c *Engine) isDynamicObstacleBlocking(from, to world.Point) bool {
	for _, obs := range c.obstacles {
		if obs == nil || obs.HP <= 0 {
			continue
		}
		if pointToSegmentDist(obs.Center, from, to) <= float64(obs.RadiusCm) {
			return true
		}
	}
	return false
}

func pointToSegmentDist(p, a, b world.Point) float64 {
	dx := float64(b.X - a.X)
	dy := float64(b.Y - a.Y)
	d2 := dx*dx + dy*dy
	t := 0.0
	if d2 > 0 {
		t = max(0, min(1, (float64(p.X-a.X)*dx+float64(p.Y-a.Y)*dy)/d2))
	}
	cx := float64(a.X) + t*dx
	cy := float64(a.Y) + t*dy
	return math.Hypot(float64(p.X)-cx, float64(p.Y)-cy)
}

func (c *Engine) tickSpatialEntities(dt time.Duration, now time.Time) {
	// 1. 清理过期动态实体墙
	if len(c.obstacles) > 0 {
		kept := c.obstacles[:0]
		for _, obs := range c.obstacles {
			if obs != nil && obs.HP > 0 && (obs.ExpiresAt.IsZero() || now.Before(obs.ExpiresAt)) {
				kept = append(kept, obs)
			}
		}
		c.obstacles = kept
	}

	// 2. 推进地面法阵（周期触发与过期）
	if len(c.zones) > 0 {
		kept := c.zones[:0]
		for _, z := range c.zones {
			if z == nil || (!z.ExpiresAt.IsZero() && !now.Before(z.ExpiresAt)) {
				if z != nil && z.AuraInstID != 0 {
					c.RemoveAura(z.AuraInstID, now)
				}
				continue
			}
			if z.TickPeriod > 0 && len(z.Effects) > 0 && !now.Before(z.NextTickAt) {
				targets := c.SelectTargets(z.OwnerID, z.Center, 0, DeliveryDef{
					Type:     DeliveryCircleAOE,
					RadiusCm: z.RadiusCm,
					Filter:   z.Filter,
				})
				for _, tgt := range targets {
					for _, ef := range z.Effects {
						_, _ = c.ApplyEffectDef(z.OwnerID, tgt.ID, ef, now)
					}
				}
				z.NextTickAt = z.NextTickAt.Add(z.TickPeriod)
			}
			kept = append(kept, z)
		}
		c.zones = kept
	}

	// 3. 推进弹道（移动、穿过火圈/领域触发 GW2 附魔、撞墙销毁、命中目标）
	if len(c.projectiles) > 0 && dt > 0 {
		dtSec := dt.Seconds()
		kept := c.projectiles[:0]
		for _, p := range c.projectiles {
			if p == nil || (!p.ExpiresAt.IsZero() && !now.Before(p.ExpiresAt)) || p.RemainingDistCm <= 0 {
				continue
			}
			dx := p.VelX * dtSec
			dy := p.VelY * dtSec
			stepLen := math.Hypot(dx, dy)
			nextPos := world.Point{
				X: p.Pos.X + int32(math.Round(dx)),
				Y: p.Pos.Y + int32(math.Round(dy)),
			}
			// 撞动态墙体或静态墙销毁
			if c.isSegmentWallBlocked(p.Pos, nextPos) {
				continue
			}
			// 检查是否穿过带 FieldTag 的地面法阵 → 触发 GW2 Zone × Delivery 附魔联携！
			if p.FinisherTag != "" {
				for _, z := range c.zones {
					if z == nil || p.AppliedZoneIDs[z.ID] {
						continue
					}
					if pointToSegmentDist(z.Center, p.Pos, nextPos) <= float64(z.RadiusCm) {
						extra := c.matchZoneDeliveryForZone(z, p.FinisherTag, p.OwnerID, now)
						if len(extra) > 0 {
							p.HitEffects = append(p.HitEffects, extra...)
							p.AppliedZoneIDs[z.ID] = true
						}
					}
				}
			}
			// 沿线段检测命中单位
			destroyed := false
			owner := c.units[p.OwnerID]
			for _, u := range c.units {
				if u == nil || u.Dead || p.HitSet[u.ID] {
					continue
				}
				if !c.matchesRelation(owner, p.Faction, u, p.Filter.Relation) {
					continue
				}
				if p.Filter.Relation == FilterEnemy && c.isUnitInSafeZone(u) {
					continue
				}
				if u.State.HasDefense(DefenseUntargetable) {
					continue
				}
				if pointToSegmentDist(u.Pos, p.Pos, nextPos) <= float64(p.HitRadiusCm) {
					p.HitSet[u.ID] = true
					for _, ef := range p.HitEffects {
						_, _ = c.ApplyEffectDef(p.OwnerID, u.ID, ef, now)
					}
					if p.PierceLeft <= 0 {
						destroyed = true
						break
					}
					p.PierceLeft--
				}
			}
			if destroyed {
				continue
			}
			p.Pos = nextPos
			p.RemainingDistCm -= stepLen
			if p.RemainingDistCm > 0 {
				kept = append(kept, p)
			}
		}
		c.projectiles = kept
	}

	// 4. 推进 FF14 双端连线（拉远扯断 + 队友穿线抢断接管 + 到期结算）
	if len(c.tethers) > 0 {
		kept := c.tethers[:0]
		for _, t := range c.tethers {
			if t == nil {
				continue
			}
			src := c.units[t.SourceID]
			tgt := c.units[t.TargetID]
			if src == nil || tgt == nil || src.Dead || tgt.Dead {
				continue
			}
			// 1. 优先检查拉远扯断（避免拉断瞬间被身后原队友反抢回去）
			dist := math.Hypot(float64(tgt.Pos.X-src.Pos.X), float64(tgt.Pos.Y-src.Pos.Y))
			if t.Def.BreakDistanceCm > 0 && dist >= float64(t.Def.BreakDistanceCm) {
				for _, ef := range t.Def.OnBreakEffects {
					_, _ = c.ApplyEffectDef(t.SourceID, t.TargetID, ef, now)
				}
				continue
			}
			// 2. 检查队友穿线抢断接管（Interceptable）
			if t.Def.Interceptable {
				for _, cand := range c.units {
					if cand == nil || cand.Dead || cand.ID == t.SourceID || cand.ID == t.TargetID {
						continue
					}
					if tgt.Faction != 0 && cand.Faction != tgt.Faction {
						continue
					}
					if pointToSegmentDist(cand.Pos, src.Pos, tgt.Pos) <= float64(t.Def.InterceptRadiusCm) {
						t.TargetID = cand.ID
						tgt = cand
						break
					}
				}
			}
			// 到期仍未扯断 → 触发到期惩罚/结算
			if !t.ExpiresAt.IsZero() && !now.Before(t.ExpiresAt) {
				for _, ef := range t.Def.OnHoldExpireEffect {
					_, _ = c.ApplyEffectDef(t.SourceID, t.TargetID, ef, now)
				}
				continue
			}
			kept = append(kept, t)
		}
		c.tethers = kept
	}
}

// evaluateZoneDeliveryReactions 评估 AOE 终结技（如 Blast/Whirl）与地面领域（火圈/烟雾圈/冰圈）的 GW2 联携反应。
func (c *Engine) evaluateZoneDeliveryReactions(casterID world.ID, origin world.Point, radiusCm int32, finisherTag GameplayTag, now time.Time) (appendHit []EffectDef, count int) {
	if finisherTag == "" || len(c.zones) == 0 || len(c.reactions) == 0 {
		return nil, 0
	}
	for _, z := range c.zones {
		if z == nil {
			continue
		}
		if math.Hypot(float64(z.Center.X-origin.X), float64(z.Center.Y-origin.Y)) > float64(z.RadiusCm+radiusCm) {
			continue
		}
		extra := c.matchZoneDeliveryForZone(z, finisherTag, casterID, now)
		if len(extra) > 0 {
			appendHit = append(appendHit, extra...)
			count++
		}
	}
	return appendHit, count
}

func (c *Engine) matchZoneDeliveryForZone(z *GroundZone, finisherTag GameplayTag, casterID world.ID, now time.Time) []EffectDef {
	var appended []EffectDef
	for _, rx := range c.reactions {
		if rx.TriggerType != ReactionTriggerZoneDelivery {
			continue
		}
		if rx.DeliveryFinisherTag == "" || !finisherTag.Matches(rx.DeliveryFinisherTag) {
			continue
		}
		fieldMatched := false
		for _, ft := range z.FieldTags {
			if ft.Matches(rx.ZoneFieldTag) {
				fieldMatched = true
				break
			}
		}
		if !fieldMatched {
			continue
		}
		if rx.ICD > 0 && z.ReactionICD != nil {
			if readyAt, ok := z.ReactionICD[rx.ReactionID]; ok && now.Before(readyAt) {
				continue
			}
		}
		if rx.ICD > 0 {
			if z.ReactionICD == nil {
				z.ReactionICD = make(map[string]time.Time)
			}
			z.ReactionICD[rx.ReactionID] = now.Add(rx.ICD)
		}
		if len(rx.AppendHitEffects) > 0 {
			appended = append(appended, rx.AppendHitEffects...)
		}
		// 若配置了区域群体结果效果（如烟雾圈 × 爆发终结技 → 全队群体隐身），直接对圈内友军施加
		if rx.ResultEffect != nil || rx.ResultEffectID != "" {
			var resEff EffectDef
			hasRes := false
			if rx.ResultEffect != nil {
				resEff = *rx.ResultEffect
				hasRes = true
			} else if ef, ok := c.effects[rx.ResultEffectID]; ok {
				resEff = ef
				hasRes = true
			}
			if hasRes {
				targets := c.SelectTargets(casterID, z.Center, 0, DeliveryDef{
					Type:     DeliveryCircleAOE,
					RadiusCm: z.RadiusCm,
					Filter:   TargetFilter{Relation: FilterFriendly, IncludeSelf: true, MaxTargets: DefaultAOEMaxTargets},
				})
				for _, tgt := range targets {
					_, _ = c.ApplyEffectDef(casterID, tgt.ID, resEff, now)
				}
			}
		}
	}
	return appended
}
