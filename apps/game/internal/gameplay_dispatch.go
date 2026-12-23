package internal

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

// DefaultItemTemplates returns the starter item & equipment catalog shared by Game modules.
func DefaultItemTemplates() map[uint64]ItemTemplate {
	return map[uint64]ItemTemplate{
		101: {TemplateID: 101, Name: "Iron Sword", Slot: SlotWeapon, MaxStack: 1, BonusAttack: 30, WeaponModel: 2},
		102: {TemplateID: 102, Name: "Frontier Greatsword", Slot: SlotWeapon, MaxStack: 1, BonusAttack: 75, WeaponModel: 5},
		201: {TemplateID: 201, Name: "Scout Armor", Slot: SlotArmor, MaxStack: 1, BonusMaxHP: 300, BonusDefense: 20},
		301: {TemplateID: 301, Name: "Ranger Boots", Slot: SlotBoots, MaxStack: 1, BonusSpeedCm: 80},
		501: {TemplateID: 501, Name: "Wolf Pelt", MaxStack: 20},
		601: {TemplateID: 601, Name: "Health Potion", MaxStack: 20},
	}
}

func DefaultQuestDefs() map[string]QuestDef {
	return map[string]QuestDef{
		"q_frontier_hunt": {
			QuestID:            "q_frontier_hunt",
			Title:              "Clear Frontier Patrol",
			TargetNPCTemplate:  1,
			RequiredKills:      2,
			RewardGold:         500,
			RewardItemTemplate: 102,
			RewardItemCount:    1,
		},
	}
}

func DefaultMountDefs() map[uint32]MountDef {
	return map[uint32]MountDef{
		1: {MountID: 1, Name: "Frontier Steed", SpeedBonusCm: 300},
	}
}

func DefaultAchievementDefs() map[string]AchievementDef {
	return map[string]AchievementDef{
		"first_kill":  {ID: "first_kill", Title: "First Blood", RewardGold: 100},
		"first_equip": {ID: "first_equip", Title: "Armed and Ready", RewardGold: 100},
	}
}

// CharacterRuntime bundles per-character gameplay state owned exclusively by one PlayerActor
// (lock-free, never shared across actors).
type CharacterRuntime struct {
	CharID       identity.CharacterID
	Name         string
	Faction      uint32
	Inventory    *InventoryState
	Wallet       *Wallet
	Mounts       *MountManager
	Achievements *AchievementTracker
	Quests       *QuestLog
	Syncer       *AttrSyncer
	CurSceneID   string
}

// GameplayHub provides shared game definitions and process-level services (Mail, Combat,
// SeasonRank, InstanceManager) without holding per-character mutable state.
// Each PlayerActor owns its own private CharacterRuntime.
type GameplayHub struct {
	mu                  sync.Mutex
	mail                *MailService
	combat              *combat.Engine
	seasons             *SeasonRankService
	instances           *world.InstanceManager
	templates           map[uint64]ItemTemplate
	quests              map[string]QuestDef
	npcRespawnDelay     time.Duration
	respawnTimers       map[uint64]*time.Timer
	closed              bool
	syncNPC             func(npcID uint64, hp, maxHP int32, dead bool)
	notifyPlayerDamaged func(ctx context.Context, charID identity.CharacterID)
	teleportPlayer      func(ctx context.Context, charID identity.CharacterID, x, y int32, snap *pbi.AttrSnapshot) (*ret.Move_Reply, error)
}

const defaultNPCRespawnDelay = 3 * time.Second

func NewGameplayHub(mail *MailService) *GameplayHub {
	if mail == nil {
		mail = NewMailService(NewMemoryMailStore(), MailServiceOptions{})
	}
	eng := combat.NewEngine()
	eng.RegisterSkill(combat.SkillDef{SkillID: 1, Name: "Slash", RangeCm: 500, Cooldown: 1500 * time.Millisecond, BaseDamage: 120})
	eng.RegisterSkill(combat.SkillDef{SkillID: 2, Name: "BattleCry", SelfOnly: true, Cooldown: 8 * time.Second, BuffAttackBonus: 40, BuffDuration: 8 * time.Second})
	eng.RegisterSkill(combat.SkillDef{SkillID: 3, Name: "Mend", SelfOnly: true, Cooldown: 5 * time.Second, HealAmount: 200})
	// Register frontier patrol NPCs (1..8) as hostile units so patrolling World NPCs are fightable.
	for i := uint64(1); i <= 8; i++ {
		pos := world.Point{X: int32(150 * i), Y: 0}
		if i == 1 {
			pos = world.Point{X: 150, Y: 0}
		}
		eng.UpsertUnit(world.ID{Number: i, NPC: true}, pos, 240, 35, 5)
		eng.SetUnitFaction(world.ID{Number: i, NPC: true}, combat.FactionHostile)
	}

	instMgr := world.NewInstanceManager(nil)
	instMgr.RegisterMap(world.MapTemplate{MapID: "main", Name: "Overworld", HalfCm: 6400, MaxPlayers: 1000, IsInstance: false})
	instMgr.RegisterMap(world.MapTemplate{MapID: "crypt", Name: "Crypt Dungeon", HalfCm: 6400, MaxPlayers: 5, IsInstance: true})
	_, _ = instMgr.CreateInstance("w1", "main", "overworld")

	return &GameplayHub{
		mail:            mail,
		combat:          eng,
		seasons:         NewSeasonRankService(nil, nil),
		instances:       instMgr,
		templates:       DefaultItemTemplates(),
		quests:          DefaultQuestDefs(),
		npcRespawnDelay: defaultNPCRespawnDelay,
		respawnTimers:   make(map[uint64]*time.Timer),
	}
}

// SetWorldSyncers attaches push callbacks so NPC HP/death/respawn updates propagate to World
// and PvP target damage notifies the victim's own PlayerActor (preserving single-writer isolation).
func (h *GameplayHub) SetWorldSyncers(syncNPC func(npcID uint64, hp, maxHP int32, dead bool), notifyPlayerDamaged func(ctx context.Context, charID identity.CharacterID)) {
	h.mu.Lock()
	h.syncNPC = syncNPC
	h.notifyPlayerDamaged = notifyPlayerDamaged
	h.mu.Unlock()
}

// SetPlayerTeleporter attaches an authoritative World teleport callback used by Respawn to return slain players to the safe zone.
func (h *GameplayHub) SetPlayerTeleporter(fn func(ctx context.Context, charID identity.CharacterID, x, y int32, snap *pbi.AttrSnapshot) (*ret.Move_Reply, error)) {
	h.mu.Lock()
	h.teleportPlayer = fn
	h.mu.Unlock()
}

// SetNPCRespawnDelay configures the respawn timer for slain NPCs (default 3s).
func (h *GameplayHub) SetNPCRespawnDelay(d time.Duration) {
	if d <= 0 {
		d = defaultNPCRespawnDelay
	}
	h.mu.Lock()
	h.npcRespawnDelay = d
	h.mu.Unlock()
}

// Close stops all pending NPC respawn timers cleanly.
func (h *GameplayHub) Close() {
	h.mu.Lock()
	h.closed = true
	for id, tm := range h.respawnTimers {
		tm.Stop()
		delete(h.respawnTimers, id)
	}
	h.mu.Unlock()
}

func (h *GameplayHub) notifyNPC(npcID uint64, hp, maxHP int32, dead bool) {
	h.mu.Lock()
	fn := h.syncNPC
	h.mu.Unlock()
	if fn != nil {
		fn(npcID, hp, maxHP, dead)
	}
}

func (h *GameplayHub) scheduleNPCRespawn(targetID world.ID) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	if old, ok := h.respawnTimers[targetID.Number]; ok {
		old.Stop()
	}
	delay := h.npcRespawnDelay
	if delay <= 0 {
		delay = defaultNPCRespawnDelay
	}
	spawnPos := world.Point{X: 150, Y: 0}
	if targetID.Number > 1 {
		spawnPos = world.Point{X: int32(150 * targetID.Number), Y: 0}
	}
	var tm *time.Timer
	tm = time.AfterFunc(delay, func() {
		h.mu.Lock()
		if h.closed {
			h.mu.Unlock()
			return
		}
		if cur, ok := h.respawnTimers[targetID.Number]; ok && cur == tm {
			delete(h.respawnTimers, targetID.Number)
		}
		fn := h.syncNPC
		h.mu.Unlock()
		if err := h.combat.Respawn(targetID, spawnPos); err == nil && fn != nil {
			hp, maxHP, _, _ := h.combat.UnitStatus(targetID)
			fn(targetID.Number, hp, maxHP, false)
		}
	})
	h.respawnTimers[targetID.Number] = tm
	h.mu.Unlock()
}

// NewCharacterRuntime constructs a private, lock-free CharacterRuntime owned exclusively
// by the caller's PlayerActor.
func (h *GameplayHub) NewCharacterRuntime(charID identity.CharacterID, name string, faction uint32) *CharacterRuntime {
	if faction == 0 {
		faction = combat.FactionDawn
	}
	inv := NewInventoryState(40, h.templates)
	_ = inv.AddItem(BagItem{UID: fmt.Sprintf("starter_sword_%d", charID), TemplateID: 101, Count: 1})
	_ = inv.AddItem(BagItem{UID: fmt.Sprintf("starter_armor_%d", charID), TemplateID: 201, Count: 1})
	_ = inv.AddItem(BagItem{UID: fmt.Sprintf("starter_boots_%d", charID), TemplateID: 301, Count: 1})

	w := NewWallet()
	_, _ = w.Credit("starter_gold", CurrencyGold, 200)
	mounts := NewMountManager(DefaultMountDefs())
	_ = mounts.Unlock(1)

	base := DefaultAttrProfile()
	base.Faction = faction
	syncer := NewAttrSyncer(uint64(charID), base)
	snap := syncer.Snapshot()
	h.combat.UpsertUnit(world.ID{Number: uint64(charID)}, world.Point{}, snap.MaxHp, snap.Attack, snap.Defense)
	h.combat.SetUnitFaction(world.ID{Number: uint64(charID)}, faction)
	_ = h.combat.LearnSkill(world.ID{Number: uint64(charID)}, 1)
	_ = h.combat.LearnSkill(world.ID{Number: uint64(charID)}, 2)
	_ = h.combat.LearnSkill(world.ID{Number: uint64(charID)}, 3)

	rt := &CharacterRuntime{
		CharID:       charID,
		Name:         name,
		Faction:      faction,
		Inventory:    inv,
		Wallet:       w,
		Mounts:       mounts,
		Achievements: NewAchievementTracker(DefaultAchievementDefs()),
		Quests:       NewQuestLog(h.quests),
		Syncer:       syncer,
		CurSceneID:   "overworld",
	}
	// Send welcome system mail idempotently on first character load
	_, _ = h.mail.SendSystemMail(context.Background(), &MailRecord{
		ToUID:          uint64(charID),
		Title:          "Welcome to Grain Frontier",
		Content:        "Enjoy your adventure! Claim your starter supplies attached.",
		Gold:           100,
		Items:          []MailAttachmentItem{{TemplateID: 601, Count: 2}},
		IdempotencyKey: fmt.Sprintf("welcome:%d", charID),
	})
	return rt
}

func (h *GameplayHub) Mail() *MailService { return h.mail }

func (h *GameplayHub) buildProfile(rt *CharacterRuntime, includeHP bool) AttrProfile {
	prof := rt.Inventory.ComputeProfile(DefaultAttrProfile())
	faction := rt.Faction
	if faction == 0 {
		faction = combat.FactionDawn
	}
	prof.Faction = faction
	if active := rt.Mounts.ActiveMount(); active != 0 {
		if def, ok := DefaultMountDefs()[active]; ok {
			prof.SpeedCm += def.SpeedBonusCm
			prof.MountID = active
		}
	}
	if includeHP {
		if hp, _, _, ok := h.combat.UnitStatus(world.ID{Number: uint64(rt.CharID)}); ok {
			prof.CurrentHP = hp
			prof.HasCurrentHP = true
		}
	}
	return prof
}

// RefreshRuntimeStats recomputes derived stats from equipment, mount, and faction
// (used after hydrating persisted character state on relog/restart).
func (h *GameplayHub) RefreshRuntimeStats(rt *CharacterRuntime) *pbi.AttrSnapshot {
	if rt == nil {
		return nil
	}
	prof := h.buildProfile(rt, true)
	h.combat.UpdateUnitStats(world.ID{Number: uint64(rt.CharID)}, prof.MaxHP, prof.Attack, prof.Defense)
	return rt.Syncer.Update(prof)
}

// ConfigureRuntime updates private runtime metadata (name & faction) and syncs combat/attr profiles when changed.
func (h *GameplayHub) ConfigureRuntime(rt *CharacterRuntime, name string, faction uint32) {
	if rt == nil {
		return
	}
	if name != "" {
		rt.Name = name
	}
	if faction == 0 {
		faction = combat.FactionDawn
	}
	if rt.Faction != faction || rt.Syncer.Snapshot().Faction != faction {
		rt.Faction = faction
		h.combat.SetUnitFaction(world.ID{Number: uint64(rt.CharID)}, faction)
		rt.Syncer.Update(h.buildProfile(rt, true))
	}
}

// SyncMovement keeps combat coordinates and safe-zone state aligned with authoritative World replies.
func (h *GameplayHub) SyncMovement(charID identity.CharacterID, mv *ret.Move_Reply) {
	if mv == nil || charID <= 0 {
		return
	}
	h.combat.UpdateUnitPosition(world.ID{Number: uint64(charID)}, world.Point{X: mv.X, Y: mv.Y}, mv.NonCombat)
	for _, n := range mv.Nearby {
		if n == nil || !n.Npc {
			continue
		}
		npcID := world.ID{Number: n.Id, NPC: true}
		if _, _, _, ok := h.combat.UnitStatus(npcID); !ok {
			h.combat.UpsertUnit(npcID, world.Point{X: n.X, Y: n.Y}, 240, 35, 5)
			h.combat.SetUnitFaction(npcID, combat.FactionHostile)
		} else {
			h.combat.UpdateUnitPosition(npcID, world.Point{X: n.X, Y: n.Y}, false)
		}
	}
}

func isMailRPC(id int32) bool {
	switch ret.Rpc_Id(id) {
	case ret.Rpc_GetMails, ret.Rpc_ListMailHeaders, ret.Rpc_ReadMail,
		ret.Rpc_ClaimMail, ret.Rpc_ClaimAllMails, ret.Rpc_DeleteMail,
		ret.Rpc_DeleteReadMails, ret.Rpc_SendPlayerMail:
		return true
	default:
		return false
	}
}

// HandleRPC dispatches Mail, Inventory/Equipment, Combat, Quest, Progression, SeasonRank,
// and Instance RPCs against the owning PlayerActor's private CharacterRuntime.
func (h *GameplayHub) HandleRPC(ctx context.Context, rt *CharacterRuntime, serverID string, r *ret.ReqPack, pushAttr func(context.Context, *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error)) *ret.ReplyPack {
	if rt == nil {
		return &ret.ReplyPack{Sn: r.Sn, RpcId: r.RpcId, Code: 500, Msg: "missing character runtime"}
	}
	charID := rt.CharID
	if isMailRPC(r.RpcId) {
		return h.mail.HandleMailRPC(ctx, uint64(charID), rt.Name, serverID, rt.Inventory, rt.Wallet, r)
	}
	reply := &ret.ReplyPack{Sn: r.Sn, RpcId: r.RpcId}
	var out proto.Message
	var err error

	if pushAttr == nil {
		pushAttr = func(_ context.Context, snap *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error) {
			h.combat.UpdateUnitStats(world.ID{Number: uint64(charID)}, snap.MaxHp, snap.Attack, snap.Defense)
			return &pbi.AttrSyncReply{Applied: true, Revision: snap.Revision, CurrentHp: snap.MaxHp}, nil
		}
	}

	switch ret.Rpc_Id(r.RpcId) {
	case ret.Rpc_GetInventory:
		bag, eq := rt.Inventory.ListBagAndEquipped()
		prof := h.buildProfile(rt, false)
		rep := &ret.GetInventory_Reply{
			MaxHp: prof.MaxHP, Attack: prof.Attack, Defense: prof.Defense,
			SpeedCm: prof.SpeedCm, WeaponModel: prof.WeaponModel,
		}
		for _, it := range bag {
			rep.Bag = append(rep.Bag, &ret.BagItemView{Uid: it.UID, TemplateId: it.TemplateID, Count: it.Count})
		}
		for slot, it := range eq {
			rep.Equipped = append(rep.Equipped, &ret.BagItemView{Uid: it.UID, TemplateId: it.TemplateID, Count: it.Count, Slot: string(slot)})
		}
		out = rep

	case ret.Rpc_EquipItem:
		var req ret.EquipItem_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.ItemUid == "" {
			reply.Code = 400
			return reply
		}
		var slot EquipSlot
		slot, err = rt.Inventory.Equip(req.ItemUid)
		if err == nil {
			prof := h.buildProfile(rt, false)
			h.combat.UpdateUnitStats(world.ID{Number: uint64(charID)}, prof.MaxHP, prof.Attack, prof.Defense)
			rt.Syncer.Update(prof)
			_, _ = rt.Syncer.SyncWithRetry(ctx, 3, time.Millisecond, pushAttr)
			_, _ = rt.Achievements.Unlock("first_equip", rt.Wallet, time.Now().UTC())
			out = &ret.EquipItem_Reply{
				Slot: string(slot), MaxHp: prof.MaxHP, Attack: prof.Attack,
				Defense: prof.Defense, SpeedCm: prof.SpeedCm, WeaponModel: prof.WeaponModel,
			}
		}

	case ret.Rpc_UnequipItem:
		var req ret.UnequipItem_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.Slot == "" {
			reply.Code = 400
			return reply
		}
		err = rt.Inventory.Unequip(EquipSlot(req.Slot))
		if err == nil {
			prof := h.buildProfile(rt, false)
			h.combat.UpdateUnitStats(world.ID{Number: uint64(charID)}, prof.MaxHP, prof.Attack, prof.Defense)
			rt.Syncer.Update(prof)
			_, _ = rt.Syncer.SyncWithRetry(ctx, 3, time.Millisecond, pushAttr)
			out = &ret.UnequipItem_Reply{
				MaxHp: prof.MaxHP, Attack: prof.Attack, Defense: prof.Defense,
				SpeedCm: prof.SpeedCm, WeaponModel: prof.WeaponModel,
			}
		}

	case ret.Rpc_LearnSkill:
		var req ret.LearnSkill_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.SkillId == 0 {
			reply.Code = 400
			return reply
		}
		err = h.combat.LearnSkill(world.ID{Number: uint64(charID)}, req.SkillId)
		out = &ret.LearnSkill_Reply{SkillId: req.SkillId}

	case ret.Rpc_SelectTarget:
		var req ret.SelectTarget_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.TargetId == 0 {
			reply.Code = 400
			return reply
		}
		err = h.combat.SelectTarget(world.ID{Number: uint64(charID)}, world.ID{Number: req.TargetId, NPC: req.Npc})
		out = &ret.SelectTarget_Reply{TargetId: req.TargetId, Npc: req.Npc}

	case ret.Rpc_CastSkill:
		var req ret.CastSkill_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.SkillId == 0 {
			reply.Code = 400
			return reply
		}
		if rt.Mounts.ActiveMount() != 0 && h.combat.IsOffensiveSkill(req.SkillId) {
			reply.Code = 409
			reply.Msg = "cannot attack while mounted"
			return reply
		}
		var res *combat.CastResult
		res, err = h.combat.CastSkill(world.ID{Number: uint64(charID)}, req.SkillId, req.CastId, time.Now().UTC())
		if err == nil && res != nil {
			if res.TargetID.NPC && res.Damage > 0 {
				if res.TargetDead {
					killEvt := fmt.Sprintf("kill:%d:%d:%d", charID, res.TargetID.Number, time.Now().UTC().UnixNano())
					rt.Quests.RecordKill(killEvt, 1, 501, rt.Inventory)
					_, _ = rt.Achievements.Unlock("first_kill", rt.Wallet, time.Now().UTC())
					h.seasons.ReportScore(killEvt, charID, 100)
					// Remove slain NPC from World immediately and respawn after npcRespawnDelay (3s).
					h.notifyNPC(res.TargetID.Number, 0, res.TargetMaxHP, true)
					h.scheduleNPCRespawn(res.TargetID)
				} else {
					// Broadcast live NPC HP drop to World so all nearby players see it immediately.
					h.notifyNPC(res.TargetID.Number, res.TargetHP, res.TargetMaxHP, false)
				}
			}
			// Sync caster HP update (from Mend heal or NPC counter-attack) to World Avatar
			if res.Healed > 0 || res.CounterDamage > 0 {
				rt.Syncer.Update(h.buildProfile(rt, true))
				_, _ = rt.Syncer.SyncWithRetry(ctx, 2, time.Millisecond, pushAttr)
			}
			// Notify PvP victim's owning PlayerActor to refresh and push its own HP snapshot to World.
			if !res.TargetID.NPC && res.Damage > 0 {
				tCharID := identity.CharacterID(res.TargetID.Number)
				h.mu.Lock()
				notify := h.notifyPlayerDamaged
				h.mu.Unlock()
				if notify != nil {
					notify(ctx, tCharID)
				}
			}
			out = &ret.CastSkill_Reply{
				TargetId: res.TargetID.Number, TargetNpc: res.TargetID.NPC,
				Damage: res.Damage, Healed: res.Healed, TargetHp: res.TargetHP,
				TargetMaxHp: res.TargetMaxHP, TargetDead: res.TargetDead, BuffApplied: res.BuffApplied,
				CasterHp: res.CasterHP, CasterMaxHp: res.CasterMaxHP,
				CounterDamage: res.CounterDamage, CasterDead: res.CasterDead,
			}
		}

	case ret.Rpc_Respawn:
		spawnPos := world.Point{X: 0, Y: 0}
		err = h.combat.Respawn(world.ID{Number: uint64(charID)}, spawnPos)
		if err == nil {
			h.combat.UpdateUnitPosition(world.ID{Number: uint64(charID)}, spawnPos, true)
			hp, maxHP, _, _ := h.combat.UnitStatus(world.ID{Number: uint64(charID)})
			snap := rt.Syncer.Update(h.buildProfile(rt, true))
			_, _ = rt.Syncer.SyncWithRetry(ctx, 2, time.Millisecond, pushAttr)
			h.mu.Lock()
			tpFn := h.teleportPlayer
			h.mu.Unlock()
			rx, ry := spawnPos.X, spawnPos.Y
			if tpFn != nil {
				if mv, tpErr := tpFn(ctx, charID, spawnPos.X, spawnPos.Y, snap); tpErr == nil && mv != nil {
					rx, ry = mv.X, mv.Y
					h.combat.UpdateUnitPosition(world.ID{Number: uint64(charID)}, world.Point{X: rx, Y: ry}, mv.NonCombat)
				}
			}
			out = &ret.Respawn_Reply{Hp: hp, MaxHp: maxHP, X: rx, Y: ry}
		}

	case ret.Rpc_ListQuests:
		rep := &ret.ListQuests_Reply{}
		keys := make([]string, 0, len(h.quests))
		for k := range h.quests {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, id := range keys {
			def := h.quests[id]
			p := rt.Quests.progress[id]
			qv := &ret.QuestView{QuestId: def.QuestID, Title: def.Title, RequiredKills: def.RequiredKills}
			if p != nil {
				qv.Accepted = p.Accepted
				qv.Kills = p.Kills
				qv.Completed = p.Completed
				qv.Claimed = p.Claimed
			}
			rep.Quests = append(rep.Quests, qv)
		}
		out = rep

	case ret.Rpc_AcceptQuest:
		var req ret.AcceptQuest_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.QuestId == "" {
			reply.Code = 400
			return reply
		}
		var p *QuestProgress
		p, err = rt.Quests.Accept(req.QuestId)
		if err == nil {
			def := h.quests[req.QuestId]
			out = &ret.AcceptQuest_Reply{Quest: &ret.QuestView{
				QuestId: p.QuestID, Title: def.Title, Accepted: p.Accepted,
				Kills: p.Kills, RequiredKills: def.RequiredKills, Completed: p.Completed, Claimed: p.Claimed,
			}}
		}

	case ret.Rpc_ClaimQuestReward:
		var req ret.ClaimQuestReward_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.QuestId == "" {
			reply.Code = 400
			return reply
		}
		var gold int64
		err = rt.Quests.ClaimReward(req.QuestId, rt.Inventory, func(g int64) {
			gold = g
			_, _ = rt.Wallet.Credit("quest_gold:"+req.QuestId, CurrencyGold, g)
		})
		if err == nil {
			out = &ret.ClaimQuestReward_Reply{QuestId: req.QuestId, RewardGold: gold}
		}

	case ret.Rpc_GetProgression:
		unlocked := make([]string, 0, len(rt.Achievements.unlocked))
		for id := range rt.Achievements.unlocked {
			unlocked = append(unlocked, id)
		}
		sort.Strings(unlocked)
		out = &ret.GetProgression_Reply{
			Gold:                 rt.Wallet.Balance(CurrencyGold),
			Gems:                 rt.Wallet.Balance(CurrencyGems),
			ActiveMount:          rt.Mounts.ActiveMount(),
			UnlockedAchievements: unlocked,
		}

	case ret.Rpc_ToggleMount:
		var req ret.ToggleMount_Request
		if proto.Unmarshal(r.Data, &req) != nil {
			reply.Code = 400
			return reply
		}
		base := rt.Inventory.ComputeProfile(DefaultAttrProfile())
		base.Faction = rt.Faction
		if base.Faction == 0 {
			base.Faction = combat.FactionDawn
		}
		if req.MountId == 0 {
			_, err = rt.Mounts.DismountAndSync(ctx, base, rt.Syncer, pushAttr)
		} else {
			_, err = rt.Mounts.MountAndSync(ctx, req.MountId, base, rt.Syncer, pushAttr)
		}
		if err == nil {
			out = &ret.ToggleMount_Reply{ActiveMount: rt.Mounts.ActiveMount(), SpeedCm: rt.Syncer.Snapshot().SpeedCm}
		}

	case ret.Rpc_GetSeasonRank:
		var req ret.GetSeasonRank_Request
		if len(r.Data) > 0 && proto.Unmarshal(r.Data, &req) != nil {
			reply.Code = 400
			return reply
		}
		sid := req.SeasonId
		if sid == 0 {
			sid = h.seasons.ActiveSeason()
		}
		var rows []SeasonRankEntry
		rows, err = h.seasons.Top(sid, int(req.Limit))
		if err == nil {
			rep := &ret.GetSeasonRank_Reply{SeasonId: sid}
			for _, row := range rows {
				rep.Rows = append(rep.Rows, &ret.SeasonRankRow{Rank: int32(row.Rank), CharacterId: int64(row.CharacterID), Score: row.Score})
			}
			out = rep
		}

	case ret.Rpc_ClaimSeasonReward:
		var req ret.ClaimSeasonReward_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.SeasonId == 0 {
			reply.Code = 400
			return reply
		}
		var reward int64
		reward, err = h.seasons.ClaimSeasonReward(req.SeasonId, charID, rt.Wallet)
		if err == nil {
			out = &ret.ClaimSeasonReward_Reply{SeasonId: req.SeasonId, RewardGold: reward}
		}

	case ret.Rpc_SwitchInstance:
		var req ret.SwitchInstance_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.MapId == "" {
			reply.Code = 400
			return reply
		}
		var target *world.SceneInstance
		if req.SceneId != "" {
			var ok bool
			target, ok = h.instances.GetInstance("w1", req.SceneId)
			if !ok {
				target, err = h.instances.CreateInstance("w1", req.MapId, req.SceneId)
			}
		} else {
			target, err = h.instances.CreateInstance("w1", req.MapId, "")
		}
		if err == nil && target != nil {
			err = h.instances.SwitchInstance("w1", world.ID{Number: uint64(charID)}, rt.CurSceneID, target.SceneID, world.Point{})
			if err == nil {
				rt.CurSceneID = target.SceneID
				out = &ret.SwitchInstance_Reply{WorldId: target.WorldID, MapId: target.MapID, SceneId: target.SceneID}
			}
		}

	default:
		reply.Code = 404
		return reply
	}

	if err != nil {
		reply.Code = 409
		reply.Msg = err.Error()
		return reply
	}
	raw, mErr := proto.Marshal(out)
	if mErr != nil {
		reply.Code = 500
		return reply
	}
	reply.Data = raw
	return reply
}
