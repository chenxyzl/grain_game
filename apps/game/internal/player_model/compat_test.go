package player_model

import (
	"testing"

	"github.com/chenxyzl/gsgen/gsmodel"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/bsontype"
)

func TestMailboxArray(t *testing.T) {
	ids := gsmodel.NewDList[uint64]()
	ids.Append(23, 45)
	m := new(Mailbox)
	m.SetMailIds(ids)
	raw, err := bson.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if got := bson.Raw(raw).Lookup("mail_ids").Type; got != bsontype.Array {
		t.Fatalf("mail_ids encoded as %v", got)
	}
	var loaded Mailbox
	if err := bson.Unmarshal(raw, &loaded); err != nil {
		t.Fatal(err)
	}
	if loaded.GetMailIds().Len() != 2 || loaded.GetMailIds().Get(1) != 45 {
		t.Fatal("mail ids changed")
	}
	loaded.CleanDirty()
	loaded.GetMailIds().Set(1, 99)
	delta := bson.M{}
	loaded.BuildBson(delta, "")
	set, _ := delta["$set"].(bson.M)
	if len(set) != 1 || set["mail_ids.1"] != uint64(99) {
		t.Fatalf("unexpected list delta: %#v", delta)
	}
}

func TestReplaceCleanChild(t *testing.T) {
	p := new(Player)
	old := new(Base)
	p.SetBase(old)
	p.CleanDirty()
	next := new(Base)
	next.SetName("new")
	next.CleanDirty()
	p.SetBase(next)
	delta := bson.M{}
	p.BuildBson(delta, "")
	set, _ := delta["$set"].(bson.M)
	if len(set) != 1 || set["base"] != next {
		t.Fatalf("missing full child replacement: %#v", delta)
	}
	p.CleanDirty()
	old.SetName("detached")
	if p.IsDirty() {
		t.Fatal("detached child marked parent dirty")
	}
}

func TestCharacterFactionBSONRoundTrip(t *testing.T) {
	c := new(Character)
	c.SetId(9001)
	c.SetOwner(100)
	c.SetSchema(1)
	c.SetName("EmberHero")
	c.SetFaction(2)
	raw, err := bson.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var loaded Character
	if err := bson.Unmarshal(raw, &loaded); err != nil {
		t.Fatal(err)
	}
	if loaded.GetFaction() != 2 || loaded.GetName() != "EmberHero" {
		t.Fatalf("expected faction=2 EmberHero, got faction=%d name=%q", loaded.GetFaction(), loaded.GetName())
	}
}
