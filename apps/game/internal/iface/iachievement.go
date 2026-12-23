package iface

import "time"

type IAchievement interface {
	IPlayerModule
	Unlock(id string, now time.Time) (bool, error)
	UnlockedIDs() []string
}
