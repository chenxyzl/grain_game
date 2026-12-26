package internal

import (
	"context"
	"time"

	"github.com/chenxyzl/aconn"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/world"
	"grain_game/proto/gen/ret"
)

// areaView 维护单条客户端连接的上一帧视野快照，通过 diff 计算增量 Entered/Updated/Left 推送包。
type areaView struct {
	seq  uint64
	prev map[world.ID]*ret.Move_Nearby
}

// diff 对比当前周围实体与上一帧快照，生成带单调序号的 AreaDelta；无任何变化时返回 nil 避免空推。
func (v *areaView) diff(rows []*ret.Move_Nearby) *ret.AreaDelta {
	d := &ret.AreaDelta{Initial: v.prev == nil}
	next := make(map[world.ID]*ret.Move_Nearby, len(rows))
	for _, r := range rows {
		id := world.ID{Number: r.Id, NPC: r.Npc}
		next[id] = r
	}
	for id, r := range next {
		if old := v.prev[id]; old == nil {
			d.Entered = append(d.Entered, r)
		} else if !proto.Equal(old, r) {
			d.Updated = append(d.Updated, r)
		}
	}
	for id, r := range v.prev {
		if next[id] == nil {
			d.Left = append(d.Left, r)
		}
	}
	if !d.Initial && len(d.Entered)+len(d.Updated)+len(d.Left) == 0 {
		return nil
	}
	v.prev = next
	v.seq++
	d.Sequence = v.seq
	return d
}

type socket struct {
	conn aconn.Conn
}

func (s *socket) Close() error {
	return s.conn.Close()
}

func (s *socket) sendReply(sn uint64, rpcID int32, data []byte) error {
	return s.send(&ret.ReplyPack{Sn: sn, RpcId: rpcID, Data: data})
}

func (s *socket) send(r *ret.ReplyPack) error {
	data, err := proto.Marshal(r)
	if err != nil {
		return err
	}
	err = s.conn.Send(data)
	if err == nil {
		metrics.Bytes.Add(float64(len(data)))
	}
	return err
}

// watch 以 20Hz（50ms）基础周期运行三级距离 LOD 频率调度、单连接下行带宽预算与可选位压缩快照下发，
// 并实时刷新 Gate 的按需活跃 Region 兴趣集；兴趣变化时立即通知 Gate 同步至 World 避免跨区延迟。
func (s *socket) watch(ctx context.Context, cache *areaCache, interest *regionInterestTracker, onInterestChanged func(), uid uint64, policy AOIPolicy, acceptPacked, acceptZstd bool) {
	sched := newAOISchedulerWithZstd(policy, acceptPacked, acceptZstd)
	if interest != nil {
		defer func() {
			if interest.RemoveWatcher(uid) && onInterestChanged != nil {
				onInterestChanged()
			}
		}()
	}
	tick := time.NewTicker(aoiTickInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		origin, rows, ok := cache.nearbyWithOrigin(uid, aoiMaxViewRadiusCm, sched.policy.MaxVisible)
		if !ok && !sched.initialized {
			continue
		}
		if ok && interest != nil && interest.UpdateWatcher(uid, origin) && onInterestChanged != nil {
			onInterestChanged()
		}
		if d, _ := sched.step(origin, rows); d != nil {
			data, err := proto.Marshal(d)
			if err != nil || s.send(&ret.ReplyPack{RpcId: int32(ret.Rpc_AreaDelta), Data: data}) != nil {
				_ = s.Close()
				return
			}
			metrics.Pushes.Inc()
		}
	}
}
