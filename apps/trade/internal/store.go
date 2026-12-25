package trade

import (
	"context"
	"errors"
	"regexp"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"grain_game/apps/shared/mongo_helper"
	model "grain_game/apps/trade/internal/trade_model"
)

// TradeStore persists trade account ledgers and auction listings via gsgen incremental updates.
type TradeStore interface {
	LoadAll(ctx context.Context) ([]*model.AccountLedgerDoc, []*model.ListingDoc, error)
	LoadAccountByID(ctx context.Context, charID int64) (*model.AccountLedgerDoc, error)
	LoadListingsByPrefix(ctx context.Context, prefix string) ([]*model.ListingDoc, error)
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

func (s *MongoTradeStore) LoadAccountByID(ctx context.Context, charID int64) (*model.AccountLedgerDoc, error) {
	doc, err := s.accounts.FindOne(ctx, bson.M{"_id": charID})
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	return doc, err
}

func (s *MongoTradeStore) LoadListingsByPrefix(ctx context.Context, prefix string) ([]*model.ListingDoc, error) {
	if prefix == "" {
		return s.listings.FindMany(ctx, bson.M{})
	}
	return s.listings.FindMany(ctx, bson.M{"_id": bson.M{"$regex": "^" + regexp.QuoteMeta(prefix)}})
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
