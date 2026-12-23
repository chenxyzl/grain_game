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
	Insert(ctx context.Context, doc *model.EstateDoc) error
	SaveDirty(ctx context.Context, doc *model.EstateDoc) error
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

func (s *MongoEstateStore) Insert(ctx context.Context, doc *model.EstateDoc) error {
	_, err := s.col.InsertOne(ctx, doc)
	return err
}

func (s *MongoEstateStore) SaveDirty(ctx context.Context, doc *model.EstateDoc) error {
	return mongo_helper.SaveDirty(ctx, s.col.Raw(), bson.M{"_id": doc.GetId()}, doc)
}

// MemoryEstateStore is a BSON-backed in-memory EstateStore used in single-actor restart tests.
type MemoryEstateStore struct {
	raw        map[string][]byte
	LastDelta  bson.M
	SaveCount  int
	FailOnSave error
}

func NewMemoryEstateStore() *MemoryEstateStore {
	return &MemoryEstateStore{raw: make(map[string][]byte)}
}

func (s *MemoryEstateStore) LoadAll(_ context.Context) ([]*model.EstateDoc, error) {
	out := make([]*model.EstateDoc, 0, len(s.raw))
	for _, b := range s.raw {
		var doc model.EstateDoc
		if err := bson.Unmarshal(b, &doc); err != nil {
			return nil, err
		}
		doc.CleanDirty()
		out = append(out, &doc)
	}
	return out, nil
}

func (s *MemoryEstateStore) Insert(_ context.Context, doc *model.EstateDoc) error {
	if s.FailOnSave != nil {
		return s.FailOnSave
	}
	b, err := bson.Marshal(doc)
	if err != nil {
		return err
	}
	s.raw[doc.GetId()] = b
	doc.CleanDirty()
	s.SaveCount++
	return nil
}

func (s *MemoryEstateStore) SaveDirty(_ context.Context, doc *model.EstateDoc) error {
	delta := bson.M{}
	doc.BuildBson(delta, "")
	if len(delta) == 0 {
		return nil
	}
	if s.FailOnSave != nil {
		return s.FailOnSave
	}
	if _, ok := s.raw[doc.GetId()]; !ok {
		return errors.New("estate document not found")
	}
	b, err := bson.Marshal(doc)
	if err != nil {
		return err
	}
	s.raw[doc.GetId()] = b
	s.LastDelta = delta
	doc.CleanDirty()
	s.SaveCount++
	return nil
}
