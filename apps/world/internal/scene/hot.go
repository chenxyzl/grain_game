package scene

import (
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/world"
	"os"
	"strconv"
	"time"
)

const (
	defaultCityBroadcastInterval = 200 * time.Millisecond
	defaultGhostOverlapCm        = int32(1500)
	defaultHysteresisCm          = int32(300)
)

// policy 定义世界边界、安全区（非战斗主城）容量阈值、无碰撞高容开关、
// E01 幽灵镜像重叠带/滞回无锁跨界参数与静态碰撞地图。
// 安全区默认拥有 2 倍于野外的限入容量，且与战斗区各自独立触发滞回限流（80% 解除）。
type policy struct {
	half                  int32
	safe                  int
	low, high             point
	statics               *world.StaticMap
	cities                *world.CityCatalog
	cityNoPlayerCollision bool
	cityBroadcastInterval time.Duration
	ghostOverlapCm        int32
	hysteresisCm          int32
	lockFreeCrossing      bool
	regionInterestPruning bool
}

func policyFromEnv(capacity int) policy {
	wCfg := config.World()
	cityNoCol := false
	if wCfg.CityNoPlayerCollision != nil {
		cityNoCol = *wCfg.CityNoPlayerCollision
	}
	if raw, ok := os.LookupEnv("GRAIN_WORLD_CITY_NO_PLAYER_COLLISION"); ok {
		if b, err := strconv.ParseBool(raw); err == nil {
			cityNoCol = b
		}
	}
	cityBroadcast := config.ParseDurationOr(wCfg.CityBroadcastInterval, defaultCityBroadcastInterval)
	if raw, ok := os.LookupEnv("GRAIN_WORLD_CITY_BROADCAST_INTERVAL"); ok {
		cityBroadcast = config.ParseDurationOr(raw, cityBroadcast)
	}
	ghostOverlap := int32(wCfg.GhostOverlapCm)
	if ghostOverlap <= 0 {
		ghostOverlap = defaultGhostOverlapCm
	}
	if raw, ok := os.LookupEnv("GRAIN_WORLD_GHOST_OVERLAP_CM"); ok {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			ghostOverlap = int32(n)
		}
	}
	hysteresis := int32(wCfg.HysteresisCm)
	if hysteresis <= 0 {
		hysteresis = defaultHysteresisCm
	}
	if raw, ok := os.LookupEnv("GRAIN_WORLD_HYSTERESIS_CM"); ok {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			hysteresis = int32(n)
		}
	}
	lockFree := true
	if wCfg.LockFreeCrossing != nil {
		lockFree = *wCfg.LockFreeCrossing
	}
	if raw, ok := os.LookupEnv("GRAIN_WORLD_LOCKFREE_CROSSING"); ok {
		if b, err := strconv.ParseBool(raw); err == nil {
			lockFree = b
		}
	}
	interestPruning := true
	if wCfg.RegionInterestPruning != nil {
		interestPruning = *wCfg.RegionInterestPruning
	}
	if raw, ok := os.LookupEnv("GRAIN_WORLD_REGION_INTEREST_PRUNING"); ok {
		if b, err := strconv.ParseBool(raw); err == nil {
			interestPruning = b
		}
	}
	defaultRect := world.DefaultSafeZoneRect()
	p := policy{
		half:                  limit,
		safe:                  capacity * 2,
		low:                   point{X: defaultRect.MinX, Y: defaultRect.MinY},
		high:                  point{X: defaultRect.MaxX, Y: defaultRect.MaxY},
		cities:                world.DefaultCityCatalog(),
		cityNoPlayerCollision: cityNoCol,
		cityBroadcastInterval: cityBroadcast,
		ghostOverlapCm:        ghostOverlap,
		hysteresisCm:          hysteresis,
		lockFreeCrossing:      lockFree,
		regionInterestPruning: interestPruning,
	}
	if v := os.Getenv("GRAIN_STATIC_COLLISION"); v == "1" {
		p.statics = world.DefaultStaticMap()
	}
	if v := os.Getenv("GRAIN_SMALL_WORLD"); v == "1" {
		p.half = 6400
	} else if v != "" && v != "0" {
		panic("GRAIN_SMALL_WORLD must be 0 or 1")
	}
	if v := os.Getenv("GRAIN_SAFE_CAP"); v != "" {
		n, e := strconv.Atoi(v)
		if e != nil || n < capacity {
			panic("invalid GRAIN_SAFE_CAP")
		}
		p.safe = n
	}
	if v := os.Getenv("GRAIN_SAFE_RECT"); v != "" {
		rect, err := world.ParseSafeZoneRect(v)
		if err != nil {
			panic("GRAIN_SAFE_RECT requires cell-aligned bounds")
		}
		p.low = point{X: rect.MinX, Y: rect.MinY}
		p.high = point{X: rect.MaxX, Y: rect.MaxY}
	}
	return p
}

func (p policy) safeRect() world.SafeZoneRect {
	return world.SafeZoneRect{MinX: p.low.X, MinY: p.low.Y, MaxX: p.high.X, MaxY: p.high.Y}
}

func (p policy) isSafe(at point) bool {
	return world.IsInSafeZone(at, p.safeRect(), p.cities)
}

func (s *Scene) safe(at point) bool {
	return s.policy.isSafe(at)
}
func (s *Scene) capAt(at point) int {
	if s.safe(at) {
		return s.policy.safe
	}
	return s.capacity
}

const radius = 1200

func inside(p, c point) bool {
	dx, dy := int64(p.X-c.X), int64(p.Y-c.Y)
	return dx*dx+dy*dy <= radius*radius
}

// disks 遍历覆盖目标点的所有 8 米步长重叠密度采样盘（半径 12 米），可跨格子和跨 Region 边界平滑检测聚集热点。
func disks(at point, fn func(point)) {
	for x := at.X/800 - 2; x <= at.X/800+2; x++ {
		for y := at.Y/800 - 2; y <= at.Y/800+2; y++ {
			c := point{X: x * 800, Y: y * 800}
			if inside(at, c) {
				fn(c)
			}
		}
	}
}
func adjust(m map[point]occupancy, k point, d, cap int) {
	v := m[k]
	v.count += d
	if v.count <= 0 {
		delete(m, k)
		return
	}
	if v.count >= cap {
		v.closed = true
	} else if v.count <= cap*4/5 {
		v.closed = false
	}
	m[k] = v
}
func (s *Scene) density(at point, d int) {
	disks(at, func(c point) { adjust(s.hot, c, d, s.capAt(c)) })
}
func (s *Scene) heated(at point) bool {
	hit := false
	disks(at, func(c point) { hit = hit || s.hot[c].closed })
	return hit
}
