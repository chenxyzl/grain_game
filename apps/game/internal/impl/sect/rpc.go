package sect

import (
	"context"
	"slices"
	"strings"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/rpcx"
	"grain_game/proto/gen/ret"
)

var _ rpcx.SectServiceServer[*iface.ClientCall] = (*Sect)(nil)

func sectDailyToProto(d iface.SectDailySnapshot) *ret.SectDailyView {
	return &ret.SectDailyView{
		QuestId:     d.QuestID,
		Title:       d.Title,
		Progress:    d.Progress,
		TargetCount: d.TargetCount,
		Completed:   d.Completed,
		Claimed:     d.Claimed,
		RewardGold:  d.RewardGold,
		RewardRep:   d.RewardRep,
	}
}

func isInCombat(ctx context.Context, call *iface.ClientCall) bool {
	return call != nil && call.IsInCombat != nil && call.IsInCombat(ctx)
}

func syncLoadout(ctx context.Context, call *iface.ClientCall) error {
	if call != nil && call.SyncCombatLoadout != nil {
		return call.SyncCombatLoadout(ctx)
	}
	return nil
}

func (s *Sect) GetSectProfile(_ context.Context, _ *iface.ClientCall, _ *ret.GetSectProfile_Request) (*ret.GetSectProfile_Reply, error) {
	s.EnsureDefaultSect()
	snap := s.ProfileSnapshot()
	aps := make([]*ret.MartialAcupointView, 0, len(snap.Acupoints))
	for mid, tiers := range snap.Acupoints {
		aps = append(aps, &ret.MartialAcupointView{MartialId: mid, Tiers: tiers})
	}
	slices.SortFunc(aps, func(a, b *ret.MartialAcupointView) int {
		return strings.Compare(a.MartialId, b.MartialId)
	})
	presets := make([]*ret.AcupointPresetView, 0, len(snap.Presets))
	for _, pr := range snap.Presets {
		presets = append(presets, &ret.AcupointPresetView{PresetName: pr.PresetName, MartialId: pr.MartialID, Tiers: pr.Tiers})
	}
	return &ret.GetSectProfile_Reply{
		SectId:             snap.SectID,
		SectName:           snap.SectName,
		Reputation:         snap.Reputation,
		PrimaryMartialId:   snap.PrimaryMartialID,
		SecondaryMartialId: snap.SecondaryMartialID,
		ActiveSlot:         snap.ActiveSlot,
		UnlockedMartialIds: snap.UnlockedMartials,
		Acupoints:          aps,
		Presets:            presets,
		Daily:              sectDailyToProto(snap.Daily),
	}, nil
}

func (s *Sect) JoinSect(ctx context.Context, call *iface.ClientCall, req *ret.JoinSect_Request) (*ret.JoinSect_Reply, error) {
	if isInCombat(ctx, call) {
		return nil, iface.ErrCannotChangeAcupointInCombat
	}
	snap, err := s.joinSect(req.SectId)
	if err != nil {
		return nil, err
	}
	if err := syncLoadout(ctx, call); err != nil {
		return nil, err
	}
	return &ret.JoinSect_Reply{
		SectId:           snap.SectID,
		PrimaryMartialId: snap.PrimaryMartialID,
		Daily:            sectDailyToProto(snap.Daily),
	}, nil
}

func (s *Sect) LearnMartialFromMaster(_ context.Context, _ *iface.ClientCall, req *ret.LearnMartialFromMaster_Request) (*ret.LearnMartialFromMaster_Reply, error) {
	sectID, weaponType, err := s.learnMartialFromMaster(req.MartialId)
	if err != nil {
		return nil, err
	}
	return &ret.LearnMartialFromMaster_Reply{
		MartialId:  req.MartialId,
		SectId:     sectID,
		WeaponType: weaponType,
	}, nil
}

func (s *Sect) EquipMartials(ctx context.Context, call *iface.ClientCall, req *ret.EquipMartials_Request) (*ret.EquipMartials_Reply, error) {
	if isInCombat(ctx, call) {
		return nil, iface.ErrCannotChangeAcupointInCombat
	}
	snap, err := s.equipMartials(req.PrimaryMartialId, req.SecondaryMartialId)
	if err != nil {
		return nil, err
	}
	if err := syncLoadout(ctx, call); err != nil {
		return nil, err
	}
	return &ret.EquipMartials_Reply{
		PrimaryMartialId:   snap.PrimaryMartialID,
		SecondaryMartialId: snap.SecondaryMartialID,
		ActiveSlot:         snap.ActiveSlot,
	}, nil
}

func (s *Sect) SetAcupoint(ctx context.Context, call *iface.ClientCall, req *ret.SetAcupoint_Request) (*ret.SetAcupoint_Reply, error) {
	if isInCombat(ctx, call) {
		return nil, iface.ErrCannotChangeAcupointInCombat
	}
	if err := s.setAcupoint(req.MartialId, req.Tier, req.AcupointId); err != nil {
		return nil, err
	}
	if err := syncLoadout(ctx, call); err != nil {
		return nil, err
	}
	return &ret.SetAcupoint_Reply{
		MartialId:  req.MartialId,
		Tier:       req.Tier,
		AcupointId: req.AcupointId,
	}, nil
}

func (s *Sect) SaveAcupointPreset(_ context.Context, _ *iface.ClientCall, req *ret.SaveAcupointPreset_Request) (*ret.SaveAcupointPreset_Reply, error) {
	pr, err := s.saveAcupointPreset(req.PresetName, req.MartialId)
	if err != nil {
		return nil, err
	}
	return &ret.SaveAcupointPreset_Reply{
		Preset: &ret.AcupointPresetView{PresetName: pr.PresetName, MartialId: pr.MartialID, Tiers: pr.Tiers},
	}, nil
}

func (s *Sect) ApplyAcupointPreset(ctx context.Context, call *iface.ClientCall, req *ret.ApplyAcupointPreset_Request) (*ret.ApplyAcupointPreset_Reply, error) {
	if isInCombat(ctx, call) {
		return nil, iface.ErrCannotChangeAcupointInCombat
	}
	mid, tiers, err := s.applyAcupointPreset(req.PresetName)
	if err != nil {
		return nil, err
	}
	if err := syncLoadout(ctx, call); err != nil {
		return nil, err
	}
	return &ret.ApplyAcupointPreset_Reply{
		Acupoints: &ret.MartialAcupointView{MartialId: mid, Tiers: tiers},
	}, nil
}

func (s *Sect) ClaimSectDaily(_ context.Context, _ *iface.ClientCall, _ *ret.ClaimSectDaily_Request) (*ret.ClaimSectDaily_Reply, error) {
	gold, rep, totalRep, err := s.claimSectDaily()
	if err != nil {
		return nil, err
	}
	return &ret.ClaimSectDaily_Reply{
		GoldGained: gold,
		RepGained:  rep,
		TotalRep:   totalRep,
	}, nil
}

func (s *Sect) SwitchWeapon(ctx context.Context, call *iface.ClientCall, req *ret.SwitchWeapon_Request) (*ret.SwitchWeapon_Reply, error) {
	if call == nil || call.SwitchWeapon == nil {
		return nil, rpcx.Unavailable("combat actor unavailable")
	}
	res, err := call.SwitchWeapon(ctx, req)
	if err != nil {
		return nil, err
	}
	s.SyncActiveSlot(res.ActiveSlot)
	return res, nil
}
