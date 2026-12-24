package iface

import "time"

type IBase interface {
	IPlayerModule
	SetName(name string)
	GetName() string
	GetFaction() uint32
	SetFaction(faction uint32)
	GetServerId() string
	GetMapId() string
	GetSceneId() string
	GetPosX() int32
	GetPosY() int32
	UpdateLocation(mapID, sceneID string, x, y int32)
	MarkDeleted(now time.Time) bool
}
