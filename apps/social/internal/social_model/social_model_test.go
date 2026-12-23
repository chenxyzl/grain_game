package social_model

import (
	"testing"

	"github.com/chenxyzl/gsgen/gsmodel"
	"go.mongodb.org/mongo-driver/bson"
)

func TestSocialDocBSONRoundTripAndDirtyDelta(t *testing.T) {
	fl := new(FriendListDoc)
	fl.SetId(1001)
	fm := gsmodel.NewDMap[int64, bool]()
	fm.Set(2002, true)
	fl.SetFriends(fm)

	raw, err := bson.Marshal(fl)
	if err != nil {
		t.Fatal(err)
	}
	var loadedFL FriendListDoc
	if err := bson.Unmarshal(raw, &loadedFL); err != nil {
		t.Fatal(err)
	}
	loadedFL.CleanDirty()
	if !loadedFL.GetFriends().Get(2002) {
		t.Fatalf("friend list round-trip mismatch: %s", loadedFL.String())
	}
	loadedFL.GetFriends().Set(3003, true)
	flDelta := bson.M{}
	loadedFL.BuildBson(flDelta, "")
	flSet, _ := flDelta["$set"].(bson.M)
	if len(flSet) != 1 || flSet["friends.3003"] != true {
		t.Fatalf("unexpected friend dirty delta: %#v", flDelta)
	}

	g := new(GuildDoc)
	g.SetId("guild_1")
	g.SetName("DawnGuard")
	members := gsmodel.NewDMap[int64, uint8]()
	members.Set(1001, 3)
	members.Set(2002, 1)
	g.SetMembers(members)

	gRaw, err := bson.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	var loadedG GuildDoc
	if err := bson.Unmarshal(gRaw, &loadedG); err != nil {
		t.Fatal(err)
	}
	loadedG.CleanDirty()
	if loadedG.GetName() != "DawnGuard" || loadedG.GetMembers().Get(1001) != 3 {
		t.Fatalf("guild round-trip mismatch: %s", loadedG.String())
	}
	loadedG.GetMembers().Set(2002, 2)
	gDelta := bson.M{}
	loadedG.BuildBson(gDelta, "")
	gSet, _ := gDelta["$set"].(bson.M)
	if len(gSet) != 1 || gSet["members.2002"] != uint8(2) {
		t.Fatalf("unexpected guild dirty delta: %#v", gDelta)
	}
}
