package trade

import (
	"context"
	"errors"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"grain_game/apps/shared/mongo_helper"
	model "grain_game/apps/trade/internal/trade_model"
)

// TradeStore persists trade account ledgers and auction listings via gsgen incremental updates.
type TradeStore interface {
	LoadAll(ctx context.Context) ([]*model.AccountLedgerDoc, []*model.ListingDoc, error)
	InsertAccount(ctx context.Context, doc *model.AccountLedgerDoc) error
	SaveAccountDirty(ctx context.Context, doc *model.AccountLedgerDoc) error
	InsertListing(ctx context.Context, doc *model.ListingDoc) error
	SaveListingDirty(ctx context.Context, doc *model.ListingDoc) error
}

// MongoTradeStore stores trade state in "trade_account" and "trade_listing" collections.
type MongoTradeStore struct {
	accounts *mongo_helper.Collection[model.AccountLedgerDoc]
	listings *mongo_helper.Collection[model.ListingDoc]
}

func NewMongoTradeStore(db *mongo.Database) *MongoTradeStore {
	return &MongoTradeStore{
		accounts: mongo_helper.WrapCollection[model.AccountLedgerDoc](db.Collection("trade_account")),
		listings: mongo_helper.WrapCollection[model.ListingDoc](db.Collection("trade_listing")),
	}
}

func (s *MongoTradeStore) LoadAll(ctx context.Context) ([]*model.AccountLedgerDoc, []*model.ListingDoc, error) {
	accs, err := s.accounts.FindMany(ctx, bson.M{})
	if err != nil {
		return nil, nil, err
	}
	listings, err := s.listings.FindMany(ctx, bson.M{})
	if err != nil {
		return nil, nil, err
	}
	return accs, listings, nil
}

func (s *MongoTradeStore) InsertAccount(ctx context.Context, doc *model.AccountLedgerDoc) error {
	_, err := s.accounts.InsertOne(ctx, doc)
	return err
}

func (s *MongoTradeStore) SaveAccountDirty(ctx context.Context, doc *model.AccountLedgerDoc) error {
	return mongo_helper.SaveDirty(ctx, s.accounts.Raw(), bson.M{"_id": doc.GetId()}, doc)
}

func (s *MongoTradeStore) InsertListing(ctx context.Context, doc *model.ListingDoc) error {
	_, err := s.listings.InsertOne(ctx, doc)
	return err
}

func (s *MongoTradeStore) SaveListingDirty(ctx context.Context, doc *model.ListingDoc) error {
	return mongo_helper.SaveDirty(ctx, s.listings.Raw(), bson.M{"_id": doc.GetId()}, doc)
}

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
