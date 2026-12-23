package iface

type IMount interface {
	IPlayerModule
	Unlock(mountID uint32) error
	Mount(mountID uint32) (MountDef, error)
	Dismount()
	ActiveMount() uint32
	ActiveSpeedBonus() uint32
}
