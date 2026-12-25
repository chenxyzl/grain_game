package mock

import (
	"context"
	"errors"
	"strings"

	"go.mongodb.org/mongo-driver/bson"
	model "grain_game/apps/trade/internal/trade_model"
)

// MemoryTradeStore is a BSON-backed in-memory TradeStore for single-actor restart tests.
type MemoryTradeStore struct {
	accounts         map[int64][]byte
	listings         map[string][]byte
	LastAccountDelta bson.M
	LastListingDelta bson.M
	SaveCount        int
}

func NewMemoryTradeStore() *MemoryTradeStore {
	return &MemoryTradeStore{
		accounts: make(map[int64][]byte),
		listings: make(map[string][]byte),
	}
}

func (s *MemoryTradeStore) LoadAll(_ context.Context) ([]*model.AccountLedgerDoc, []*model.ListingDoc, error) {
	accs := make([]*model.AccountLedgerDoc, 0, len(s.accounts))
	for _, b := range s.accounts {
		var doc model.AccountLedgerDoc
		if err := bson.Unmarshal(b, &doc); err != nil {
			return nil, nil, err
		}
		doc.CleanDirty()
		accs = append(accs, &doc)
	}
	listings := make([]*model.ListingDoc, 0, len(s.listings))
	for _, b := range s.listings {
		var doc model.ListingDoc
		if err := bson.Unmarshal(b, &doc); err != nil {
			return nil, nil, err
		}
		doc.CleanDirty()
		listings = append(listings, &doc)
	}
	return accs, listings, nil
}

func (s *MemoryTradeStore) LoadAccountByID(_ context.Context, charID int64) (*model.AccountLedgerDoc, error) {
	b, ok := s.accounts[charID]
	if !ok {
		return nil, nil
	}
	var doc model.AccountLedgerDoc
	if err := bson.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	doc.CleanDirty()
	return &doc, nil
}

func (s *MemoryTradeStore) LoadListingsByPrefix(_ context.Context, prefix string) ([]*model.ListingDoc, error) {
	out := make([]*model.ListingDoc, 0)
	for id, b := range s.listings {
		if prefix != "" && !strings.HasPrefix(id, prefix) {
			continue
		}
		var doc model.ListingDoc
		if err := bson.Unmarshal(b, &doc); err != nil {
			return nil, err
		}
		doc.CleanDirty()
		out = append(out, &doc)
	}
	return out, nil
}

func (s *MemoryTradeStore) InsertAccount(_ context.Context, doc *model.AccountLedgerDoc) error {
	b, err := bson.Marshal(doc)
	if err != nil {
		return err
	}
	s.accounts[doc.GetId()] = b
	doc.CleanDirty()
	s.SaveCount++
	return nil
}

func (s *MemoryTradeStore) SaveAccountDirty(_ context.Context, doc *model.AccountLedgerDoc) error {
	delta := bson.M{}
	doc.BuildBson(delta, "")
	if len(delta) == 0 {
		return nil
	}
	if _, ok := s.accounts[doc.GetId()]; !ok {
		return errors.New("trade account document not found")
	}
	b, err := bson.Marshal(doc)
	if err != nil {
		return err
	}
	s.accounts[doc.GetId()] = b
	s.LastAccountDelta = delta
	doc.CleanDirty()
	s.SaveCount++
	return nil
}

func (s *MemoryTradeStore) InsertListing(_ context.Context, doc *model.ListingDoc) error {
	b, err := bson.Marshal(doc)
	if err != nil {
		return err
	}
	s.listings[doc.GetId()] = b
	doc.CleanDirty()
	s.SaveCount++
	return nil
}

func (s *MemoryTradeStore) SaveListingDirty(_ context.Context, doc *model.ListingDoc) error {
	delta := bson.M{}
	doc.BuildBson(delta, "")
	if len(delta) == 0 {
		return nil
	}
	if _, ok := s.listings[doc.GetId()]; !ok {
		return errors.New("trade listing document not found")
	}
	b, err := bson.Marshal(doc)
	if err != nil {
		return err
	}
	s.listings[doc.GetId()] = b
	s.LastListingDelta = delta
	doc.CleanDirty()
	s.SaveCount++
	return nil
}
