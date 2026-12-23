package housing_model

import "github.com/chenxyzl/gsgen/gsmodel"

type PlacementDoc struct {
	gsmodel.DirtyModel `bson:"-"`
	id                 string `bson:"id"`
	kind               string `bson:"kind"`
	templateId         uint32 `bson:"templateId"`
	minX               int32  `bson:"minX"`
	minY               int32  `bson:"minY"`
	maxX               int32  `bson:"maxX"`
	maxY               int32  `bson:"maxY"`
	rotDeg             int32  `bson:"rotDeg"`
}

type EstateDoc struct {
	gsmodel.DirtyModel `bson:"-"`
	id                 string                               `bson:"_id"`
	plotId             string                               `bson:"plotId"`
	worldId            string                               `bson:"worldId"`
	sceneId            string                               `bson:"sceneId"`
	plotMinX           int32                                `bson:"plotMinX"`
	plotMinY           int32                                `bson:"plotMinY"`
	plotMaxX           int32                                `bson:"plotMaxX"`
	plotMaxY           int32                                `bson:"plotMaxY"`
	owner              int64                                `bson:"owner"`
	publicVisit        bool                                 `bson:"publicVisit"`
	acl                *gsmodel.DMap[int64, uint8]          `bson:"acl,omitempty"`
	version            uint64                               `bson:"version"`
	placements         *gsmodel.DMap[string, *PlacementDoc] `bson:"placements,omitempty"`
	updatedAt          int64                                `bson:"updatedAt"`
}
