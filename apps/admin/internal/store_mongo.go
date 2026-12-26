package internal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// MongoAdminStore 基于 MongoDB 持久化后台管理员、角色、API Key 与双人审批工单（全无业务锁）。
type MongoAdminStore struct {
	client       *mongo.Client
	db           *mongo.Database
	users        *mongo.Collection
	roles        *mongo.Collection
	apiKeys      *mongo.Collection
	approvals    *mongo.Collection
	transferApps *mongo.Collection
}

// Database exposes the shared MongoDB database handle for co-located read-only Ops governance (e.g., economy reconciliation).
func (s *MongoAdminStore) Database() *mongo.Database {
	if s == nil {
		return nil
	}
	return s.db
}

// NewMongoAdminStore 初始化治理集合并自动创建唯一索引与查询索引。
func NewMongoAdminStore(ctx context.Context, client *mongo.Client, dbName string) (*MongoAdminStore, error) {
	db := client.Database(dbName)
	s := &MongoAdminStore{
		client:       client,
		db:           db,
		users:        db.Collection("admin_users"),
		roles:        db.Collection("admin_roles"),
		apiKeys:      db.Collection("admin_api_keys"),
		approvals:    db.Collection("admin_approvals"),
		transferApps: db.Collection("admin_transfer_applications"),
	}
	if err := s.ensureIndexes(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *MongoAdminStore) ensureIndexes(ctx context.Context) error {
	if _, err := s.users.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "usernameLower", Value: 1}},
		Options: options.Index().SetUnique(true).SetName("uniq_admin_username_lower"),
	}); err != nil {
		return fmt.Errorf("create admin_users index: %w", err)
	}
	if _, err := s.apiKeys.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "keyHash", Value: 1}},
		Options: options.Index().SetUnique(true).SetName("uniq_admin_apikey_hash"),
	}); err != nil {
		return fmt.Errorf("create admin_api_keys index: %w", err)
	}
	if _, err := s.approvals.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "status", Value: 1}, {Key: "createdAt", Value: -1}},
		Options: options.Index().SetName("idx_admin_approvals_status_created"),
	}); err != nil {
		return fmt.Errorf("create admin_approvals index: %w", err)
	}
	if _, err := s.transferApps.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "status", Value: 1}, {Key: "createdAt", Value: -1}},
			Options: options.Index().SetName("idx_transfer_app_status_created"),
		},
		{
			Keys: bson.D{{Key: "characterId", Value: 1}},
			Options: options.Index().
				SetUnique(true).
				SetName("uniq_transfer_app_active_char").
				SetPartialFilterExpression(bson.M{
					"status": bson.M{"$in": bson.A{TransferAppPending, TransferAppExecuting}},
				}),
		},
		{
			Keys: bson.D{{Key: "orderId", Value: 1}},
			Options: options.Index().
				SetUnique(true).
				SetName("uniq_transfer_app_order_id").
				SetPartialFilterExpression(bson.M{
					"orderId": bson.M{"$exists": true, "$gt": ""},
				}),
		},
	}); err != nil {
		return fmt.Errorf("create admin_transfer_applications indexes: %w", err)
	}
	return nil
}

func (s *MongoAdminStore) Ping(ctx context.Context) error {
	if err := s.client.Ping(ctx, nil); err != nil {
		return ErrStoreUnavailable
	}
	return nil
}

func (s *MongoAdminStore) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.client.Disconnect(ctx)
}

func (s *MongoAdminStore) EnsureBuiltInRoles(ctx context.Context, roles []AdminRole) error {
	for _, r := range roles {
		_, err := s.roles.UpdateOne(
			ctx,
			bson.M{"_id": r.Name},
			bson.M{"$setOnInsert": r},
			options.Update().SetUpsert(true),
		)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *MongoAdminStore) CountUsers(ctx context.Context) (int64, error) {
	return s.users.CountDocuments(ctx, bson.M{})
}

func (s *MongoAdminStore) CreateUser(ctx context.Context, user *AdminUser) error {
	user.UsernameLower = strings.ToLower(strings.TrimSpace(user.Username))
	_, err := s.users.InsertOne(ctx, user)
	if mongo.IsDuplicateKeyError(err) {
		return ErrAlreadyExists
	}
	return err
}

func (s *MongoAdminStore) GetUserByID(ctx context.Context, id string) (*AdminUser, error) {
	var u AdminUser
	err := s.users.FindOne(ctx, bson.M{"_id": id}).Decode(&u)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (s *MongoAdminStore) GetUserByUsername(ctx context.Context, username string) (*AdminUser, error) {
	var u AdminUser
	err := s.users.FindOne(ctx, bson.M{"usernameLower": strings.ToLower(strings.TrimSpace(username))}).Decode(&u)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (s *MongoAdminStore) ListUsers(ctx context.Context) ([]AdminUser, error) {
	cur, err := s.users.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{Key: "createdAt", Value: 1}}))
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	out := make([]AdminUser, 0)
	if err := cur.All(ctx, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *MongoAdminStore) UpdateUser(ctx context.Context, user *AdminUser) error {
	user.UsernameLower = strings.ToLower(strings.TrimSpace(user.Username))
	res, err := s.users.ReplaceOne(ctx, bson.M{"_id": user.ID}, user)
	if mongo.IsDuplicateKeyError(err) {
		return ErrAlreadyExists
	}
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *MongoAdminStore) DeleteUser(ctx context.Context, id string) error {
	res, err := s.users.DeleteOne(ctx, bson.M{"_id": id})
	if err != nil {
		return err
	}
	if res.DeletedCount == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *MongoAdminStore) ListRoles(ctx context.Context) ([]AdminRole, error) {
	cur, err := s.roles.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{Key: "system", Value: -1}, {Key: "_id", Value: 1}}))
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	out := make([]AdminRole, 0)
	if err := cur.All(ctx, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *MongoAdminStore) GetRole(ctx context.Context, name string) (*AdminRole, error) {
	var r AdminRole
	err := s.roles.FindOne(ctx, bson.M{"_id": name}).Decode(&r)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *MongoAdminStore) UpsertRole(ctx context.Context, role *AdminRole) error {
	_, err := s.roles.ReplaceOne(ctx, bson.M{"_id": role.Name}, role, options.Replace().SetUpsert(true))
	return err
}

func (s *MongoAdminStore) DeleteRole(ctx context.Context, name string) error {
	r, err := s.GetRole(ctx, name)
	if err != nil {
		return err
	}
	if r.System {
		return ErrSystemRole
	}
	res, err := s.roles.DeleteOne(ctx, bson.M{"_id": name, "system": false})
	if err != nil {
		return err
	}
	if res.DeletedCount == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *MongoAdminStore) CreateAPIKey(ctx context.Context, key *AdminAPIKey) error {
	_, err := s.apiKeys.InsertOne(ctx, key)
	if mongo.IsDuplicateKeyError(err) {
		return ErrAlreadyExists
	}
	return err
}

func (s *MongoAdminStore) GetAPIKeyByHash(ctx context.Context, keyHash string) (*AdminAPIKey, error) {
	var k AdminAPIKey
	err := s.apiKeys.FindOne(ctx, bson.M{"keyHash": keyHash}).Decode(&k)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &k, nil
}

func (s *MongoAdminStore) ListAPIKeys(ctx context.Context) ([]AdminAPIKey, error) {
	cur, err := s.apiKeys.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{Key: "createdAt", Value: -1}}))
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	out := make([]AdminAPIKey, 0)
	if err := cur.All(ctx, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *MongoAdminStore) RevokeAPIKey(ctx context.Context, id string, now time.Time) error {
	res, err := s.apiKeys.UpdateOne(
		ctx,
		bson.M{"_id": id},
		bson.M{"$set": bson.M{"revoked": true, "revokedAt": now}},
	)
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *MongoAdminStore) TouchAPIKey(ctx context.Context, id string, now time.Time) error {
	_, err := s.apiKeys.UpdateOne(
		ctx,
		bson.M{"_id": id},
		bson.M{"$set": bson.M{"lastUsedAt": now}},
	)
	return err
}

func (s *MongoAdminStore) CreateApproval(ctx context.Context, ticket *ApprovalTicket) error {
	_, err := s.approvals.InsertOne(ctx, ticket)
	return err
}

func (s *MongoAdminStore) GetApproval(ctx context.Context, id string) (*ApprovalTicket, error) {
	var t ApprovalTicket
	err := s.approvals.FindOne(ctx, bson.M{"_id": id}).Decode(&t)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *MongoAdminStore) ListApprovals(ctx context.Context, status ApprovalStatus, limit int) ([]ApprovalTicket, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	filter := bson.M{}
	if status != "" {
		filter["status"] = status
	}
	opts := options.Find().SetSort(bson.D{{Key: "createdAt", Value: -1}}).SetLimit(int64(limit))
	cur, err := s.approvals.Find(ctx, filter, opts)
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	out := make([]ApprovalTicket, 0)
	if err := cur.All(ctx, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ClaimApprovalForExecution 通过 MongoDB 单文档条件更新原子抢占高危工单执行权：
// 同时校验 status=pending、requesterId!=approverID 且未过期，防止自审和并发重复执行。
func (s *MongoAdminStore) ClaimApprovalForExecution(ctx context.Context, id, approverID, approverName, comment string, now time.Time) (*ApprovalTicket, error) {
	existing, err := s.GetApproval(ctx, id)
	if err != nil {
		return nil, err
	}
	if existing.RequesterID == approverID {
		return nil, ErrSelfApproval
	}
	filter := bson.M{
		"_id":         id,
		"status":      ApprovalPending,
		"requesterId": bson.M{"$ne": approverID},
		"expiresAt":   bson.M{"$gt": now},
	}
	update := bson.M{
		"$set": bson.M{
			"status":        ApprovalApproved,
			"approverId":    approverID,
			"approverName":  approverName,
			"reviewComment": comment,
			"updatedAt":     now,
		},
	}
	var updated ApprovalTicket
	err = s.approvals.FindOneAndUpdate(
		ctx,
		filter,
		update,
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&updated)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrApprovalConflict
	}
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

func (s *MongoAdminStore) CompleteApproval(ctx context.Context, id string, status ApprovalStatus, result json.RawMessage, errMsg string, now time.Time) error {
	set := bson.M{
		"status":     status,
		"updatedAt":  now,
		"executedAt": now,
		"error":      errMsg,
	}
	if len(result) > 0 {
		set["result"] = result
	}
	_, err := s.approvals.UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": set})
	return err
}

func (s *MongoAdminStore) RejectApproval(ctx context.Context, id, approverID, approverName, comment string, now time.Time) (*ApprovalTicket, error) {
	existing, err := s.GetApproval(ctx, id)
	if err != nil {
		return nil, err
	}
	if existing.RequesterID == approverID {
		return nil, ErrSelfApproval
	}
	filter := bson.M{
		"_id":         id,
		"status":      ApprovalPending,
		"requesterId": bson.M{"$ne": approverID},
	}
	update := bson.M{
		"$set": bson.M{
			"status":        ApprovalRejected,
			"approverId":    approverID,
			"approverName":  approverName,
			"reviewComment": comment,
			"updatedAt":     now,
		},
	}
	var updated ApprovalTicket
	err = s.approvals.FindOneAndUpdate(
		ctx,
		filter,
		update,
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&updated)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrApprovalConflict
	}
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

func (s *MongoAdminStore) CancelApproval(ctx context.Context, id, requesterID string, now time.Time) (*ApprovalTicket, error) {
	filter := bson.M{
		"_id":         id,
		"status":      ApprovalPending,
		"requesterId": requesterID,
	}
	update := bson.M{
		"$set": bson.M{
			"status":    ApprovalCancelled,
			"updatedAt": now,
		},
	}
	var updated ApprovalTicket
	err := s.approvals.FindOneAndUpdate(
		ctx,
		filter,
		update,
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&updated)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrApprovalConflict
	}
	if err != nil {
		return nil, err
	}
	return &updated, nil
}
