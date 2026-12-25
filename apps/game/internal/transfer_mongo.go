package internal

import (
	"context"
	"errors"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"grain_game/apps/shared/identity"
)

const (
	transferCollectionName = "character_transfer"
	transferActiveCharIdx  = "uniq_active_char_transfer"
)

// MongoTransferStore persists TransferRecord state machines in MongoDB ("character_transfer").
type MongoTransferStore struct {
	col *mongo.Collection
}

func NewMongoTransferStore(ctx context.Context, db *mongo.Database) (*MongoTransferStore, error) {
	col := db.Collection(transferCollectionName)
	_, err := col.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "characterId", Value: 1}},
		Options: options.Index().
			SetUnique(true).
			SetName(transferActiveCharIdx).
			SetPartialFilterExpression(bson.M{
				"state": bson.M{"$in": bson.A{
					TransferStateLocking,
					TransferStateSettling,
					TransferStateSwitching,
					TransferStateUnlocking,
				}},
			}),
	})
	if err != nil {
		return nil, err
	}
	return &MongoTransferStore{col: col}, nil
}

func (s *MongoTransferStore) Save(ctx context.Context, rec *TransferRecord) error {
	if rec == nil || rec.TransferID == "" {
		return errors.New("transfer record requires transferId")
	}
	_, err := s.col.ReplaceOne(ctx, bson.M{"_id": rec.TransferID}, rec, options.Replace().SetUpsert(true))
	return err
}

func (s *MongoTransferStore) FindByID(ctx context.Context, transferID string) (*TransferRecord, error) {
	var rec TransferRecord
	err := s.col.FindOne(ctx, bson.M{"_id": transferID}).Decode(&rec)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

func (s *MongoTransferStore) FindActiveByChar(ctx context.Context, charID identity.CharacterID) (*TransferRecord, error) {
	var rec TransferRecord
	err := s.col.FindOne(ctx, bson.M{
		"characterId": charID,
		"state": bson.M{"$in": bson.A{
			TransferStateLocking,
			TransferStateSettling,
			TransferStateSwitching,
			TransferStateUnlocking,
		}},
	}).Decode(&rec)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &rec, nil
}
