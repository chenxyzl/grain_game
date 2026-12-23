package trade_model

import "github.com/chenxyzl/gsgen/gsmodel"

type TradeItemDoc struct {
	gsmodel.DirtyModel `bson:"-"`
	uid                string `bson:"uid"`
	templateId         uint64 `bson:"templateId"`
}

type AccountLedgerDoc struct {
	gsmodel.DirtyModel `bson:"-"`
	id                 int64                                `bson:"_id"`
	gold               int64                                `bson:"gold"`
	items              *gsmodel.DMap[string, *TradeItemDoc] `bson:"items,omitempty"`
}

type ListingDoc struct {
	gsmodel.DirtyModel `bson:"-"`
	id                 string `bson:"_id"`
	seller             int64  `bson:"seller"`
	itemUid            string `bson:"itemUid"`
	itemTemplateId     uint64 `bson:"itemTemplateId"`
	priceGold          int64  `bson:"priceGold"`
	status             string `bson:"status"`
	buyer              int64  `bson:"buyer,omitempty"`
	createdAt          int64  `bson:"createdAt"`
}
