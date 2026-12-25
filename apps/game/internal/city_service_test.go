package internal

import (
	"context"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func TestLayerlessMultiCityTeleportAndSatelliteOverflowFallback(t *testing.T) {
	world.ResetCityOverflowDirectory()
	defer world.ResetCityOverflowDirectory()

	store := NewMemoryCharacterStore()
	ch, err := store.Create(context.Background(), 100, "s1", "Traveler", "req-city-1")
	if err != nil {
		t.Fatalf("create character failed: %v", err)
	}
	ch.GetBase().SetFaction(1)
	ch.SetStarterInit(true)
	charID := identity.CharacterID(ch.GetId())

	p := NewPlayer()
	hub := NewGameplayHub(nil)
	var lastTeleport world.Point
	hub.SetPlayerTeleporter(func(_ context.Context, _ string, _ identity.CharacterID, x, y int32, _ *pbi.AttrSnapshot) (*ret.Move_Reply, error) {
		lastTeleport = world.Point{X: x, Y: y}
		return &ret.Move_Reply{X: x, Y: y, NonCombat: true}, nil
	})
	hub.BindPlayerRPCs(p)
	cache := NewCharacterCache(store, 100, charID)
	cache.Bind(ch)
	p.BindCharacter(cache)

	callRPC := func(rpcID ret.Rpc_Id, req proto.Message) *ret.ReplyPack {
		raw, err := proto.Marshal(req)
		if err != nil {
			t.Fatalf("marshal failed: %v", err)
		}
		return p.DispatchClientRPC(context.Background(), hub.NewClientCall(p, "s1", nil), &ret.ReqPack{
			Sn:    1,
			RpcId: int32(rpcID),
			Data:  raw,
		})
	}

	// 1. ListCities returns all 3 capital cities and 3 satellite towns (initially inactive).
	listRep := callRPC(ret.Rpc_ListCities, &ret.ListCities_Request{})
	if listRep.Code != 0 {
		t.Fatalf("ListCities failed: %+v", listRep)
	}
	var cities ret.ListCities_Reply
	if err := proto.Unmarshal(listRep.Data, &cities); err != nil {
		t.Fatalf("unmarshal ListCities failed: %v", err)
	}
	if len(cities.Cities) != 3 || len(cities.Satellites) != 3 {
		t.Fatalf("expected 3 cities and 3 satellites, got %d / %d", len(cities.Cities), len(cities.Satellites))
	}
	if cities.Satellites[0].Active {
		t.Fatal("expected satellite town inactive before city overflow")
	}

	// 2. Direct teleport to peripheral capital city Ember Citadel succeeds cleanly.
	tpEmber := callRPC(ret.Rpc_TeleportCity, &ret.TeleportCity_Request{TargetId: world.CityIDEmberCitadel})
	if tpEmber.Code != 0 {
		t.Fatalf("TeleportCity to Ember Citadel failed: %+v", tpEmber)
	}
	var tpRes ret.TeleportCity_Reply
	_ = proto.Unmarshal(tpEmber.Data, &tpRes)
	if tpRes.ActualTargetId != world.CityIDEmberCitadel || tpRes.X != -25600 || lastTeleport.X != -25600 {
		t.Fatalf("unexpected Ember teleport reply: %+v", &tpRes)
	}
	baseMod := giface.GetMust[iface.IBase](p)
	if baseMod.GetPosX() != -25600 {
		t.Fatalf("expected persisted posX=-25600, got %d", baseMod.GetPosX())
	}

	// 3. Direct teleport to inactive satellite town is rejected with CodeSatelliteInactive.
	tpInactiveSat := callRPC(ret.Rpc_TeleportCity, &ret.TeleportCity_Request{TargetId: world.TownIDMorningbreeze})
	if tpInactiveSat.Code != errcode.CodeSatelliteInactive {
		t.Fatalf("expected CodeSatelliteInactive (%d), got %+v", errcode.CodeSatelliteInactive, tpInactiveSat)
	}

	// 4. Simulate Dawn Capital reaching 100% full -> overflow satellite town activates!
	tr := world.NewCityOverflowTracker("s1", world.DefaultCityCatalog(), 85, 70, 5*time.Minute)
	tr.UpdatePopulation(world.CityIDDawnCapital, 256, time.Now().UTC())
	world.PublishCityOverflow(tr.Snapshot(time.Now().UTC()))

	// Without auto_fallback -> returns CodeCityFull.
	tpFullDeny := callRPC(ret.Rpc_TeleportCity, &ret.TeleportCity_Request{TargetId: world.CityIDDawnCapital, AutoFallback: false})
	if tpFullDeny.Code != errcode.CodeCityFull {
		t.Fatalf("expected CodeCityFull (%d), got %+v", errcode.CodeCityFull, tpFullDeny)
	}

	// With auto_fallback=true -> redirects seamlessly to Morningbreeze satellite town!
	tpFallback := callRPC(ret.Rpc_TeleportCity, &ret.TeleportCity_Request{TargetId: world.CityIDDawnCapital, AutoFallback: true})
	if tpFallback.Code != 0 {
		t.Fatalf("expected auto_fallback teleport success, got %+v", tpFallback)
	}
	var fbRes ret.TeleportCity_Reply
	_ = proto.Unmarshal(tpFallback.Data, &fbRes)
	if !fbRes.Redirected || fbRes.ActualTargetId != world.TownIDMorningbreeze || fbRes.X != 6400 {
		t.Fatalf("expected redirect to Morningbreeze (6400,0), got %+v", &fbRes)
	}
}
