package internal

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/mongo_helper"
)

const (
	characterSchema         = 1
	maxCharactersPerAccount = 8
)

var (
	errCharacterSchema   = errors.New("unsupported character schema")
	errInvalidCharName   = errors.New("invalid character name")
	errInvalidFaction    = errors.New("invalid character faction")
	errCharacterLimit    = errors.New("character limit reached")
	errRequestIDConflict = errors.New("idempotency request_id reused with different parameters")
	errWrongServer       = errors.New("character belongs to another server")
)

func normalizeFaction(raw uint32) (uint32, error) {
	if raw == 0 {
		return 1, nil
	}
	if raw != 1 && raw != 2 {
		return 0, errInvalidFaction
	}
	return raw, nil
}

// CharacterStore 抽象正式角色在 MongoDB 独立集合中的持久化操作：
// 包含基于 (accountId, requestId) 唯一索引的幂等创角、软注销，以及带 saveVersion 乐观锁的增量/全量存盘。
type CharacterStore interface {
	ListByAccount(ctx context.Context, owner identity.AccountID, serverID string) ([]*model.Character, error)
	Create(ctx context.Context, owner identity.AccountID, serverID, name, requestID string) (*model.Character, error)
	CreateWithFaction(ctx context.Context, owner identity.AccountID, serverID, name, requestID string, faction uint32) (*model.Character, error)
	FindOwned(ctx context.Context, owner identity.AccountID, id identity.CharacterID, serverID string) (*model.Character, error)
	FindByID(ctx context.Context, id identity.CharacterID) (*model.Character, error)
	SoftDelete(ctx context.Context, id identity.CharacterID, now time.Time) (*model.Character, error)
	SaveLocation(ctx context.Context, owner identity.AccountID, id identity.CharacterID, expectedVersion int64, mapID, sceneID string, x, y int32) (int64, error)
	SaveCharacterDirty(ctx context.Context, doc *model.Character, expectedVersion int64) (int64, error)
	SaveCharacterFull(ctx context.Context, doc *model.Character, expectedVersion int64) (int64, error)
}

func validateCharacterName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(name)
	if n < 2 || n > 24 {
		return "", errInvalidCharName
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", errInvalidCharName
		}
	}
	return name, nil
}

func ensureCharacterIndexes(ctx context.Context, col *mongo.Collection) error {
	_, err := col.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{
			Keys:    bson.D{{Key: "accountId", Value: 1}},
			Options: options.Index().SetName("idx_char_account"),
		},
		{
			Keys: bson.D{{Key: "accountId", Value: 1}, {Key: "requestId", Value: 1}},
			Options: options.Index().
				SetUnique(true).
				SetName("uniq_char_account_request").
				SetPartialFilterExpression(bson.M{"requestId": bson.M{"$exists": true, "$gt": ""}}),
		},
	})
	return err
}

// MongoCharacterStore implements CharacterStore backed by the isolated MongoDB character collection.
type MongoCharacterStore struct {
	col *mongo.Collection
}

func NewMongoCharacterStore(col *mongo.Collection) *MongoCharacterStore {
	return &MongoCharacterStore{col: col}
}

func (m *MongoCharacterStore) ListByAccount(ctx context.Context, owner identity.AccountID, serverID string) ([]*model.Character, error) {
	if owner <= 0 {
		return nil, nil
	}
	filter := bson.M{
		"accountId": owner,
		"deleted":   bson.M{"$ne": true},
	}
	if serverID != "" {
		filter["$or"] = bson.A{
			bson.M{"serverId": serverID},
			bson.M{"serverId": bson.M{"$in": bson.A{nil, ""}}},
		}
	}
	list, err := mongo_helper.FindMany[model.Character](ctx, m.col, filter)
	if err != nil {
		return nil, err
	}
	for _, c := range list {
		if c.GetSchema() != characterSchema {
			return nil, errCharacterSchema
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].GetId() < list[j].GetId() })
	return list, nil
}

func (m *MongoCharacterStore) Create(ctx context.Context, owner identity.AccountID, serverID, rawName, requestID string) (*model.Character, error) {
	return m.CreateWithFaction(ctx, owner, serverID, rawName, requestID, 1)
}

func (m *MongoCharacterStore) CreateWithFaction(ctx context.Context, owner identity.AccountID, serverID, rawName, requestID string, rawFaction uint32) (*model.Character, error) {
	if owner <= 0 {
		return nil, errors.New("invalid character owner")
	}
	name, err := validateCharacterName(rawName)
	if err != nil {
		return nil, err
	}
	faction, err := normalizeFaction(rawFaction)
	if err != nil {
		return nil, err
	}
	requestID = strings.TrimSpace(requestID)
	if requestID != "" {
		existing, err := mongo_helper.FindOne[model.Character](ctx, m.col, bson.M{"accountId": owner, "requestId": requestID})
		if err == nil {
			existingName := ""
			if b := existing.GetBase(); b != nil {
				existingName = b.GetName()
			}
			if existingName != name || (serverID != "" && existing.GetServerId() != "" && existing.GetServerId() != serverID) {
				return nil, errRequestIDConflict
			}
			return existing, nil
		}
		if !errors.Is(err, mongo.ErrNoDocuments) {
			return nil, err
		}
	}
	count, err := m.col.CountDocuments(ctx, bson.M{"accountId": owner, "deleted": bson.M{"$ne": true}})
	if err != nil {
		return nil, err
	}
	if count >= maxCharactersPerAccount {
		return nil, errCharacterLimit
	}
	for range 3 {
		var raw [8]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return nil, err
		}
		id := identity.CharacterID(binary.BigEndian.Uint64(raw[:]) >> 1)
		if id == 0 {
			continue
		}
		c := new(model.Character)
		c.SetId(int64(id))
		c.SetOwner(int64(owner))
		c.SetSchema(characterSchema)
		c.SetSaveVersion(1)
		base := c.EnsureBase()
		base.SetName(name)
		base.SetFaction(faction)
		base.SetMapId(DefaultMapID)
		base.SetSceneId(DefaultSceneID)
		if serverID != "" {
			c.SetServerId(serverID)
		}
		if requestID != "" {
			c.SetRequestId(requestID)
		}
		_, err := mongo_helper.WrapCollection[model.Character](m.col).InsertOne(ctx, c)
		if mongo.IsDuplicateKeyError(err) {
			if requestID != "" {
				existing, findErr := mongo_helper.FindOne[model.Character](ctx, m.col, bson.M{"accountId": owner, "requestId": requestID})
				if findErr == nil {
					existingName := ""
					if b := existing.GetBase(); b != nil {
						existingName = b.GetName()
					}
					if existingName != name || (serverID != "" && existing.GetServerId() != "" && existing.GetServerId() != serverID) {
						return nil, errRequestIDConflict
					}
					return existing, nil
				}
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		return c, nil
	}
	return nil, errors.New("character ID allocation failed")
}

func (m *MongoCharacterStore) FindOwned(ctx context.Context, owner identity.AccountID, id identity.CharacterID, serverID string) (*model.Character, error) {
	if owner <= 0 || id <= 0 {
		return nil, mongo.ErrNoDocuments
	}
	c, err := mongo_helper.FindOne[model.Character](ctx, m.col, bson.M{"_id": id, "accountId": owner, "deleted": bson.M{"$ne": true}})
	if err != nil {
		return nil, err
	}
	if c.GetSchema() != characterSchema {
		return nil, errCharacterSchema
	}
	if serverID != "" && c.GetServerId() != "" && c.GetServerId() != serverID {
		return nil, errWrongServer
	}
	return c, nil
}

func (m *MongoCharacterStore) FindByID(ctx context.Context, id identity.CharacterID) (*model.Character, error) {
	if id <= 0 {
		return nil, mongo.ErrNoDocuments
	}
	return mongo_helper.FindOne[model.Character](ctx, m.col, bson.M{"_id": id})
}

func (m *MongoCharacterStore) SoftDelete(ctx context.Context, id identity.CharacterID, now time.Time) (*model.Character, error) {
	c, err := m.FindByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if c.GetDeleted() {
		return c, nil
	}
	c.SetDeleted(true)
	c.SetDeletedAt(now.UTC().Unix())
	if err := mongo_helper.SaveDirty(ctx, m.col, bson.M{"_id": id}, c); err != nil {
		return nil, err
	}
	return c, nil
}

func (m *MongoCharacterStore) SaveCharacterDirty(ctx context.Context, doc *model.Character, expectedVersion int64) (int64, error) {
	if doc == nil || doc.GetId() <= 0 {
		return 0, errors.New("invalid character document")
	}
	if !doc.IsDirty() {
		return expectedVersion, nil
	}
	nextVer := expectedVersion + 1
	doc.SetSaveVersion(nextVer)
	filter := bson.M{"_id": doc.GetId(), "saveVersion": expectedVersion}
	if expectedVersion == 0 {
		filter["saveVersion"] = bson.M{"$in": bson.A{nil, int64(0)}}
	}
	if err := mongo_helper.SaveDirty(ctx, m.col, filter, doc); err != nil {
		doc.SetSaveVersion(expectedVersion)
		if errors.Is(err, mongo.ErrNoDocuments) {
			return 0, errSaveVersionConflict
		}
		return 0, err
	}
	return nextVer, nil
}

// SaveCharacterFull replaces the entire character document in MongoDB guarded by saveVersion
// optimistic concurrency control. Used on PlayerActor PreStop eviction as a full-state safety net.
func (m *MongoCharacterStore) SaveCharacterFull(ctx context.Context, doc *model.Character, expectedVersion int64) (int64, error) {
	if doc == nil || doc.GetId() <= 0 {
		return 0, errors.New("invalid character document")
	}
	nextVer := expectedVersion + 1
	doc.SetSaveVersion(nextVer)
	filter := bson.M{"_id": doc.GetId(), "saveVersion": expectedVersion}
	if expectedVersion == 0 {
		filter["saveVersion"] = bson.M{"$in": bson.A{nil, int64(0)}}
	}
	res, err := mongo_helper.WrapCollection[model.Character](m.col).ReplaceOne(ctx, filter, doc)
	if err != nil {
		doc.SetSaveVersion(expectedVersion)
		return 0, err
	}
	if res.MatchedCount != 1 {
		doc.SetSaveVersion(expectedVersion)
		return 0, errSaveVersionConflict
	}
	doc.CleanDirty()
	return nextVer, nil
}

func (m *MongoCharacterStore) SaveLocation(ctx context.Context, owner identity.AccountID, id identity.CharacterID, expectedVersion int64, mapID, sceneID string, x, y int32) (int64, error) {
	c, err := m.FindOwned(ctx, owner, id, "")
	if err != nil {
		return 0, err
	}
	curVer := c.GetSaveVersion()
	if curVer != expectedVersion {
		return 0, errSaveVersionConflict
	}
	base := c.EnsureBase()
	base.SetMapId(mapID)
	base.SetSceneId(sceneID)
	base.SetPosX(x)
	base.SetPosY(y)
	return m.SaveCharacterDirty(ctx, c, expectedVersion)
}

// Legacy A06 internal helpers kept intact for existing tests.
func (s *Services) createCharacter(ctx context.Context, owner identity.AccountID, name string) (*model.Character, error) {
	if owner <= 0 || name == "" {
		return nil, errors.New("invalid character owner or name")
	}
	for range 3 {
		var raw [8]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return nil, err
		}
		id := identity.CharacterID(binary.BigEndian.Uint64(raw[:]) >> 1)
		if id == 0 {
			continue
		}
		c := new(model.Character)
		c.SetId(int64(id))
		c.SetOwner(int64(owner))
		c.SetSchema(characterSchema)
		c.EnsureBase().SetName(name)
		_, err := mongo_helper.WrapCollection[model.Character](s.characters).InsertOne(ctx, c)
		if mongo.IsDuplicateKeyError(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return c, nil
	}
	return nil, errors.New("character ID allocation failed")
}

func (s *Services) ownedCharacter(ctx context.Context, owner identity.AccountID, id identity.CharacterID) (*model.Character, error) {
	return NewMongoCharacterStore(s.characters).FindOwned(ctx, owner, id, "")
}
