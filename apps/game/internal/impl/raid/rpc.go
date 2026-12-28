package raid

import (
	"context"
	"fmt"
	"strings"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/idgen"
	"grain_game/apps/shared/rpcx"
	"grain_game/proto/gen/ret"
)

var _ rpcx.RaidServiceServer[*iface.ClientCall] = (*Raid)(nil)

func (r *Raid) ListRaids(_ context.Context, _ *iface.ClientCall, _ *ret.ListRaids_Request) (*ret.ListRaids_Reply, error) {
	entries := listRaidCatalog()
	out := make([]*ret.RaidTemplateView, 0, len(entries))
	for _, e := range entries {
		out = append(out, &ret.RaidTemplateView{
			RaidId:              e.ID,
			Name:                e.Name,
			RaidSize:            e.RaidSize,
			Difficulty:          e.Difficulty,
			BossName:            e.BossName,
			EnrageSec:           e.EnrageSec,
			RewardGold:          e.RewardGold,
			RewardMaterialId:    e.RewardMaterialID,
			RewardMaterialCount: e.RewardMaterialCnt,
			PhaseCount:          e.PhaseCount,
		})
	}
	return &ret.ListRaids_Reply{Raids: out}, nil
}

func (r *Raid) CreateRaid(ctx context.Context, call *iface.ClientCall, req *ret.CreateRaid_Request) (*ret.CreateRaid_Reply, error) {
	entry, ok := lookupRaidEntry(req.RaidId)
	if !ok {
		return nil, iface.ErrRaidNotFound
	}
	if call == nil || call.RaidProxy == nil {
		return nil, iface.ErrRaidServiceUnavailable
	}
	if prevInst, _ := r.ActiveInstance(); prevInst != "" {
		_ = call.RaidProxy.LeaveRaid(ctx, prevInst)
		r.clearActiveInstance()
	}
	instID := fmt.Sprintf("%s_%d", entry.ID, idgen.Next())
	view, err := call.RaidProxy.CreateRaid(ctx, instID, entry.ID)
	if err != nil {
		return nil, err
	}
	r.setActiveInstance(instID, entry.ID)
	return &ret.CreateRaid_Reply{Instance: view}, nil
}

func (r *Raid) JoinRaid(ctx context.Context, call *iface.ClientCall, req *ret.JoinRaid_Request) (*ret.JoinRaid_Reply, error) {
	instID := strings.TrimSpace(req.InstanceId)
	if instID == "" {
		return nil, iface.ErrRaidInstanceNotFound
	}
	if req.RaidId != "" {
		if _, ok := lookupRaidEntry(req.RaidId); !ok {
			return nil, iface.ErrRaidNotFound
		}
	}
	if call == nil || call.RaidProxy == nil {
		return nil, iface.ErrRaidServiceUnavailable
	}
	if prevInst, _ := r.ActiveInstance(); prevInst != "" && prevInst != instID {
		_ = call.RaidProxy.LeaveRaid(ctx, prevInst)
		r.clearActiveInstance()
	}
	view, err := call.RaidProxy.JoinRaid(ctx, instID, strings.TrimSpace(req.RaidId))
	if err != nil {
		return nil, err
	}
	rid := strings.TrimSpace(req.RaidId)
	if view != nil && view.RaidId != "" {
		rid = view.RaidId
	}
	r.setActiveInstance(instID, rid)
	return &ret.JoinRaid_Reply{Instance: view}, nil
}

func (r *Raid) LeaveRaid(ctx context.Context, call *iface.ClientCall, _ *ret.LeaveRaid_Request) (*ret.LeaveRaid_Reply, error) {
	instID, _ := r.ActiveInstance()
	if instID == "" {
		return &ret.LeaveRaid_Reply{Left: false}, nil
	}
	if call != nil && call.RaidProxy != nil {
		_ = call.RaidProxy.LeaveRaid(ctx, instID)
	}
	r.clearActiveInstance()
	return &ret.LeaveRaid_Reply{Left: true}, nil
}

func (r *Raid) GetRaidState(ctx context.Context, call *iface.ClientCall, _ *ret.GetRaidState_Request) (*ret.GetRaidState_Reply, error) {
	instID, _ := r.ActiveInstance()
	if instID == "" {
		return &ret.GetRaidState_Reply{InRaid: false}, nil
	}
	if call == nil || call.RaidProxy == nil {
		return nil, iface.ErrRaidServiceUnavailable
	}
	view, err := call.RaidProxy.GetRaidState(ctx, instID)
	if err != nil {
		return nil, err
	}
	return &ret.GetRaidState_Reply{InRaid: true, Instance: view}, nil
}

func (r *Raid) InteractRaidMechanism(ctx context.Context, call *iface.ClientCall, req *ret.InteractRaidMechanism_Request) (*ret.InteractRaidMechanism_Reply, error) {
	instID, _ := r.ActiveInstance()
	if instID == "" {
		return nil, iface.ErrRaidNotInInstance
	}
	if call == nil || call.RaidProxy == nil {
		return nil, iface.ErrRaidServiceUnavailable
	}
	res, err := call.RaidProxy.InteractMechanism(ctx, instID, strings.TrimSpace(req.MechanismId))
	if err != nil {
		return nil, err
	}
	return &ret.InteractRaidMechanism_Reply{
		MechanismId:      strings.TrimSpace(req.MechanismId),
		Healed:           res.Healed,
		BossShieldBroken: res.BossShieldBroken,
		BossPoiseDamaged: res.BossPoiseDamaged,
		Instance:         res.Instance,
	}, nil
}

func (r *Raid) ClaimRaidWeeklyReward(_ context.Context, _ *iface.ClientCall, req *ret.ClaimRaidWeeklyReward_Request) (*ret.ClaimRaidWeeklyReward_Reply, error) {
	gold, matID, matCnt, err := r.claimWeeklyReward(req.RaidId)
	if err != nil {
		return nil, err
	}
	return &ret.ClaimRaidWeeklyReward_Reply{
		RaidId:        strings.TrimSpace(req.RaidId),
		GoldGained:    gold,
		MaterialId:    matID,
		MaterialCount: matCnt,
	}, nil
}

func (r *Raid) GetRaidProgress(_ context.Context, _ *iface.ClientCall, _ *ret.GetRaidProgress_Request) (*ret.GetRaidProgress_Reply, error) {
	snap := r.ProgressSnapshot()
	clears := make([]*ret.RaidWeeklyClearView, 0, len(snap.WeeklyClears))
	for _, c := range snap.WeeklyClears {
		clears = append(clears, &ret.RaidWeeklyClearView{
			RaidId:        c.RaidID,
			Cleared:       c.Cleared,
			RewardClaimed: c.RewardClaimed,
			ClearedAtUnix: c.ClearedAtUnix,
			ClearCount:    c.ClearCount,
		})
	}
	return &ret.GetRaidProgress_Reply{
		WeeklyResetWeek:  snap.WeeklyResetWeek,
		TotalClears:      snap.TotalClears,
		ActiveInstanceId: snap.ActiveInstanceID,
		ActiveRaidId:     snap.ActiveRaidID,
		WeeklyClears:     clears,
	}, nil
}
