package housing_model

import (
	"testing"

	"github.com/chenxyzl/gsgen/gsmodel"
	"go.mongodb.org/mongo-driver/bson"
)

func TestEstateDocBSONRoundTripAndDirtyDelta(t *testing.T) {
	doc := new(EstateDoc)
	doc.SetId("estate_1")
	doc.SetPlotId("plot_frontier_1")
	doc.SetWorldId("w1")
	doc.SetSceneId("overworld")
	doc.SetPlotMinX(-600)
	doc.SetPlotMinY(200)
	doc.SetPlotMaxX(600)
	doc.SetPlotMaxY(1400)
	doc.SetOwner(1001)
	doc.SetPublicVisit(true)
	doc.SetVersion(1)

	acl := gsmodel.NewDMap[int64, uint8]()
	acl.Set(2002, 2)
	doc.SetAcl(acl)

	pls := gsmodel.NewDMap[string, *PlacementDoc]()
	pl := new(PlacementDoc)
	pl.SetId("st_1")
	pl.SetKind("building")
	pl.SetTemplateId(3001)
	pl.SetMinX(-100)
	pl.SetMinY(300)
	pl.SetMaxX(100)
	pl.SetMaxY(500)
	pls.Set("st_1", pl)
	doc.SetPlacements(pls)

	raw, err := bson.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var loaded EstateDoc
	if err := bson.Unmarshal(raw, &loaded); err != nil {
		t.Fatal(err)
	}
	loaded.CleanDirty()
	if loaded.IsDirty() {
		t.Fatal("expected clean after CleanDirty")
	}
	if loaded.GetOwner() != 1001 || loaded.GetAcl().Get(2002) != 2 || loaded.GetPlacements().Get("st_1").GetTemplateId() != 3001 {
		t.Fatalf("estate round-trip mismatch: %s", loaded.String())
	}

	// Mutating only one placement + version emits targeted $set
	loaded.GetPlacements().Get("st_1").SetRotDeg(90)
	loaded.SetVersion(2)
	delta := bson.M{}
	loaded.BuildBson(delta, "")
	set, _ := delta["$set"].(bson.M)
	if len(set) != 2 || set["version"] != uint64(2) || set["placements.st_1"] == nil {
		t.Fatalf("unexpected estate dirty delta: %#v", delta)
	}
}
