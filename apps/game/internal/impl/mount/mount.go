package mount

import (
	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/giface"
)

var _ iface.IMount = (*Mount)(nil)

// Mount manages unlocked mounts and active mount state directly on its auto-bound *player_model.CharMounts.
// Lock-free inside PlayerActor.
type Mount struct {
	iface.BasePlayerModule[model.CharMounts]
	MountDefs map[uint32]iface.MountDef
	wallet    iface.IWallet
	ach       iface.IAchievement
	attr      iface.IAttr
}

func (m *Mount) OnInit() {
	if m.MountDefs == nil {
		m.MountDefs = iface.DefaultMountDefs()
	}
}

func (m *Mount) OnStarted() {
	m.wallet, _ = giface.Get[iface.IWallet](m.GetEntity())
	m.ach, _ = giface.Get[iface.IAchievement](m.GetEntity())
	m.attr, _ = giface.Get[iface.IAttr](m.GetEntity())
}

func (m *Mount) OnLoad(isNew bool) {
	if isNew {
		_ = m.Unlock(1)
	}
}

func (m *Mount) Unlock(mountID uint32) error {
	if _, ok := m.MountDefs[mountID]; !ok {
		return iface.ErrMountNotOwned
	}
	om := m.Data().GetOwned()
	if !om.Get(mountID) {
		om.Set(mountID, true)
	}
	return nil
}

func (m *Mount) HasMount(mountID uint32) bool {
	return m.Data().GetOwned().Get(mountID)
}

func (m *Mount) MountDef(mountID uint32) (iface.MountDef, bool) {
	def, ok := m.MountDefs[mountID]
	return def, ok
}

func (m *Mount) Mount(mountID uint32) (iface.MountDef, error) {
	if !m.Data().GetOwned().Get(mountID) {
		return iface.MountDef{}, iface.ErrMountNotOwned
	}
	def, ok := m.MountDefs[mountID]
	if !ok {
		return iface.MountDef{}, iface.ErrMountNotOwned
	}
	d := m.Data()
	if d.GetActiveMount() != mountID {
		d.SetActiveMount(mountID)
		m.Emit(iface.EventMountChanged{
			MountID: mountID,
			Mounted: true,
		})
	}
	return def, nil
}

func (m *Mount) Dismount() {
	d := m.Data()
	if prev := d.GetActiveMount(); prev != 0 {
		d.SetActiveMount(0)
		m.Emit(iface.EventMountChanged{
			MountID: prev,
			Mounted: false,
		})
	}
}

func (m *Mount) ActiveMount() uint32 {
	return m.Data().GetActiveMount()
}

func (m *Mount) ActiveSpeedBonus() uint32 {
	active := m.ActiveMount()
	if active == 0 {
		return 0
	}
	if def, ok := m.MountDefs[active]; ok {
		return def.SpeedBonusCm
	}
	return 0
}
