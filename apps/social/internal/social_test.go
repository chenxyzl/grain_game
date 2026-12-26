package social

import (
	"context"
	"errors"
	"strings"
	"testing"

	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/identity"
	"grain_game/apps/social/internal/mock"
)

func TestD02SocialCrossGateDeliveryPartyLeaveAndGuildPermissions(t *testing.T) {
	type delivery struct {
		gate string
		to   identity.CharacterID
		msg  ChatMessage
	}
	var inbox []delivery
	deliver := func(gateID string, recipient identity.CharacterID, msg ChatMessage) {
		inbox = append(inbox, delivery{gate: gateID, to: recipient, msg: msg})
	}

	const p1, p2, p3 identity.CharacterID = 101, 102, 103

	// 1. Friends & cross-Gate private whisper (FriendBook owned by FriendActor)
	friends := NewFriendBook(p1, deliver, nil)
	friends.BindOnline(p1, "gate-1")
	friends.BindOnline(p2, "gate-2")
	if err := friends.AddFriend(p1, p2); err != nil || !friends.AreFriends(p2, p1) {
		t.Fatal("mutual friendship failed")
	}
	if err := friends.SendPrivateChat(p1, p2, "hello across gates"); err != nil {
		t.Fatal(err)
	}
	if len(inbox) != 1 || inbox[0].gate != "gate-2" || inbox[0].to != p2 {
		t.Fatalf("cross-gate whisper failed: %+v", inbox)
	}

	// 2. Party across 3 Gates -> leave party transfers leadership & stops party chat to leaver
	party := NewPartyState("party_1", deliver, nil)
	party.BindOnline(p1, "gate-1")
	party.BindOnline(p2, "gate-2")
	party.BindOnline(p3, "gate-3")
	pid, err := party.Create(p1)
	if err != nil {
		t.Fatal(err)
	}
	_ = party.Join(pid, p2)
	_ = party.Join(pid, p3)
	if err := party.Leave(p1); err != nil {
		t.Fatal(err)
	}
	if leader, ok := party.Leader(); !ok || leader != p2 {
		t.Fatalf("expected p2 promoted to leader, got %d %v", leader, ok)
	}
	inbox = nil
	if err := party.SendPartyChat(p2, "dungeon ready"); err != nil {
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

	// 3. Guild permissions: member cannot kick; promoted officer CAN kick; demoted officer CANNOT kick
	guild := NewGuildState("guild_1", deliver, nil)
	gid, err := guild.Create(p1, "Frontier Guard")
	if err != nil {
		t.Fatal(err)
	}
	_ = guild.Join(gid, p2)
	_ = guild.Join(gid, p3)
	if err := guild.Kick(p2, p3); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("member p2 must not kick p3: %v", err)
	}
	if err := guild.SetRole(p1, p2, RoleOfficer); err != nil {
		t.Fatal(err)
	}
	if err := guild.Kick(p2, p3); err != nil {
		t.Fatalf("officer p2 should kick member p3: %v", err)
	}
	_ = guild.Join(gid, p3)
	if err := guild.SetRole(p1, p2, RoleMember); err != nil {
		t.Fatal(err)
	}
	if err := guild.Kick(p2, p3); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("demoted p2 must not kick p3: %v", err)
	}
}

func TestI04SocialWordFilterAndGuildNameUniqueness(t *testing.T) {
	ctx := context.Background()
	store := mock.NewMemorySocialStore()
	var delivered []ChatMessage
	deliver := func(_ string, _ identity.CharacterID, msg ChatMessage) {
		delivered = append(delivered, msg)
	}

	// 1. Sensitive guild name blocked with ErrGuildNameSensitive.
	g1 := NewGuildState("guild_a", deliver, nil)
	if err := g1.AttachStore(ctx, store); err != nil {
		t.Fatal(err)
	}
	if _, err := g1.Create(1, "GM_Admin_Squad"); !errors.Is(err, errcode.ErrGuildNameSensitive) {
		t.Fatalf("expected ErrGuildNameSensitive, got %v", err)
	}

	// 2. Guild name uniqueness enforced across independent GuildActors via DB unique index (case & full-width folded).
	if _, err := g1.Create(1, "Dawn Knights"); err != nil {
		t.Fatalf("first CreateGuild failed: %v", err)
	}
	g2 := NewGuildState("guild_b", deliver, nil)
	if err := g2.AttachStore(ctx, store); err != nil {
		t.Fatal(err)
	}
	if _, err := g2.Create(2, "ｄａｗｎ knights"); !errors.Is(err, errcode.ErrGuildNameTaken) {
		t.Fatalf("expected ErrGuildNameTaken for normalized duplicate across GuildActors, got %v", err)
	}

	// 3. Chat messages mask sensitive words while preserving clean text.
	friends := NewFriendBook(1, deliver, nil)
	friends.BindOnline(1, "gate-1")
	friends.BindOnline(2, "gate-1")
	if err := friends.SendPrivateChat(1, 2, "Try this b.a.d_word tool!"); err != nil {
		t.Fatalf("SendPrivateChat failed: %v", err)
	}
	if len(delivered) != 1 || strings.Contains(strings.ToLower(delivered[0].Text), "bad") || !strings.Contains(delivered[0].Text, "*") {
		t.Fatalf("expected chat message masked, got %+v", delivered)
	}
}
