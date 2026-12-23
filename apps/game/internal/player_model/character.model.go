package player_model

import "github.com/chenxyzl/gsgen/gsmodel"

type CharItem struct {
	gsmodel.DirtyModel `bson:"-"`
	uid                string `bson:"uid"`
	templateId         uint64 `bson:"templateId"`
	count              int32  `bson:"count"`
}

type CharQuest struct {
	gsmodel.DirtyModel `bson:"-"`
	questId            string `bson:"questId"`
	accepted           bool   `bson:"accepted"`
	kills              int32  `bson:"kills"`
	completed          bool   `bson:"completed"`
	claimed            bool   `bson:"claimed"`
}

type Character struct {
	gsmodel.DirtyModel `bson:"-"`
	id                 int64                             `bson:"_id"`
	owner              int64                             `bson:"accountId"`
	schema             int                               `bson:"schemaVersion"`
	name               string                            `bson:"name"`
	serverId           string                            `bson:"serverId,omitempty"`
	requestId          string                            `bson:"requestId,omitempty"`
	mapId              string                            `bson:"mapId,omitempty"`
	sceneId            string                            `bson:"sceneId,omitempty"`
	posX               int32                             `bson:"posX"`
	posY               int32                             `bson:"posY"`
	saveVersion        int64                             `bson:"saveVersion"`
	deleted            bool                              `bson:"deleted,omitempty"`
	deletedAt          int64                             `bson:"deletedAt,omitempty"`
	gold               int64                             `bson:"gold,omitempty"`
	faction            uint32                            `bson:"faction,omitempty"`
	gems               int64                             `bson:"gems,omitempty"`
	activeMount        uint32                            `bson:"activeMount,omitempty"`
	starterInit        bool                              `bson:"starterInit,omitempty"`
	bag                *gsmodel.DMap[string, *CharItem]  `bson:"bag,omitempty"`
	equipped           *gsmodel.DMap[string, *CharItem]  `bson:"equipped,omitempty"`
	quests             *gsmodel.DMap[string, *CharQuest] `bson:"quests,omitempty"`
	seenKills          *gsmodel.DMap[string, bool]       `bson:"seenKills,omitempty"`
	ownedMounts        *gsmodel.DMap[uint32, bool]       `bson:"ownedMounts,omitempty"`
	achievements       *gsmodel.DMap[string, int64]      `bson:"achievements,omitempty"`
	seenWalletTx       *gsmodel.DMap[string, bool]       `bson:"seenWalletTx,omitempty"`
}
