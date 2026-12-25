package internal

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"grain_game/apps/shared/identity"
)

const (
	offlineIDGenAttempts    = 4
	offlineInsertRetries    = 3
	idxOfflineCharPending   = "idx_offline_inbox_char_pending"
	idxOfflineCharIdem      = "uniq_offline_inbox_char_idem"
	idxOfflineInboxExpire   = "ttl_offline_inbox_expire"
)

// MongoOfflineInboxStore persists deferred per-character commands in MongoDB collection `offline_inbox`.
type MongoOfflineInboxStore struct {
	col *mongo.Collection
}

func NewMongoOfflineInboxStore(ctx context.Context, db *mongo.Database) (*MongoOfflineInboxStore, error) {
	s := &MongoOfflineInboxStore{
		col: db.Collection(offlineInboxCollectionName),
	}
	if err := s.ensureIndexes(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *MongoOfflineInboxStore) ensureIndexes(ctx context.Context) error {
	_, err := s.col.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "charId", Value: 1}, {Key: "status", Value: 1}, {Key: "createdAt", Value: 1}, {Key: "_id", Value: 1}},
			Options: options.Index().SetName(idxOfflineCharPending),
		},
		{
			Keys: bson.D{{Key: "charId", Value: 1}, {Key: "idempotencyKey", Value: 1}},
			Options: options.Index().
				SetUnique(true).
				SetName(idxOfflineCharIdem).
				SetPartialFilterExpression(bson.M{"idempotencyKey": bson.M{"$exists": true, "$gt": ""}}),
		},
		{
			Keys:    bson.D{{Key: "expireAt", Value: 1}},
			Options: options.Index().SetExpireAfterSeconds(0).SetName(idxOfflineInboxExpire),
		},
	})
	if err != nil {
		return fmt.Errorf("create offline_inbox indexes: %w", err)
	}
	return nil
}

func genOfflineOpID() (uint64, error) {
	for range offlineIDGenAttempts {
		var raw [8]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return 0, err
		}
		id := binary.BigEndian.Uint64(raw[:]) >> 1
		if id > 0 {
			return id, nil
		}
	}
	return 0, errors.New("offline op ID generation failed")
}

func (s *MongoOfflineInboxStore) Enqueue(ctx context.Context, op *OfflineOpRecord) (*OfflineOpRecord, bool, error) {
	cp := op.Clone()
	if cp.IdempotencyKey != "" {
		var existing OfflineOpRecord
		err := s.col.FindOne(ctx, bson.M{"charId": cp.CharID, "idempotencyKey": cp.IdempotencyKey}).Decode(&existing)
		if err == nil {
			return &existing, false, nil
		}
		if !errors.Is(err, mongo.ErrNoDocuments) {
			return nil, false, err
		}
	}
	for range offlineInsertRetries {
		if cp.ID == 0 {
			id, err := genOfflineOpID()
			if err != nil {
				return nil, false, err
			}
			cp.ID = id
		}
		_, err := s.col.InsertOne(ctx, cp)
		if mongo.IsDuplicateKeyError(err) {
			if cp.IdempotencyKey != "" {
				var existing OfflineOpRecord
				if fErr := s.col.FindOne(ctx, bson.M{"charId": cp.CharID, "idempotencyKey": cp.IdempotencyKey}).Decode(&existing); fErr == nil {
					return &existing, false, nil
				}
			}
			cp.ID = 0
			continue
		}
		if err != nil {
			return nil, false, err
		}
		return cp, true, nil
	}
	return nil, false, errors.New("offline op insert conflict")
}

func (s *MongoOfflineInboxStore) ListPending(ctx context.Context, charID identity.CharacterID, limit int) ([]*OfflineOpRecord, error) {
	if limit <= 0 {
		limit = defaultOfflineBatchLimit
	}
	opts := options.Find().
		SetSort(bson.D{{Key: "createdAt", Value: 1}, {Key: "_id", Value: 1}}).
		SetLimit(int64(limit))
	cur, err := s.col.Find(ctx, bson.M{
		"charId": int64(charID),
		"status": OfflineStatusPending,
	}, opts)
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	var out []*OfflineOpRecord
	for cur.Next(ctx) {
		var rec OfflineOpRecord
		if err := cur.Decode(&rec); err != nil {
			return nil, err
		}
		out = append(out, &rec)
	}
	return out, cur.Err()
}

func (s *MongoOfflineInboxStore) CountPending(ctx context.Context, charID identity.CharacterID) (int64, error) {
	return s.col.CountDocuments(ctx, bson.M{
		"charId": int64(charID),
		"status": OfflineStatusPending,
	})
}

func (s *MongoOfflineInboxStore) MarkConsumed(ctx context.Context, charID identity.CharacterID, opID uint64, status OfflineOpStatus, resultMsg string, now, expireAt time.Time) (bool, error) {
	res, err := s.col.UpdateOne(
		ctx,
		bson.M{"_id": opID, "charId": int64(charID), "status": OfflineStatusPending},
		bson.M{"$set": bson.M{
			"status":     status,
			"resultMsg":  resultMsg,
			"consumedAt": now,
			"expireAt":   expireAt,
		}},
	)
	if err != nil {
		return false, err
	}
	return res.ModifiedCount > 0, nil
}
