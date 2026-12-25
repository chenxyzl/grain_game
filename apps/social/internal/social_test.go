package social

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/identity"
)

func TestD02SocialCrossGateDeliveryPartyLeaveAndGuildPermissions(t *testing.T) {
	type delivery struct {
		gate string
		to   identity.CharacterID
		msg  ChatMessage
	}
	var mu sync.Mutex
	var inbox []delivery
	svc := NewSocialService(func(gateID string, recipient identity.CharacterID, msg ChatMessage) {
		mu.Lock()
		inbox = append(inbox, delivery{gate: gateID, to: recipient, msg: msg})
		mu.Unlock()
	}, nil)

	const p1, p2, p3 identity.CharacterID = 101, 102, 103
	svc.BindOnline(p1, "gate-1")
	svc.BindOnline(p2, "gate-2")
	svc.BindOnline(p3, "gate-3")

	// 1. Friends & cross-Gate private whisper (gate-1 -> gate-2)
	if err := svc.AddFriend(p1, p2); err != nil || !svc.AreFriends(p2, p1) {
		t.Fatal("mutual friendship failed")
	}
	if err := svc.SendPrivateChat(p1, p2, "hello across gates"); err != nil {
		t.Fatal(err)
	}
	if len(inbox) != 1 || inbox[0].gate != "gate-2" || inbox[0].to != p2 {
		t.Fatalf("cross-gate whisper failed: %+v", inbox)
	}

	// 2. Party across 3 Gates -> leave party transfers leadership & immediately stops party chat to leaver
	pid, err := svc.CreateParty(p1)
	if err != nil {
		t.Fatal(err)
	}
	_ = svc.JoinParty(pid, p2)
	_ = svc.JoinParty(pid, p3)
	if err := svc.LeaveParty(p1); err != nil {
		t.Fatal(err)
	}
	if leader, ok := svc.PartyLeader(pid); !ok || leader != p2 {
		t.Fatalf("expected p2 promoted to leader, got %d %v", leader, ok)
	}
	inbox = nil
	if err := svc.SendPartyChat(p2, "dungeon ready"); err != nil {
		t.Fatal(err)
	}
	if len(inbox) != 2 {
		t.Fatalf("expected party chat delivered only to p2(gate-2) and p3(gate-3), got %+v", inbox)
	}
	for _, d := range inbox {
		if d.to == p1 {
			t.Fatal("ex-party member p1 must not receive party chat")
		}
	}

	// 3. Guild permissions: member cannot kick; promoted officer CAN kick; demoted officer CANNOT kick!
	gid, err := svc.CreateGuild(p1, "Frontier Guard")
	if err != nil {
		t.Fatal(err)
	}
	_ = svc.JoinGuild(gid, p2)
	_ = svc.JoinGuild(gid, p3)
	if err := svc.KickFromGuild(p2, p3); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("member p2 must not kick p3: %v", err)
	}
	if err := svc.SetGuildRole(p1, p2, RoleOfficer); err != nil {
		t.Fatal(err)
	}
	if err := svc.KickFromGuild(p2, p3); err != nil {
		t.Fatalf("officer p2 should kick member p3: %v", err)
	}
	// Re-add p3, demote p2 back to member -> kick immediately rejected again!
	_ = svc.JoinGuild(gid, p3)
	if err := svc.SetGuildRole(p1, p2, RoleMember); err != nil {
		t.Fatal(err)
	}
	if err := svc.KickFromGuild(p2, p3); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("demoted p2 must not kick p3: %v", err)
	}
}

func TestI04SocialWordFilterAndGuildNameUniqueness(t *testing.T) {
	var delivered []ChatMessage
	svc := NewSocialService(func(_ string, _ identity.CharacterID, msg ChatMessage) {
		delivered = append(delivered, msg)
	}, nil)
	svc.BindOnline(1, "gate-1")
	svc.BindOnline(2, "gate-1")

	// 1. Sensitive guild name blocked with ErrGuildNameSensitive.
	if _, err := svc.CreateGuild(1, "GM_Admin_Squad"); !errors.Is(err, errcode.ErrGuildNameSensitive) {
		t.Fatalf("expected ErrGuildNameSensitive, got %v", err)
	}

	// 2. Guild name uniqueness ignores case and full-width ASCII.
	if _, err := svc.CreateGuild(1, "Dawn Knights"); err != nil {
		t.Fatalf("first CreateGuild failed: %v", err)
	}
	if _, err := svc.CreateGuild(2, "ｄａｗｎ knights"); !errors.Is(err, errcode.ErrGuildNameTaken) {
		t.Fatalf("expected ErrGuildNameTaken for normalized duplicate, got %v", err)
	}

	// 3. Chat messages mask sensitive words while preserving clean text.
	if err := svc.SendPrivateChat(1, 2, "Try this b.a.d_word tool!"); err != nil {
		t.Fatalf("SendPrivateChat failed: %v", err)
	}
	if len(delivered) != 1 || strings.Contains(strings.ToLower(delivered[0].Text), "bad") || !strings.Contains(delivered[0].Text, "*") {
		t.Fatalf("expected chat message masked, got %+v", delivered)
	}
}
