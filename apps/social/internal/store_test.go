package social

import (
	"context"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"grain_game/apps/social/internal/mock"
)

func TestSocialPersistenceRestartAndIncrementalDelta(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	store := mock.NewMemorySocialStore()

	// 1. FriendBook owned by FriendActor(1001) persists mutual friendship and restores cleanly across restart.
	fb1 := NewFriendBook(1001, nil, func() time.Time { return now })
	if err := fb1.AttachStore(ctx, store); err != nil {
		t.Fatal(err)
	}
	if err := fb1.AddFriend(1001, 2002); err != nil {
		t.Fatal(err)
	}

	fb1Reload := NewFriendBook(1001, nil, func() time.Time { return now.Add(time.Minute) })
	if err := fb1Reload.AttachStore(ctx, store); err != nil {
		t.Fatal(err)
	}
	fb2Reload := NewFriendBook(2002, nil, func() time.Time { return now.Add(time.Minute) })
	if err := fb2Reload.AttachStore(ctx, store); err != nil {
		t.Fatal(err)
	}
	if !fb1Reload.AreFriends(1001, 2002) || !fb2Reload.AreFriends(2002, 1001) {
		t.Fatal("friends not restored across FriendActor restart")
	}

	// 2. GuildState owned by GuildActor("guild_1") writes incremental deltas and isolates from other guilds.
	g1 := NewGuildState("guild_1", nil, func() time.Time { return now })
	if err := g1.AttachStore(ctx, store); err != nil {
		t.Fatal(err)
	}
	gid, err := g1.Create(1001, "DawnGuard")
	if err != nil {
		t.Fatal(err)
	}
	if err := g1.Join(gid, 2002); err != nil {
		t.Fatal(err)
	}
	if err := g1.SetRole(1001, 2002, RoleOfficer); err != nil {
		t.Fatal(err)
	}
	gSet, _ := store.LastGuildDelta["$set"].(bson.M)
	if gSet == nil || gSet["members.2002"] != uint8(RoleOfficer) {
		t.Fatalf("expected incremental guild member delta, got %#v", store.LastGuildDelta)
	}

	// Restart GuildActor("guild_1"): officer role persists and can kick newly joined member.
	g1Reload := NewGuildState(gid, nil, func() time.Time { return now.Add(time.Minute) })
	if err := g1Reload.AttachStore(ctx, store); err != nil {
		t.Fatal(err)
	}
	if err := g1Reload.Join(gid, 3003); err != nil {
		t.Fatal(err)
	}
	if err := g1Reload.Kick(2002, 3003); err != nil {
		t.Fatalf("expected restored officer to kick member, got %v", err)
	}

	// Independent GuildActor("guild_2") must NOT hydrate or allow operations against guild_1.
	g2 := NewGuildState("guild_2", nil, func() time.Time { return now.Add(time.Minute) })
	if err := g2.AttachStore(ctx, store); err != nil {
		t.Fatal(err)
	}
	if _, err := g2.Create(4004, "NightWatch"); err != nil {
		t.Fatal(err)
	}
	if err := g2.Join(gid, 5005); err != ErrNotFound {
		t.Fatalf("GuildActor(guild_2) must not touch unrelated guild %s, got %v", gid, err)
	}
	if err := g2.Join("guild_2", 5005); err != nil {
		t.Fatalf("expected GuildActor(guild_2) to allow join, got %v", err)
	}
}
