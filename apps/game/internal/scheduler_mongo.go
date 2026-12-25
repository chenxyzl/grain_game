package internal

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

const (
	schedulerRunsCollection = "scheduler_runs"
	defaultRecentRunLimit   = 20
)

func schedulerRunID(taskName, cycleKey string) string {
	return taskName + ":" + cycleKey
}

// MongoSchedulerStore persists idempotent cluster task execution runs in MongoDB.
type MongoSchedulerStore struct {
	col *mongo.Collection
}

func NewMongoSchedulerStore(ctx context.Context, db *mongo.Database) (*MongoSchedulerStore, error) {
	if db == nil {
		return nil, errors.New("mongodb database required for scheduler store")
	}
	col := db.Collection(schedulerRunsCollection)
	_, err := col.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "taskName", Value: 1}, {Key: "startedAt", Value: -1}},
		Options: options.Index().SetName("idx_scheduler_task_started"),
	})
	if err != nil {
		return nil, err
	}
	return &MongoSchedulerStore{col: col}, nil
}

func (s *MongoSchedulerStore) TryAcquire(ctx context.Context, taskName, cycleKey string, now time.Time) (bool, error) {
	id := schedulerRunID(taskName, cycleKey)
	rec := ScheduledRunRecord{
		ID:        id,
		TaskName:  taskName,
		CycleKey:  cycleKey,
		Status:    RunStatusRunning,
		StartedAt: now.UTC(),
	}
	_, err := s.col.InsertOne(ctx, rec)
	if err == nil {
		return true, nil
	}
	if !mongo.IsDuplicateKeyError(err) {
		return false, err
	}
	// Allow atomic reclamation ONLY if the previous attempt for this cycle failed.
	res, updErr := s.col.UpdateOne(
		ctx,
		bson.M{"_id": id, "status": RunStatusFailed},
		bson.M{"$set": bson.M{
			"status":    RunStatusRunning,
			"startedAt": now.UTC(),
			"error":     "",
		}},
	)
	if updErr != nil {
		return false, updErr
	}
	return res.ModifiedCount == 1, nil
}

func (s *MongoSchedulerStore) MarkCompleted(ctx context.Context, taskName, cycleKey, detail string, now time.Time) error {
	_, err := s.col.UpdateOne(
		ctx,
		bson.M{"_id": schedulerRunID(taskName, cycleKey)},
		bson.M{"$set": bson.M{
			"status":      RunStatusCompleted,
			"completedAt": now.UTC(),
			"detail":      detail,
			"error":       "",
		}},
	)
	return err
}

func (s *MongoSchedulerStore) MarkFailed(ctx context.Context, taskName, cycleKey, errMsg string, now time.Time) error {
	_, err := s.col.UpdateOne(
		ctx,
		bson.M{"_id": schedulerRunID(taskName, cycleKey)},
		bson.M{"$set": bson.M{
			"status":      RunStatusFailed,
			"completedAt": now.UTC(),
			"error":       errMsg,
		}},
	)
	return err
}

func (s *MongoSchedulerStore) ListRecent(ctx context.Context, taskName string, limit int) ([]ScheduledRunRecord, error) {
	if limit <= 0 {
		limit = defaultRecentRunLimit
	}
	filter := bson.M{}
	if taskName != "" {
		filter["taskName"] = taskName
	}
	opts := options.Find().SetSort(bson.D{{Key: "startedAt", Value: -1}}).SetLimit(int64(limit))
	cur, err := s.col.Find(ctx, filter, opts)
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	var out []ScheduledRunRecord
	if err := cur.All(ctx, &out); err != nil {
		return nil, err
	}
	return out, nil
}
