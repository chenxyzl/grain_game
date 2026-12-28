package internal

import (
	"context"
	"errors"

	"github.com/chenxyzl/grain"
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/giface"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

const (
	defaultBFMemberMaxHP   int32 = 2200
	defaultBFMemberAttack  int32 = 210
	defaultBFMemberDefense int32 = 75
)

type gameplayBattlefieldProxy struct {
	h        *GameplayHub
	p        *Player
	serverID string
}

func newGameplayBattlefieldProxy(h *GameplayHub, p *Player, serverID string) iface.BattlefieldProxy {
	if h == nil || h.sys == nil {
		return nil
	}
	return gameplayBattlefieldProxy{h: h, p: p, serverID: serverID}
}

func (g gameplayBattlefieldProxy) bfRef(battleID string) (*grain.ActorRef, error) {
	if g.h == nil || g.h.sys == nil {
		return nil, iface.ErrBattlefieldUnavailable
	}
	wID := g.serverID
	if wID == "" {
		wID = common.DefaultWorldID
	}
	ref, err := g.h.sys.ClusterRef(common.WorldScopedKind(wID, common.BattlefieldKind), common.BattlefieldActorName(battleID))
	if err != nil {
		return nil, iface.ErrBattlefieldUnavailable
	}
	return ref, nil
}

func mapBattlefieldReplyErr(rep *pbi.BattlefieldOpReply) error {
	if rep == nil {
		return iface.ErrBattlefieldUnavailable
	}
	if rep.Code >= errcode.CodeBattlefieldNotFound && rep.Code <= errcode.CodeBattlefieldModeNotFound {
		return errcode.New(rep.Code, "err.battlefield.remote", rep.Msg)
	}
	return errors.New(rep.Msg)
}

func (g gameplayBattlefieldProxy) memberStats() (maxHP, atk, def int32, faction uint32) {
	faction = giface.GetMust[iface.IBase](g.p).GetFaction()
	if snap := giface.GetMust[iface.IAttr](g.p).Snapshot(); snap != nil {
		return snap.MaxHp, snap.Attack, snap.Defense, faction
	}
	return defaultBFMemberMaxHP, defaultBFMemberAttack, defaultBFMemberDefense, faction
}

func (g gameplayBattlefieldProxy) JoinBattlefield(ctx context.Context, battleID, modeID, guildID string) (*iface.BattlefieldJoinResult, error) {
	ref, err := g.bfRef(battleID)
	if err != nil {
		return nil, err
	}
	hp, atk, def, faction := g.memberStats()
	rep, err := grain.Ask[*pbi.BattlefieldOpReply](ctx, ref, &pbi.BattlefieldJoinReq{
		BattleId: battleID,
		ModeId:   modeID,
		CharId:   uint64(g.p.CharID()),
		Faction:  faction,
		GuildId:  guildID,
		MaxHp:    hp,
		Attack:   atk,
		Defense:  def,
	})
	if err != nil {
		return nil, err
	}
	if !rep.Ok {
		return nil, mapBattlefieldReplyErr(rep)
	}
	return &iface.BattlefieldJoinResult{
		State:  rep.State,
		SpawnX: rep.X,
		SpawnY: rep.Y,
	}, nil
}

func (g gameplayBattlefieldProxy) LeaveBattlefield(ctx context.Context, battleID string) error {
	ref, err := g.bfRef(battleID)
	if err != nil {
		return err
	}
	rep, err := grain.Ask[*pbi.BattlefieldOpReply](ctx, ref, &pbi.BattlefieldLeaveReq{
		BattleId: battleID,
		CharId:   uint64(g.p.CharID()),
	})
	if err != nil {
		return err
	}
	if !rep.Ok {
		return mapBattlefieldReplyErr(rep)
	}
	return nil
}

func (g gameplayBattlefieldProxy) GetBattlefieldState(ctx context.Context, battleID string) (*ret.BattlefieldStateView, error) {
	ref, err := g.bfRef(battleID)
	if err != nil {
		return nil, err
	}
	rep, err := grain.Ask[*pbi.BattlefieldOpReply](ctx, ref, &pbi.BattlefieldStateReq{BattleId: battleID})
	if err != nil {
		return nil, err
	}
	if !rep.Ok {
		return nil, mapBattlefieldReplyErr(rep)
	}
	return rep.State, nil
}

func (g gameplayBattlefieldProxy) MoveUnit(ctx context.Context, battleID string, targetX, targetY int32, usePhaseStep bool) (*iface.BattlefieldMoveResult, error) {
	ref, err := g.bfRef(battleID)
	if err != nil {
		return nil, err
	}
	rep, err := grain.Ask[*pbi.BattlefieldOpReply](ctx, ref, &pbi.BattlefieldMoveReq{
		BattleId:     battleID,
		CharId:       uint64(g.p.CharID()),
		TargetX:      targetX,
		TargetY:      targetY,
		UsePhaseStep: usePhaseStep,
	})
	if err != nil {
		return nil, err
	}
	if !rep.Ok {
		return nil, mapBattlefieldReplyErr(rep)
	}
	return &iface.BattlefieldMoveResult{
		Moved:         rep.Moved,
		PhasedThrough: rep.PhasedThrough,
		X:             rep.X,
		Y:             rep.Y,
		State:         rep.State,
	}, nil
}
