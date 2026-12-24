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
	base := c.EnsureBase()
	base.SetName("EmberHero")
	base.SetFaction(2)
	raw, err := bson.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var loaded Character
	if err := bson.Unmarshal(raw, &loaded); err != nil {
		t.Fatal(err)
	}
	if loaded.GetBase() == nil || loaded.GetBase().GetFaction() != 2 || loaded.GetBase().GetName() != "EmberHero" {
		t.Fatalf("expected faction=2 EmberHero, got %+v", loaded.String())
	}
}

func TestCharacterFullNestedBSONRoundTripAndDirtyDelta(t *testing.T) {
	c := new(Character)
	c.SetId(9002)
	c.SetOwner(101)
	c.SetSchema(1)
	c.SetStarterInit(true)

	base := c.EnsureBase()
	base.SetName("NestedHero")
	base.SetFaction(2)

	wallet := new(CharWallet)
	wallet.SetGold(500)
	wallet.SetGems(25)
	c.SetWallet(wallet)

	bag := new(CharBag)
	bag.EnsureContainers()
	sword := new(CharItem)
	sword.SetUid("sword_1")
	sword.SetTemplateId(101)
	sword.SetCount(1)
	bag.GetItems().Set("sword_1", sword)
	c.SetBag(bag)

	quests := new(CharQuests)
	quests.EnsureContainers()
	q := new(CharQuest)
	q.SetQuestId("q_frontier_hunt")
	q.SetAccepted(true)
	q.SetKills(1)
	quests.GetQuests().Set("q_frontier_hunt", q)
	c.SetQuests(quests)

	mounts := new(CharMounts)
	mounts.EnsureContainers()
	mounts.GetOwned().Set(1, true)
	mounts.SetActiveMount(1)
	c.SetMounts(mounts)

	raw, err := bson.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var loaded Character
	if err := bson.Unmarshal(raw, &loaded); err != nil {
		t.Fatal(err)
	}
	loaded.CleanDirty()
	if loaded.IsDirty() {
		t.Fatal("expected clean after CleanDirty")
	}
	if loaded.GetWallet().GetGold() != 500 || loaded.GetWallet().GetGems() != 25 || loaded.GetMounts().GetActiveMount() != 1 || !loaded.GetStarterInit() {
		t.Fatalf("scalar round-trip mismatch: %+v", loaded.String())
	}
	if got := loaded.GetBag().GetItems().Get("sword_1"); got == nil || got.GetTemplateId() != 101 {
		t.Fatalf("bag round-trip mismatch: %+v", got)
	}
	if !loaded.GetMounts().GetOwned().Get(1) {
		t.Fatal("owned mount round-trip mismatch")
	}

	// Mutating only one nested map entry must generate a single targeted $set for that map entry
	// without touching bag, wallet, mounts, or other entries.
	loaded.GetQuests().GetQuests().Get("q_frontier_hunt").SetKills(2)
	delta := bson.M{}
	loaded.BuildBson(delta, "")
	set, _ := delta["$set"].(bson.M)
	gotQuest, ok := set["quests.quests.q_frontier_hunt"].(*CharQuest)
	if len(set) != 1 || !ok || gotQuest.GetKills() != 2 {
		t.Fatalf("unexpected nested quest dirty delta: %#v", delta)
	}

	// Verify CleanDirty preserves parentLink for freshly attached absent sub-models:
	// attaching an absent CharAchievements + EnsureContainers + CleanDirty must leave
	// the document clean until an actual write occurs, then emit a targeted $set.
	loaded.CleanDirty()
	ach := new(CharAchievements)
	loaded.SetAchievements(ach)
	ach.EnsureContainers()
	loaded.CleanDirty()
	if loaded.IsDirty() {
		t.Fatal("expected clean after structural attach + CleanDirty")
	}
	ach.GetUnlocked().Set("first_blood", 12345)
	if !loaded.IsDirty() {
		t.Fatal("expected root dirty after mutating freshly attached sub-model container")
	}
	delta = bson.M{}
	loaded.BuildBson(delta, "")
	set, _ = delta["$set"].(bson.M)
	if len(set) != 1 || set["achievements.unlocked.first_blood"] != int64(12345) {
		t.Fatalf("unexpected freshly attached sub-model delta: %#v", delta)
	}
}
