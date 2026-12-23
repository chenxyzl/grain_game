package internal

import (
	"context"
	"fmt"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

// GameplayHub provides shared process-level services (Mail, Combat, SeasonRank, InstanceManager)
// without holding any per-character mutable state. All per-character state lives directly inside
// the owning PlayerActor's IPlayerModule implementations backed by *player_model.Character.
type GameplayHub struct {
	mu                  sync.Mutex
	mail                *MailService
	combat              *combat.Engine
	seasons             *SeasonRankService
	instances           *world.InstanceManager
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

func (h *GameplayHub) Mail() *MailService { return h.mail }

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

// RegisterPlayerCombat registers a loaded PlayerActor into the combat engine and idempotently delivers welcome mail.
func (h *GameplayHub) RegisterPlayerCombat(p *Player) *pbi.AttrSnapshot {
	charID := p.CharID()
	uid := world.ID{Number: uint64(charID)}
	baseMod := giface.GetMust[iface.IBase](p)
	attrMod := giface.GetMust[iface.IAttr](p)
	snap := h.RefreshPlayerStats(p)
	if _, _, _, exists := h.combat.UnitStatus(uid); !exists {
		h.combat.UpsertUnit(uid, world.Point{}, snap.MaxHp, snap.Attack, snap.Defense)
		h.combat.SetUnitFaction(uid, baseMod.GetFaction())
		_ = h.combat.LearnSkill(uid, 1)
		_ = h.combat.LearnSkill(uid, 2)
		_ = h.combat.LearnSkill(uid, 3)
	} else {
		h.combat.SetUnitFaction(uid, baseMod.GetFaction())
		h.combat.UpdateUnitStats(uid, snap.MaxHp, snap.Attack, snap.Defense)
	}
	_, _ = h.mail.SendSystemMail(context.Background(), &MailRecord{
		ToUID:          uint64(charID),
		Title:          "Welcome to Grain Frontier",
		Content:        "Enjoy your adventure! Claim your starter supplies attached.",
		Gold:           100,
		Items:          []MailAttachmentItem{{TemplateID: 601, Count: 2}},
		IdempotencyKey: fmt.Sprintf("welcome:%d", charID),
	})
	return attrMod.Snapshot()
}

// RefreshPlayerStats recomputes derived attributes from PlayerActor's modules (IBase, IEquip, IMount)
// and synchronizes combat unit maxHP/attack/defense.
func (h *GameplayHub) RefreshPlayerStats(p *Player) *pbi.AttrSnapshot {
	uid := world.ID{Number: uint64(p.CharID())}
	attrMod := giface.GetMust[iface.IAttr](p)
	hp, _, _, ok := h.combat.UnitStatus(uid)
	snap := attrMod.Recompute(hp, ok)
	if ok {
		h.combat.UpdateUnitStats(uid, snap.MaxHp, snap.Attack, snap.Defense)
	}
	return snap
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

// HandleRPC dispatches Mail, Bag/Equip, Combat, Quest, Mount/Achievement, SeasonRank,
// and Instance RPCs directly against the owning PlayerActor's IPlayerModule implementations.
func (h *GameplayHub) HandleRPC(ctx context.Context, p *Player, serverID string, r *ret.ReqPack, pushAttr func(context.Context, *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error)) *ret.ReplyPack {
	if p == nil || p.Character() == nil {
		return &ret.ReplyPack{Sn: r.Sn, RpcId: r.RpcId, Code: 500, Msg: "player character not loaded"}
	}
	charID := p.CharID()
	uid := world.ID{Number: uint64(charID)}
	baseMod := giface.GetMust[iface.IBase](p)
	bagMod := giface.GetMust[iface.IBag](p)
	equipMod := giface.GetMust[iface.IEquip](p)
	walletMod := giface.GetMust[iface.IWallet](p)
	questMod := giface.GetMust[iface.IQuest](p)
	mountMod := giface.GetMust[iface.IMount](p)
	achMod := giface.GetMust[iface.IAchievement](p)
	attrMod := giface.GetMust[iface.IAttr](p)

	if isMailRPC(r.RpcId) {
		mailMod := giface.GetMust[iface.IMails](p)
		return h.mail.HandleMailRPC(ctx, uint64(charID), baseMod.GetName(), serverID, bagMod, walletMod, mailMod, r)
	}
	reply := &ret.ReplyPack{Sn: r.Sn, RpcId: r.RpcId}
	var out proto.Message
	var err error

	if pushAttr == nil {
		pushAttr = func(_ context.Context, snap *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error) {
			h.combat.UpdateUnitStats(uid, snap.MaxHp, snap.Attack, snap.Defense)
			return &pbi.AttrSyncReply{Applied: true, Revision: snap.Revision, CurrentHp: snap.MaxHp}, nil
		}
	}

	switch ret.Rpc_Id(r.RpcId) {
	case ret.Rpc_GetInventory:
		snap := attrMod.Recompute(0, false)
		rep := &ret.GetInventory_Reply{
			MaxHp: snap.MaxHp, Attack: snap.Attack, Defense: snap.Defense,
			SpeedCm: snap.SpeedCm, WeaponModel: snap.WeaponModel,
		}
		for _, it := range bagMod.ListBag() {
			rep.Bag = append(rep.Bag, &ret.BagItemView{Uid: it.UID, TemplateId: it.TemplateID, Count: it.Count})
		}
		for slot, it := range equipMod.ListEquipped() {
			rep.Equipped = append(rep.Equipped, &ret.BagItemView{Uid: it.UID, TemplateId: it.TemplateID, Count: it.Count, Slot: string(slot)})
		}
		out = rep

	case ret.Rpc_EquipItem:
		var req ret.EquipItem_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.ItemUid == "" {
			reply.Code = 400
			return reply
		}
		var slot iface.EquipSlot
		slot, err = equipMod.Equip(req.ItemUid)
		if err == nil {
			snap := attrMod.Recompute(0, false)
			h.combat.UpdateUnitStats(uid, snap.MaxHp, snap.Attack, snap.Defense)
			_, _ = attrMod.SyncWithRetry(ctx, 3, time.Millisecond, pushAttr)
			_, _ = achMod.Unlock("first_equip", time.Now().UTC())
			out = &ret.EquipItem_Reply{
				Slot: string(slot), MaxHp: snap.MaxHp, Attack: snap.Attack,
				Defense: snap.Defense, SpeedCm: snap.SpeedCm, WeaponModel: snap.WeaponModel,
			}
		}

	case ret.Rpc_UnequipItem:
		var req ret.UnequipItem_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.Slot == "" {
			reply.Code = 400
			return reply
		}
		err = equipMod.Unequip(iface.EquipSlot(req.Slot))
		if err == nil {
			snap := attrMod.Recompute(0, false)
			h.combat.UpdateUnitStats(uid, snap.MaxHp, snap.Attack, snap.Defense)
			_, _ = attrMod.SyncWithRetry(ctx, 3, time.Millisecond, pushAttr)
			out = &ret.UnequipItem_Reply{
				MaxHp: snap.MaxHp, Attack: snap.Attack, Defense: snap.Defense,
				SpeedCm: snap.SpeedCm, WeaponModel: snap.WeaponModel,
			}
		}

	case ret.Rpc_LearnSkill:
		var req ret.LearnSkill_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.SkillId == 0 {
			reply.Code = 400
			return reply
		}
		err = h.combat.LearnSkill(uid, req.SkillId)
		out = &ret.LearnSkill_Reply{SkillId: req.SkillId}

	case ret.Rpc_SelectTarget:
		var req ret.SelectTarget_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.TargetId == 0 {
			reply.Code = 400
			return reply
		}
		err = h.combat.SelectTarget(uid, world.ID{Number: req.TargetId, NPC: req.Npc})
		out = &ret.SelectTarget_Reply{TargetId: req.TargetId, Npc: req.Npc}

	case ret.Rpc_CastSkill:
		var req ret.CastSkill_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.SkillId == 0 {
			reply.Code = 400
			return reply
		}
		if mountMod.ActiveMount() != 0 && h.combat.IsOffensiveSkill(req.SkillId) {
			reply.Code = 409
			reply.Msg = "cannot attack while mounted"
			return reply
		}
		var res *combat.CastResult
		res, err = h.combat.CastSkill(uid, req.SkillId, req.CastId, time.Now().UTC())
		if err == nil && res != nil {
			if res.TargetID.NPC && res.Damage > 0 {
				if res.TargetDead {
					killEvt := fmt.Sprintf("kill:%d:%d:%d", charID, res.TargetID.Number, time.Now().UTC().UnixNano())
					questMod.RecordKill(killEvt, 1, 501)
					_, _ = achMod.Unlock("first_kill", time.Now().UTC())
					h.seasons.ReportScore(killEvt, charID, 100)
					h.notifyNPC(res.TargetID.Number, 0, res.TargetMaxHP, true)
					h.scheduleNPCRespawn(res.TargetID)
				} else {
					h.notifyNPC(res.TargetID.Number, res.TargetHP, res.TargetMaxHP, false)
				}
			}
			if res.Healed > 0 || res.CounterDamage > 0 {
				h.RefreshPlayerStats(p)
				_, _ = attrMod.SyncWithRetry(ctx, 2, time.Millisecond, pushAttr)
			}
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
		err = h.combat.Respawn(uid, spawnPos)
		if err == nil {
			h.combat.UpdateUnitPosition(uid, spawnPos, true)
			hp, maxHP, _, _ := h.combat.UnitStatus(uid)
			snap := h.RefreshPlayerStats(p)
			_, _ = attrMod.SyncWithRetry(ctx, 2, time.Millisecond, pushAttr)
			h.mu.Lock()
			tpFn := h.teleportPlayer
			h.mu.Unlock()
			rx, ry := spawnPos.X, spawnPos.Y
			if tpFn != nil {
				if mv, tpErr := tpFn(ctx, charID, spawnPos.X, spawnPos.Y, snap); tpErr == nil && mv != nil {
					rx, ry = mv.X, mv.Y
					h.combat.UpdateUnitPosition(uid, world.Point{X: rx, Y: ry}, mv.NonCombat)
				}
			}
			out = &ret.Respawn_Reply{Hp: hp, MaxHp: maxHP, X: rx, Y: ry}
		}

	case ret.Rpc_ListQuests:
		rep := &ret.ListQuests_Reply{}
		defs := questMod.Defs()
		for _, qp := range questMod.List() {
			def := defs[qp.QuestID]
			rep.Quests = append(rep.Quests, &ret.QuestView{
				QuestId:       qp.QuestID,
				Title:         def.Title,
				RequiredKills: def.RequiredKills,
				Accepted:      qp.Accepted,
				Kills:         qp.Kills,
				Completed:     qp.Completed,
				Claimed:       qp.Claimed,
			})
		}
		out = rep

	case ret.Rpc_AcceptQuest:
		var req ret.AcceptQuest_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.QuestId == "" {
			reply.Code = 400
			return reply
		}
		var qp *iface.QuestProgress
		qp, err = questMod.Accept(req.QuestId)
		if err == nil {
			def := questMod.Defs()[req.QuestId]
			out = &ret.AcceptQuest_Reply{Quest: &ret.QuestView{
				QuestId: qp.QuestID, Title: def.Title, Accepted: qp.Accepted,
				Kills: qp.Kills, RequiredKills: def.RequiredKills, Completed: qp.Completed, Claimed: qp.Claimed,
			}}
		}

	case ret.Rpc_ClaimQuestReward:
		var req ret.ClaimQuestReward_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.QuestId == "" {
			reply.Code = 400
			return reply
		}
		var gold int64
		gold, err = questMod.ClaimReward(req.QuestId)
		if err == nil {
			out = &ret.ClaimQuestReward_Reply{QuestId: req.QuestId, RewardGold: gold}
		}

	case ret.Rpc_GetProgression:
		out = &ret.GetProgression_Reply{
			Gold:                 walletMod.Balance(iface.CurrencyGold),
			Gems:                 walletMod.Balance(iface.CurrencyGems),
			ActiveMount:          mountMod.ActiveMount(),
			UnlockedAchievements: achMod.UnlockedIDs(),
		}

	case ret.Rpc_ToggleMount:
		var req ret.ToggleMount_Request
		if proto.Unmarshal(r.Data, &req) != nil {
			reply.Code = 400
			return reply
		}
		if req.MountId == 0 {
			mountMod.Dismount()
		} else {
			_, err = mountMod.Mount(req.MountId)
		}
		if err == nil {
			snap := attrMod.Recompute(0, false)
			_, _ = attrMod.SyncWithRetry(ctx, 3, time.Millisecond, pushAttr)
			out = &ret.ToggleMount_Reply{ActiveMount: mountMod.ActiveMount(), SpeedCm: snap.SpeedCm}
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
		reward, err = h.seasons.ClaimSeasonReward(req.SeasonId, charID, walletMod)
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
			err = h.instances.SwitchInstance("w1", uid, p.curSceneID, target.SceneID, world.Point{})
			if err == nil {
				p.curSceneID = target.SceneID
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
