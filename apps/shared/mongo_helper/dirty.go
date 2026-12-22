package mongo_helper

import (
	"context"
	"errors"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

// Generated setters also run during BSON decoding.
func cleanLoaded(doc any) {
	if m, ok := doc.(interface{ CleanDirty() }); ok {
		m.CleanDirty()
	}
}

type DirtyDocument interface {
	BuildBson(bson.M, string)
	CleanDirty()
}

// SaveDirty updates one existing document. The caller owns the model exclusively
// and supplies the identity and any optimistic concurrency checks in filter.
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
