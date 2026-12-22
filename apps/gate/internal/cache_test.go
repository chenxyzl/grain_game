package internal

import (
	"google.golang.org/protobuf/proto"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
	"testing"
	"time"
)

func TestBatchRecovery(t *testing.T) {
	var c areaCache
	now := time.Now()
	batch := func(x int32, start int64, base, v uint64, full bool, bs ...*pbi.SpatialBody) {
		c.accept(&pbi.RegionBatch{X: x, Started: start, BaseVersion: base, Delta: &pbi.RegionDelta{Full: full, Cursor: &pbi.RegionCursor{Version: v, Generation: "a"}, Changed: bs}}, now)
	}
	me := &pbi.SpatialBody{Uid: 1}
	npc := &pbi.SpatialBody{Uid: 1, Npc: true, X: -1}
	batch(0, 1, 0, 1, true, me)
	batch(-1, 1, 0, 1, true, npc)
	if rows, ok := c.nearby(1); !ok || len(rows) != 1 || !rows[0].Npc {
		t.Fatal("cross-region AOI")
	}
	batch(-1, 1, 2, 3, false, &pbi.SpatialBody{Uid: 1, Npc: true, X: -5000})
	if rows, _ := c.nearby(1); len(rows) != 1 {
		t.Fatal("accepted gap")
	}
	batch(-1, 2, 0, 1, true)
	batch(-1, 1, 0, 4, true, npc)
	if rows, _ := c.nearby(1); len(rows) != 0 {
		t.Fatal("old generation")
	}
	c.expire(now.Add(7 * time.Second))
	if _, ok := c.nearby(1); ok {
		t.Fatal("stale replica")
	}
}
func TestRetryPolicy(t *testing.T) {
	data, _ := proto.Marshal(&ret.Move_Request{Dx: 1})
	if retryable(&ret.ReqPack{RpcId: int32(ret.Rpc_Move), Data: data}) || retryable(&ret.ReqPack{RpcId: int32(ret.Rpc_CheckIn)}) || !retryable(&ret.ReqPack{RpcId: int32(ret.Rpc_Move)}) {
		t.Fatal("unsafe retry policy")
	}
}
