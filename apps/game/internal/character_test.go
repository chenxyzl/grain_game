package internal

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/mongo_helper"
)

func TestCharacterBSON(t *testing.T) {
	c := new(model.Character)
	c.SetId(1<<62 + 1)
	c.SetOwner(1<<62 + 2)
	c.SetSchema(characterSchema)
	c.EnsureBase().SetName("测试")
	b, err := bson.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var got model.Character
	if err = bson.Unmarshal(b, &got); err != nil || got.GetId() != c.GetId() || got.GetOwner() != c.GetOwner() || got.GetBase() == nil || got.GetBase().GetName() != c.GetBase().GetName() || got.GetSchema() != c.GetSchema() {
		t.Fatalf("got %+v, %v", &got, err)
	}
}

func TestCharacterIsolation(t *testing.T) {
	uri := os.Getenv("GRAIN_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("set GRAIN_TEST_MONGO_URI for isolated database test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Disconnect(context.Background())
	db := client.Database("grain_test_" + primitive.NewObjectID().Hex())
	defer func() {
		if err := db.Drop(ctx); err != nil {
			t.Error(err)
		}
	}()
	s := Services{players: db.Collection("player"), characters: db.Collection("character")}
	fresh, err := s.load(72, false)
	if err != nil || fresh.GetBase().GetName() != "Guest" || fresh.IsDirty() {
		t.Fatalf("first visit: %v", err)
	}
	const owner identity.AccountID = 12
	a, err := s.createCharacter(ctx, owner, "甲")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.createCharacter(ctx, owner, "乙")
	if err != nil || a.GetId() == b.GetId() {
		t.Fatalf("second character: %v", err)
	}
	for _, c := range []*model.Character{a, b} {
		got, err := s.ownedCharacter(ctx, owner, identity.CharacterID(c.GetId()))
		if err != nil || got.IsDirty() || c.IsDirty() || got.GetId() != c.GetId() || got.GetOwner() != c.GetOwner() || got.GetBase() == nil || got.GetBase().GetName() != c.GetBase().GetName() || got.GetSchema() != c.GetSchema() {
			t.Fatalf("read: %+v %v", got, err)
		}
	}
	a.EnsureBase().SetName("改名")
	if err := mongo_helper.SaveDirty(ctx, s.characters, bson.M{"_id": a.GetId(), "accountId": 13}, a); !errors.Is(err, mongo.ErrNoDocuments) || !a.IsDirty() {
		t.Fatalf("failed save lost dirty state: %v", err)
	}
	if err := mongo_helper.SaveDirty(ctx, s.characters, bson.M{"_id": a.GetId(), "accountId": owner}, a); err != nil || a.IsDirty() {
		t.Fatalf("retry: %v", err)
	}
	// A guest with the same numeric ID must remain a separate document.
	if _, err = s.players.InsertOne(ctx, bson.M{"_id": identity.CharacterID(a.GetId()), "days": 7, "base": bson.M{"name": "Guest", "extra": true}}); err != nil {
		t.Fatal(err)
	}
	for _, other := range []identity.AccountID{0, 13} {
		if _, err = s.ownedCharacter(ctx, other, identity.CharacterID(a.GetId())); !errors.Is(err, mongo.ErrNoDocuments) {
			t.Fatalf("unexpected ownership: %v", err)
		}
	}
	if _, err = s.characters.UpdateByID(ctx, identity.CharacterID(a.GetId()), bson.M{"$set": bson.M{"schemaVersion": characterSchema + 1}}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ownedCharacter(ctx, owner, identity.CharacterID(a.GetId())); !errors.Is(err, errCharacterSchema) {
		t.Fatalf("future schema: %v", err)
	}
	errs := make(chan error, 16)
	for range cap(errs) {
		go func() { _, e := s.load(uint64(a.GetId()), true); errs <- e }()
	}
	for range cap(errs) {
		if e := <-errs; e != nil {
			t.Fatal(e)
		}
	}
	if err = s.players.FindOne(ctx, bson.M{"_id": a.GetId(), "base.extra": true}).Err(); err != nil {
		t.Fatalf("unknown field lost: %v", err)
	}
	if err = db.Collection("character").Drop(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ownedCharacter(ctx, owner, identity.CharacterID(a.GetId())); !errors.Is(err, mongo.ErrNoDocuments) {
		t.Fatalf("guest fallback: %v", err)
	}
	old, err := s.load(uint64(a.GetId()), false)
	if err != nil || old.GetDays() != 8 || old.GetBase().GetName() != "Guest" {
		t.Fatalf("legacy rollback: %+v %v", old, err)
	}
}

func TestNestedDirtyPaths(t *testing.T) {
	p := new(model.Player)
	p.SetBase(new(model.Base))
	p.SetGame(new(model.Game))
	p.GetGame().SetMailbox(new(model.Mailbox))
	p.CleanDirty()
	p.GetBase().SetName("Guest")
	p.GetGame().GetMailbox().SetLastGlobalMailTime(9)
	m := bson.M{}
	p.BuildBson(m, "")
	want := bson.M{"$set": bson.M{"base.name": "Guest", "game.mailbox.last_global_mail_time": uint64(9)}}
	if !reflect.DeepEqual(m, want) {
		t.Fatalf("delta: %#v", m)
	}
	p.CleanDirty()
	p.GetGame().SetBag(new(model.Bag))
	p.CleanDirty()
	p.GetGame().GetBag().SetItems(nil)
	m = bson.M{}
	p.BuildBson(m, "")
	if _, ok := m["$unset"].(bson.M)["game.bag.items"]; !ok {
		t.Fatalf("first field: %#v", m)
	}
}

func TestAbsentChildren(t *testing.T) {
	p := new(model.Player)
	p.SetUid(10)
	p.SetBase(new(model.Base))
	raw, err := bson.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = bson.Raw(raw).LookupErr("game"); err == nil {
		t.Fatal("expected absent game")
	}
}
