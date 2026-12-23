package internal

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

const (
	defaultNPCRespawnDelay = 3 * time.Second
	combatActorName        = "overworld"
	seasonRankActorName    = "global"
)

// GameplayHub routes Mail, Combat (to World CombatActor), SeasonRank (to SeasonRankActor),
// and InstanceManager operations without holding per-character state or business mutexes.
// In unit tests without a Grain system, it falls back to local lock-free engine/rank instances.
type GameplayHub struct {
	sys                 *grain.System
	mail                *MailService
	combat              *combat.Engine
	seasons             *SeasonRankService
	instances           *world.InstanceManager
	npcRespawnDelay     time.Duration
	pendingNPCRespawns  map[uint64]time.Time
	syncNPC             func(npcID uint64, hp, maxHP int32, dead bool)
	notifyPlayerDamaged func(ctx context.Context, charID identity.CharacterID)
	teleportPlayer      func(ctx context.Context, charID identity.CharacterID, x, y int32, snap *pbi.AttrSnapshot) (*ret.Move_Reply, error)
}

func NewGameplayHub(mail *MailService) *GameplayHub {
	if mail == nil {
		mail = NewMailService(NewMemoryMailStore(), MailServiceOptions{})
	}
	instMgr := world.NewInstanceManager(nil)
	instMgr.RegisterMap(world.MapTemplate{MapID: "main", Name: "Overworld", HalfCm: 6400, MaxPlayers: 1000, IsInstance: false})
	instMgr.RegisterMap(world.MapTemplate{MapID: "crypt", Name: "Crypt Dungeon", HalfCm: 6400, MaxPlayers: 5, IsInstance: true})
	_, _ = instMgr.CreateInstance("w1", "main", "overworld")

	return &GameplayHub{
		mail:               mail,
		combat:             combat.NewDefaultEngine(),
		seasons:            NewSeasonRankService(nil, nil),
		instances:          instMgr,
		npcRespawnDelay:    defaultNPCRespawnDelay,
		pendingNPCRespawns: make(map[uint64]time.Time),
	}
}

// AttachSystem binds the Grain system so Combat and SeasonRank route via lock-free cluster actors.
func (h *GameplayHub) AttachSystem(sys *grain.System) {
	h.sys = sys
}

// SetWorldSyncers attaches push callbacks used in standalone tests or PvP victim refresh.
func (h *GameplayHub) SetWorldSyncers(syncNPC func(npcID uint64, hp, maxHP int32, dead bool), notifyPlayerDamaged func(ctx context.Context, charID identity.CharacterID)) {
	h.syncNPC = syncNPC
	h.notifyPlayerDamaged = notifyPlayerDamaged
}

// SetPlayerTeleporter attaches an authoritative World teleport callback used by Respawn.
func (h *GameplayHub) SetPlayerTeleporter(fn func(ctx context.Context, charID identity.CharacterID, x, y int32, snap *pbi.AttrSnapshot) (*ret.Move_Reply, error)) {
	h.teleportPlayer = fn
}

// SetNPCRespawnDelay configures the respawn delay for standalone combat tests.
func (h *GameplayHub) SetNPCRespawnDelay(d time.Duration) {
	if d <= 0 {
		d = defaultNPCRespawnDelay
	}
	h.npcRespawnDelay = d
}

// StepNPCRespawns advances any pending NPC respawns due at or before now (used in standalone tests
// without background time.AfterFunc goroutines; production uses World CombatActor.ScheduleOnce).
func (h *GameplayHub) StepNPCRespawns(now time.Time) {
	for npcID, readyAt := range h.pendingNPCRespawns {
		if now.Before(readyAt) {
			continue
		}
		delete(h.pendingNPCRespawns, npcID)
		targetID := world.ID{Number: npcID, NPC: true}
		spawnPos := world.Point{X: int32(150 * npcID), Y: 0}
		if err := h.combat.Respawn(targetID, spawnPos); err == nil && h.syncNPC != nil {
			hp, maxHP, _, _ := h.combat.UnitStatus(targetID)
			h.syncNPC(npcID, hp, maxHP, false)
		}
	}
}

func (h *GameplayHub) Close() {}

func (h *GameplayHub) Mail() *MailService { return h.mail }

func (h *GameplayHub) combatRef() (grain.ActorRef, bool) {
	if h.sys == nil {
		return nil, false
	}
	ref, err := h.sys.ClusterRef(common.CombatKind, combatActorName)
	return ref, err == nil
}

func (h *GameplayHub) seasonRef() (grain.ActorRef, bool) {
	if h.sys == nil {
		return nil, false
	}
	ref, err := h.sys.ClusterRef(common.SeasonRankKind, seasonRankActorName)
	return ref, err == nil
}

func isOffensiveSkillID(skillID uint32) bool {
	return skillID == 1
}

// RegisterPlayerCombat registers a loaded PlayerActor into Combat (World CombatActor in cluster mode)
// and sends welcome mail ONLY when isNew == true (first-ever character load).
func (h *GameplayHub) RegisterPlayerCombat(p *Player, isNew bool) *pbi.AttrSnapshot {
	charID := p.CharID()
	uid := world.ID{Number: uint64(charID)}
	baseMod := giface.GetMust[iface.IBase](p)
	attrMod := giface.GetMust[iface.IAttr](p)
	snap := h.RefreshPlayerStats(p)

	if ref, ok := h.combatRef(); ok {
		ref.Tell(&pbi.CombatUpsertUnit{
			Uid:     uint64(charID),
			MaxHp:   snap.MaxHp,
			Attack:  snap.Attack,
			Defense: snap.Defense,
			Faction: baseMod.GetFaction(),
		})
	} else {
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
	}
	if isNew {
		_, _ = h.mail.SendSystemMail(context.Background(), &MailRecord{
			ToUID:          uint64(charID),
			Title:          "Welcome to Grain Frontier",
			Content:        "Enjoy your adventure! Claim your starter supplies attached.",
			Gold:           100,
			Items:          []MailAttachmentItem{{TemplateID: 601, Count: 2}},
			IdempotencyKey: fmt.Sprintf("welcome:%d", charID),
		})
	}
	return attrMod.Snapshot()
}

// RefreshPlayerStats recomputes derived attributes from PlayerActor's modules (IBase, IEquip, IMount)
// and synchronizes combat unit maxHP/attack/defense.
func (h *GameplayHub) RefreshPlayerStats(p *Player) *pbi.AttrSnapshot {
	uid := world.ID{Number: uint64(p.CharID())}
	attrMod := giface.GetMust[iface.IAttr](p)
	var (
		hp int32
		ok bool
	)
	if ref, hasCluster := h.combatRef(); hasCluster {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if st, err := grain.Ask[*pbi.CombatUnitStatusReply](ctx, ref, &pbi.CombatUnitStatusReq{Uid: uint64(p.CharID())}); err == nil && st != nil && st.Ok {
			hp, ok = st.Hp, true
		}
		snap := attrMod.Recompute(hp, ok)
		ref.Tell(&pbi.CombatUpsertUnit{
			Uid:             uint64(p.CharID()),
			MaxHp:           snap.MaxHp,
			Attack:          snap.Attack,
			Defense:         snap.Defense,
			Faction:         snap.Faction,
			UpdateStatsOnly: true,
		})
		return snap
	}
	hp, _, _, ok = h.combat.UnitStatus(uid)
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
	if ref, ok := h.combatRef(); ok {
		ref.Tell(&pbi.CombatUpsertUnit{
			Uid:           uint64(charID),
			X:             mv.X,
			Y:             mv.Y,
			NonCombat:     mv.NonCombat,
			UpdatePosOnly: true,
		})
		for _, n := range mv.Nearby {
			if n == nil || !n.Npc {
				continue
			}
			ref.Tell(&pbi.CombatUpsertUnit{
				Uid:           n.Id,
				Npc:           true,
				X:             n.X,
				Y:             n.Y,
				UpdatePosOnly: true,
			})
		}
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
			if ref, ok := h.combatRef(); ok {
				ref.Tell(&pbi.CombatUpsertUnit{
					Uid: uint64(charID), MaxHp: snap.MaxHp, Attack: snap.Attack, Defense: snap.Defense, Faction: snap.Faction, UpdateStatsOnly: true,
				})
			} else {
				h.combat.UpdateUnitStats(uid, snap.MaxHp, snap.Attack, snap.Defense)
			}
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
			snap := h.RefreshPlayerStats(p)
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
			snap := h.RefreshPlayerStats(p)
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
		if ref, ok := h.combatRef(); ok {
			rep, askErr := grain.Ask[*pbi.CombatOpReply](ctx, ref, &pbi.CombatLearnSkill{Uid: uint64(charID), SkillId: req.SkillId})
			if askErr != nil {
				err = askErr
			} else if !rep.Ok {
				err = errors.New(rep.Msg)
			}
		} else {
			err = h.combat.LearnSkill(uid, req.SkillId)
		}
		out = &ret.LearnSkill_Reply{SkillId: req.SkillId}

	case ret.Rpc_SelectTarget:
		var req ret.SelectTarget_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.TargetId == 0 {
			reply.Code = 400
			return reply
		}
		if ref, ok := h.combatRef(); ok {
			rep, askErr := grain.Ask[*pbi.CombatOpReply](ctx, ref, &pbi.CombatSelectTarget{Uid: uint64(charID), TargetId: req.TargetId, Npc: req.Npc})
			if askErr != nil {
				err = askErr
			} else if !rep.Ok {
				err = errors.New(rep.Msg)
			}
		} else {
			err = h.combat.SelectTarget(uid, world.ID{Number: req.TargetId, NPC: req.Npc})
		}
		out = &ret.SelectTarget_Reply{TargetId: req.TargetId, Npc: req.Npc}

	case ret.Rpc_CastSkill:
		var req ret.CastSkill_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.SkillId == 0 {
			reply.Code = 400
			return reply
		}
		if mountMod.ActiveMount() != 0 && isOffensiveSkillID(req.SkillId) {
			reply.Code = 409
			reply.Msg = "cannot attack while mounted"
			return reply
		}
		var castReply *ret.CastSkill_Reply
		if ref, ok := h.combatRef(); ok {
			cr, askErr := grain.Ask[*pbi.CombatCastReply](ctx, ref, &pbi.CombatCastSkill{
				Uid: uint64(charID), SkillId: req.SkillId, CastId: req.CastId,
			})
			if askErr != nil {
				err = askErr
			} else if !cr.Ok {
				err = errors.New(cr.Msg)
			} else {
				castReply = cr.Result
			}
		} else {
			now := time.Now().UTC()
			res, castErr := h.combat.CastSkill(uid, req.SkillId, req.CastId, now)
			err = castErr
			if err == nil && res != nil {
				if res.TargetID.NPC && res.Damage > 0 {
					if res.TargetDead {
						if h.syncNPC != nil {
							h.syncNPC(res.TargetID.Number, 0, res.TargetMaxHP, true)
						}
						h.pendingNPCRespawns[res.TargetID.Number] = now.Add(h.npcRespawnDelay)
					} else if h.syncNPC != nil {
						h.syncNPC(res.TargetID.Number, res.TargetHP, res.TargetMaxHP, false)
					}
				}
				castReply = &ret.CastSkill_Reply{
					TargetId: res.TargetID.Number, TargetNpc: res.TargetID.NPC,
					Damage: res.Damage, Healed: res.Healed, TargetHp: res.TargetHP,
					TargetMaxHp: res.TargetMaxHP, TargetDead: res.TargetDead, BuffApplied: res.BuffApplied,
					CasterHp: res.CasterHP, CasterMaxHp: res.CasterMaxHP,
					CounterDamage: res.CounterDamage, CasterDead: res.CasterDead,
				}
			}
		}
		if err == nil && castReply != nil {
			if castReply.TargetNpc && castReply.TargetDead {
				killEvt := fmt.Sprintf("kill:%d:%d:%d", charID, castReply.TargetId, time.Now().UTC().UnixNano())
				questMod.RecordKill(killEvt, 1, 501)
				_, _ = achMod.Unlock("first_kill", time.Now().UTC())
				if sRef, ok := h.seasonRef(); ok {
					sRef.Tell(&pbi.SeasonReportScore{ReportId: killEvt, CharacterId: int64(charID), Delta: 100})
				} else {
					h.seasons.ReportScore(killEvt, charID, 100)
				}
			}
			if castReply.Healed > 0 || castReply.CounterDamage > 0 {
				h.RefreshPlayerStats(p)
				_, _ = attrMod.SyncWithRetry(ctx, 2, time.Millisecond, pushAttr)
			}
			if !castReply.TargetNpc && castReply.Damage > 0 && h.notifyPlayerDamaged != nil {
				h.notifyPlayerDamaged(ctx, identity.CharacterID(castReply.TargetId))
			}
			out = castReply
		}

	case ret.Rpc_Respawn:
		spawnPos := world.Point{X: 0, Y: 0}
		var hp, maxHP int32
		if ref, ok := h.combatRef(); ok {
			cr, askErr := grain.Ask[*pbi.CombatRespawnReply](ctx, ref, &pbi.CombatRespawn{
				Uid: uint64(charID), X: spawnPos.X, Y: spawnPos.Y,
			})
			if askErr != nil {
				err = askErr
			} else if !cr.Ok {
				err = errors.New(cr.Msg)
			} else {
				hp, maxHP = cr.Hp, cr.MaxHp
			}
		} else {
			err = h.combat.Respawn(uid, spawnPos)
			if err == nil {
				h.combat.UpdateUnitPosition(uid, spawnPos, true)
				hp, maxHP, _, _ = h.combat.UnitStatus(uid)
			}
		}
		if err == nil {
			snap := h.RefreshPlayerStats(p)
			_, _ = attrMod.SyncWithRetry(ctx, 2, time.Millisecond, pushAttr)
			rx, ry := spawnPos.X, spawnPos.Y
			if h.teleportPlayer != nil {
				if mv, tpErr := h.teleportPlayer(ctx, charID, spawnPos.X, spawnPos.Y, snap); tpErr == nil && mv != nil {
					rx, ry = mv.X, mv.Y
					h.SyncMovement(charID, mv)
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
		if sRef, ok := h.seasonRef(); ok {
			sr, askErr := grain.Ask[*pbi.SeasonQueryTopReply](ctx, sRef, &pbi.SeasonQueryTop{SeasonId: req.SeasonId, Limit: req.Limit})
			if askErr != nil {
				err = askErr
			} else {
				out = &ret.GetSeasonRank_Reply{SeasonId: sr.SeasonId, Rows: sr.Rows}
			}
		} else {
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
		}

	case ret.Rpc_ClaimSeasonReward:
		var req ret.ClaimSeasonReward_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.SeasonId == 0 {
			reply.Code = 400
			return reply
		}
		var reward int64
		if sRef, ok := h.seasonRef(); ok {
			sr, askErr := grain.Ask[*pbi.SeasonClaimRewardReply](ctx, sRef, &pbi.SeasonClaimReward{SeasonId: req.SeasonId, CharacterId: int64(charID)})
			if askErr != nil {
				err = askErr
			} else if !sr.Ok {
				err = errors.New(sr.Msg)
			} else {
				reward = sr.RewardGold
				if reward > 0 {
					_, _ = walletMod.Credit(fmt.Sprintf("season:%d:%d", req.SeasonId, charID), iface.CurrencyGold, reward)
				}
			}
		} else {
			reward, err = h.seasons.ClaimSeasonReward(req.SeasonId, charID, walletMod)
		}
		if err == nil {
			out = &ret.ClaimSeasonReward_Reply{SeasonId: req.SeasonId, RewardGold: reward}
		}

	case ret.Rpc_SwitchInstance:
		var req ret.SwitchInstance_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.MapId == "" {
			reply.Code = 400
			return reply
		}
		if cRef, ok := h.combatRef(); ok {
			ir, askErr := grain.Ask[*pbi.InstanceSwitchReply](ctx, cRef, &pbi.InstanceSwitchReq{
				Uid:         uid.Number,
				WorldId:     "w1",
				MapId:       req.MapId,
				FromSceneId: p.curSceneID,
				ToSceneId:   req.SceneId,
			})
			if askErr != nil {
				err = askErr
			} else if !ir.Ok {
				err = errors.New(ir.Msg)
			} else {
				p.curSceneID = ir.SceneId
				out = &ret.SwitchInstance_Reply{WorldId: ir.WorldId, MapId: ir.MapId, SceneId: ir.SceneId}
			}
		} else {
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
