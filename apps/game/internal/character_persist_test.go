package internal

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

type recordingSpawner struct {
	lastSpawn SpawnTarget
	worldHalf int32
}

func (r *recordingSpawner) EnterWorld(_ context.Context, _ identity.CharacterID, _ uint32, _ int64, spawn SpawnTarget) (*ret.Move_Reply, error) {
	r.lastSpawn = spawn
	x, y := spawn.X, spawn.Y
	half := r.worldHalf
	if half <= 0 {
		half = 6400
	}
	if !spawn.HasSpawn || x < -half || x > half || y < -half || y > half {
		x, y = 0, 0
	}
	return &ret.Move_Reply{X: x, Y: y, Epoch: 1, Radius: 40, WorldHalfCm: uint32(half)}, nil
}

func (r *recordingSpawner) LeaveWorld(_ context.Context, _ identity.CharacterID, _ int64) error {
	return nil
}

func TestCharacterLocationPersistenceRecoveryFallbackAndOptimisticLock(t *testing.T) {
	store := NewMemoryCharacterStore()
	ctx := context.Background()
	const acc identity.AccountID = 900

	// 1. Create character -> initial version=1, map=main, (0,0)
	c, err := store.Create(ctx, acc, "s1", "Traveler", "req-p1")
	if err != nil {
		t.Fatal(err)
	}
	charID := identity.CharacterID(c.GetId())
	if c.GetSaveVersion() != 1 || c.GetBase().GetMapId() != DefaultMapID || c.GetBase().GetPosX() != 0 || c.GetBase().GetPosY() != 0 {
		t.Fatalf("unexpected initial persisted state: ver=%d map=%q (%d,%d)", c.GetSaveVersion(), c.GetBase().GetMapId(), c.GetBase().GetPosX(), c.GetBase().GetPosY())
	}

	// 2. Save location after crossing to west region (-1200, 450) via CharacterStore.SaveCharacterDirty
	c.EnsureBase().SetMapId(DefaultMapID)
	c.EnsureBase().SetSceneId(DefaultSceneID)
	c.EnsureBase().SetPosX(-1200)
	c.EnsureBase().SetPosY(450)
	v2, err := store.SaveCharacterDirty(ctx, c, 1)
	if err != nil || v2 != 2 {
		t.Fatalf("save v2 failed: v=%d err=%v", v2, err)
	}

	// 3. Stale save (expectedVersion=1) CANNOT overwrite newer v2!
	c.EnsureBase().SetPosX(999)
	c.EnsureBase().SetPosY(999)
	if _, err := store.SaveCharacterDirty(ctx, c, 1); !errors.Is(err, errSaveVersionConflict) {
		t.Fatalf("expected errSaveVersionConflict for stale save, got %v", err)
	}
	reloaded, err := store.FindOwned(ctx, acc, charID, "s1")
	if err != nil || reloaded.GetBase().GetPosX() != -1200 || reloaded.GetBase().GetPosY() != 450 || reloaded.GetSaveVersion() != 2 {
		t.Fatalf("stale save corrupted state: %+v %v", reloaded, err)
	}

	// 4. Simulate disconnect / process restart -> new AccountService + spawner restores (-1200, 450)!
	spawner := &recordingSpawner{worldHalf: 6400}
	restartedSvc := NewAccountService(store, spawner)
	rep := restartedSvc.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: int64(acc), SessionId: "s_restart", ConnGen: 2, ServerId: "s1",
		Req: &ret.ReqPack{Sn: 1, RpcId: int32(ret.Rpc_SelectCharacter), Data: mustMarshal(t, &ret.SelectCharacter_Request{CharacterId: int64(charID)})},
	})
	if rep.Reply.Code != 0 {
		t.Fatalf("select after restart failed: %+v", rep.Reply)
	}
	var selOut ret.SelectCharacter_Reply
	_ = proto.Unmarshal(rep.Reply.Data, &selOut)
	if !spawner.lastSpawn.HasSpawn || selOut.Spawn.X != -1200 || selOut.Spawn.Y != 450 {
		t.Fatalf("expected restored west position (-1200,450), got spawn=%+v reply=%+v", spawner.lastSpawn, selOut.Spawn)
	}

	// 5. Illegal map or out-of-bounds coordinates fall back safely to (0,0) on default map
	m1, _, x1, y1, fb1 := SafeSpawnPoint("corrupt_map", "s", 100, 200, 6400)
	if !fb1 || m1 != DefaultMapID || x1 != 0 || y1 != 0 {
		t.Fatalf("expected fallback for illegal map, got %q (%d,%d) fb=%v", m1, x1, y1, fb1)
	}
	m2, _, x2, y2, fb2 := SafeSpawnPoint(DefaultMapID, DefaultSceneID, 999999, -999999, 6400)
	if !fb2 || m2 != DefaultMapID || x2 != 0 || y2 != 0 {
		t.Fatalf("expected fallback for out-of-bounds coords, got %q (%d,%d) fb=%v", m2, x2, y2, fb2)
	}

	// 6. Save an out-of-bounds point directly and verify SelectCharacter safely falls back to (0,0)
	reloaded.EnsureBase().SetMapId("invalid_map")
	reloaded.EnsureBase().SetSceneId("")
	reloaded.EnsureBase().SetPosX(888888)
	reloaded.EnsureBase().SetPosY(888888)
	if _, err := store.SaveCharacterDirty(ctx, reloaded, 2); err != nil {
		t.Fatal(err)
	}
	restartedSvc2 := NewAccountService(store, spawner)
	rep2 := restartedSvc2.HandleAccountRPC(ctx, &pbi.AccountRPC{
		AccountId: int64(acc), SessionId: "s_fallback", ConnGen: 3, ServerId: "s1",
		Req: &ret.ReqPack{Sn: 1, RpcId: int32(ret.Rpc_SelectCharacter), Data: mustMarshal(t, &ret.SelectCharacter_Request{CharacterId: int64(charID)})},
	})
	if rep2.Reply.Code != 0 {
		t.Fatalf("select with corrupt saved location should recover safely: %+v", rep2.Reply)
	}
	var sel2 ret.SelectCharacter_Reply
	_ = proto.Unmarshal(rep2.Reply.Data, &sel2)
	if sel2.Spawn.X != 0 || sel2.Spawn.Y != 0 {
		t.Fatalf("expected safe fallback to (0,0), got (%d,%d)", sel2.Spawn.X, sel2.Spawn.Y)
	}
}
