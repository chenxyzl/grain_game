package scene

import (
	"grain_game/apps/shared/metrics"
	pbi "grain_game/proto/gen/inner"
	"time"
)

// areaFeed 管理单个 Region 向全局 Gate 推送的 AOI 状态流（100ms 增量节流 + 每 2s 周期性全量纠偏）。
type areaFeed struct {
	key      point
	started  int64
	cursor   *pbi.RegionCursor
	fullAt   time.Time
	pending  bool
	deferred bool
}

func (a *regionActor) scheduleFeed() {
	if a.feed.pending || len(a.bodies) == 0 && (a.feed.cursor == nil || a.feed.cursor.Version == a.log.version) {
		return
	}
	_, err := a.ScheduleOnce(2*framePeriod, &pbi.AreaFlush{})
	a.feed.pending = err == nil
	if err != nil {
		a.Logger().Warn("area timer", "err", err)
	}
}
// publish 在 Region 未被跨区事务锁定时发布 RegionBatch：
// 常规情况仅下发自上次游标以来的增量变化，每 2 秒发送一次全量快照供新上线或失步 Gate 恢复视野。
func (a *regionActor) publish(now time.Time) {
	f := &a.feed
	defer a.scheduleFeed()
	if a.token != "" && now.Before(a.until) {
		f.deferred = true
		return
	}
	f.deferred = false
	a.spatial(now)
	c := f.cursor
	if c == nil || !now.Before(f.fullAt) {
		c = &pbi.RegionCursor{X: f.key.X, Y: f.key.Y}
		f.fullAt = now.Add(2 * time.Second)
	} else if c.Version == a.log.version {
		return
	}
	d := a.delta(c)
	metrics.Batches.Inc()
	a.System().PublishGlobal(&pbi.RegionBatch{
		X:           f.key.X,
		Y:           f.key.Y,
		Started:     f.started,
		BaseVersion: c.Version,
		Delta:       d,
		WorldId:     a.worldID,
	})
	f.cursor = d.Cursor
}
