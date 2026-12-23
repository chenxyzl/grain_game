package player_model

import "github.com/chenxyzl/gsgen/gsmodel"

type Character struct {
	gsmodel.DirtyModel `bson:"-"`
	id                 int64  `bson:"_id"`
	owner              int64  `bson:"accountId"`
	schema             int    `bson:"schemaVersion"`
	name               string `bson:"name"`
	serverId           string `bson:"serverId,omitempty"`
	requestId          string `bson:"requestId,omitempty"`
	mapId              string `bson:"mapId,omitempty"`
	sceneId            string `bson:"sceneId,omitempty"`
	posX               int32  `bson:"posX"`
	posY               int32  `bson:"posY"`
	saveVersion        int64  `bson:"saveVersion"`
	deleted            bool   `bson:"deleted,omitempty"`
	deletedAt          int64  `bson:"deletedAt,omitempty"`
	gold               int64  `bson:"gold,omitempty"`
	faction            uint32 `bson:"faction,omitempty"`
}
