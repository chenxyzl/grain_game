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

// CharacterRuntime bundles per-character gameplay state owned by Game.
type CharacterRuntime struct {
	CharID       identity.CharacterID
	Name         string
	Inventory    *InventoryState
	Wallet       *Wallet
	Mounts       *MountManager
	Achievements *AchievementTracker
	Quests       *QuestLog
	Syncer       *AttrSyncer
	CurSceneID   string
}

// GameplayHub coordinates Mail, Inventory/Equipment, Combat, Quests, Progression,
// SeasonRank, and InstanceManager RPCs for formal characters.
type GameplayHub struct {
	mu        sync.Mutex
	runtimes  map[identity.CharacterID]*CharacterRuntime
	mail      *MailService
	combat    *combat.Engine
	seasons   *SeasonRankService
	instances *world.InstanceManager
	templates map[uint64]ItemTemplate
	quests    map[string]QuestDef
}

func NewGameplayHub(mail *MailService) *GameplayHub {
	if mail == nil {
		mail = NewMailService(NewMemoryMailStore(), MailServiceOptions{})
	}
	eng := combat.NewEngine()
	eng.RegisterSkill(combat.SkillDef{SkillID: 1, Name: "Slash", RangeCm: 400, Cooldown: 1500 * time.Millisecond, BaseDamage: 120})
	eng.RegisterSkill(combat.SkillDef{SkillID: 2, Name: "BattleCry", SelfOnly: true, Cooldown: 8 * time.Second, BuffAttackBonus: 40, BuffDuration: 8 * time.Second})
	eng.RegisterSkill(combat.SkillDef{SkillID: 3, Name: "Mend", SelfOnly: true, Cooldown: 5 * time.Second, HealAmount: 200})
	// Register a default training patrol NPC (ID=1, NPC=true) near spawn so players can test combat + quests!
	eng.UpsertUnit(world.ID{Number: 1, NPC: true}, world.Point{X: 150, Y: 0}, 240, 15, 5)

	instMgr := world.NewInstanceManager(nil)
	instMgr.RegisterMap(world.MapTemplate{MapID: "main", Name: "Overworld", HalfCm: 6400, MaxPlayers: 1000, IsInstance: false})
	instMgr.RegisterMap(world.MapTemplate{MapID: "crypt", Name: "Crypt Dungeon", HalfCm: 6400, MaxPlayers: 5, IsInstance: true})
	_, _ = instMgr.CreateInstance("w1", "main", "overworld")

	return &GameplayHub{
		runtimes:  make(map[identity.CharacterID]*CharacterRuntime),
		mail:      mail,
		combat:    eng,
		seasons:   NewSeasonRankService(nil, nil),
		instances: instMgr,
		templates: DefaultItemTemplates(),
		quests:    DefaultQuestDefs(),
	}
}

func (h *GameplayHub) Runtime(charID identity.CharacterID, name string) *CharacterRuntime {
	h.mu.Lock()
	defer h.mu.Unlock()
	if rt, ok := h.runtimes[charID]; ok {
		if name != "" {
			rt.Name = name
		}
		return rt
	}
	inv := NewInventoryState(40, h.templates)
	_ = inv.AddItem(BagItem{UID: fmt.Sprintf("starter_sword_%d", charID), TemplateID: 101, Count: 1})
	_ = inv.AddItem(BagItem{UID: fmt.Sprintf("starter_armor_%d", charID), TemplateID: 201, Count: 1})
	_ = inv.AddItem(BagItem{UID: fmt.Sprintf("starter_boots_%d", charID), TemplateID: 301, Count: 1})

	w := NewWallet()
	_, _ = w.Credit("starter_gold", CurrencyGold, 200)
	mounts := NewMountManager(DefaultMountDefs())
	_ = mounts.Unlock(1)

	syncer := NewAttrSyncer(uint64(charID), DefaultAttrProfile())
	snap := syncer.Snapshot()
	h.combat.UpsertUnit(world.ID{Number: uint64(charID)}, world.Point{}, snap.MaxHp, snap.Attack, snap.Defense)
	_ = h.combat.LearnSkill(world.ID{Number: uint64(charID)}, 1)

	rt := &CharacterRuntime{
		CharID:       charID,
		Name:         name,
		Inventory:    inv,
		Wallet:       w,
		Mounts:       mounts,
		Achievements: NewAchievementTracker(DefaultAchievementDefs()),
		Quests:       NewQuestLog(h.quests),
		Syncer:       syncer,
		CurSceneID:   "overworld",
	}
	h.runtimes[charID] = rt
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

// HandleRPC dispatches Mail, Inventory/Equipment, Combat, Quest, Progression, SeasonRank, and Instance RPCs.
func (h *GameplayHub) HandleRPC(ctx context.Context, charID identity.CharacterID, name, serverID string, r *ret.ReqPack, pushAttr func(context.Context, *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error)) *ret.ReplyPack {
	rt := h.Runtime(charID, name)
	if isMailRPC(r.RpcId) {
		return h.mail.HandleMailRPC(ctx, uint64(charID), rt.Name, serverID, rt.Inventory, rt.Wallet, r)
	}
	reply := &ret.ReplyPack{Sn: r.Sn, RpcId: r.RpcId}
	var out proto.Message
	var err error

	if pushAttr == nil {
		pushAttr = func(_ context.Context, snap *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error) {
			h.combat.UpsertUnit(world.ID{Number: uint64(charID)}, world.Point{}, snap.MaxHp, snap.Attack, snap.Defense)
			return &pbi.AttrSyncReply{Applied: true, Revision: snap.Revision, CurrentHp: snap.MaxHp}, nil
		}
	}

	switch ret.Rpc_Id(r.RpcId) {
	case ret.Rpc_GetInventory:
		bag, eq := rt.Inventory.ListBagAndEquipped()
		prof := rt.Inventory.ComputeProfile(DefaultAttrProfile())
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
			prof := rt.Inventory.ComputeProfile(DefaultAttrProfile())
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
			prof := rt.Inventory.ComputeProfile(DefaultAttrProfile())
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
		var res *combat.CastResult
		res, err = h.combat.CastSkill(world.ID{Number: uint64(charID)}, req.SkillId, req.CastId, time.Now().UTC())
		if err == nil && res != nil {
			if res.TargetDead && res.TargetID.NPC {
				killEvt := fmt.Sprintf("kill:%d:%d:%d", charID, res.TargetID.Number, time.Now().UTC().UnixNano())
				rt.Quests.RecordKill(killEvt, uint32(res.TargetID.Number), 501, rt.Inventory)
				_, _ = rt.Achievements.Unlock("first_kill", rt.Wallet, time.Now().UTC())
				h.seasons.ReportScore(killEvt, charID, 100)
				// Respawn training NPC immediately for repeatable playtesting
				_ = h.combat.Respawn(res.TargetID, world.Point{X: 150, Y: 0})
			}
			out = &ret.CastSkill_Reply{
				TargetId: res.TargetID.Number, TargetNpc: res.TargetID.NPC,
				Damage: res.Damage, Healed: res.Healed, TargetHp: res.TargetHP,
				TargetDead: res.TargetDead, BuffApplied: res.BuffApplied,
			}
		}

	case ret.Rpc_Respawn:
		err = h.combat.Respawn(world.ID{Number: uint64(charID)}, world.Point{})
		if err == nil {
			hp, maxHP, _, _ := h.combat.UnitStatus(world.ID{Number: uint64(charID)})
			out = &ret.Respawn_Reply{Hp: hp, MaxHp: maxHP}
		}

	case ret.Rpc_ListQuests:
		rep := &ret.ListQuests_Reply{}
		keys := make([]string, 0, len(h.quests))
		for k := range h.quests {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		rt.Quests.mu.Lock()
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
		rt.Quests.mu.Unlock()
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
		rt.Achievements.mu.Lock()
		unlocked := make([]string, 0, len(rt.Achievements.unlocked))
		for id := range rt.Achievements.unlocked {
			unlocked = append(unlocked, id)
		}
		rt.Achievements.mu.Unlock()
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
