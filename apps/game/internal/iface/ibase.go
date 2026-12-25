package iface

import "time"

// ResetTransition reports whether daily and/or weekly logic reset watermarks advanced.
type ResetTransition struct {
	DailyReset  bool
	PrevDay     int32
	CurDay      int32
	WeeklyReset bool
	PrevWeek    int32
	CurWeek     int32
}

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
	LastDailyResetDay() int32
	LastWeeklyResetWeek() int32
	// AdvanceResetWatermarks checks persisted daily/weekly watermarks against (curDay, curWeek).
	// When seedOnly is true (or a watermark is 0 and seedIfZero is true), it initializes watermarks without triggering a reset.
	AdvanceResetWatermarks(curDay, curWeek int32, seedOnly bool, seedIfZero bool) ResetTransition
	MarkDeleted(now time.Time) bool
}
