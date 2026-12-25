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

	svc1 := NewSocialService(nil, func() time.Time { return now })
	if err := svc1.AttachStore(ctx, store); err != nil {
		t.Fatal(err)
	}
	if err := svc1.AddFriend(1001, 2002); err != nil {
		t.Fatal(err)
	}
	gid, err := svc1.CreateGuild(1001, "DawnGuard")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc1.JoinGuild(gid, 2002); err != nil {
		t.Fatal(err)
	}
	if err := svc1.SetGuildRole(1001, 2002, RoleOfficer); err != nil {
		t.Fatal(err)
	}
	gSet, _ := store.LastGuildDelta["$set"].(bson.M)
	if gSet == nil || gSet["members.2002"] != uint8(RoleOfficer) {
		t.Fatalf("expected incremental guild member delta, got %#v", store.LastGuildDelta)
	}

	// Restart into a brand-new SocialService hydrated from store.
	svc2 := NewSocialService(nil, func() time.Time { return now.Add(time.Minute) })
	if err := svc2.AttachStore(ctx, store); err != nil {
		t.Fatal(err)
	}
	if !svc2.AreFriends(1001, 2002) || !svc2.AreFriends(2002, 1001) {
		t.Fatal("friends not restored across restart")
	}
	// Officer 2002 can kick a newly joined member 3003 after restart, proving guild role persisted.
	if err := svc2.JoinGuild(gid, 3003); err != nil {
		t.Fatal(err)
	}
	if err := svc2.KickFromGuild(2002, 3003); err != nil {
		t.Fatalf("expected restored officer to kick member, got %v", err)
	}
	// Creating a new guild after restart must not collide with existing guild IDs.
	gid2, err := svc2.CreateGuild(4004, "NightWatch")
	if err != nil {
		t.Fatal(err)
	}
	if gid2 == gid {
		t.Fatalf("guild ID collided after restart: %s", gid2)
	}

	// Verify sharded FriendActor & GuildActor hydrate ONLY their own entity document.
	friendOnly := NewSocialService(nil, nil)
	if err := friendOnly.AttachStoreForFriend(ctx, store, 1001); err != nil {
		t.Fatal(err)
	}
	if !friendOnly.AreFriends(1001, 2002) {
		t.Fatal("expected sharded FriendActor to hydrate char 1001 friend list")
	}
	guildOnly := NewSocialService(nil, nil)
	if err := guildOnly.AttachStoreForGuild(ctx, store, gid2); err != nil {
		t.Fatal(err)
	}
	if err := guildOnly.JoinGuild(gid, 5005); err != ErrNotFound {
		t.Fatalf("sharded GuildActor(%s) must not hydrate unrelated guild %s, got %v", gid2, gid, err)
	}
	if err := guildOnly.JoinGuild(gid2, 5005); err != nil {
		t.Fatalf("expected sharded GuildActor(%s) to allow join, got %v", gid2, err)
	}
}
