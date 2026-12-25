package internal

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/mongo"
	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/metrics"
)

// SaveMode aliases iface.SaveMode for convenience inside apps/game/internal.
type SaveMode = iface.SaveMode

const (
	SaveAll   = iface.SaveAll
	SaveDirty = iface.SaveDirty
)

// CharacterCache 是单一 PlayerActor 独占的无锁持久化句柄：
// 所有 IPlayerModule 直接读写 *model.Character（由 gsgen 自动追踪嵌套脏字段），
// 统一经 Save(ctx, SaveDirty/SaveAll) 落库，彻底消除中间态拷贝与手动 diff。
type CharacterCache struct {
	owner  identity.AccountID
	charID identity.CharacterID
	store  CharacterStore
	char   *model.Character
}

func NewCharacterCache(store CharacterStore, owner identity.AccountID, charID identity.CharacterID) *CharacterCache {
	return &CharacterCache{
		owner:  owner,
		charID: charID,
		store:  store,
	}
}

func (c *CharacterCache) Load(ctx context.Context) (*model.Character, error) {
	if c.char != nil {
		if c.char.GetDeleted() {
			return nil, mongo.ErrNoDocuments
		}
		if c.owner > 0 && identity.AccountID(c.char.GetOwner()) != c.owner {
			return nil, mongo.ErrNoDocuments
		}
		return c.char, nil
	}
	if c.store == nil {
		return nil, mongo.ErrNoDocuments
	}
	var (
		loaded *model.Character
		err    error
	)
	if c.owner > 0 {
		loaded, err = c.store.FindOwned(ctx, c.owner, c.charID, "")
	} else {
		loaded, err = c.store.FindByID(ctx, c.charID)
		if err == nil && loaded.GetDeleted() {
			return nil, mongo.ErrNoDocuments
		}
	}
	if err != nil {
		return nil, err
	}
	c.char = loaded
	if c.owner == 0 {
		c.owner = identity.AccountID(loaded.GetOwner())
	}
	return c.char, nil
}

// LoadAllowDeleted loads the authoritative Character model even if soft-deleted
// (used by GM inspection and idempotent soft-delete routed to PlayerActor).
func (c *CharacterCache) LoadAllowDeleted(ctx context.Context) (*model.Character, error) {
	if c.char != nil {
		return c.char, nil
	}
	if c.store == nil {
		return nil, mongo.ErrNoDocuments
	}
	loaded, err := c.store.FindByID(ctx, c.charID)
	if err != nil {
		return nil, err
	}
	c.char = loaded
	if c.owner == 0 {
		c.owner = identity.AccountID(loaded.GetOwner())
	}
	return c.char, nil
}

// Character returns the currently cached gsgen model (nil if not yet loaded).
func (c *CharacterCache) Character() *model.Character {
	return c.char
}

// Bind attaches an already-constructed *model.Character (primarily for unit tests).
func (c *CharacterCache) Bind(ch *model.Character) {
	c.char = ch
	if ch != nil {
		if c.charID == 0 {
			c.charID = identity.CharacterID(ch.GetId())
		}
		if c.owner == 0 {
			c.owner = identity.AccountID(ch.GetOwner())
		}
	}
}

// Save persists the cached character immediately according to mode:
//   - SaveAll (0): full-document ReplaceOne guarded by saveVersion (used on PreStop).
//   - SaveDirty (non-zero): incremental dirty-field UpdateOne guarded by saveVersion;
//     skips DB I/O if no fields are dirty.
func (c *CharacterCache) Save(ctx context.Context, mode SaveMode) error {
	if c.char == nil || c.store == nil {
		return nil
	}
	if mode == SaveAll {
		start := time.Now()
		_, err := c.store.SaveCharacterFull(ctx, c.char, c.char.GetSaveVersion())
		recordCharacterSaveMetrics(metrics.SaveModeLabelAll, err, time.Since(start))
		return err
	}
	if !c.char.IsDirty() {
		return nil
	}
	start := time.Now()
	_, err := c.store.SaveCharacterDirty(ctx, c.char, c.char.GetSaveVersion())
	recordCharacterSaveMetrics(metrics.SaveModeLabelDirty, err, time.Since(start))
	return err
}

func recordCharacterSaveMetrics(modeLabel string, err error, dur time.Duration) {
	metrics.ObserveDB("mongo", "character_save_"+modeLabel, err, dur)
	switch {
	case err == nil:
		metrics.RecordPlayerSave(modeLabel, metrics.SaveStatusOK)
	case errors.Is(err, errSaveVersionConflict):
		metrics.RecordPlayerSave(modeLabel, metrics.SaveStatusConflict)
	default:
		metrics.RecordPlayerSave(modeLabel, metrics.SaveStatusError)
	}
}

func (c *CharacterCache) IsDirty() bool {
	return c.char != nil && c.char.IsDirty()
}
