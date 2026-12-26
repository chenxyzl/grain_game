package scene

import (
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"slices"
	"time"
)

const gateInterestTTL = 6 * time.Second

// areaFeed 管理单个 Region 向全局 Gate 推送的 AOI 状态流（野外 100ms / 主城降频 200ms + 每 2s 周期性全量纠偏）。
type areaFeed struct {
	key      point
	started  int64
	cursor   *pbi.RegionCursor
	fullAt   time.Time
	pending  bool
	deferred bool
}

func (a *regionActor) broadcastInterval() time.Duration {
	if a.policy.cityBroadcastInterval > 2*framePeriod && len(a.bodies) > 0 && a.allBodiesInCity() {
		return a.policy.cityBroadcastInterval
	}
	return 2 * framePeriod
}

func (a *regionActor) allBodiesInCity() bool {
	cat := a.policy.cities
	if cat == nil {
		return false
	}
	for _, b := range a.bodies {
		if b == nil || b.Npc {
			continue
		}
		if !cat.IsInAnyCity(point{X: b.X, Y: b.Y}) {
			return false
		}
	}
	return true
}

func (a *regionActor) reportCityLoads() {
	cat := a.policy.cities
	sys := a.System()
	if cat == nil || sys == nil {
		return
	}
	counts := make(map[string]uint32, len(cat.Cities))
	for _, b := range a.bodies {
		if b == nil || b.Npc {
			continue
		}
		if city, ok := cat.CityAt(point{X: b.X, Y: b.Y}); ok {
			counts[city.CityID]++
		}
	}
	if a.lastCityPop == nil {
		a.lastCityPop = make(map[string]uint32)
	}
	ref, err := sys.ClusterRef(common.MeshControllerKind, common.MeshControllerSingletonName)
	if err != nil {
		return
	}
	wID := a.worldID
	if wID == "" {
		wID = common.DefaultWorldID
	}
	reporterID := a.cityReporterID()
	for _, c := range cat.Cities {
		pop := counts[c.CityID]
		prev, seen := a.lastCityPop[c.CityID]
		if !seen && pop == 0 {
			continue
		}
		if seen && prev == pop {
			continue
		}
		a.lastCityPop[c.CityID] = pop
		ref.Tell(&pbi.CityLoadReport{
			WorldId:    wID,
			CityId:     c.CityID,
			Population: pop,
			ReporterId: reporterID,
		})
	}
}

func (a *regionActor) cityReporterID() string {
	if a.Self() != nil && a.Self().Name() != "" {
		if a.meshSlotID != "" {
			return a.meshSlotID + ":" + a.Self().Name()
		}
		return a.Self().Name()
	}
	return a.meshCellID
}

func (a *regionActor) clearCityLoads() {
	if len(a.lastCityPop) == 0 {
		return
	}
	sys := a.System()
	if sys == nil {
		clear(a.lastCityPop)
		return
	}
	ref, err := sys.ClusterRef(common.MeshControllerKind, common.MeshControllerSingletonName)
	if err != nil {
		clear(a.lastCityPop)
		return
	}
	wID := a.worldID
	if wID == "" {
		wID = common.DefaultWorldID
	}
	reporterID := a.cityReporterID()
	for cityID, prev := range a.lastCityPop {
		if prev > 0 {
			ref.Tell(&pbi.CityLoadReport{
				WorldId:    wID,
				CityId:     cityID,
				Population: 0,
				ReporterId: reporterID,
			})
		}
	}
	clear(a.lastCityPop)
}

func (a *regionActor) scheduleFeed() {
	if a.handingOver || a.feed.pending || len(a.bodies) == 0 && (a.feed.cursor == nil || a.feed.cursor.Version == a.log.version) {
		return
	}
	_, err := a.ScheduleOnce(a.broadcastInterval(), &pbi.AreaFlush{})
	a.feed.pending = err == nil
	if err != nil {
		a.Logger().Warn("area timer", "err", err)
	}
}

// canonicalInterestKey returns the Region/MeshCell key used by Gate RegionInterestSync.
func (a *regionActor) canonicalInterestKey() string {
	if a.meshCellID != "" {
		return world.CanonicalMeshCellKey(a.meshCellID)
	}
	return world.CanonicalRegionKey(a.feed.key)
}

// applyGateInterest updates per-Gate on-demand region subscription state (lock-free, actor-private).
func (a *regionActor) applyGateInterest(msg *pbi.RegionInterestSync, now time.Time) {
	if msg == nil || msg.GateNodeId == 0 {
		return
	}
	if msg.WorldId != "" && a.worldID != "" && msg.WorldId != a.worldID {
		return
	}
	if a.knownGates == nil {
		a.knownGates = make(map[uint64]time.Time)
	}
	if a.gateInterests == nil {
		a.gateInterests = make(map[uint64]time.Time)
	}
	a.knownGates[msg.GateNodeId] = now
	myKey := a.canonicalInterestKey()
	if slices.Contains(msg.RegionKeys, myKey) {
		a.gateInterests[msg.GateNodeId] = now
	} else {
		delete(a.gateInterests, msg.GateNodeId)
	}
}

// shouldPruneBroadcast returns true when interest pruning is active, at least one live Gate
// has reported its active Region interest set, and zero Gates currently subscribe to this Region.
func (a *regionActor) shouldPruneBroadcast(now time.Time) bool {
	for gateID, seen := range a.knownGates {
		if now.Sub(seen) > gateInterestTTL {
			delete(a.knownGates, gateID)
			delete(a.gateInterests, gateID)
		}
	}
	for gateID, seen := range a.gateInterests {
		if now.Sub(seen) > gateInterestTTL {
			delete(a.gateInterests, gateID)
		}
	}
	if !a.policy.regionInterestPruning || len(a.knownGates) == 0 {
		return false
	}
	return len(a.gateInterests) == 0
}

// publish 在 Region 未被跨区事务锁定且未处于热移交冻结态时发布 RegionBatch：
// 常规情况仅下发自上次游标以来的增量变化，每 2 秒发送一次全量快照供新上线或失步 Gate 恢复视野；
// E03: 若已开启按需订阅裁剪且当前无任何 Gate 订阅本区，则零推送（直接裁剪）。
func (a *regionActor) publish(now time.Time) {
	f := &a.feed
	if a.handingOver {
		return
	}
	defer a.scheduleFeed()
	if a.token != "" && now.Before(a.until) {
		f.deferred = true
		return
	}
	f.deferred = false
	a.spatial(now)
	a.reportCityLoads()
	if a.shouldPruneBroadcast(now) {
		metrics.BatchesPruned.Inc()
		return
	}
	c := f.cursor
	if c == nil || !now.Before(f.fullAt) {
		c = &pbi.RegionCursor{X: f.key.X, Y: f.key.Y}
		f.fullAt = now.Add(2 * time.Second)
	} else if c.Version == a.log.version {
		return
	}
	d := a.delta(c)
	metrics.Batches.Inc()
	if sys := a.safeSystem(); sys != nil {
		sys.PublishGlobal(&pbi.RegionBatch{
			X:           f.key.X,
			Y:           f.key.Y,
			Started:     f.started,
			BaseVersion: c.Version,
			Delta:       d,
			WorldId:     a.worldID,
			CellId:      a.meshCellID,
		})
	}
	f.cursor = d.Cursor
}
