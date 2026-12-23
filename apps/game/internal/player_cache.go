package internal

import (
	"context"
	"sync"
	"time"

	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/identity"
)

// CharacterCache provides an in-memory write-behind cache for an active PlayerActor.
// Location and state mutations update the cached model immediately and flush periodically
// on tick or PreStop, preserving dirty state on transient save errors.
type CharacterCache struct {
	mu          sync.Mutex
	owner       identity.AccountID
	charID      identity.CharacterID
	store       CharacterStore
	char        *model.Character
	dirtyLoc    bool
	pendingMap  string
	pendingScn  string
	pendingX    int32
	pendingY    int32
	lastFlushed time.Time
	flushEvery  time.Duration
}

func NewCharacterCache(store CharacterStore, owner identity.AccountID, charID identity.CharacterID, flushEvery time.Duration) *CharacterCache {
	if flushEvery <= 0 {
		flushEvery = 5 * time.Second
	}
	return &CharacterCache{
		owner:      owner,
		charID:     charID,
		store:      store,
		flushEvery: flushEvery,
	}
}

func (c *CharacterCache) Load(ctx context.Context) (*model.Character, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.char != nil {
		return c.char, nil
	}
	loaded, err := c.store.FindOwned(ctx, c.owner, c.charID, "")
	if err != nil {
		return nil, err
	}
	c.char = loaded
	return c.char, nil
}

// MarkLocationDirty updates the in-memory cached position without blocking on MongoDB I/O.
func (c *CharacterCache) MarkLocationDirty(mapID, sceneID string, x, y int32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if mapID == "" {
		mapID = DefaultMapID
	}
	if sceneID == "" {
		sceneID = DefaultSceneID
	}
	c.pendingMap = mapID
	c.pendingScn = sceneID
	c.pendingX = x
	c.pendingY = y
	c.dirtyLoc = true
	if c.char != nil {
		c.char.SetMapId(mapID)
		c.char.SetSceneId(sceneID)
		c.char.SetPosX(x)
		c.char.SetPosY(y)
	}
}

// FlushIfDue flushes dirty fields if flushEvery has elapsed (or force == true for PreStop/Leave).
// On error, dirtyLoc remains true so a subsequent flush retries safely without losing progress.
func (c *CharacterCache) FlushIfDue(ctx context.Context, now time.Time, force bool) error {
	c.mu.Lock()
	if !c.dirtyLoc || c.char == nil {
		c.mu.Unlock()
		return nil
	}
	if !force && !c.lastFlushed.IsZero() && now.Sub(c.lastFlushed) < c.flushEvery {
		c.mu.Unlock()
		return nil
	}
	expectedVer := c.char.GetSaveVersion()
	mapID, scnID, x, y := c.pendingMap, c.pendingScn, c.pendingX, c.pendingY
	c.mu.Unlock()

	nextVer, err := PersistCharacterLocation(ctx, c.store, c.owner, c.charID, expectedVer, mapID, scnID, x, y)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.char.SetSaveVersion(nextVer)
	c.char.CleanDirty()
	c.lastFlushed = now
	// Only clear dirty flag if no newer move arrived while saving
	if c.pendingX == x && c.pendingY == y && c.pendingMap == mapID && c.pendingScn == scnID {
		c.dirtyLoc = false
	}
	return nil
}

func (c *CharacterCache) IsDirty() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dirtyLoc
}
