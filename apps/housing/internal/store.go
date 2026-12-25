package housing

import (
	"context"
	"errors"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	model "grain_game/apps/housing/internal/housing_model"
	"grain_game/apps/shared/mongo_helper"
)

// EstateStore persists EstateDoc records using gsgen incremental dirty updates.
type EstateStore interface {
	LoadAll(ctx context.Context) ([]*model.EstateDoc, error)
	LoadByID(ctx context.Context, estateID string) (*model.EstateDoc, error)
	Insert(ctx context.Context, doc *model.EstateDoc) error
	SaveDirty(ctx context.Context, doc *model.EstateDoc) error
	Delete(ctx context.Context, estateID string) error
}

// MongoEstateStore stores estates in the "estate" collection with incremental gsgen updates.
type MongoEstateStore struct {
	col *mongo_helper.Collection[model.EstateDoc]
}

func NewMongoEstateStore(db *mongo.Database) *MongoEstateStore {
	return &MongoEstateStore{
		col: mongo_helper.WrapCollection[model.EstateDoc](db.Collection("estate")),
	}
}

func (s *MongoEstateStore) LoadAll(ctx context.Context) ([]*model.EstateDoc, error) {
	return s.col.FindMany(ctx, bson.M{})
}

func (s *MongoEstateStore) LoadByID(ctx context.Context, estateID string) (*model.EstateDoc, error) {
	doc, err := s.col.FindOne(ctx, bson.M{"_id": estateID})
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	return doc, err
}

func (s *MongoEstateStore) Insert(ctx context.Context, doc *model.EstateDoc) error {
	_, err := s.col.InsertOne(ctx, doc)
	return err
}

func (s *MongoEstateStore) SaveDirty(ctx context.Context, doc *model.EstateDoc) error {
	return mongo_helper.SaveDirty(ctx, s.col.Raw(), bson.M{"_id": doc.GetId()}, doc)
}

func (s *MongoEstateStore) Delete(ctx context.Context, estateID string) error {
	_, err := s.col.Raw().DeleteOne(ctx, bson.M{"_id": estateID})
	return err
}
