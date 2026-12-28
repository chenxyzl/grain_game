package battlefield

import (
	"context"
	"strings"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/rpcx"
	"grain_game/proto/gen/ret"
)

var _ rpcx.BattlefieldServiceServer[*iface.ClientCall] = (*Battlefield)(nil)

func (b *Battlefield) ListBattlefields(_ context.Context, _ *iface.ClientCall, _ *ret.ListBattlefields_Request) (*ret.ListBattlefields_Reply, error) {
	out := make([]*ret.BattlefieldModeView, 0, len(canonicalModes))
	for _, m := range canonicalModes {
		out = append(out, &ret.BattlefieldModeView{
			ModeId:         m.ModeID,
			Name:           m.Name,
			MaxPlayers:     m.MaxPlayers,
			TargetScore:    m.TargetScore,
			DurationSec:    m.DurationSec,
			WinGold:        m.WinGold,
			LoseGold:       m.LoseGold,
			WinSeasonScore: m.WinSeasonScore,
		})
	}
	return &ret.ListBattlefields_Reply{Modes: out}, nil
}

func (b *Battlefield) JoinBattlefield(ctx context.Context, call *iface.ClientCall, req *ret.JoinBattlefield_Request) (*ret.JoinBattlefield_Reply, error) {
	modeID := strings.TrimSpace(req.ModeId)
	if modeID == "" {
		modeID = iface.BattleModeGuildWar
	}
	if !isValidMode(modeID) {
		return nil, iface.ErrBattlefieldModeNotFound
	}
	battleID := strings.TrimSpace(req.BattleId)
	if battleID == "" {
		battleID = iface.DefaultBattlePrefix + modeID
	}
	if call == nil || call.BattlefieldProxy == nil {
		return nil, iface.ErrBattlefieldUnavailable
	}
	if prev := b.ActiveBattleID(); prev != "" && prev != battleID {
		_ = call.BattlefieldProxy.LeaveBattlefield(ctx, prev)
		b.setActiveBattleID("")
	}
	res, err := call.BattlefieldProxy.JoinBattlefield(ctx, battleID, modeID, strings.TrimSpace(req.GuildId))
	if err != nil {
		return nil, err
	}
	b.setActiveBattleID(battleID)
	return &ret.JoinBattlefield_Reply{
		State:  res.State,
		SpawnX: res.SpawnX,
		SpawnY: res.SpawnY,
	}, nil
}

func (b *Battlefield) LeaveBattlefield(ctx context.Context, call *iface.ClientCall, _ *ret.LeaveBattlefield_Request) (*ret.LeaveBattlefield_Reply, error) {
	battleID := b.ActiveBattleID()
	if battleID == "" {
		return &ret.LeaveBattlefield_Reply{Left: false}, nil
	}
	if call != nil && call.BattlefieldProxy != nil {
		_ = call.BattlefieldProxy.LeaveBattlefield(ctx, battleID)
	}
	b.setActiveBattleID("")
	return &ret.LeaveBattlefield_Reply{Left: true}, nil
}

func (b *Battlefield) GetBattlefieldState(ctx context.Context, call *iface.ClientCall, _ *ret.GetBattlefieldState_Request) (*ret.GetBattlefieldState_Reply, error) {
	battleID := b.ActiveBattleID()
	if battleID == "" {
		return &ret.GetBattlefieldState_Reply{InBattlefield: false}, nil
	}
	if call == nil || call.BattlefieldProxy == nil {
		return nil, iface.ErrBattlefieldUnavailable
	}
	st, err := call.BattlefieldProxy.GetBattlefieldState(ctx, battleID)
	if err != nil {
		return nil, err
	}
	return &ret.GetBattlefieldState_Reply{InBattlefield: true, State: st}, nil
}

func (b *Battlefield) MoveBattlefieldUnit(ctx context.Context, call *iface.ClientCall, req *ret.MoveBattlefieldUnit_Request) (*ret.MoveBattlefieldUnit_Reply, error) {
	battleID := b.ActiveBattleID()
	if battleID == "" {
		return nil, iface.ErrBattlefieldNotInMatch
	}
	if call == nil || call.BattlefieldProxy == nil {
		return nil, iface.ErrBattlefieldUnavailable
	}
	res, err := call.BattlefieldProxy.MoveUnit(ctx, battleID, req.TargetX, req.TargetY, req.UsePhaseStep)
	if err != nil {
		return nil, err
	}
	return &ret.MoveBattlefieldUnit_Reply{
		Moved:         res.Moved,
		PhasedThrough: res.PhasedThrough,
		X:             res.X,
		Y:             res.Y,
		State:         res.State,
	}, nil
}
