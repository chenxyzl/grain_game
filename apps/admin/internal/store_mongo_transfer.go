package internal

import (
	"context"
	"errors"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func (s *MongoAdminStore) CreateTransferApp(ctx context.Context, app *TransferApplication) error {
	_, err := s.transferApps.InsertOne(ctx, app)
	if mongo.IsDuplicateKeyError(err) {
		return ErrAlreadyExists
	}
	return err
}

func (s *MongoAdminStore) GetTransferApp(ctx context.Context, id string) (*TransferApplication, error) {
	var app TransferApplication
	err := s.transferApps.FindOne(ctx, bson.M{"_id": id}).Decode(&app)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &app, nil
}

func (s *MongoAdminStore) ListTransferApps(ctx context.Context, f TransferAppFilter) ([]TransferApplication, error) {
	limit := f.Limit
	if limit <= 0 || limit > maxTransferAppLimit {
		limit = defaultTransferAppLimit
	}
	filter := bson.M{}
	if f.Status != "" {
		filter["status"] = f.Status
	}
	if f.SourceServerID != "" {
		filter["sourceServerId"] = f.SourceServerID
	}
	if f.TargetServerID != "" {
		filter["targetServerId"] = f.TargetServerID
	}
	if f.CharacterID > 0 {
		filter["characterId"] = f.CharacterID
	}
	if f.OrderID != "" {
		filter["orderId"] = f.OrderID
	}
	opts := options.Find().SetSort(bson.D{{Key: "createdAt", Value: -1}}).SetLimit(int64(limit))
	cur, err := s.transferApps.Find(ctx, filter, opts)
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	out := make([]TransferApplication, 0)
	if err := cur.All(ctx, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ClaimTransferAppForExecution atomically transitions a pending/failed application into executing
// (blocking unpaid applications and preventing concurrent duplicate executions).
func (s *MongoAdminStore) ClaimTransferAppForExecution(ctx context.Context, id, reviewerID, reviewerName, comment, transferID string, now time.Time) (*TransferApplication, error) {
	existing, err := s.GetTransferApp(ctx, id)
	if err != nil {
		return nil, err
	}
	if existing.PaymentStatus == PaymentUnpaid || existing.PaymentStatus == PaymentRefunded {
		return nil, ErrTransferAppUnpaid
	}
	if existing.TransferID != "" {
		transferID = existing.TransferID
	}
	filter := bson.M{
		"_id":           id,
		"status":        bson.M{"$in": bson.A{TransferAppPending, TransferAppFailed}},
		"paymentStatus": bson.M{"$in": bson.A{PaymentFree, PaymentPaid}},
	}
	update := bson.M{
		"$set": bson.M{
			"status":        TransferAppExecuting,
			"reviewerId":    reviewerID,
			"reviewerName":  reviewerName,
			"reviewComment": comment,
			"transferId":    transferID,
			"error":         "",
			"updatedAt":     now,
		},
	}
	var updated TransferApplication
	err = s.transferApps.FindOneAndUpdate(
		ctx,
		filter,
		update,
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&updated)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrTransferAppConflict
	}
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

func (s *MongoAdminStore) CompleteTransferApp(ctx context.Context, id string, status TransferAppStatus, transferID, errMsg string, now time.Time) error {
	setFields := bson.M{
		"status":     status,
		"error":      errMsg,
		"updatedAt":  now,
		"executedAt": now,
	}
	if transferID != "" {
		setFields["transferId"] = transferID
	}
	res, err := s.transferApps.UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": setFields})
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *MongoAdminStore) RejectTransferApp(ctx context.Context, id, reviewerID, reviewerName, comment string, now time.Time) (*TransferApplication, error) {
	filter := bson.M{
		"_id":    id,
		"status": TransferAppPending,
	}
	update := bson.M{
		"$set": bson.M{
			"status":        TransferAppRejected,
			"reviewerId":    reviewerID,
			"reviewerName":  reviewerName,
			"reviewComment": comment,
			"updatedAt":     now,
		},
	}
	var updated TransferApplication
	err := s.transferApps.FindOneAndUpdate(
		ctx,
		filter,
		update,
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&updated)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrTransferAppConflict
	}
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

func (s *MongoAdminStore) CancelTransferApp(ctx context.Context, id, operatorName, reason string, now time.Time) (*TransferApplication, error) {
	filter := bson.M{
		"_id":    id,
		"status": TransferAppPending,
	}
	update := bson.M{
		"$set": bson.M{
			"status":        TransferAppCanceled,
			"reviewComment": strings.TrimSpace(operatorName + ": " + reason),
			"updatedAt":     now,
		},
	}
	var updated TransferApplication
	err := s.transferApps.FindOneAndUpdate(
		ctx,
		filter,
		update,
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&updated)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrTransferAppConflict
	}
	if err != nil {
		return nil, err
	}
	return &updated, nil
}
