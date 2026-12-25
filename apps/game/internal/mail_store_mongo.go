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
)

// MongoMailStore persists personal mails, global broadcast mails, and per-user global watermarks.
type MongoMailStore struct {
	mails   *mongo.Collection
	globals *mongo.Collection
	meta    *mongo.Collection
}

func NewMongoMailStore(ctx context.Context, db *mongo.Database) (*MongoMailStore, error) {
	s := &MongoMailStore{
		mails:   db.Collection("mail"),
		globals: db.Collection("global_mail"),
		meta:    db.Collection("mailbox_meta"),
	}
	if err := s.ensureIndexes(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *MongoMailStore) ensureIndexes(ctx context.Context) error {
	_, err := s.mails.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "toUid", Value: 1}, {Key: "deleted", Value: 1}, {Key: "createTime", Value: -1}},
			Options: options.Index().SetName("idx_mail_owner_active"),
		},
		{
			Keys: bson.D{{Key: "toUid", Value: 1}, {Key: "idempotencyKey", Value: 1}},
			Options: options.Index().
				SetUnique(true).
				SetName("uniq_mail_owner_idem").
				SetPartialFilterExpression(bson.M{"idempotencyKey": bson.M{"$exists": true, "$gt": ""}}),
		},
		{
			Keys:    bson.D{{Key: "expireAt", Value: 1}},
			Options: options.Index().SetExpireAfterSeconds(0).SetName("ttl_mail_expire"),
		},
	})
	if err != nil {
		return fmt.Errorf("create mail indexes: %w", err)
	}
	_, err = s.globals.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "expireAt", Value: 1}},
		Options: options.Index().SetExpireAfterSeconds(0).SetName("ttl_global_mail_expire"),
	})
	return err
}

func genMailID() (uint64, error) {
	for range 4 {
		var raw [8]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return 0, err
		}
		id := binary.BigEndian.Uint64(raw[:]) >> 1
		if id > 0 {
			return id, nil
		}
	}
	return 0, errors.New("mail ID generation failed")
}

func (s *MongoMailStore) InsertMail(ctx context.Context, m *MailRecord) (*MailRecord, bool, error) {
	cp := m.Clone()
	if cp.IdempotencyKey != "" {
		var existing MailRecord
		err := s.mails.FindOne(ctx, bson.M{"toUid": cp.ToUID, "idempotencyKey": cp.IdempotencyKey}).Decode(&existing)
		if err == nil {
			return &existing, false, nil
		}
		if !errors.Is(err, mongo.ErrNoDocuments) {
			return nil, false, err
		}
	}
	for range 3 {
		if cp.ID == 0 {
			id, err := genMailID()
			if err != nil {
				return nil, false, err
			}
			cp.ID = id
		}
		_, err := s.mails.InsertOne(ctx, cp)
		if mongo.IsDuplicateKeyError(err) {
			if cp.IdempotencyKey != "" {
				var existing MailRecord
				if fErr := s.mails.FindOne(ctx, bson.M{"toUid": cp.ToUID, "idempotencyKey": cp.IdempotencyKey}).Decode(&existing); fErr == nil {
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
	return nil, false, errors.New("mail insert conflict")
}

func (s *MongoMailStore) ListActiveMails(ctx context.Context, toUID uint64, now time.Time) ([]*MailRecord, error) {
	cur, err := s.mails.Find(ctx, bson.M{
		"toUid":    toUID,
		"deleted":  false,
		"expireAt": bson.M{"$gt": now},
	}, options.Find().SetSort(bson.D{{Key: "createTime", Value: -1}, {Key: "_id", Value: -1}}))
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	var out []*MailRecord
	for cur.Next(ctx) {
		var m MailRecord
		if err := cur.Decode(&m); err != nil {
			return nil, err
		}
		out = append(out, &m)
	}
	return out, cur.Err()
}

func (s *MongoMailStore) GetMail(ctx context.Context, toUID, mailID uint64) (*MailRecord, error) {
	var m MailRecord
	err := s.mails.FindOne(ctx, bson.M{"_id": mailID, "toUid": toUID, "deleted": false}).Decode(&m)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, ErrMailNotFound
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (s *MongoMailStore) GetMailsByIDs(ctx context.Context, toUID uint64, mailIDs []uint64) ([]*MailRecord, error) {
	if len(mailIDs) == 0 {
		return nil, nil
	}
	cur, err := s.mails.Find(ctx, bson.M{"_id": bson.M{"$in": mailIDs}, "toUid": toUID, "deleted": false})
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	var out []*MailRecord
	for cur.Next(ctx) {
		var m MailRecord
		if err := cur.Decode(&m); err != nil {
			return nil, err
		}
		out = append(out, &m)
	}
	return out, cur.Err()
}

func (s *MongoMailStore) MarkRead(ctx context.Context, toUID, mailID uint64, now time.Time) (*MailRecord, error) {
	var m MailRecord
	err := s.mails.FindOneAndUpdate(
		ctx,
		bson.M{"_id": mailID, "toUid": toUID, "deleted": false, "expireAt": bson.M{"$gt": now}},
		bson.M{"$set": bson.M{"read": true, "readAt": now}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&m)
	if errors.Is(err, mongo.ErrNoDocuments) {
		existing, e2 := s.GetMail(ctx, toUID, mailID)
		if e2 == nil && existing.IsExpired(now) {
			return nil, ErrMailExpired
		}
		return nil, ErrMailNotFound
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (s *MongoMailStore) ClaimAttachments(ctx context.Context, toUID, mailID uint64, now time.Time) (*MailRecord, error) {
	var m MailRecord
	err := s.mails.FindOneAndUpdate(
		ctx,
		bson.M{
			"_id":      mailID,
			"toUid":    toUID,
			"deleted":  false,
			"claimed":  false,
			"expireAt": bson.M{"$gt": now},
		},
		bson.M{"$set": bson.M{"claimed": true, "claimedAt": now, "read": true, "readAt": now}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&m)
	if errors.Is(err, mongo.ErrNoDocuments) {
		existing, e2 := s.GetMail(ctx, toUID, mailID)
		if e2 != nil {
			return nil, ErrMailNotFound
		}
		if existing.IsExpired(now) {
			return nil, ErrMailExpired
		}
		if !existing.HasAttachments() {
			return nil, ErrMailNoAttachments
		}
		if existing.Claimed {
			return nil, ErrMailAlreadyClaimed
		}
		return nil, ErrMailAlreadyClaimed
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (s *MongoMailStore) SoftDeleteMail(ctx context.Context, toUID, mailID uint64, now time.Time) error {
	res, err := s.mails.UpdateOne(ctx, bson.M{"_id": mailID, "toUid": toUID, "deleted": false}, bson.M{"$set": bson.M{"deleted": true, "deletedAt": now}})
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return ErrMailNotFound
	}
	return nil
}

func (s *MongoMailStore) PurgeExpired(ctx context.Context, toUID uint64, now time.Time) (int64, error) {
	res, err := s.mails.UpdateMany(ctx, bson.M{"toUid": toUID, "deleted": false, "expireAt": bson.M{"$lte": now}}, bson.M{"$set": bson.M{"deleted": true, "deletedAt": now}})
	if err != nil {
		return 0, err
	}
	return res.ModifiedCount, nil
}

func (s *MongoMailStore) InsertGlobalMail(ctx context.Context, g *GlobalMailRecord) (*GlobalMailRecord, error) {
	cp := *g
	if cp.GlobalID == 0 {
		cp.GlobalID = uint64(time.Now().UTC().UnixNano())
	}
	if _, err := s.globals.InsertOne(ctx, &cp); err != nil {
		return nil, err
	}
	return &cp, nil
}

func (s *MongoMailStore) ListGlobalMailsAfter(ctx context.Context, afterGlobalID uint64, now time.Time) ([]*GlobalMailRecord, error) {
	cur, err := s.globals.Find(ctx, bson.M{
		"_id":      bson.M{"$gt": afterGlobalID},
		"expireAt": bson.M{"$gt": now},
	}, options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}))
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	var out []*GlobalMailRecord
	for cur.Next(ctx) {
		var g GlobalMailRecord
		if err := cur.Decode(&g); err != nil {
			return nil, err
		}
		out = append(out, &g)
	}
	return out, cur.Err()
}

func (s *MongoMailStore) GetLastGlobalMailID(ctx context.Context, uid uint64) (uint64, error) {
	var meta MailboxMeta
	err := s.meta.FindOne(ctx, bson.M{"_id": uid}).Decode(&meta)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return 0, nil
	}
	return meta.LastGlobalMailID, err
}

func (s *MongoMailStore) SetLastGlobalMailID(ctx context.Context, uid, globalID uint64) error {
	_, err := s.meta.UpdateOne(
		ctx,
		bson.M{"_id": uid},
		bson.M{"$max": bson.M{"lastGlobalMailId": globalID}},
		options.Update().SetUpsert(true),
	)
	return err
}

// CountBadges computes unread and unclaimed badge counts using a minimal projection
// without fetching mail body content or full item arrays.
func (s *MongoMailStore) CountBadges(ctx context.Context, toUID uint64, now time.Time) (int32, int32, error) {
	cur, err := s.mails.Find(
		ctx,
		bson.M{
			"toUid":    toUID,
			"deleted":  false,
			"expireAt": bson.M{"$gt": now},
		},
		options.Find().SetProjection(bson.M{
			"read":    1,
			"claimed": 1,
			"gold":    1,
			"gems":    1,
			"items":   bson.M{"$slice": 1},
		}),
	)
	if err != nil {
		return 0, 0, err
	}
	defer cur.Close(ctx)
	var unread, unclaimed int32
	for cur.Next(ctx) {
		var row struct {
			Read    bool                 `bson:"read"`
			Claimed bool                 `bson:"claimed"`
			Gold    int64                `bson:"gold"`
			Gems    int64                `bson:"gems"`
			Items   []MailAttachmentItem `bson:"items"`
		}
		if err := cur.Decode(&row); err != nil {
			return 0, 0, err
		}
		if !row.Read {
			unread++
		}
		if !row.Claimed && (len(row.Items) > 0 || row.Gold > 0 || row.Gems > 0) {
			unclaimed++
		}
	}
	return unread, unclaimed, cur.Err()
}
