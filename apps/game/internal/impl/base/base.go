package base

import (
	"time"

	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
)

const (
	defaultMapID   = "main"
	defaultSceneID = "overworld"
)

var _ iface.IBase = (*Base)(nil)

// Base owns basic character identity, faction, and persisted spatial location on *model.CharBase.
// Lock-free inside PlayerActor; data is auto-bound via BasePlayerModule.
type Base struct {
	iface.BasePlayerModule[model.CharBase]
}

func (m *Base) SetName(name string) {
	d := m.Data()
	if d.GetName() != name {
		d.SetName(name)
	}
}

func (m *Base) GetName() string {
	return m.Data().GetName()
}

func (m *Base) GetFaction() uint32 {
	if f := m.Data().GetFaction(); f != 0 {
		return f
	}
	return 1
}

func (m *Base) SetFaction(faction uint32) {
	if faction == 0 {
		faction = 1
	}
	d := m.Data()
	if d.GetFaction() != faction {
		d.SetFaction(faction)
	}
}

func (m *Base) GetServerId() string {
	return m.GetEntity().ServerID()
}

func (m *Base) GetMapId() string {
	if mapID := m.Data().GetMapId(); mapID != "" {
		return mapID
	}
	return defaultMapID
}

func (m *Base) GetSceneId() string {
	if sceneID := m.Data().GetSceneId(); sceneID != "" {
		return sceneID
	}
	return defaultSceneID
}

func (m *Base) GetPosX() int32 {
	return m.Data().GetPosX()
}

func (m *Base) GetPosY() int32 {
	return m.Data().GetPosY()
}

func (m *Base) UpdateLocation(mapID, sceneID string, x, y int32) {
	if mapID == "" {
		mapID = defaultMapID
	}
	if sceneID == "" {
		sceneID = defaultSceneID
	}
	d := m.Data()
	if d.GetMapId() != mapID {
		d.SetMapId(mapID)
	}
	if d.GetSceneId() != sceneID {
		d.SetSceneId(sceneID)
	}
	if d.GetPosX() != x {
		d.SetPosX(x)
	}
	if d.GetPosY() != y {
		d.SetPosY(y)
	}
}

func (m *Base) MarkDeleted(now time.Time) bool {
	return m.GetEntity().MarkDeleted(now)
}
