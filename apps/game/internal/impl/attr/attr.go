package attr

import (
	"context"
	"errors"
	"time"

	"google.golang.org/protobuf/proto"
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/giface"
	pbi "grain_game/proto/gen/inner"
)

var _ iface.IAttr = (*Attr)(nil)

// Attr maintains versioned derived character attributes (base + equipment + mount + faction)
// and handles versioned World Avatar synchronization with retry. Lock-free inside PlayerActor.
type Attr struct {
	iface.BasePlayerModule[iface.NoModel]
	uid      uint64
	revision uint64
	profile  iface.AttrProfile
	synced   uint64

	base  iface.IBase
	equip iface.IEquip
	mount iface.IMount
}

func (m *Attr) OnInit() {
	m.revision = 1
	m.profile = iface.DefaultAttrProfile()
}

func (m *Attr) OnStarted() {
	m.base, _ = giface.Get[iface.IBase](m.GetEntity())
	m.equip, _ = giface.Get[iface.IEquip](m.GetEntity())
	m.mount, _ = giface.Get[iface.IMount](m.GetEntity())
}

func (m *Attr) OnLoad(_ bool) {
	m.uid = uint64(m.GetEntity().CharID())
	m.Recompute(0, false)
}

func (m *Attr) Update(next iface.AttrProfile) *pbi.AttrSnapshot {
	if m.uid == 0 && m.GetEntity() != nil {
		m.uid = uint64(m.GetEntity().CharID())
	}
	m.revision++
	m.profile = next
	return m.Snapshot()
}

func (m *Attr) Recompute(currentHP int32, hasCurrentHP bool) *pbi.AttrSnapshot {
	prof := iface.DefaultAttrProfile()
	if m.equip != nil {
		prof = m.equip.ComputeProfile(prof)
	}
	if m.base != nil {
		prof.Faction = m.base.GetFaction()
	}
	if m.mount != nil {
		if active := m.mount.ActiveMount(); active != 0 {
			prof.MountID = active
			prof.SpeedCm += m.mount.ActiveSpeedBonus()
		}
	}
	prof.CurrentHP = currentHP
	prof.HasCurrentHP = hasCurrentHP
	return m.Update(prof)
}

func (m *Attr) Snapshot() *pbi.AttrSnapshot {
	uid := m.uid
	if uid == 0 && m.GetEntity() != nil {
		uid = uint64(m.GetEntity().CharID())
	}
	return &pbi.AttrSnapshot{
		Uid:           uid,
		Revision:      m.revision,
		MaxHp:         m.profile.MaxHP,
		Attack:        m.profile.Attack,
		Defense:       m.profile.Defense,
		SpeedCm:       m.profile.SpeedCm,
		AttackSpeedMs: m.profile.AttackSpeedMs,
		RadiusCm:      m.profile.RadiusCm,
		WeaponModel:   m.profile.WeaponModel,
		Faction:       m.profile.Faction,
		MountId:       m.profile.MountID,
		CurrentHp:     m.profile.CurrentHP,
		HasCurrentHp:  m.profile.HasCurrentHP,
	}
}

func (m *Attr) SyncWithRetry(ctx context.Context, maxAttempts int, backoff time.Duration, push func(context.Context, *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error)) (*pbi.AttrSyncReply, error) {
	if maxAttempts < 1 {
		maxAttempts = 3
	}
	var lastErr error
	for attempt := range maxAttempts {
		if attempt > 0 && backoff > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff * time.Duration(attempt)):
			}
		}
		snap := proto.CloneOf(m.Snapshot())
		rep, err := push(ctx, snap)
		if err != nil {
			lastErr = err
			continue
		}
		if rep == nil {
			lastErr = errors.New("empty attr sync reply")
			continue
		}
		if rep.Revision > m.synced {
			m.synced = rep.Revision
		}
		if rep.Revision >= m.revision {
			return rep, nil
		}
		lastErr = errors.New("avatar revision behind player revision")
	}
	return nil, lastErr
}

func (m *Attr) SyncedRevision() uint64 {
	return m.synced
}
