package trade_model

import (
	"testing"

	"github.com/chenxyzl/gsgen/gsmodel"
	"go.mongodb.org/mongo-driver/bson"
)

func TestTradeDocBSONRoundTripAndDirtyDelta(t *testing.T) {
	acc := new(AccountLedgerDoc)
	acc.SetId(1001)
	acc.SetGold(500)
	items := gsmodel.NewDMap[int64, *TradeItemDoc]()
	it := new(TradeItemDoc)
	it.SetUid(2000000000001)
	it.SetTemplateId(101)
	items.Set(2000000000001, it)
	acc.SetItems(items)

	raw, err := bson.Marshal(acc)
	if err != nil {
		t.Fatal(err)
	}
	var loaded AccountLedgerDoc
	if err := bson.Unmarshal(raw, &loaded); err != nil {
		t.Fatal(err)
	}
	loaded.CleanDirty()
	if loaded.GetGold() != 500 || loaded.GetItems().Get(2000000000001).GetTemplateId() != 101 {
		t.Fatalf("account ledger round-trip mismatch: %s", loaded.String())
	}

	loaded.SetGold(350)
	loaded.GetItems().Remove(2000000000001)
	delta := bson.M{}
	loaded.BuildBson(delta, "")
	set, _ := delta["$set"].(bson.M)
	unset, _ := delta["$unset"].(bson.M)
	if set["gold"] != int64(350) || unset["items.2000000000001"] == nil {
		t.Fatalf("unexpected ledger dirty delta: %#v", delta)
	}

	l := new(ListingDoc)
	l.SetId("auc_1")
	l.SetSeller(1001)
	l.SetItemUid(2000000000001)
	l.SetItemTemplateId(101)
	l.SetPriceGold(150)
	l.SetStatus("open")
	lRaw, err := bson.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	var loadedL ListingDoc
	if err := bson.Unmarshal(lRaw, &loadedL); err != nil {
		t.Fatal(err)
	}
	loadedL.CleanDirty()
	loadedL.SetStatus("sold")
	loadedL.SetBuyer(2002)
	lDelta := bson.M{}
	loadedL.BuildBson(lDelta, "")
	lSet, _ := lDelta["$set"].(bson.M)
	if len(lSet) != 2 || lSet["status"] != "sold" || lSet["buyer"] != int64(2002) {
		t.Fatalf("unexpected listing dirty delta: %#v", lDelta)
	}
}
