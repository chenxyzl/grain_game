package iface

type IMount interface {
	IPlayerModule
	Unlock(mountID uint32) error
	HasMount(mountID uint32) bool
	MountDef(mountID uint32) (MountDef, bool)
	Mount(mountID uint32) (MountDef, error)
	Dismount()
	ActiveMount() uint32
	ActiveSpeedBonus() uint32
}
