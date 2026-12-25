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
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/rpcx"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

const (
	combatActorName             = common.CombatOverworldActorName
	seasonRankActorName         = common.SeasonRankSingletonName
	defaultMonsterNPCTemplate   = uint32(1)
	defaultKillSeasonScoreDelta = int64(100)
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
	notifyPlayerDamaged func(ctx context.Context, worldID string, charID identity.CharacterID)
	teleportPlayer      func(ctx context.Context, worldID string, charID identity.CharacterID, x, y int32, snap *pbi.AttrSnapshot) (*ret.Move_Reply, error)
}

func NewGameplayHub(mail *MailService) *GameplayHub {
	return &GameplayHub{mail: mail}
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
	ref, err := h.sys.ClusterRef(common.WorldScopedKind(worldID, common.CombatKind), combatActorName)
	return ref, err == nil
}

func (h *GameplayHub) seasonRef() (*grain.ActorRef, bool) {
	if h.sys == nil {
		return nil, false
	}
	ref, err := h.sys.ClusterRef(common.SeasonRankKind, seasonRankActorName)
	return ref, err == nil
}

// RegisterPlayerCombat registers a loaded PlayerActor into World CombatActor
// and sends welcome mail ONLY when isNew == true (first-ever character load).
func (h *GameplayHub) RegisterPlayerCombat(p *Player, isNew bool) *pbi.AttrSnapshot {
	charID := p.CharID()
	baseMod := giface.GetMust[iface.IBase](p)
	attrMod := giface.GetMust[iface.IAttr](p)
	snap := h.RefreshPlayerStats(p)

	if ref, ok := h.combatRef(p.ServerID()); ok {
		ref.Tell(&pbi.CombatUpsertUnit{
			Uid:     uint64(charID),
			MaxHp:   snap.MaxHp,
			Attack:  snap.Attack,
			Defense: snap.Defense,
			Faction: baseMod.GetFaction(),
		})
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
	if ref, hasCluster := h.combatRef(p.ServerID()); hasCluster {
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
)

// BindPlayerRPCs auto-binds CombatService, SeasonRankService, and MailService onto p's ClientDispatcher.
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
}

func (g playerGameplayRPC) LearnSkill(ctx context.Context, _ *iface.ClientCall, req *ret.LearnSkill_Request) (*ret.LearnSkill_Reply, error) {
	if req.SkillId == 0 {
		return nil, rpcx.BadRequest("skill_id required")
	}
	ref, ok := g.h.combatRef(g.p.ServerID())
	if !ok {
		return nil, rpcx.Unavailable(errCombatActorUnavailable.Error())
	}
	rep, err := grain.Ask[*pbi.CombatOpReply](ctx, ref, &pbi.CombatLearnSkill{Uid: uint64(g.p.CharID()), SkillId: req.SkillId})
	if err != nil {
		return nil, err
	}
	if !rep.Ok {
		return nil, errors.New(rep.Msg)
	}
	return &ret.LearnSkill_Reply{SkillId: req.SkillId}, nil
}

func (g playerGameplayRPC) SelectTarget(ctx context.Context, _ *iface.ClientCall, req *ret.SelectTarget_Request) (*ret.SelectTarget_Reply, error) {
	if req.TargetId == 0 {
		return nil, rpcx.BadRequest("target_id required")
	}
	ref, ok := g.h.combatRef(g.p.ServerID())
	if !ok {
		return nil, rpcx.Unavailable(errCombatActorUnavailable.Error())
	}
	rep, err := grain.Ask[*pbi.CombatOpReply](ctx, ref, &pbi.CombatSelectTarget{Uid: uint64(g.p.CharID()), TargetId: req.TargetId, Npc: req.Npc})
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
	ref, ok := g.h.combatRef(g.p.ServerID())
	if !ok {
		return nil, rpcx.Unavailable(errCombatActorUnavailable.Error())
	}
	charID := g.p.CharID()
	cr, err := grain.Ask[*pbi.CombatCastReply](ctx, ref, &pbi.CombatCastSkill{
		Uid: uint64(charID), SkillId: req.SkillId, CastId: req.CastId,
	})
	if err != nil {
		return nil, err
	}
	if !cr.Ok {
		return nil, errors.New(cr.Msg)
	}
	castReply := cr.Result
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

func (g playerGameplayRPC) Respawn(ctx context.Context, call *iface.ClientCall, _ *ret.Respawn_Request) (*ret.Respawn_Reply, error) {
	ref, ok := g.h.combatRef(g.p.ServerID())
	if !ok {
		return nil, rpcx.Unavailable(errCombatActorUnavailable.Error())
	}
	charID := g.p.CharID()
	spawnPos := world.Point{X: 0, Y: 0}
	cr, err := grain.Ask[*pbi.CombatRespawnReply](ctx, ref, &pbi.CombatRespawn{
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
	cRef, ok := g.h.combatRef(g.p.ServerID())
	if !ok {
		return nil, rpcx.Unavailable(errCombatActorUnavailable.Error())
	}
	worldID := g.p.ServerID()
	if worldID == "" {
		worldID = common.DefaultWorldID
	}
	ir, err := grain.Ask[*pbi.InstanceSwitchReply](ctx, cRef, &pbi.InstanceSwitchReq{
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
			ref, ok := h.combatRef(serverID)
			if !ok {
				return nil, iface.ErrCombatEffectUnavailable
			}
			rep, err := grain.Ask[*pbi.CombatApplyItemEffectReply](ctx, ref, &pbi.CombatApplyItemEffect{
				Uid:             uint64(charID),
				HealAmount:      req.HealAmount,
				BuffAttackBonus: req.BuffAttackBonus,
				BuffDurationSec: req.BuffDurationSec,
				EffectSourceId:  req.EffectSourceID,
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
