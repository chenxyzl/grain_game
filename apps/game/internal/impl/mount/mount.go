package mount

import (
	"github.com/chenxyzl/gsgen/gsmodel"
	"grain_game/apps/game/internal/iface"
)

var _ iface.IMount = (*Mount)(nil)

// Mount manages unlocked mounts and active mount state directly on *player_model.Character.
// Lock-free inside PlayerActor.
type Mount struct {
	iface.BasePlayerModule
	MountDefs map[uint32]iface.MountDef
}

func (m *Mount) OnInit() {
	if m.MountDefs == nil {
		m.MountDefs = iface.DefaultMountDefs()
	}
}

func (m *Mount) OnLoad(isNew bool) {
	if isNew {
		_ = m.Unlock(1)
	}
}

func (m *Mount) ownedMap(create bool) *gsmodel.DMap[uint32, bool] {
	ch := m.GetEntity().Character()
	if ch == nil {
		return nil
	}
	om := ch.GetOwnedMounts()
	if om == nil && create {
		om = gsmodel.NewDMap[uint32, bool]()
		ch.SetOwnedMounts(om)
	}
	return om
}

func (m *Mount) Unlock(mountID uint32) error {
	if _, ok := m.MountDefs[mountID]; !ok {
		return iface.ErrMountNotOwned
	}
	om := m.ownedMap(true)
	if !om.Get(mountID) {
		om.Set(mountID, true)
	}
	return nil
}

func (m *Mount) Mount(mountID uint32) (iface.MountDef, error) {
	om := m.ownedMap(false)
	if om == nil || !om.Get(mountID) {
		return iface.MountDef{}, iface.ErrMountNotOwned
	}
	def, ok := m.MountDefs[mountID]
	if !ok {
		return iface.MountDef{}, iface.ErrMountNotOwned
	}
	if ch := m.GetEntity().Character(); ch != nil && ch.GetActiveMount() != mountID {
		ch.SetActiveMount(mountID)
	}
	return def, nil
}

func (m *Mount) Dismount() {
	if ch := m.GetEntity().Character(); ch != nil && ch.GetActiveMount() != 0 {
		ch.SetActiveMount(0)
	}
}

func (m *Mount) ActiveMount() uint32 {
	if ch := m.GetEntity().Character(); ch != nil {
		return ch.GetActiveMount()
	}
	return 0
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
