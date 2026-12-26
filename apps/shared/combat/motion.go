package combat

import (
	"math"
	"time"

	"grain_game/apps/shared/world"
)

// MotionDef 描述一个强制物理运动模板（击飞/击落/击退/倒地/牵引/冲锋/抓取）。
type MotionDef struct {
	Type            MotionType
	Priority        int32
	DirMode         MotionDirMode
	FixedDirX       float64
	FixedDirY       float64
	SpeedCmPerSec   int32
	DistanceCm      int32
	InitVelZCmSec   int32 // 击飞向上初速度（>0）或击落向下速度（<0）
	GravityCmPerSec int32 // 垂直重力加速度（默认 DefaultGravityCmPerSec2）
	OverlapPolicy   MotionOverlapPolicy
	StopOnWall      bool
}

// ActiveMotion 为单位上正在执行的强制运动通道实例。
type ActiveMotion struct {
	EffectInstID  uint64
	SourceID      world.ID
	Def           MotionDef
	Priority      int32
	VelX          float64
	VelY          float64
	VelZ          float64
	RemainingDist float64
	StartedAt     time.Time
	LastSteppedAt time.Time
	ExpiresAt     time.Time
	Center        world.Point // MotionPull 目标吸引中心
}

// MotionTickResult 汇报单帧运动步进结果（位移、撞墙、落地），用于触发 OnWallCollide / OnLand。
type MotionTickResult struct {
	Moved          bool
	WallCollided   bool
	Landed         bool
	AirSlamLanded  bool
	EndedEffectIDs []uint64
}

// MotionController 管理单单位 7 通道强制物理运动仲裁（单写者无锁）。
type MotionController struct {
	motions []ActiveMotion
}

func defaultMotionPriority(t MotionType) int32 {
	switch t {
	case MotionPull:
		return MotionPriorityPull
	case MotionKnockdown:
		return MotionPriorityKnockdown
	case MotionKnockback:
		return MotionPriorityKnockback
	case MotionAirborne:
		return MotionPriorityAirborne
	case MotionDash:
		return MotionPriorityDash
	case MotionSlamDown:
		return MotionPrioritySlamDown
	case MotionAttach:
		return MotionPriorityAttach
	default:
		return 0
	}
}

// AddMotion 按通道优先级与叠加策略挂入强制运动。
func (mc *MotionController) AddMotion(
	effectInstID uint64,
	sourceID world.ID,
	sourcePos world.Point,
	targetPos world.Point,
	casterYaw float64,
	def MotionDef,
	now time.Time,
	duration time.Duration,
) {
	if def.Type == MotionNone {
		return
	}
	pri := def.Priority
	if pri <= 0 {
		pri = defaultMotionPriority(def.Type)
	}
	if def.GravityCmPerSec <= 0 {
		def.GravityCmPerSec = DefaultGravityCmPerSec2
	}

	// Attach（抓取/处决锁位）最高独占，立即取消低优先级运动。
	if def.Type == MotionAttach {
		mc.motions = mc.motions[:0]
	} else if mc.HasType(MotionAttach) {
		return
	}

	// 击落（SlamDown）强制中断正在进行的击飞浮空（Airborne）。
	if def.Type == MotionSlamDown {
		mc.RemoveByType(MotionAirborne)
	}

	dirX, dirY := computeMotionDir(def, sourcePos, targetPos, casterYaw)
	speed := float64(def.SpeedCmPerSec)
	if speed <= 0 && def.DistanceCm > 0 && duration > 0 {
		speed = float64(def.DistanceCm) / duration.Seconds()
	}

	inst := ActiveMotion{
		EffectInstID:  effectInstID,
		SourceID:      sourceID,
		Def:           def,
		Priority:      pri,
		VelX:          dirX * speed,
		VelY:          dirY * speed,
		VelZ:          float64(def.InitVelZCmSec),
		RemainingDist: float64(def.DistanceCm),
		StartedAt:     now,
		LastSteppedAt: now,
		Center:        sourcePos,
	}
	if duration > 0 {
		inst.ExpiresAt = now.Add(duration)
	}

	// 同类型仲裁（Override / Extend / VectorSum）。
	switch def.OverlapPolicy {
	case MotionOverlapVectorSum:
		// 持续牵引/漩涡允许多个同通道并存做矢量和
		mc.motions = append(mc.motions, inst)
	case MotionOverlapExtend:
		// 击飞连招：刷新垂直速度与过期时间
		for i := range mc.motions {
			if mc.motions[i].Def.Type == def.Type {
				if inst.VelZ > mc.motions[i].VelZ {
					mc.motions[i].VelZ = inst.VelZ
				}
				if inst.ExpiresAt.After(mc.motions[i].ExpiresAt) {
					mc.motions[i].ExpiresAt = inst.ExpiresAt
				}
				mc.motions[i].EffectInstID = effectInstID
				return
			}
		}
		mc.motions = append(mc.motions, inst)
	default:
		// 默认同类型后到覆盖
		mc.RemoveByType(def.Type)
		mc.motions = append(mc.motions, inst)
	}
}

func computeMotionDir(def MotionDef, sourcePos, targetPos world.Point, casterYaw float64) (float64, float64) {
	switch def.DirMode {
	case MotionDirFixedVector:
		l := math.Hypot(def.FixedDirX, def.FixedDirY)
		if l > 1e-6 {
			return def.FixedDirX / l, def.FixedDirY / l
		}
		return 1, 0
	case MotionDirCasterFacing:
		return math.Cos(casterYaw), math.Sin(casterYaw)
	case MotionDirTowardSource:
		dx := float64(sourcePos.X - targetPos.X)
		dy := float64(sourcePos.Y - targetPos.Y)
		l := math.Hypot(dx, dy)
		if l > 1e-6 {
			return dx / l, dy / l
		}
		return 0, 0
	default: // MotionDirAwayFromSource
		dx := float64(targetPos.X - sourcePos.X)
		dy := float64(targetPos.Y - sourcePos.Y)
		l := math.Hypot(dx, dy)
		if l > 1e-6 {
			return dx / l, dy / l
		}
		return math.Cos(casterYaw), math.Sin(casterYaw)
	}
}

func (mc *MotionController) RemoveByEffect(effectInstID uint64) {
	if len(mc.motions) == 0 {
		return
	}
	kept := mc.motions[:0]
	for _, m := range mc.motions {
		if m.EffectInstID != effectInstID {
			kept = append(kept, m)
		}
	}
	mc.motions = kept
}

func (mc *MotionController) RemoveByType(t MotionType) {
	if len(mc.motions) == 0 {
		return
	}
	kept := mc.motions[:0]
	for _, m := range mc.motions {
		if m.Def.Type != t {
			kept = append(kept, m)
		}
	}
	mc.motions = kept
}

func (mc *MotionController) HasType(t MotionType) bool {
	for _, m := range mc.motions {
		if m.Def.Type == t {
			return true
		}
	}
	return false
}

func (mc *MotionController) Active() []ActiveMotion {
	return mc.motions
}

func (mc *MotionController) Clear() {
	mc.motions = mc.motions[:0]
}

// Step 在固定 Tick 推进所有活跃强制运动，并经由 wallBlocked 回调检测撞墙与地面高度落地。
func (mc *MotionController) Step(
	pos *world.Point,
	z *int32,
	groundZ int32,
	dt time.Duration,
	now time.Time,
	wallBlocked func(from, to world.Point) bool,
) MotionTickResult {
	var res MotionTickResult
	if len(mc.motions) == 0 || dt <= 0 {
		return res
	}

	var sumDX, sumDY float64
	hasXYMove := false
	stopOnWall := false

	kept := mc.motions[:0]
	for i := range mc.motions {
		m := mc.motions[i]
		if !m.ExpiresAt.IsZero() && !now.Before(m.ExpiresAt) {
			res.EndedEffectIDs = append(res.EndedEffectIDs, m.EffectInstID)
			continue
		}
		mDt := dt
		if !m.LastSteppedAt.IsZero() && now.After(m.LastSteppedAt) {
			since := now.Sub(m.LastSteppedAt)
			if since < mDt {
				mDt = since
			}
		}
		m.LastSteppedAt = now
		dtSec := mDt.Seconds()
		if dtSec <= 0 {
			kept = append(kept, m)
			continue
		}

		switch m.Def.Type {
		case MotionAirborne:
			dz := m.VelZ*dtSec - 0.5*float64(m.Def.GravityCmPerSec)*dtSec*dtSec
			m.VelZ -= float64(m.Def.GravityCmPerSec) * dtSec
			nextZ := *z + int32(math.Round(dz))
			if nextZ <= groundZ && m.VelZ <= 0 {
				*z = groundZ
				res.Moved = true
				res.Landed = true
				res.EndedEffectIDs = append(res.EndedEffectIDs, m.EffectInstID)
				continue
			}
			*z = nextZ
			res.Moved = true
			kept = append(kept, m)

		case MotionSlamDown:
			vz := m.VelZ
			if vz >= 0 {
				vz = DefaultSlamDownFallbackVelZ
			}
			nextZ := *z + int32(math.Round(vz*dtSec))
			if nextZ <= groundZ {
				*z = groundZ
				res.Moved = true
				res.Landed = true
				res.AirSlamLanded = true
				res.EndedEffectIDs = append(res.EndedEffectIDs, m.EffectInstID)
				continue
			}
			*z = nextZ
			res.Moved = true
			kept = append(kept, m)

		case MotionKnockback, MotionDash:
			stepDX := m.VelX * dtSec
			stepDY := m.VelY * dtSec
			stepLen := math.Hypot(stepDX, stepDY)
			if m.RemainingDist > 0 && stepLen >= m.RemainingDist {
				scale := m.RemainingDist / stepLen
				stepDX *= scale
				stepDY *= scale
				m.RemainingDist = 0
				sumDX += stepDX
				sumDY += stepDY
				hasXYMove = true
				if m.Def.StopOnWall {
					stopOnWall = true
				}
				res.EndedEffectIDs = append(res.EndedEffectIDs, m.EffectInstID)
				continue
			}
			if m.RemainingDist > 0 {
				m.RemainingDist -= stepLen
			}
			sumDX += stepDX
			sumDY += stepDY
			hasXYMove = true
			if m.Def.StopOnWall {
				stopOnWall = true
			}
			kept = append(kept, m)

		case MotionPull:
			dx := float64(m.Center.X - pos.X)
			dy := float64(m.Center.Y - pos.Y)
			dist := math.Hypot(dx, dy)
			if dist > 1.0 {
				speed := float64(m.Def.SpeedCmPerSec)
				step := math.Min(dist, speed*dtSec)
				sumDX += (dx / dist) * step
				sumDY += (dy / dist) * step
				hasXYMove = true
			}
			kept = append(kept, m)

		default: // MotionKnockdown, MotionAttach
			kept = append(kept, m)
		}
	}
	mc.motions = kept

	if hasXYMove && (sumDX != 0 || sumDY != 0) {
		cand := world.Point{
			X: pos.X + int32(math.Round(sumDX)),
			Y: pos.Y + int32(math.Round(sumDY)),
		}
		if wallBlocked != nil && wallBlocked(*pos, cand) {
			res.WallCollided = true
			if stopOnWall {
				mc.RemoveByType(MotionKnockback)
				mc.RemoveByType(MotionDash)
			}
		} else {
			*pos = cand
			res.Moved = true
		}
	}
	return res
}
