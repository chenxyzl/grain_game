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

func TestNearbyPropagatesVisualAndCombatFields(t *testing.T) {
	var c areaCache
	now := time.Now()
	me := &pbi.SpatialBody{Uid: 1001, X: 0, Y: 0, Faction: 1, Hp: 1000, MaxHp: 1000}
	peer := &pbi.SpatialBody{Uid: 1002, X: 120, Y: 50, Revision: 3, Speed: 900, WeaponModel: 5, Faction: 2, Hp: 760, MaxHp: 1300, MountId: 1}
	c.accept(&pbi.RegionBatch{
		X: 0, Y: 0, Started: 1, BaseVersion: 0,
		Delta: &pbi.RegionDelta{
			Full:    true,
			Cursor:  &pbi.RegionCursor{Version: 1, Generation: "g1"},
			Changed: []*pbi.SpatialBody{me, peer},
		},
	}, now)
	rows, ok := c.nearby(1001)
	if !ok || len(rows) != 1 {
		t.Fatalf("expected 1 nearby peer, got ok=%v len=%d", ok, len(rows))
	}
	r := rows[0]
	if r.Id != 1002 || r.WeaponModel != 5 || r.Faction != 2 || r.Hp != 760 || r.MaxHp != 1300 || r.MountId != 1 || r.SpeedCm != 900 {
		t.Fatalf("nearby visual/combat fields lost: %+v", r)
	}
}
