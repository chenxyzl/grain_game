package internal

import (
	"context"
	"grain_game/apps/shared/metrics"
	"net"
	"sync"
	"time"

	"github.com/gobwas/ws/wsutil"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/world"

	"grain_game/proto/gen/ret"
)

type areaView struct {
	seq  uint64
	prev map[world.ID]*ret.Move_Nearby
}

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
	net.Conn
	mu sync.Mutex
}

func (s *socket) send(r *ret.ReplyPack) error {
	data, err := proto.Marshal(r)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = s.SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	err = wsutil.WriteServerBinary(s.Conn, data)
	if err == nil {
		metrics.Bytes.Add(float64(len(data)))
	}
	return err
}

// Serialize WebSocket control frames with replies and pushes.
func (s *socket) Write(data []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return 0, err
	}
	return s.Conn.Write(data)
}
func (s *socket) watch(ctx context.Context, cache *areaCache, uid uint64) {
	var view areaView
	tick := time.NewTicker(230 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		rows, ok := cache.nearby(uid)
		if !ok && view.prev == nil {
			continue
		}
		if d := view.diff(rows); d != nil {
			data, err := proto.Marshal(d)
			if err != nil || s.send(&ret.ReplyPack{RpcId: int32(ret.Rpc_AreaDelta), Data: data}) != nil {
				s.Close()
				return
			}
			metrics.Pushes.Inc()
		}
	}
}
