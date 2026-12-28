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

type gameplayRaidProxy struct {
	h        *GameplayHub
	p        *Player
	serverID string
}

func newGameplayRaidProxy(h *GameplayHub, p *Player, serverID string) iface.RaidProxy {
	if h == nil || h.sys == nil {
		return nil
	}
	return gameplayRaidProxy{h: h, p: p, serverID: serverID}
}

func (g gameplayRaidProxy) raidRef(instanceID string) (*grain.ActorRef, error) {
	if g.h == nil || g.h.sys == nil {
		return nil, iface.ErrRaidServiceUnavailable
	}
	wID := g.serverID
	if wID == "" {
		wID = common.DefaultWorldID
	}
	ref, err := g.h.sys.ClusterRef(common.WorldScopedKind(wID, common.RaidKind), common.RaidActorName(instanceID))
	if err != nil {
		return nil, iface.ErrRaidServiceUnavailable
	}
	return ref, nil
}

func mapRaidReplyErr(rep *pbi.RaidOpReply) error {
	if rep == nil {
		return iface.ErrRaidServiceUnavailable
	}
	if rep.Code >= errcode.CodeRaidNotFound && rep.Code <= errcode.CodeRaidServiceUnavailable {
		return errcode.New(rep.Code, "err.raid.remote", rep.Msg)
	}
	return errors.New(rep.Msg)
}

const (
	defaultRaidMemberMaxHP   int32 = 1500
	defaultRaidMemberAttack  int32 = 180
	defaultRaidMemberDefense int32 = 60
)

func (g gameplayRaidProxy) memberStats() (maxHP, atk, def int32) {
	snap := giface.GetMust[iface.IAttr](g.p).Snapshot()
	if snap != nil {
		return snap.MaxHp, snap.Attack, snap.Defense
	}
	return defaultRaidMemberMaxHP, defaultRaidMemberAttack, defaultRaidMemberDefense
}

func (g gameplayRaidProxy) CreateRaid(ctx context.Context, instanceID, raidID string) (*ret.RaidInstanceView, error) {
	ref, err := g.raidRef(instanceID)
	if err != nil {
		return nil, err
	}
	hp, atk, def := g.memberStats()
	rep, err := grain.Ask[*pbi.RaidOpReply](ctx, ref, &pbi.RaidCreateReq{
		InstanceId:   instanceID,
		RaidId:       raidID,
		LeaderCharId: uint64(g.p.CharID()),
		MaxHp:        hp,
		Attack:       atk,
		Defense:      def,
	})
	if err != nil {
		return nil, err
	}
	if !rep.Ok {
		return nil, mapRaidReplyErr(rep)
	}
	return rep.Instance, nil
}

func (g gameplayRaidProxy) JoinRaid(ctx context.Context, instanceID, raidID string) (*ret.RaidInstanceView, error) {
	ref, err := g.raidRef(instanceID)
	if err != nil {
		return nil, err
	}
	hp, atk, def := g.memberStats()
	rep, err := grain.Ask[*pbi.RaidOpReply](ctx, ref, &pbi.RaidJoinReq{
		InstanceId: instanceID,
		RaidId:     raidID,
		CharId:     uint64(g.p.CharID()),
		MaxHp:      hp,
		Attack:     atk,
		Defense:    def,
	})
	if err != nil {
		return nil, err
	}
	if !rep.Ok {
		return nil, mapRaidReplyErr(rep)
	}
	return rep.Instance, nil
}

func (g gameplayRaidProxy) LeaveRaid(ctx context.Context, instanceID string) error {
	ref, err := g.raidRef(instanceID)
	if err != nil {
		return err
	}
	rep, err := grain.Ask[*pbi.RaidOpReply](ctx, ref, &pbi.RaidLeaveReq{
		InstanceId: instanceID,
		CharId:     uint64(g.p.CharID()),
	})
	if err != nil {
		return err
	}
	if !rep.Ok {
		return mapRaidReplyErr(rep)
	}
	return nil
}

func (g gameplayRaidProxy) GetRaidState(ctx context.Context, instanceID string) (*ret.RaidInstanceView, error) {
	ref, err := g.raidRef(instanceID)
	if err != nil {
		return nil, err
	}
	rep, err := grain.Ask[*pbi.RaidOpReply](ctx, ref, &pbi.RaidStateReq{InstanceId: instanceID})
	if err != nil {
		return nil, err
	}
	if !rep.Ok {
		return nil, mapRaidReplyErr(rep)
	}
	return rep.Instance, nil
}

func (g gameplayRaidProxy) InteractMechanism(ctx context.Context, instanceID, mechanismID string) (*iface.RaidMechanismInteractReply, error) {
	ref, err := g.raidRef(instanceID)
	if err != nil {
		return nil, err
	}
	rep, err := grain.Ask[*pbi.RaidOpReply](ctx, ref, &pbi.RaidInteractMechanismReq{
		InstanceId:  instanceID,
		CharId:      uint64(g.p.CharID()),
		MechanismId: mechanismID,
	})
	if err != nil {
		return nil, err
	}
	if !rep.Ok {
		return nil, mapRaidReplyErr(rep)
	}
	return &iface.RaidMechanismInteractReply{
		Healed:           rep.Healed,
		BossShieldBroken: rep.BossShieldBroken,
		BossPoiseDamaged: rep.BossPoiseDamaged,
		Instance:         rep.Instance,
	}, nil
}
