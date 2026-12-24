package mongo_helper

import (
	"context"
	"errors"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

// cleanLoaded 在 MongoDB BSON 反序列化加载完成后清理 gsgen 脏标记，避免读库触发的 setter 导致误判为脏文档。
func cleanLoaded(doc any) {
	if m, ok := doc.(interface{ CleanDirty() }); ok {
		m.CleanDirty()
	}
}

type DirtyDocument interface {
	BuildBson(bson.M, string)
	CleanDirty()
}

// SaveDirty 将 gsgen 模型的脏字段增量写入 MongoDB（无脏字段时零写库）：
// filter 必须包含 _id 及调用方的乐观锁条件（如 saveVersion），写入失败时保留脏位供下次重试，成功后再清脏。
func SaveDirty(ctx context.Context, col *mongo.Collection, filter bson.M, doc DirtyDocument) error {
	if filter["_id"] == nil {
		return errors.New("missing document id")
	}
	update := bson.M{}
	doc.BuildBson(update, "")
	if len(update) == 0 {
		return nil
	}
	for _, op := range update {
		fields, ok := op.(bson.M)
		if !ok {
			return errors.New("unsupported gsgen update format")
		}
		if _, ok := fields["_id"]; ok {
			return errors.New("cannot update document id")
		}
	}
	result, err := col.UpdateOne(ctx, filter, update)
	if err != nil {
		return err
	}
	if result.MatchedCount != 1 {
		return mongo.ErrNoDocuments
	}
	doc.CleanDirty()
	return nil
}
