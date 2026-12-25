package internal

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/testkit"
	pbi "grain_game/proto/gen/inner"
)

func TestGameAdminHandlerLifecycleItemsMailAndOps(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryCharacterStore()
	hub := newTestGameplayHub()
	svc := &Services{
		charStore: store,
		gameplay:  hub,
	}

	sys := testkit.StartGrainSystem(t, "",
		grain.WithKind(common.PlayerKind, svc.NewPlayer),
		grain.WithKind(common.AdminKind, svc.NewAdminActor),
	)
	svc.AttachSystem(sys)

	ch, err := store.Create(ctx, 1001, "s1", "AdminHero", "req-admin-1")
	if err != nil {
		t.Fatal(err)
	}
	charID := identity.CharacterID(ch.GetId())

	adminRef, err := sys.ClusterRef(common.AdminKind, common.AdminSingletonName)
	if err != nil {
		t.Fatal(err)
	}
	call := func(action, reqID string, body any) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(body)
		askCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		rep, err := grain.Ask[*pbi.AdminReply](askCtx, adminRef, &pbi.AdminCommand{
			Action: action, Operator: "gm_alice", RequestId: reqID, Payload: raw,
		})
		if err != nil {
			t.Fatalf("action %s ask failed: %v", action, err)
		}
		if rep.Code != 0 {
			t.Fatalf("action %s failed: code=%d msg=%s", action, rep.Code, rep.Msg)
		}
		var out map[string]any
		_ = json.Unmarshal(rep.Payload, &out)
		return out
	}

	// Notify AdminActor of account 1001 / charID online presence via Tell (same as AccountActor).
	adminRef.Tell(&pbi.OnlinePresenceUpdate{
		AccountId:      1001,
		CharacterId:    int64(charID),
		SessionId:      "sess-1",
		ConnGen:        1,
		LeaseUntilUnix: time.Now().Add(time.Minute).Unix(),
		Offline:        false,
	})

	// Wait briefly for OnlinePresenceUpdate delivery to AdminActor
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		summary := call("online_summary", "", map[string]any{})
		if summary["onlineCount"].(float64) == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// 1. List & Get character (routed through real Grain AdminKind -> PlayerKind!)
	listed := call("list_characters", "", map[string]any{"accountId": 1001})
	if len(listed["characters"].([]any)) != 1 {
		t.Fatalf("expected 1 character, got %+v", listed)
	}
	detail := call("get_character", "", map[string]any{"characterId": int64(charID)})
	if detail["online"] != true || detail["name"] != "AdminHero" {
		t.Fatalf("unexpected character detail: %+v", detail)
	}

	// 2. Grant item & revoke item via PlayerActor
	grant := call("grant_item", "req-grant-1", map[string]any{
		"characterId": int64(charID), "templateId": 2010001, "count": 5, "reason": "event",
	})
	if grant["delivered"] != "bag" {
		t.Fatalf("expected bag delivery, got %+v", grant)
	}
	rev := call("revoke_item", "", map[string]any{
		"characterId": int64(charID), "templateId": 2010001, "count": 3, "reason": "dup_fix",
	})
	if rev["removed"].(float64) != 3 {
		t.Fatalf("expected 3 items revoked, got %+v", rev)
	}

	// 3. Adjust gold (+500 then -200) -> immediately persisted to CharacterStore!
	adj1 := call("adjust_gold", "gold-1", map[string]any{"characterId": int64(charID), "delta": 500})
	adj2 := call("adjust_gold", "gold-2", map[string]any{"characterId": int64(charID), "delta": -200})
	if adj2["balance"].(float64) != adj1["balance"].(float64)-200 {
		t.Fatalf("unexpected gold balance progression: %+v -> %+v", adj1, adj2)
	}
	persistedChar, err := store.FindByID(ctx, charID)
	if err != nil || persistedChar.GetWallet() == nil || persistedChar.GetWallet().GetGold() != int64(adj2["balance"].(float64)) {
		t.Fatalf("expected GM gold adjustment immediately persisted, store=%+v err=%v", persistedChar, err)
	}

	// 4. Targeted GM mail + Global mail + List & Delete mail
	sent := call("send_mail", "gm-mail-1", map[string]any{
		"toCharacterId": uint64(charID), "title": "Compensation", "content": "Sorry for downtime", "gold": 300,
	})
	if sent["mailId"].(float64) <= 0 {
		t.Fatalf("expected mailId, got %+v", sent)
	}
	gm := call("send_global_mail", "gm-global-1", map[string]any{
		"serverId": "s1", "title": "Festival Gift", "content": "Happy launch!", "gold": 100,
	})
	if gm["globalMailId"].(float64) <= 0 {
		t.Fatalf("expected globalMailId, got %+v", gm)
	}
	mails := call("list_mails", "", map[string]any{"characterId": uint64(charID), "serverId": "s1"})
	if mails["total"].(float64) < 2 {
		t.Fatalf("expected at least 2 mails, got %+v", mails)
	}

	// 5. Broadcast notice + Online summary
	call("broadcast_notice", "", map[string]any{"text": "Maintenance in 5 minutes"})
	summary := call("online_summary", "", map[string]any{})
	if summary["onlineCount"].(float64) != 1 {
		t.Fatalf("expected 1 online session, got %+v", summary)
	}

	// 6. Soft-delete character -> hidden from ListByAccount & evicted!
	del := call("delete_character", "", map[string]any{"characterId": int64(charID), "reason": "player_request"})
	if del["deleted"] != true {
		t.Fatalf("expected deleted=true, got %+v", del)
	}
	remaining, _ := store.ListByAccount(ctx, 1001, "s1")
	if len(remaining) != 0 {
		t.Fatalf("soft-deleted character must not appear in ListByAccount, got %d", len(remaining))
	}
}

func TestAdminHandlerRoutesSingleCharacterOpsAndFlushesOnKick(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryCharacterStore()
	online := NewOnlineSessionManager(OnlineOptions{})
	ch, err := store.Create(ctx, 2002, "s1", "RoutedHero", "req-routed")
	if err != nil {
		t.Fatal(err)
	}
	charID := identity.CharacterID(ch.GetId())
	if err := online.CommitSelect(2002, charID, "sess-2", 1); err != nil {
		t.Fatal(err)
	}

	var routedActions []string
	var flushedChars []identity.CharacterID
	h := NewAdminHandler(store, online, nil, nil)
	h.execPlayerOp = func(_ context.Context, target identity.CharacterID, op *pbi.PlayerAdminOp) *pbi.AdminReply {
		if target != charID || op.CharacterId != int64(charID) {
			t.Fatalf("unexpected route target: target=%d op=%+v", target, op)
		}
		routedActions = append(routedActions, op.Action)
		return okReply(map[string]any{"characterId": int64(charID), "accountId": int64(2002), "routed": true})
	}
	h.flushPlayer = func(_ context.Context, target identity.CharacterID, _ string) {
		flushedChars = append(flushedChars, target)
	}

	for _, tc := range []struct {
		action string
		body   any
	}{
		{"get_character", map[string]any{"characterId": int64(charID)}},
		{"grant_item", map[string]any{"characterId": int64(charID), "templateId": 2010001, "count": 1}},
		{"revoke_item", map[string]any{"characterId": int64(charID), "templateId": 2010001, "count": 1}},
		{"adjust_gold", map[string]any{"characterId": int64(charID), "delta": 100}},
		{"delete_character", map[string]any{"characterId": int64(charID)}},
	} {
		raw, _ := json.Marshal(tc.body)
		rep := h.Handle(ctx, &pbi.AdminCommand{Action: tc.action, Payload: raw})
		if rep.Code != 0 {
			t.Fatalf("routed action %s failed: %+v", tc.action, rep)
		}
	}
	if len(routedActions) != 5 {
		t.Fatalf("expected all 5 single-character GM ops routed to PlayerActor, got %v", routedActions)
	}

	// Re-bind online session and verify kick_account flushes PlayerActor before eviction!
	_ = online.CommitSelect(2002, charID, "sess-3", 2)
	rawKick, _ := json.Marshal(map[string]any{"accountId": 2002, "reason": "test_kick"})
	if rep := h.Handle(ctx, &pbi.AdminCommand{Action: "kick_account", Payload: rawKick}); rep.Code != 0 {
		t.Fatalf("kick_account failed: %+v", rep)
	}
	if len(flushedChars) != 1 || flushedChars[0] != charID {
		t.Fatalf("expected PlayerFlush before kick eviction, got %v", flushedChars)
	}
}
