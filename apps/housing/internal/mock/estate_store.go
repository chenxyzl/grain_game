package mock

import (
	"context"
	"errors"

	"go.mongodb.org/mongo-driver/bson"
	model "grain_game/apps/housing/internal/housing_model"
)

// MemoryEstateStore is a BSON-backed in-memory EstateStore for single-actor restart tests.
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

func (s *MemoryEstateStore) LoadByID(_ context.Context, estateID string) (*model.EstateDoc, error) {
	b, ok := s.raw[estateID]
	if !ok {
		return nil, nil
	}
	var doc model.EstateDoc
	if err := bson.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	doc.CleanDirty()
	return &doc, nil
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

func (s *MemoryEstateStore) Delete(_ context.Context, estateID string) error {
	delete(s.raw, estateID)
	return nil
}
