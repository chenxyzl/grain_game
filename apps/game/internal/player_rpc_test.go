package internal

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

// TestPlayerModulesSelfRegisterClientRPCs verifies that PlayerActor's IPlayerModule implementations
// (Base, Equip/Bag, Quest, Mount/Progression) register and serve their own external RPCs directly
// through Player.ClientDispatcher without depending on GameplayHub.
func TestPlayerModulesSelfRegisterClientRPCs(t *testing.T) {
	store := NewMemoryCharacterStore()
	ctx := context.Background()
	c, err := store.Create(ctx, identity.AccountID(101), "s1", "ModuleHero", "req-mod-1")
	if err != nil {
		t.Fatalf("create character: %v", err)
	}
	p := NewPlayer()
	cache := NewCharacterCache(store, identity.AccountID(101), identity.CharacterID(c.GetId()))
	if _, err := cache.Load(ctx); err != nil {
		t.Fatalf("load cache: %v", err)
	}
	p.BindCharacter(cache)

	call := func(id ret.Rpc_Id, req proto.Message, out proto.Message) *ret.ReplyPack {
		var raw []byte
		if req != nil {
			raw, _ = proto.Marshal(req)
		}
		rep := p.DispatchClientRPC(ctx, &iface.ClientCall{ServerID: "s1"}, &ret.ReqPack{Sn: 1, RpcId: int32(id), Data: raw})
		if rep.Code == 0 && out != nil && len(rep.Data) > 0 {
			if err := proto.Unmarshal(rep.Data, out); err != nil {
				t.Fatalf("unmarshal %s reply: %v", id, err)
			}
		}
		return rep
	}

	var userInfo ret.GetUserInfo_Reply
	if rep := call(ret.Rpc_GetUserInfo, nil, &userInfo); rep.Code != 0 || userInfo.Base.GetName() != "ModuleHero" {
		t.Fatalf("GetUserInfo failed: rep=%+v out=%+v", rep, &userInfo)
	}

	var inv ret.GetInventory_Reply
	if rep := call(ret.Rpc_GetInventory, nil, &inv); rep.Code != 0 || len(inv.Bag) != 3 {
		t.Fatalf("GetInventory failed: rep=%+v bag=%d", rep, len(inv.Bag))
	}
	seenUIDs := make(map[int64]struct{}, len(inv.Bag))
	for _, it := range inv.Bag {
		if it.Uid <= 0 {
			t.Fatalf("expected positive 63-bit ItemUID, got %d", it.Uid)
		}
		if _, dup := seenUIDs[it.Uid]; dup {
			t.Fatalf("duplicate starter ItemUID: %d", it.Uid)
		}
		seenUIDs[it.Uid] = struct{}{}
	}
	// Verify BagItem JSON encodes 63-bit UID as a decimal string to protect JS/Vue Admin precision.
	rawJSON, err := json.Marshal(giface.GetMust[iface.IBag](p).ListBag(iface.BagAll)[0])
	if err != nil || !strings.Contains(string(rawJSON), `"uid":"`) {
		t.Fatalf("expected JSON string encoding for 63-bit BagItem.UID, got %s err=%v", string(rawJSON), err)
	}

	var eq ret.EquipItem_Reply
	if rep := call(ret.Rpc_EquipItem, &ret.EquipItem_Request{ItemUid: inv.Bag[0].Uid}, &eq); rep.Code != 0 || eq.Slot == "" {
		t.Fatalf("EquipItem failed: rep=%+v out=%+v", rep, &eq)
	}

	var quests ret.ListQuests_Reply
	if rep := call(ret.Rpc_ListQuests, nil, &quests); rep.Code != 0 || len(quests.Quests) == 0 {
		t.Fatalf("ListQuests failed: rep=%+v", rep)
	}

	var prog ret.GetProgression_Reply
	if rep := call(ret.Rpc_GetProgression, nil, &prog); rep.Code != 0 || len(prog.UnlockedAchievements) == 0 {
		t.Fatalf("GetProgression failed: rep=%+v out=%+v", rep, &prog)
	}

	var mountRep ret.ToggleMount_Reply
	if rep := call(ret.Rpc_ToggleMount, &ret.ToggleMount_Request{MountId: 1}, &mountRep); rep.Code != 0 || mountRep.ActiveMount != 1 {
		t.Fatalf("ToggleMount failed: rep=%+v out=%+v", rep, &mountRep)
	}
}

// TestGMGrantItemPersistedIdempotency verifies that repeating grant_item with the same RequestId
// never duplicates non-stackable or stackable items, survives Character reload, and prevents
// cross-path (bag-full -> mail fallback -> retry after freeing bag) double grants.
func TestGMGrantItemPersistedIdempotency(t *testing.T) {
	store := NewMemoryCharacterStore()
	mailSvc := NewMailService(NewMemoryMailStore(), MailServiceOptions{})
	svc := &Services{
		charStore: store,
		gameplay:  NewGameplayHub(mailSvc),
	}
	ctx := context.Background()
	c, err := store.Create(ctx, identity.AccountID(202), "s1", "GrantHero", "req-grant-hero")
	if err != nil {
		t.Fatalf("create character: %v", err)
	}
	charID := identity.CharacterID(c.GetId())

	runGrant := func(p *Player, cache *CharacterCache, reqID string, templateID uint64, count int32, viaMail bool) *pbi.AdminReply {
		payload, _ := json.Marshal(map[string]any{
			"characterId": int64(charID),
			"templateId":  templateID,
			"count":       count,
			"viaMail":     viaMail,
			"reason":      "gm_test",
		})
		ensureLoaded := func(ctx context.Context, _ identity.AccountID, _ identity.CharacterID, _ bool) (*model.Character, bool, error) {
			doc, loadErr := cache.LoadAllowDeleted(ctx)
			if loadErr != nil {
				return nil, false, loadErr
			}
			isNew := p.BindCharacter(cache)
			return doc, isNew, nil
		}
		return svc.execPlayerAdminOp(ctx, p, ensureLoaded, &pbi.PlayerAdminOp{
			CharacterId: int64(charID),
			Action:      "grant_item",
			Operator:    "gm_alice",
			RequestId:   reqID,
			Payload:     payload,
		})
	}

	p1 := NewPlayer()
	cache1 := NewCharacterCache(store, identity.AccountID(202), charID)

	// 1. Repeat grant of non-stackable sword (TplFrontierGreatsword) 5 times with same requestId -> exactly 1 sword added.
	for i := range 5 {
		rep := runGrant(p1, cache1, "gm-tx-sword-1", iface.TplFrontierGreatsword, 1, false)
		if rep.Code != 0 {
			t.Fatalf("grant non-stackable attempt %d failed: %+v", i, rep)
		}
	}
	bag1 := giface.GetMust[iface.IBag](p1)
	swordCount := 0
	for _, it := range bag1.ListBag(iface.BagAll) {
		if it.TemplateID == iface.TplFrontierGreatsword {
			swordCount++
		}
	}
	if swordCount != 1 {
		t.Fatalf("expected exactly 1 granted sword after 5 retries, got %d", swordCount)
	}

	// 2. Repeat grant of stackable potion (TplHealthPotion x3) 5 times with same requestId -> exactly count 3.
	for i := range 5 {
		rep := runGrant(p1, cache1, "gm-tx-potion-1", iface.TplHealthPotion, 3, false)
		if rep.Code != 0 {
			t.Fatalf("grant stackable attempt %d failed: %+v", i, rep)
		}
	}
	var potionTotal int32
	for _, it := range bag1.ListBag(iface.BagAll) {
		if it.TemplateID == iface.TplHealthPotion {
			potionTotal += it.Count
		}
	}
	if potionTotal != 3 {
		t.Fatalf("expected exactly 3 potions after 5 retries, got %d", potionTotal)
	}

	// 3. Reload fresh PlayerActor from store and replay both requestIds -> still 0 duplicates!
	p2 := NewPlayer()
	cache2 := NewCharacterCache(store, identity.AccountID(202), charID)
	if rep := runGrant(p2, cache2, "gm-tx-sword-1", iface.TplFrontierGreatsword, 1, false); rep.Code != 0 {
		t.Fatalf("replayed sword grant after reload failed: %+v", rep)
	}
	if rep := runGrant(p2, cache2, "gm-tx-potion-1", iface.TplHealthPotion, 3, false); rep.Code != 0 {
		t.Fatalf("replayed potion grant after reload failed: %+v", rep)
	}
	bag2 := giface.GetMust[iface.IBag](p2)
	swordCount, potionTotal = 0, 0
	for _, it := range bag2.ListBag(iface.BagAll) {
		if it.TemplateID == iface.TplFrontierGreatsword {
			swordCount++
		}
		if it.TemplateID == iface.TplHealthPotion {
			potionTotal += it.Count
		}
	}
	if swordCount != 1 || potionTotal != 3 {
		t.Fatalf("idempotency broken across reload: swords=%d potions=%d", swordCount, potionTotal)
	}

	// 4. Mail fallback records grant tx -> later retry with viaMail=false cannot double-grant into bag.
	if rep := runGrant(p2, cache2, "gm-tx-mail-1", iface.TplFrontierGreatsword, 1, true); rep.Code != 0 {
		t.Fatalf("mail grant failed: %+v", rep)
	}
	if rep := runGrant(p2, cache2, "gm-tx-mail-1", iface.TplFrontierGreatsword, 1, false); rep.Code != 0 {
		t.Fatalf("replayed mail grant as bag failed: %+v", rep)
	}
	swordCount = 0
	for _, it := range bag2.ListBag(iface.BagAll) {
		if it.TemplateID == iface.TplFrontierGreatsword {
			swordCount++
		}
	}
	if swordCount != 1 {
		t.Fatalf("mail-granted tx leaked into bag on retry: swords=%d", swordCount)
	}
}
