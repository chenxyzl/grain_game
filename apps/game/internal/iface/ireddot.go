package iface

import "grain_game/proto/gen/ret"

// IRedDot manages coalesced per-character UI badge/notification counts inside PlayerActor.
// Pure in-memory module (uses iface.NoModel) driven by intra-player domain events and explicit updates.
type IRedDot interface {
	IPlayerModule
	SetCount(dotType ret.RedDotType, count int32)
	Clear(dotType ret.RedDotType)
	Count(dotType ret.RedDotType) int32
	Snapshot() []*ret.RedDotEntry
	// FlushDirty returns a coalesced RedDotNotify containing only changed badge entries since last flush
	// (or nil if clean) and resets the dirty set.
	FlushDirty() *ret.RedDotNotify
}
