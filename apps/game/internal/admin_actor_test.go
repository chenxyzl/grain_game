package internal

import (
	"context"
	"encoding/json"
	"testing"

	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func TestGameAdminHandlerLifecycleItemsMailAndOps(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryCharacterStore()
	online := NewOnlineSessionManager(OnlineOptions{})
	hub := NewGameplayHub(nil)

	ch, err := store.Create(ctx, 1001, "s1", "AdminHero", "req-admin-1")
	if err != nil {
		t.Fatal(err)
	}
	charID := identity.CharacterID(ch.GetId())
	if err := online.CommitSelect(1001, charID, "sess-1", 1); err != nil {
		t.Fatal(err)
	}

	var kickedAccs []identity.AccountID
	var leftChars []identity.CharacterID
	var broadcasts int
	h := NewAdminHandler(store, online, hub)
	h.kick = func(acc identity.AccountID, _ string) { kickedAccs = append(kickedAccs, acc) }
	h.leave = func(cid identity.CharacterID, _ int64) { leftChars = append(leftChars, cid) }
	h.broadcast = func(ret.Rpc_Id, []byte) { broadcasts++ }

	call := func(action, reqID string, body any) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(body)
		rep := h.Handle(ctx, &pbi.AdminCommand{Action: action, Operator: "gm_alice", RequestId: reqID, Payload: raw})
		if rep.Code != 0 {
			t.Fatalf("action %s failed: code=%d msg=%s", action, rep.Code, rep.Msg)
		}
		var out map[string]any
		_ = json.Unmarshal(rep.Payload, &out)
		return out
	}

	// 1. List & Get character
	listed := call("list_characters", "", map[string]any{"accountId": 1001})
	if len(listed["characters"].([]any)) != 1 {
		t.Fatalf("expected 1 character, got %+v", listed)
	}
	detail := call("get_character", "", map[string]any{"characterId": int64(charID)})
	if detail["online"] != true || detail["name"] != "AdminHero" {
		t.Fatalf("unexpected character detail: %+v", detail)
	}

	// 2. Grant item & revoke item
	grant := call("grant_item", "req-grant-1", map[string]any{
		"characterId": int64(charID), "templateId": 601, "count": 5, "reason": "event",
	})
	if grant["delivered"] != "bag" {
		t.Fatalf("expected bag delivery, got %+v", grant)
	}
	rev := call("revoke_item", "", map[string]any{
		"characterId": int64(charID), "templateId": 601, "count": 3, "reason": "dup_fix",
	})
	if rev["removed"].(float64) != 3 {
		t.Fatalf("expected 3 items revoked, got %+v", rev)
	}

	// 3. Adjust gold (+500 then -200)
	adj1 := call("adjust_gold", "gold-1", map[string]any{"characterId": int64(charID), "delta": 500})
	adj2 := call("adjust_gold", "gold-2", map[string]any{"characterId": int64(charID), "delta": -200})
	if adj2["balance"].(float64) != adj1["balance"].(float64)-200 {
		t.Fatalf("unexpected gold balance progression: %+v -> %+v", adj1, adj2)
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
		t.Fatalf("expected at least 2 mails (welcome+gm+global), got %+v", mails)
	}

	// 5. Broadcast notice + Online summary
	call("broadcast_notice", "", map[string]any{"text": "Maintenance in 5 minutes"})
	if broadcasts != 1 {
		t.Fatalf("expected 1 broadcast, got %d", broadcasts)
	}
	summary := call("online_summary", "", map[string]any{})
	if summary["onlineCount"].(float64) != 1 {
		t.Fatalf("expected 1 online session, got %+v", summary)
	}

	// 6. Soft-delete character -> hidden from ListByAccount, evicted online, kicked & left World!
	del := call("delete_character", "", map[string]any{"characterId": int64(charID), "reason": "player_request"})
	if del["deleted"] != true {
		t.Fatalf("expected deleted=true, got %+v", del)
	}
	remaining, _ := store.ListByAccount(ctx, 1001, "s1")
	if len(remaining) != 0 {
		t.Fatalf("soft-deleted character must not appear in ListByAccount, got %d", len(remaining))
	}
	if len(kickedAccs) != 1 || kickedAccs[0] != 1001 || len(leftChars) != 1 || leftChars[0] != charID {
		t.Fatalf("expected kick+leave on character deletion, kicked=%v left=%v", kickedAccs, leftChars)
	}
}
