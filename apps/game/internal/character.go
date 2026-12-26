package internal

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/gameclock"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/migration"
	"grain_game/apps/shared/mongo_helper"
	"grain_game/apps/shared/wordfilter"
)

const (
	characterMinSchema      = 1
	characterSchema         = 1
	maxCharactersPerAccount = 8
	charNameIndexName       = "uniq_char_name_lower"
)

var defaultCharacterMigrator = mustBuildCharacterMigrator()

func mustBuildCharacterMigrator() *migration.Chain[*model.Character] {
	chain := migration.NewChain[*model.Character](characterMinSchema, characterSchema)
	if err := chain.Validate(); err != nil {
		panic(err)
	}
	return chain
}

// MigrateCharacterSchema lazily upgrades a loaded Character document from an older schemaVersion
// to characterSchema, and fails closed (returning errCharacterSchema) if schemaVersion is newer
// than supported (e.g., during a binary rollback) or below characterMinSchema.
func MigrateCharacterSchema(c *model.Character) (bool, error) {
	return migrateCharacterWithChain(defaultCharacterMigrator, c)
}

func migrateCharacterWithChain(chain *migration.Chain[*model.Character], c *model.Character) (bool, error) {
	if c == nil {
		return false, nil
	}
	upgraded, _, err := chain.Migrate(c, c.GetSchema(), func(doc *model.Character, v int) {
		doc.SetSchema(v)
	})
	if err != nil {
		return false, fmt.Errorf("%w: %w", errCharacterSchema, err)
	}
	return upgraded, nil
}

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
	ListByServer(ctx context.Context, serverID string) ([]*model.Character, error)
	Create(ctx context.Context, owner identity.AccountID, serverID, name, requestID string) (*model.Character, error)
	CreateWithFaction(ctx context.Context, owner identity.AccountID, serverID, name, requestID string, faction uint32) (*model.Character, error)
	FindOwned(ctx context.Context, owner identity.AccountID, id identity.CharacterID, serverID string) (*model.Character, error)
	FindByID(ctx context.Context, id identity.CharacterID) (*model.Character, error)
	SoftDelete(ctx context.Context, id identity.CharacterID, now time.Time) (*model.Character, error)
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
	if wordfilter.Default().Contains(name) {
		return "", errcode.ErrCharNameSensitive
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
		{
			Keys: bson.D{{Key: "base.nameLower", Value: 1}},
			Options: options.Index().
				SetUnique(true).
				SetName(charNameIndexName).
				SetPartialFilterExpression(bson.M{
					"base.nameLower": bson.M{"$exists": true, "$gt": ""},
				}),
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
		if _, err := MigrateCharacterSchema(c); err != nil {
			return nil, err
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].GetId() < list[j].GetId() })
	return list, nil
}

func (m *MongoCharacterStore) ListByServer(ctx context.Context, serverID string) ([]*model.Character, error) {
	serverID = strings.TrimSpace(serverID)
	if serverID == "" {
		return nil, nil
	}
	filter := bson.M{
		"serverId": serverID,
		"deleted":  bson.M{"$ne": true},
	}
	list, err := mongo_helper.FindMany[model.Character](ctx, m.col, filter)
	if err != nil {
		return nil, err
	}
	for _, c := range list {
		if _, err := MigrateCharacterSchema(c); err != nil {
			return nil, err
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
		now := gameclock.Now()
		clk := gameclock.Default()
		c.SetCreatedAt(now.UTC().Unix())
		base := c.EnsureBase()
		base.SetName(name)
		base.SetNameLower(wordfilter.NormalizeName(name))
		base.SetFaction(faction)
		base.SetMapId(DefaultMapID)
		base.SetSceneId(DefaultSceneID)
		base.SetLastDailyResetDay(clk.LogicDayKey(now))
		base.SetLastWeeklyResetWeek(clk.LogicWeekKey(now))
		if serverID != "" {
			c.SetServerId(serverID)
		}
		if requestID != "" {
			c.SetRequestId(requestID)
		}
		_, err := mongo_helper.WrapCollection[model.Character](m.col).InsertOne(ctx, c)
		if mongo.IsDuplicateKeyError(err) {
			if strings.Contains(err.Error(), charNameIndexName) {
				return nil, errcode.ErrCharNameTaken.WithParams(name)
			}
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
	if _, err := MigrateCharacterSchema(c); err != nil {
		return nil, err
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
	c, err := mongo_helper.FindOne[model.Character](ctx, m.col, bson.M{"_id": id})
	if err != nil {
		return nil, err
	}
	if _, err := MigrateCharacterSchema(c); err != nil {
		return nil, err
	}
	return c, nil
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
	if base := c.GetBase(); base != nil {
		base.SetNameLower("")
	}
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
