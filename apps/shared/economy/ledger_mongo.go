package economy

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

const (
	ledgerCollectionName  = "asset_ledger_tx"
	outboxCollectionName  = "asset_outbox"
	mongoErrCodeIllegalOp = 20 // Standalone MongoDB returns code 20 when transactions require a replica set
)

// MongoStore persists double-entry LedgerTx and OutboxEvent into MongoDB with unique _id idempotency
// and multi-document transactions when the cluster supports sessions/replica sets.
type MongoStore struct {
	client *mongo.Client
	txs    *mongo.Collection
	outbox *mongo.Collection
}

func NewMongoStore(ctx context.Context, db *mongo.Database) (*MongoStore, error) {
	if db == nil {
		return nil, errors.New("economy: mongo database required")
	}
	s := &MongoStore{
		client: db.Client(),
		txs:    db.Collection(ledgerCollectionName),
		outbox: db.Collection(outboxCollectionName),
	}
	_, err := s.outbox.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys: bson.D{{Key: "status", Value: 1}, {Key: "nextRetryAt", Value: 1}},
			Options: options.Index().SetName("idx_outbox_status_retry"),
		},
		{
			Keys:    bson.D{{Key: "idempotencyKey", Value: 1}},
			Options: options.Index().SetUnique(true).SetName("uniq_outbox_idem_key"),
		},
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (m *MongoStore) CommitTxAndOutbox(ctx context.Context, tx *LedgerTx, events []*OutboxEvent) error {
	writeFn := func(sc context.Context) error {
		if _, err := m.txs.InsertOne(sc, tx); err != nil {
			if mongo.IsDuplicateKeyError(err) {
				return ErrDuplicateTx
			}
			return err
		}
		if len(events) > 0 {
			docs := make([]any, len(events))
			for i, ev := range events {
				docs[i] = ev
			}
			if _, err := m.outbox.InsertMany(sc, docs); err != nil {
				return err
			}
		}
		return nil
	}

	if m.client != nil && len(events) > 0 {
		sess, err := m.client.StartSession()
		if err == nil {
			defer sess.EndSession(ctx)
			_, txErr := sess.WithTransaction(ctx, func(sc mongo.SessionContext) (any, error) {
				return nil, writeFn(sc)
			})
			if txErr == nil || errors.Is(txErr, ErrDuplicateTx) {
				return txErr
			}
			// Fallback gracefully on standalone dev MongoDB (non-replica-set returns IllegalOperation).
			var cmdErr mongo.CommandError
			if !errors.As(txErr, &cmdErr) || cmdErr.Code != mongoErrCodeIllegalOp {
				return txErr
			}
		}
	}
	return writeFn(ctx)
}

func (m *MongoStore) ListDueOutbox(ctx context.Context, now time.Time, limit int) ([]*OutboxEvent, error) {
	filter := bson.M{
		"status":      OutboxStatusPending,
		"nextRetryAt": bson.M{"$lte": now},
	}
	opts := options.Find().SetSort(bson.D{{Key: "nextRetryAt", Value: 1}}).SetLimit(int64(limit))
	cur, err := m.outbox.Find(ctx, filter, opts)
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	var out []*OutboxEvent
	if err := cur.All(ctx, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (m *MongoStore) MarkOutboxAcked(ctx context.Context, eventID string, ackedAt time.Time) error {
	res, err := m.outbox.UpdateOne(ctx, bson.M{"_id": eventID}, bson.M{
		"$set": bson.M{"status": OutboxStatusAcked, "ackedAt": ackedAt, "lastError": ""},
	})
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return ErrOutboxEventMissing
	}
	return nil
}

func (m *MongoStore) MarkOutboxRetry(ctx context.Context, eventID string, attempts int, nextRetryAt time.Time, lastErr string, deadLetter bool) error {
	status := OutboxStatusPending
	if deadLetter {
		status = OutboxStatusDeadLetter
	}
	res, err := m.outbox.UpdateOne(ctx, bson.M{"_id": eventID}, bson.M{
		"$set": bson.M{
			"status":      status,
			"attempts":    attempts,
			"nextRetryAt": nextRetryAt,
			"lastError":   lastErr,
		},
	})
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return ErrOutboxEventMissing
	}
	return nil
}

func (m *MongoStore) ListAllTxs(ctx context.Context) ([]*LedgerTx, error) {
	cur, err := m.txs.Find(ctx, bson.M{})
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	var out []*LedgerTx
	if err := cur.All(ctx, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (m *MongoStore) CountOutboxByStatus(ctx context.Context) (pending, deadLetter int64, err error) {
	pending, err = m.outbox.CountDocuments(ctx, bson.M{"status": OutboxStatusPending})
	if err != nil {
		return 0, 0, err
	}
	deadLetter, err = m.outbox.CountDocuments(ctx, bson.M{"status": OutboxStatusDeadLetter})
	return pending, deadLetter, err
}
