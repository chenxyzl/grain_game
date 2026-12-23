package internal

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/chenxyzl/gsgen/gsmodel"
	"go.mongodb.org/mongo-driver/mongo"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/identity"
)

// SaveMode defines how character persistence writes to MongoDB.
// Zero value (SaveAll) performs a full-document ReplaceOne; any non-zero mode (SaveDirty)
// performs an incremental dirty-field UpdateOne.
type SaveMode uint8

const (
	SaveAll   SaveMode = iota // 0: full-document ReplaceOne guarded by saveVersion
	SaveDirty                 // 1: incremental dirty-field UpdateOne guarded by saveVersion
)

// CharacterCache provides the single-writer in-memory persistence cache owned exclusively
// by one PlayerActor. All character state mutations (location, inventory, equipment, wallet,
// quests, mounts, achievements, soft-delete) mutate the same gsgen Character model and flow
// through one Save(ctx, mode) entry point.
type CharacterCache struct {
	mu       sync.Mutex
	owner    identity.AccountID
	charID   identity.CharacterID
	store    CharacterStore
	char     *model.Character
	hydrated bool
}

func NewCharacterCache(store CharacterStore, owner identity.AccountID, charID identity.CharacterID) *CharacterCache {
	return &CharacterCache{
		owner:  owner,
		charID: charID,
		store:  store,
	}
}

func (c *CharacterCache) Load(ctx context.Context) (*model.Character, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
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
	c.mu.Lock()
	defer c.mu.Unlock()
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
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.char
}

// MarkLocationDirty updates cached spatial coordinates on the gsgen model only when changed.
func (c *CharacterCache) MarkLocationDirty(mapID, sceneID string, x, y int32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.char == nil {
		return
	}
	if mapID == "" {
		mapID = DefaultMapID
	}
	if sceneID == "" {
		sceneID = DefaultSceneID
	}
	if c.char.GetMapId() != mapID {
		c.char.SetMapId(mapID)
	}
	if c.char.GetSceneId() != sceneID {
		c.char.SetSceneId(sceneID)
	}
	if c.char.GetPosX() != x {
		c.char.SetPosX(x)
	}
	if c.char.GetPosY() != y {
		c.char.SetPosY(y)
	}
}

// MarkDeleted marks the cached character soft-deleted in memory so FlushNow persists it
// through the same single-writer dirty save path.
func (c *CharacterCache) MarkDeleted(now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.char == nil || c.char.GetDeleted() {
		return false
	}
	c.char.SetDeleted(true)
	c.char.SetDeletedAt(now.UTC().Unix())
	return true
}

// HydrateRuntime synchronizes persisted character progression into rt once after Load.
// For a brand-new character (starterInit == false), it captures the initial starter kit
// into the gsgen model so it will be persisted cleanly without re-granting on restart.
func (c *CharacterCache) HydrateRuntime(rt *CharacterRuntime) bool {
	if rt == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.char == nil || c.hydrated {
		return false
	}
	c.hydrated = true
	if !c.char.GetStarterInit() {
		c.syncRuntimeLocked(rt)
		c.char.SetStarterInit(true)
		return true
	}

	// Restore wallet balances & idempotent tx log
	seenTx := make(map[string]bool)
	if m := c.char.GetSeenWalletTx(); m != nil {
		m.Range(func(k string, v bool) bool {
			if v {
				seenTx[decodeBsonKey(k)] = true
			}
			return true
		})
	}
	rt.Wallet.RestoreState(c.char.GetGold(), c.char.GetGems(), seenTx)

	// Restore bag & equipped items
	var bagItems []BagItem
	if m := c.char.GetBag(); m != nil {
		m.Range(func(_ string, it *model.CharItem) bool {
			if it != nil {
				bagItems = append(bagItems, BagItem{
					UID:        it.GetUid(),
					TemplateID: it.GetTemplateId(),
					Count:      it.GetCount(),
				})
			}
			return true
		})
	}
	equipped := make(map[EquipSlot]BagItem)
	if m := c.char.GetEquipped(); m != nil {
		m.Range(func(slot string, it *model.CharItem) bool {
			if it != nil {
				equipped[EquipSlot(slot)] = BagItem{
					UID:        it.GetUid(),
					TemplateID: it.GetTemplateId(),
					Count:      it.GetCount(),
				}
			}
			return true
		})
	}
	rt.Inventory.RestoreFromItems(bagItems, equipped)

	// Restore quests & idempotent kill events
	quests := make(map[string]QuestProgress)
	if m := c.char.GetQuests(); m != nil {
		m.Range(func(_ string, q *model.CharQuest) bool {
			if q != nil {
				quests[q.GetQuestId()] = QuestProgress{
					QuestID:   q.GetQuestId(),
					Accepted:  q.GetAccepted(),
					Kills:     q.GetKills(),
					Completed: q.GetCompleted(),
					Claimed:   q.GetClaimed(),
				}
			}
			return true
		})
	}
	seenKills := make(map[string]bool)
	if m := c.char.GetSeenKills(); m != nil {
		m.Range(func(k string, v bool) bool {
			if v {
				seenKills[decodeBsonKey(k)] = true
			}
			return true
		})
	}
	rt.Quests.RestoreState(quests, seenKills)

	// Restore mounts
	ownedMounts := make(map[uint32]bool)
	if m := c.char.GetOwnedMounts(); m != nil {
		m.Range(func(id uint32, ok bool) bool {
			if ok {
				ownedMounts[id] = true
			}
			return true
		})
	}
	rt.Mounts.RestoreState(ownedMounts, c.char.GetActiveMount())

	// Restore achievements
	achs := make(map[string]int64)
	if m := c.char.GetAchievements(); m != nil {
		m.Range(func(k string, ts int64) bool {
			achs[decodeBsonKey(k)] = ts
			return true
		})
	}
	rt.Achievements.RestoreState(achs)
	return false
}

// SyncFromRuntime diffs rt against the cached gsgen Character model so only truly changed
// fields or sub-entries are marked dirty for minimal incremental MongoDB updates.
func (c *CharacterCache) SyncFromRuntime(rt *CharacterRuntime) {
	if rt == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.char == nil {
		return
	}
	c.syncRuntimeLocked(rt)
}

func (c *CharacterCache) syncRuntimeLocked(rt *CharacterRuntime) {
	// 1. Wallet
	gold, gems, seenTx := rt.Wallet.ExportState()
	if c.char.GetGold() != gold {
		c.char.SetGold(gold)
	}
	if c.char.GetGems() != gems {
		c.char.SetGems(gems)
	}
	syncBoolMap(c.char.GetSeenWalletTx, c.char.SetSeenWalletTx, seenTx)

	// 2. Inventory & Equipment
	bagItems, equipped := rt.Inventory.ListBagAndEquipped()
	wantBag := make(map[string]BagItem, len(bagItems))
	for _, it := range bagItems {
		wantBag[encodeBsonKey(it.UID)] = it
	}
	syncItemMap(c.char.GetBag, c.char.SetBag, wantBag)

	wantEq := make(map[string]BagItem, len(equipped))
	for slot, it := range equipped {
		wantEq[encodeBsonKey(string(slot))] = it
	}
	syncItemMap(c.char.GetEquipped, c.char.SetEquipped, wantEq)

	// 3. Quests & seen kills
	quests, seenKills := rt.Quests.ExportState()
	syncQuestMap(c.char.GetQuests, c.char.SetQuests, quests)
	syncBoolMap(c.char.GetSeenKills, c.char.SetSeenKills, seenKills)

	// 4. Mounts
	ownedMounts, activeMount := rt.Mounts.ExportState()
	if c.char.GetActiveMount() != activeMount {
		c.char.SetActiveMount(activeMount)
	}
	syncUint32BoolMap(c.char.GetOwnedMounts, c.char.SetOwnedMounts, ownedMounts)

	// 5. Achievements
	achs := rt.Achievements.ExportState()
	syncInt64Map(c.char.GetAchievements, c.char.SetAchievements, achs)
}

// Save persists the cached character immediately according to mode:
//   - SaveAll (0): full-document ReplaceOne guarded by saveVersion (used on PreStop).
//   - SaveDirty (non-zero): incremental dirty-field UpdateOne guarded by saveVersion;
//     skips DB I/O if no fields are dirty.
// On transient error, dirty flags remain set on c.char so the next attempt retries safely.
func (c *CharacterCache) Save(ctx context.Context, mode SaveMode) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.char == nil || c.store == nil {
		return nil
	}
	if mode == SaveAll {
		_, err := c.store.SaveCharacterFull(ctx, c.char, c.char.GetSaveVersion())
		return err
	}
	if !c.char.IsDirty() {
		return nil
	}
	_, err := c.store.SaveCharacterDirty(ctx, c.char, c.char.GetSaveVersion())
	return err
}

func (c *CharacterCache) IsDirty() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.char != nil && c.char.IsDirty()
}

func encodeBsonKey(k string) string {
	if !strings.ContainsAny(k, ".$%") {
		return k
	}
	r := strings.NewReplacer("%", "%25", ".", "%2E", "$", "%24")
	return r.Replace(k)
}

func decodeBsonKey(k string) string {
	if !strings.Contains(k, "%") {
		return k
	}
	r := strings.NewReplacer("%24", "$", "%2E", ".", "%25", "%")
	return r.Replace(k)
}

func syncItemMap(get func() *gsmodel.DMap[string, *model.CharItem], set func(*gsmodel.DMap[string, *model.CharItem]), want map[string]BagItem) {
	cur := get()
	if cur == nil {
		if len(want) == 0 {
			return
		}
		cur = gsmodel.NewDMap[string, *model.CharItem]()
		set(cur)
	}
	var toRemove []string
	cur.Range(func(k string, _ *model.CharItem) bool {
		if _, ok := want[k]; !ok {
			toRemove = append(toRemove, k)
		}
		return true
	})
	for _, k := range toRemove {
		cur.Remove(k)
	}
	for k, it := range want {
		existing := cur.Get(k)
		if existing == nil {
			n := new(model.CharItem)
			n.SetUid(it.UID)
			n.SetTemplateId(it.TemplateID)
			n.SetCount(it.Count)
			cur.Set(k, n)
			continue
		}
		if existing.GetUid() != it.UID {
			existing.SetUid(it.UID)
		}
		if existing.GetTemplateId() != it.TemplateID {
			existing.SetTemplateId(it.TemplateID)
		}
		if existing.GetCount() != it.Count {
			existing.SetCount(it.Count)
		}
	}
}

func syncQuestMap(get func() *gsmodel.DMap[string, *model.CharQuest], set func(*gsmodel.DMap[string, *model.CharQuest]), want map[string]QuestProgress) {
	cur := get()
	if cur == nil {
		if len(want) == 0 {
			return
		}
		cur = gsmodel.NewDMap[string, *model.CharQuest]()
		set(cur)
	}
	encWant := make(map[string]QuestProgress, len(want))
	for id, p := range want {
		encWant[encodeBsonKey(id)] = p
	}
	var toRemove []string
	cur.Range(func(k string, _ *model.CharQuest) bool {
		if _, ok := encWant[k]; !ok {
			toRemove = append(toRemove, k)
		}
		return true
	})
	for _, k := range toRemove {
		cur.Remove(k)
	}
	for k, p := range encWant {
		existing := cur.Get(k)
		if existing == nil {
			n := new(model.CharQuest)
			n.SetQuestId(p.QuestID)
			n.SetAccepted(p.Accepted)
			n.SetKills(p.Kills)
			n.SetCompleted(p.Completed)
			n.SetClaimed(p.Claimed)
			cur.Set(k, n)
			continue
		}
		if existing.GetQuestId() != p.QuestID {
			existing.SetQuestId(p.QuestID)
		}
		if existing.GetAccepted() != p.Accepted {
			existing.SetAccepted(p.Accepted)
		}
		if existing.GetKills() != p.Kills {
			existing.SetKills(p.Kills)
		}
		if existing.GetCompleted() != p.Completed {
			existing.SetCompleted(p.Completed)
		}
		if existing.GetClaimed() != p.Claimed {
			existing.SetClaimed(p.Claimed)
		}
	}
}

func syncBoolMap(get func() *gsmodel.DMap[string, bool], set func(*gsmodel.DMap[string, bool]), want map[string]bool) {
	cur := get()
	if cur == nil {
		if len(want) == 0 {
			return
		}
		cur = gsmodel.NewDMap[string, bool]()
		set(cur)
	}
	encWant := make(map[string]bool, len(want))
	for k, v := range want {
		if v {
			encWant[encodeBsonKey(k)] = true
		}
	}
	var toRemove []string
	cur.Range(func(k string, _ bool) bool {
		if !encWant[k] {
			toRemove = append(toRemove, k)
		}
		return true
	})
	for _, k := range toRemove {
		cur.Remove(k)
	}
	for k := range encWant {
		if !cur.Get(k) {
			cur.Set(k, true)
		}
	}
}

func syncUint32BoolMap(get func() *gsmodel.DMap[uint32, bool], set func(*gsmodel.DMap[uint32, bool]), want map[uint32]bool) {
	cur := get()
	if cur == nil {
		if len(want) == 0 {
			return
		}
		cur = gsmodel.NewDMap[uint32, bool]()
		set(cur)
	}
	var toRemove []uint32
	cur.Range(func(k uint32, _ bool) bool {
		if !want[k] {
			toRemove = append(toRemove, k)
		}
		return true
	})
	for _, k := range toRemove {
		cur.Remove(k)
	}
	for k, v := range want {
		if v && !cur.Get(k) {
			cur.Set(k, true)
		}
	}
}

func syncInt64Map(get func() *gsmodel.DMap[string, int64], set func(*gsmodel.DMap[string, int64]), want map[string]int64) {
	cur := get()
	if cur == nil {
		if len(want) == 0 {
			return
		}
		cur = gsmodel.NewDMap[string, int64]()
		set(cur)
	}
	encWant := make(map[string]int64, len(want))
	for k, v := range want {
		encWant[encodeBsonKey(k)] = v
	}
	var toRemove []string
	cur.Range(func(k string, _ int64) bool {
		if _, ok := encWant[k]; !ok {
			toRemove = append(toRemove, k)
		}
		return true
	})
	for _, k := range toRemove {
		cur.Remove(k)
	}
	for k, v := range encWant {
		if cur.Get(k) != v {
			cur.Set(k, v)
		}
	}
}
