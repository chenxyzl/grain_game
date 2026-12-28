package internal

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/economy"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/meshctrl"
	"grain_game/apps/shared/rpcx"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

const (
	combatActorName                   = common.CombatOverworldActorName
	seasonRankActorName               = common.SeasonRankSingletonName
	defaultMonsterNPCTemplate         = uint32(1)
	defaultKillSeasonScoreDelta       = int64(100)
	redirectReasonCityFullSatellite   = "city_full_redirect_satellite"
	redirectReasonCityFullRecommended = "city_full_redirect_recommended_city"
)

var (
	errCombatActorUnavailable = errors.New("world combat actor unavailable")
	errSeasonActorUnavailable = errors.New("season rank actor unavailable")
)

// GameplayHub 负责跨服务协作（World CombatActor、SeasonRankActor、MailService）
// 以及将跨服代理类客户端 RPC 强类型注册到 PlayerActor 的 ClientDispatcher；
// 本身不持有任何单角色可变状态，全程无业务锁。
type GameplayHub struct {
	sys                 *grain.System
	mail                *MailService
	ledger              *economy.LedgerService
	notifyPlayerDamaged func(ctx context.Context, worldID string, charID identity.CharacterID)
	teleportPlayer      func(ctx context.Context, worldID string, charID identity.CharacterID, x, y int32, snap *pbi.AttrSnapshot) (*ret.Move_Reply, error)
}

func NewGameplayHub(mail *MailService) *GameplayHub {
	return &GameplayHub{mail: mail}
}

// AttachLedger binds the E05 double-entry AssetLedger for zero-sum economy sink accounting (M03 Forge, etc.).
func (h *GameplayHub) AttachLedger(ledger *economy.LedgerService) {
	h.ledger = ledger
}

// Ledger returns the attached E05 double-entry AssetLedger (may be nil in lightweight unit tests).
func (h *GameplayHub) Ledger() *economy.LedgerService {
	return h.ledger
}

// AttachSystem binds the Grain system so Combat and SeasonRank route via lock-free cluster actors.
func (h *GameplayHub) AttachSystem(sys *grain.System) {
	h.sys = sys
}

// SetPlayerDamageNotifier attaches a callback to refresh a PvP victim's Avatar HP snapshot.
func (h *GameplayHub) SetPlayerDamageNotifier(fn func(ctx context.Context, worldID string, charID identity.CharacterID)) {
	h.notifyPlayerDamaged = fn
}

// SetPlayerTeleporter attaches an authoritative World teleport callback used by Respawn.
func (h *GameplayHub) SetPlayerTeleporter(fn func(ctx context.Context, worldID string, charID identity.CharacterID, x, y int32, snap *pbi.AttrSnapshot) (*ret.Move_Reply, error)) {
	h.teleportPlayer = fn
}

func (h *GameplayHub) Mail() *MailService { return h.mail }

func (h *GameplayHub) combatRef(worldID string) (*grain.ActorRef, bool) {
	if h.sys == nil {
		return nil, false
	}
	ref, err := meshctrl.CombatRef(h.sys, worldID)
	return ref, err == nil
}

func (h *GameplayHub) seasonRef() (*grain.ActorRef, bool) {
	if h.sys == nil {
		return nil, false
	}
	ref, err := h.sys.ClusterRef(common.SeasonRankKind, seasonRankActorName)
	return ref, err == nil
}

// ReportBattlefieldSeasonScore forwards settled battlefield season points to the lock-free SeasonRankActor.
func (h *GameplayHub) ReportBattlefieldSeasonScore(charID identity.CharacterID, battleID string, delta int64) {
	if delta <= 0 || charID <= 0 || battleID == "" {
		return
	}
	if sRef, ok := h.seasonRef(); ok {
		sRef.Tell(&pbi.SeasonReportScore{
			ReportId:    fmt.Sprintf("bf_season:%s:%d", battleID, charID),
			CharacterId: int64(charID),
			Delta:       delta,
		})
	}
}

// RegisterPlayerCombat registers a loaded PlayerActor into World CombatActor
// and sends welcome mail ONLY when isNew == true (first-ever character load).
func (h *GameplayHub) RegisterPlayerCombat(p *Player, isNew bool) *pbi.AttrSnapshot {
	charID := p.CharID()
	baseMod := giface.GetMust[iface.IBase](p)
	attrMod := giface.GetMust[iface.IAttr](p)
	skillMod := giface.GetMust[iface.ISkill](p)
	sectMod := giface.GetMust[iface.ISect](p)
	skillMod.EnsureStarterSkills()
	skillMod.PruneExpiredCooldowns(p.now().UnixMilli())
	sectMod.EnsureDefaultSect()
	snap := h.RefreshPlayerStats(p)

	if ref, ok := h.combatRef(p.ServerID()); ok {
		ref.Tell(&pbi.CombatUpsertUnit{
			Uid:     uint64(charID),
			MaxHp:   snap.MaxHp,
			Attack:  snap.Attack,
			Defense: snap.Defense,
			Faction: baseMod.GetFaction(),
		})
		h.tellSkillProfile(p)
		h.tellCombatLoadout(p)
	}
	if isNew && h.mail != nil {
		_, _ = h.mail.SendSystemMail(context.Background(), &MailRecord{
			ToUID:          uint64(charID),
			Title:          "Welcome to Grain Frontier",
			Content:        "Enjoy your adventure! Claim your starter supplies attached.",
			Gold:           100,
			Items:          []MailAttachmentItem{{TemplateID: iface.TplHealthPotion, Count: 2}},
			IdempotencyKey: fmt.Sprintf("welcome:%d", charID),
		})
	}
	return attrMod.Snapshot()
}

// RefreshPlayerStats recomputes derived attributes from PlayerActor's modules (IBase, IEquip, IMount)
// and synchronizes World CombatActor unit maxHP/attack/defense.
func (h *GameplayHub) RefreshPlayerStats(p *Player) *pbi.AttrSnapshot {
	attrMod := giface.GetMust[iface.IAttr](p)
	var (
		hp int32
		ok bool
	)
	if _, hasCluster := h.combatRef(p.ServerID()); hasCluster {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if st, err := meshctrl.AskCombatWithMeshRetry[*pbi.CombatUnitStatusReply](ctx, h.sys, p.ServerID(), &pbi.CombatUnitStatusReq{Uid: uint64(p.CharID())}); err == nil && st != nil && st.Ok {
			hp, ok = st.Hp, true
		}
		snap := attrMod.Recompute(hp, ok)
		if ref, okRef := h.combatRef(p.ServerID()); okRef {
			ref.Tell(&pbi.CombatUpsertUnit{
				Uid:             uint64(p.CharID()),
				MaxHp:           snap.MaxHp,
				Attack:          snap.Attack,
				Defense:         snap.Defense,
				Faction:         snap.Faction,
				UpdateStatsOnly: true,
			})
		}
		return snap
	}
	return attrMod.Recompute(0, false)
}

// SyncMovement keeps World CombatActor coordinates and safe-zone state aligned with authoritative World replies.
func (h *GameplayHub) SyncMovement(worldID string, charID identity.CharacterID, mv *ret.Move_Reply) {
	if mv == nil || charID <= 0 {
		return
	}
	ref, ok := h.combatRef(worldID)
	if !ok {
		return
	}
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
}

type playerGameplayRPC struct {
	h *GameplayHub
	p *Player
}

var (
	_ rpcx.CombatServiceServer[*iface.ClientCall]     = playerGameplayRPC{}
	_ rpcx.SeasonRankServiceServer[*iface.ClientCall] = playerGameplayRPC{}
	_ rpcx.CityServiceServer[*iface.ClientCall]       = playerGameplayRPC{}
)

// BindPlayerRPCs auto-binds CombatService, SeasonRankState, and MailService onto p's ClientDispatcher.
func (h *GameplayHub) BindPlayerRPCs(p *Player) {
	if p == nil {
		return
	}
	d := p.ClientDispatcher()
	if d.Has(ret.Rpc_LearnSkill) {
		return
	}
	if h.mail != nil {
		h.mail.RegisterPlayerRPCs(p)
	}
	rpcx.BindAuto(d, playerGameplayRPC{h: h, p: p})
	giface.Subscribe(p, func(ev iface.EventMonsterKilled) {
		if sRef, ok := h.seasonRef(); ok {
			sRef.Tell(&pbi.SeasonReportScore{
				ReportId:    ev.KillEventID,
				CharacterId: int64(p.CharID()),
				Delta:       defaultKillSeasonScoreDelta,
			})
		}
	})
	// 穿戴/卸下含词条的装备时，自动实时同步 eff_affix_* 至 World CombatActor
	giface.Subscribe(p, func(_ iface.EventEquipChanged) {
		h.tellCombatLoadout(p)
	})
}

func (h *GameplayHub) buildSkillProfileSync(p *Player) *pbi.CombatSyncSkillProfile {
	skillMod := giface.GetMust[iface.ISkill](p)
	snap := skillMod.ProfileSnapshot(p.now().UnixMilli())
	return &pbi.CombatSyncSkillProfile{
		Uid:                   uint64(p.CharID()),
		LearnedSkillIds:       snap.LearnedIDs,
		TalentEffectIds:       snap.Talents,
		LongCooldownReadyAtMs: snap.LongCooldowns,
	}
}

func (h *GameplayHub) tellSkillProfile(p *Player) {
	if ref, ok := h.combatRef(p.ServerID()); ok {
		ref.Tell(h.buildSkillProfileSync(p))
	}
}

func (h *GameplayHub) syncSkillProfile(ctx context.Context, p *Player) error {
	if _, ok := h.combatRef(p.ServerID()); !ok {
		return nil
	}
	rep, err := meshctrl.AskCombatWithMeshRetry[*pbi.CombatOpReply](ctx, h.sys, p.ServerID(), h.buildSkillProfileSync(p))
	if err != nil {
		return err
	}
	if !rep.Ok {
		return errors.New(rep.Msg)
	}
	return nil
}

func (h *GameplayHub) buildFullCombatLoadout(p *Player) combat.WeaponLoadout {
	sectMod := giface.GetMust[iface.ISect](p)
	equipMod := giface.GetMust[iface.IEquip](p)
	loadout := sectMod.BuildCombatLoadout()
	loadout.AffixEffectIDs = equipMod.EquippedAffixEffects()
	return loadout
}

func (h *GameplayHub) tellCombatLoadout(p *Player) {
	if ref, ok := h.combatRef(p.ServerID()); ok {
		ref.Tell(combat.WeaponLoadoutToProto(uint64(p.CharID()), h.buildFullCombatLoadout(p)))
	}
}

func (h *GameplayHub) syncCombatLoadout(ctx context.Context, p *Player) error {
	if _, ok := h.combatRef(p.ServerID()); !ok {
		return nil
	}
	rep, err := meshctrl.AskCombatWithMeshRetry[*pbi.CombatOpReply](ctx, h.sys, p.ServerID(), combat.WeaponLoadoutToProto(uint64(p.CharID()), h.buildFullCombatLoadout(p)))
	if err != nil {
		return err
	}
	if !rep.Ok {
		return errors.New(rep.Msg)
	}
	return nil
}

func (h *GameplayHub) isPlayerInCombat(ctx context.Context, p *Player) bool {
	if _, ok := h.combatRef(p.ServerID()); !ok {
		return false
	}
	st, err := meshctrl.AskCombatWithMeshRetry[*pbi.CombatUnitStatusReply](ctx, h.sys, p.ServerID(), &pbi.CombatUnitStatusReq{Uid: uint64(p.CharID())})
	return err == nil && st != nil && st.Ok && st.InCombat
}

func (g playerGameplayRPC) LearnSkill(ctx context.Context, _ *iface.ClientCall, req *ret.LearnSkill_Request) (*ret.LearnSkill_Reply, error) {
	if req.SkillId == 0 {
		return nil, rpcx.BadRequest("skill_id required")
	}
	skillMod := giface.GetMust[iface.ISkill](g.p)
	if _, err := skillMod.LearnSkill(req.SkillId); err != nil {
		return nil, err
	}
	if err := g.h.syncSkillProfile(ctx, g.p); err != nil {
		return nil, err
	}
	return &ret.LearnSkill_Reply{SkillId: req.SkillId}, nil
}

func (g playerGameplayRPC) SaveSkillChain(_ context.Context, _ *iface.ClientCall, req *ret.SaveSkillChain_Request) (*ret.SaveSkillChain_Reply, error) {
	skillMod := giface.GetMust[iface.ISkill](g.p)
	chain, err := skillMod.SaveSkillChain(req.Slot, req.SkillIds)
	if err != nil {
		return nil, err
	}
	return &ret.SaveSkillChain_Reply{
		Chain: &ret.SkillChainProto{
			Slot:     chain.Slot,
			SkillIds: chain.SkillIDs,
		},
	}, nil
}

func (g playerGameplayRPC) SetTalents(ctx context.Context, _ *iface.ClientCall, req *ret.SetTalents_Request) (*ret.SetTalents_Reply, error) {
	skillMod := giface.GetMust[iface.ISkill](g.p)
	talents, err := skillMod.SetTalents(req.TalentEffectIds)
	if err != nil {
		return nil, err
	}
	if err := g.h.syncSkillProfile(ctx, g.p); err != nil {
		return nil, err
	}
	return &ret.SetTalents_Reply{TalentEffectIds: talents}, nil
}

func (g playerGameplayRPC) GetSkillProfile(_ context.Context, _ *iface.ClientCall, _ *ret.GetSkillProfile_Request) (*ret.GetSkillProfile_Reply, error) {
	skillMod := giface.GetMust[iface.ISkill](g.p)
	snap := skillMod.ProfileSnapshot(g.p.now().UnixMilli())
	learned := make([]*ret.SkillEntryProto, 0, len(snap.LearnedIDs))
	for _, sid := range snap.LearnedIDs {
		learned = append(learned, &ret.SkillEntryProto{SkillId: sid, Level: snap.Learned[sid]})
	}
	chains := make([]*ret.SkillChainProto, 0, len(snap.Chains))
	for _, c := range snap.Chains {
		chains = append(chains, &ret.SkillChainProto{Slot: c.Slot, SkillIds: c.SkillIDs})
	}
	return &ret.GetSkillProfile_Reply{
		Learned:         learned,
		TalentEffectIds: snap.Talents,
		Chains:          chains,
		LongCooldowns:   snap.LongCooldowns,
	}, nil
}

func (g playerGameplayRPC) SelectTarget(ctx context.Context, _ *iface.ClientCall, req *ret.SelectTarget_Request) (*ret.SelectTarget_Reply, error) {
	if req.TargetId == 0 {
		return nil, rpcx.BadRequest("target_id required")
	}
	if _, ok := g.h.combatRef(g.p.ServerID()); !ok {
		return nil, rpcx.Unavailable(errCombatActorUnavailable.Error())
	}
	rep, err := meshctrl.AskCombatWithMeshRetry[*pbi.CombatOpReply](ctx, g.h.sys, g.p.ServerID(), &pbi.CombatSelectTarget{Uid: uint64(g.p.CharID()), TargetId: req.TargetId, Npc: req.Npc})
	if err != nil {
		return nil, err
	}
	if !rep.Ok {
		return nil, errors.New(rep.Msg)
	}
	return &ret.SelectTarget_Reply{TargetId: req.TargetId, Npc: req.Npc}, nil
}

func (g playerGameplayRPC) CastSkill(ctx context.Context, call *iface.ClientCall, req *ret.CastSkill_Request) (*ret.CastSkill_Reply, error) {
	if req.SkillId == 0 {
		return nil, rpcx.BadRequest("skill_id required")
	}
	mountMod := giface.GetMust[iface.IMount](g.p)
	if mountMod.ActiveMount() != 0 && combat.IsOffensiveSkillID(req.SkillId) {
		return nil, rpcx.Conflict("cannot attack while mounted")
	}
	if _, ok := g.h.combatRef(g.p.ServerID()); !ok {
		return nil, rpcx.Unavailable(errCombatActorUnavailable.Error())
	}
	charID := g.p.CharID()
	cr, err := meshctrl.AskCombatWithMeshRetry[*pbi.CombatCastReply](ctx, g.h.sys, g.p.ServerID(), &pbi.CombatCastSkill{
		Uid:        uint64(charID),
		SkillId:    req.SkillId,
		CastId:     req.CastId,
		AimX:       req.AimX,
		AimY:       req.AimY,
		AimYaw:     req.AimYaw,
		ChargeMs:   req.ChargeMs,
		ClientTsMs: req.ClientTsMs,
		ChainSlot:  req.ChainSlot,
	})
	if err != nil {
		return nil, err
	}
	if !cr.Ok {
		return nil, errors.New(cr.Msg)
	}
	castReply := cr.Result
	if cat := combat.ActiveCatalog(); cat != nil {
		if sk, ok := cat.Skills[req.SkillId]; ok && sk.Cooldown.Milliseconds() >= iface.LongCooldownMinMs {
			readyAtMs := g.p.now().Add(sk.Cooldown).UnixMilli()
			giface.GetMust[iface.ISkill](g.p).RecordLongCooldown(req.SkillId, readyAtMs)
		}
	}
	if castReply != nil {
		if castReply.TargetNpc && castReply.TargetDead {
			now := time.Now().UTC()
			killEvt := fmt.Sprintf("kill:%d:%d:%d", charID, castReply.TargetId, now.UnixNano())
			giface.Emit(g.p, iface.EventMonsterKilled{
				KillEventID:  killEvt,
				TargetID:     castReply.TargetId,
				NPCTemplate:  defaultMonsterNPCTemplate,
				DropTemplate: iface.TplWolfPelt,
				At:           now,
			})
		}
		if castReply.Healed > 0 || castReply.CounterDamage > 0 {
			g.h.RefreshPlayerStats(g.p)
			if call != nil && call.SyncAttr != nil {
				_, _ = giface.GetMust[iface.IAttr](g.p).SyncWithRetry(ctx, 2, time.Millisecond, call.SyncAttr)
			}
		}
		if !castReply.TargetNpc && castReply.Damage > 0 && g.h.notifyPlayerDamaged != nil {
			g.h.notifyPlayerDamaged(ctx, g.p.ServerID(), identity.CharacterID(castReply.TargetId))
		}
	}
	return castReply, nil
}

func (g playerGameplayRPC) CombatAction(ctx context.Context, _ *iface.ClientCall, req *ret.CombatAction_Request) (*ret.CombatAction_Reply, error) {
	if _, ok := g.h.combatRef(g.p.ServerID()); !ok {
		return nil, rpcx.Unavailable(errCombatActorUnavailable.Error())
	}
	rep, err := meshctrl.AskCombatWithMeshRetry[*pbi.CombatActionReply](ctx, g.h.sys, g.p.ServerID(), &pbi.CombatActionReq{
		Uid:        uint64(g.p.CharID()),
		ActionType: req.ActionType,
		AimYaw:     req.AimYaw,
		ClientTsMs: req.ClientTsMs,
	})
	if err != nil {
		return nil, err
	}
	if !rep.Ok {
		return nil, errors.New(rep.Msg)
	}
	return rep.Result, nil
}

func (g playerGameplayRPC) Respawn(ctx context.Context, call *iface.ClientCall, _ *ret.Respawn_Request) (*ret.Respawn_Reply, error) {
	if _, ok := g.h.combatRef(g.p.ServerID()); !ok {
		return nil, rpcx.Unavailable(errCombatActorUnavailable.Error())
	}
	charID := g.p.CharID()
	spawnPos := world.Point{X: 0, Y: 0}
	cr, err := meshctrl.AskCombatWithMeshRetry[*pbi.CombatRespawnReply](ctx, g.h.sys, g.p.ServerID(), &pbi.CombatRespawn{
		Uid: uint64(charID), X: spawnPos.X, Y: spawnPos.Y,
	})
	if err != nil {
		return nil, err
	}
	if !cr.Ok {
		return nil, errors.New(cr.Msg)
	}
	snap := g.h.RefreshPlayerStats(g.p)
	if call != nil && call.SyncAttr != nil {
		_, _ = giface.GetMust[iface.IAttr](g.p).SyncWithRetry(ctx, 2, time.Millisecond, call.SyncAttr)
	}
	rx, ry := spawnPos.X, spawnPos.Y
	if g.h.teleportPlayer != nil {
		if mv, tpErr := g.h.teleportPlayer(ctx, g.p.ServerID(), charID, spawnPos.X, spawnPos.Y, snap); tpErr == nil && mv != nil {
			rx, ry = mv.X, mv.Y
			g.h.SyncMovement(g.p.ServerID(), charID, mv)
		}
	}
	return &ret.Respawn_Reply{Hp: cr.Hp, MaxHp: cr.MaxHp, X: rx, Y: ry}, nil
}

func (g playerGameplayRPC) SwitchInstance(ctx context.Context, _ *iface.ClientCall, req *ret.SwitchInstance_Request) (*ret.SwitchInstance_Reply, error) {
	if req.MapId == "" {
		return nil, rpcx.BadRequest("map_id required")
	}
	if _, ok := g.h.combatRef(g.p.ServerID()); !ok {
		return nil, rpcx.Unavailable(errCombatActorUnavailable.Error())
	}
	worldID := g.p.ServerID()
	if worldID == "" {
		worldID = common.DefaultWorldID
	}
	ir, err := meshctrl.AskCombatWithMeshRetry[*pbi.InstanceSwitchReply](ctx, g.h.sys, g.p.ServerID(), &pbi.InstanceSwitchReq{
		Uid:         uint64(g.p.CharID()),
		WorldId:     worldID,
		MapId:       req.MapId,
		FromSceneId: g.p.curSceneID,
		ToSceneId:   req.SceneId,
	})
	if err != nil {
		return nil, err
	}
	if !ir.Ok {
		return nil, errors.New(ir.Msg)
	}
	g.p.curSceneID = ir.SceneId
	return &ret.SwitchInstance_Reply{WorldId: ir.WorldId, MapId: ir.MapId, SceneId: ir.SceneId}, nil
}

func (g playerGameplayRPC) GetSeasonRank(ctx context.Context, _ *iface.ClientCall, req *ret.GetSeasonRank_Request) (*ret.GetSeasonRank_Reply, error) {
	sRef, ok := g.h.seasonRef()
	if !ok {
		return nil, rpcx.Unavailable(errSeasonActorUnavailable.Error())
	}
	sr, err := grain.Ask[*pbi.SeasonQueryTopReply](ctx, sRef, &pbi.SeasonQueryTop{SeasonId: req.SeasonId, Limit: req.Limit})
	if err != nil {
		return nil, err
	}
	return &ret.GetSeasonRank_Reply{SeasonId: sr.SeasonId, Rows: sr.Rows}, nil
}

func (g playerGameplayRPC) ClaimSeasonReward(_ context.Context, _ *iface.ClientCall, _ *ret.ClaimSeasonReward_Request) (*ret.ClaimSeasonReward_Reply, error) {
	return nil, rpcx.NotImplemented("season settlement not enabled")
}

func (g playerGameplayRPC) ListCities(_ context.Context, _ *iface.ClientCall, _ *ret.ListCities_Request) (*ret.ListCities_Reply, error) {
	worldID := g.p.ServerID()
	if worldID == "" {
		worldID = common.DefaultWorldID
	}
	cat := world.DefaultCityCatalog()
	snap := world.ActiveCityOverflow(worldID)
	var states map[string]world.CityRuntimeState
	if snap != nil {
		states = snap.States
	}
	rep := &ret.ListCities_Reply{
		WorldId:           worldID,
		RecommendedCityId: cat.RecommendCity(states),
		Cities:            make([]*ret.CityInfo, 0, len(cat.Cities)),
		Satellites:        make([]*ret.SatelliteTownInfo, 0, len(cat.Satellites)),
	}
	for _, c := range cat.Cities {
		st, ok := states[c.CityID]
		if !ok {
			st = world.CityRuntimeState{
				CityID:        c.CityID,
				Capacity:      c.Capacity,
				LoadLevel:     world.CityLoadIdle,
				OverflowState: world.CityOverflowIdle,
			}
		}
		rep.Cities = append(rep.Cities, &ret.CityInfo{
			CityId:        c.CityID,
			Name:          c.Name,
			SpawnX:        c.Spawn.X,
			SpawnY:        c.Spawn.Y,
			Population:    st.Population,
			Capacity:      st.Capacity,
			LoadLevel:     st.LoadLevel,
			OverflowState: st.OverflowState,
			CloseAtUnix:   st.CloseAtUnix,
			SatelliteIds:  append([]string(nil), c.SatelliteIDs...),
		})
	}
	for _, t := range cat.Satellites {
		parentState := states[t.ParentCityID]
		svcs := make([]string, 0, len(t.OverflowServices))
		for _, sv := range t.OverflowServices {
			svcs = append(svcs, string(sv))
		}
		rep.Satellites = append(rep.Satellites, &ret.SatelliteTownInfo{
			TownId:       t.TownID,
			Name:         t.Name,
			ParentCityId: t.ParentCityID,
			SpawnX:       t.Spawn.X,
			SpawnY:       t.Spawn.Y,
			Active:       parentState.IsSatelliteOpen(),
			Closing:      parentState.OverflowState == world.CityOverflowClosing,
			CloseAtUnix:  parentState.CloseAtUnix,
			OpenServices: svcs,
		})
	}
	return rep, nil
}

func (g playerGameplayRPC) TeleportCity(ctx context.Context, _ *iface.ClientCall, req *ret.TeleportCity_Request) (*ret.TeleportCity_Reply, error) {
	if req == nil || req.TargetId == "" {
		return nil, rpcx.BadRequest("target_id required")
	}
	worldID := g.p.ServerID()
	if worldID == "" {
		worldID = common.DefaultWorldID
	}
	cat := world.DefaultCityCatalog()
	snap := world.ActiveCityOverflow(worldID)
	var states map[string]world.CityRuntimeState
	if snap != nil {
		states = snap.States
	}

	var (
		actualID       string
		actualName     string
		dest           world.Point
		redirected     bool
		redirectReason string
	)
	if city, ok := cat.CityByID(req.TargetId); ok {
		st := states[city.CityID]
		if st.LoadLevel == world.CityLoadFull {
			if !req.AutoFallback {
				return nil, errcode.ErrCityFull.WithParams(city.CityID)
			}
			// Prefer an active overflow satellite town of this capital city first; else pick least-loaded city.
			for _, satID := range city.SatelliteIDs {
				if sat, okSat := cat.SatelliteByID(satID); okSat && st.IsSatelliteOpen() {
					actualID = sat.TownID
					actualName = sat.Name
					dest = sat.Spawn
					redirected = true
					redirectReason = redirectReasonCityFullSatellite
					break
				}
			}
			if actualID == "" {
				recID := cat.RecommendCity(states)
				if recCity, okRec := cat.CityByID(recID); okRec && recCity.CityID != city.CityID {
					actualID = recCity.CityID
					actualName = recCity.Name
					dest = recCity.Spawn
					redirected = true
					redirectReason = redirectReasonCityFullRecommended
				} else {
					return nil, errcode.ErrCityFull.WithParams(city.CityID)
				}
			}
		} else {
			actualID = city.CityID
			actualName = city.Name
			dest = city.Spawn
		}
	} else if sat, ok := cat.SatelliteByID(req.TargetId); ok {
		parentState := states[sat.ParentCityID]
		if !parentState.IsSatelliteOpen() {
			return nil, errcode.ErrSatelliteInactive.WithParams(sat.TownID)
		}
		actualID = sat.TownID
		actualName = sat.Name
		dest = sat.Spawn
	} else {
		return nil, errcode.ErrCityNotFound.WithParams(req.TargetId)
	}

	charID := g.p.CharID()
	rx, ry := dest.X, dest.Y
	attrSnap := giface.GetMust[iface.IAttr](g.p).Snapshot()
	if g.h.teleportPlayer != nil {
		mv, err := g.h.teleportPlayer(ctx, worldID, charID, dest.X, dest.Y, attrSnap)
		if err != nil {
			return nil, rpcx.Unavailable("world teleport unavailable")
		}
		if mv != nil {
			rx, ry = mv.X, mv.Y
			g.h.SyncMovement(worldID, charID, mv)
		}
	}
	baseMod := giface.GetMust[iface.IBase](g.p)
	baseMod.UpdateLocation(baseMod.GetMapId(), baseMod.GetSceneId(), rx, ry)
	return &ret.TeleportCity_Reply{
		ActualTargetId:   actualID,
		ActualTargetName: actualName,
		Redirected:       redirected,
		RedirectReason:   redirectReason,
		X:                rx,
		Y:                ry,
	}, nil
}

// NewClientCall constructs the per-request ClientCall context wired with combat stats refresh
// and authoritative Avatar attribute synchronization.
func (h *GameplayHub) NewClientCall(p *Player, serverID string, pushAttr func(context.Context, *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error)) *iface.ClientCall {
	charID := p.CharID()
	if pushAttr == nil {
		pushAttr = func(_ context.Context, snap *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error) {
			if ref, ok := h.combatRef(serverID); ok {
				ref.Tell(&pbi.CombatUpsertUnit{
					Uid: uint64(charID), MaxHp: snap.MaxHp, Attack: snap.Attack, Defense: snap.Defense, Faction: snap.Faction, UpdateStatsOnly: true,
				})
			}
			return &pbi.AttrSyncReply{Applied: true, Revision: snap.Revision, CurrentHp: snap.MaxHp}, nil
		}
	}
	return &iface.ClientCall{
		ServerID:     serverID,
		RefreshStats: func() *pbi.AttrSnapshot { return h.RefreshPlayerStats(p) },
		SyncAttr:     pushAttr,
		ApplyCombatEffect: func(ctx context.Context, req iface.CombatItemEffectRequest) (*iface.CombatItemEffectReply, error) {
			if _, ok := h.combatRef(serverID); !ok {
				return nil, iface.ErrCombatEffectUnavailable
			}
			rep, err := meshctrl.AskCombatWithMeshRetry[*pbi.CombatApplyEffectReply](ctx, h.sys, serverID, &pbi.CombatApplyEffectByID{
				Uid:      uint64(charID),
				EffectId: req.EffectID,
			})
			if err != nil {
				return nil, err
			}
			if !rep.Ok {
				return nil, errors.New(rep.Msg)
			}
			return &iface.CombatItemEffectReply{
				Healed:      rep.Healed,
				CurrentHP:   rep.Hp,
				MaxHP:       rep.MaxHp,
				BuffApplied: rep.BuffApplied,
			}, nil
		},
		SyncCombatLoadout: func(ctx context.Context) error {
			return h.syncCombatLoadout(ctx, p)
		},
		IsInCombat: func(ctx context.Context) bool {
			return h.isPlayerInCombat(ctx, p)
		},
		SwitchWeapon: func(ctx context.Context, req *ret.SwitchWeapon_Request) (*ret.SwitchWeapon_Reply, error) {
			if _, ok := h.combatRef(serverID); !ok {
				return nil, rpcx.Unavailable(errCombatActorUnavailable.Error())
			}
			rep, err := meshctrl.AskCombatWithMeshRetry[*pbi.CombatSwitchWeaponReply](ctx, h.sys, serverID, &pbi.CombatSwitchWeaponReq{
				Uid:        uint64(charID),
				TargetSlot: req.TargetSlot,
				AimYaw:     req.AimYaw,
				ClientTsMs: req.ClientTsMs,
			})
			if err != nil {
				return nil, err
			}
			if !rep.Ok || rep.Result == nil {
				return nil, errors.New(rep.Msg)
			}
			return rep.Result, nil
		},
		RaidProxy:        newGameplayRaidProxy(h, p, serverID),
		BattlefieldProxy: newGameplayBattlefieldProxy(h, p, serverID),
		RecordForgeSink: func(ctx context.Context, txID, bizType string, goldSpent int64) error {
			if h.ledger == nil || goldSpent <= 0 {
				return nil
			}
			playerAcct := fmt.Sprintf("%s%d", economy.AccountPrefixPlayer, charID)
			return h.ledger.Commit(ctx, &economy.LedgerTx{
				TxID:    txID,
				BizType: bizType,
				Entries: []economy.LedgerLine{
					{Account: playerAcct, Currency: economy.CurrencyGold, Delta: -goldSpent},
					{Account: economy.AccountSystemSink, Currency: economy.CurrencyGold, Delta: goldSpent},
				},
			}, nil)
		},
	}
}

// HandleRPC dispatches a formal client ReqPack through p's unified module-owned ClientDispatcher.
func (h *GameplayHub) HandleRPC(ctx context.Context, p *Player, serverID string, r *ret.ReqPack, pushAttr func(context.Context, *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error)) *ret.ReplyPack {
	if p == nil || p.Character() == nil {
		return &ret.ReplyPack{Sn: r.Sn, RpcId: r.RpcId, Code: 500, Msg: "player character not loaded"}
	}
	h.BindPlayerRPCs(p)
	return p.DispatchClientRPC(ctx, h.NewClientCall(p, serverID, pushAttr), r)
}
