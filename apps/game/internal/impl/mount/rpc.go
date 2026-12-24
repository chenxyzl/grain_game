package mount

import (
	"context"
	"time"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/rpcx"
	"grain_game/proto/gen/ret"
)

var _ rpcx.ProgressionServiceServer[*iface.ClientCall] = (*Mount)(nil)

func (m *Mount) GetProgression(_ context.Context, _ *iface.ClientCall, _ *ret.GetProgression_Request) (*ret.GetProgression_Reply, error) {
	rep := &ret.GetProgression_Reply{
		ActiveMount: m.ActiveMount(),
	}
	if m.wallet != nil {
		rep.Gold = m.wallet.Balance(iface.CurrencyGold)
		rep.Gems = m.wallet.Balance(iface.CurrencyGems)
	}
	if m.ach != nil {
		rep.UnlockedAchievements = m.ach.UnlockedIDs()
	}
	return rep, nil
}

func (m *Mount) ToggleMount(ctx context.Context, call *iface.ClientCall, req *ret.ToggleMount_Request) (*ret.ToggleMount_Reply, error) {
	if req.MountId == 0 {
		m.Dismount()
	} else {
		if _, err := m.Mount(req.MountId); err != nil {
			return nil, err
		}
	}
	var speedCm uint32
	if m.attr != nil {
		snap := m.attr.Recompute(0, false)
		speedCm = snap.SpeedCm
		if call != nil && call.SyncAttr != nil {
			_, _ = m.attr.SyncWithRetry(ctx, 3, time.Millisecond, call.SyncAttr)
		}
	}
	return &ret.ToggleMount_Reply{ActiveMount: m.ActiveMount(), SpeedCm: speedCm}, nil
}
