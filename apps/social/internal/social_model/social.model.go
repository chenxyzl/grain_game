package social_model

import "github.com/chenxyzl/gsgen/gsmodel"

type FriendListDoc struct {
	gsmodel.DirtyModel `bson:"-"`
	id                 int64                      `bson:"_id"`
	friends            *gsmodel.DMap[int64, bool] `bson:"friends,omitempty"`
}

type GuildDoc struct {
	gsmodel.DirtyModel `bson:"-"`
	id                 string                      `bson:"_id"`
	name               string                      `bson:"name"`
	nameLower          string                      `bson:"nameLower,omitempty"`
	members            *gsmodel.DMap[int64, uint8] `bson:"members,omitempty"`
}
