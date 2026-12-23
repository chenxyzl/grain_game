package base

import (
	"time"

	"grain_game/apps/game/internal/iface"
)

const (
	defaultMapID   = "main"
	defaultSceneID = "overworld"
)

var _ iface.IBase = (*Base)(nil)

// Base owns basic character identity, faction, spatial persistence fields, and soft-delete flags.
// All mutations write directly to *player_model.Character and are lock-free inside PlayerActor.
type Base struct {
	iface.BasePlayerModule
}

func (m *Base) SetName(name string) {
	c := m.GetEntity().Character()
	if c != nil && c.GetName() != name {
		c.SetName(name)
	}
}

func (m *Base) GetName() string {
	if c := m.GetEntity().Character(); c != nil {
		return c.GetName()
	}
	return ""
}

func (m *Base) GetFaction() uint32 {
	if c := m.GetEntity().Character(); c != nil && c.GetFaction() != 0 {
		return c.GetFaction()
	}
	return 1
}

func (m *Base) SetFaction(faction uint32) {
	if faction == 0 {
		faction = 1
	}
	if c := m.GetEntity().Character(); c != nil && c.GetFaction() != faction {
		c.SetFaction(faction)
	}
}

func (m *Base) GetServerId() string {
	if c := m.GetEntity().Character(); c != nil {
		return c.GetServerId()
	}
	return ""
}

func (m *Base) GetMapId() string {
	if c := m.GetEntity().Character(); c != nil && c.GetMapId() != "" {
		return c.GetMapId()
	}
	return defaultMapID
}

func (m *Base) GetSceneId() string {
	if c := m.GetEntity().Character(); c != nil && c.GetSceneId() != "" {
		return c.GetSceneId()
	}
	return defaultSceneID
}

func (m *Base) UpdateLocation(mapID, sceneID string, x, y int32) {
	c := m.GetEntity().Character()
	if c == nil {
		return
	}
	if mapID == "" {
		mapID = defaultMapID
	}
	if sceneID == "" {
		sceneID = defaultSceneID
	}
	if c.GetMapId() != mapID {
		c.SetMapId(mapID)
	}
	if c.GetSceneId() != sceneID {
		c.SetSceneId(sceneID)
	}
	if c.GetPosX() != x {
		c.SetPosX(x)
	}
	if c.GetPosY() != y {
		c.SetPosY(y)
	}
}

func (m *Base) MarkDeleted(now time.Time) bool {
	c := m.GetEntity().Character()
	if c == nil || c.GetDeleted() {
		return false
	}
	c.SetDeleted(true)
	c.SetDeletedAt(now.UTC().Unix())
	return true
}
