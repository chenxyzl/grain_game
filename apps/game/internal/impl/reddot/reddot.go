package reddot

import (
	"context"
	"sort"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/rpcx"
	"grain_game/proto/gen/ret"
)

var (
	_ iface.IRedDot                              = (*RedDot)(nil)
	_ rpcx.RedDotServiceServer[*iface.ClientCall] = (*RedDot)(nil)
)

// RedDot is a lock-free pure-memory IPlayerModule that subscribes to intra-player domain events,
// coalesces badge changes, serves GetRedDots (11500), and produces delta RedDotNotify pushes (11501).
type RedDot struct {
	iface.BasePlayerModule[iface.NoModel]
	counts map[ret.RedDotType]int32
	dirty  map[ret.RedDotType]struct{}
	quest  iface.IQuest
}

func (m *RedDot) OnInit() {
	m.counts = make(map[ret.RedDotType]int32)
	m.dirty = make(map[ret.RedDotType]struct{})
}

func (m *RedDot) OnStarted() {
	m.quest, _ = giface.Get[iface.IQuest](m.GetEntity())
	m.Subscribe(func(iface.EventQuestCompleted) {
		m.recomputeClaimableQuests()
	})
	m.Subscribe(func(iface.EventQuestClaimed) {
		m.recomputeClaimableQuests()
	})
	m.Subscribe(func(iface.EventAchievementUnlocked) {
		m.SetCount(ret.RedDotType_RED_DOT_ACHIEVEMENT, m.Count(ret.RedDotType_RED_DOT_ACHIEVEMENT)+1)
	})
	m.Subscribe(func(ev iface.EventItemChanged) {
		if ev.Delta > 0 {
			m.SetCount(ret.RedDotType_RED_DOT_BAG_NEW, m.Count(ret.RedDotType_RED_DOT_BAG_NEW)+1)
		}
	})
	m.Subscribe(func(iface.EventDailyReset) {
		m.SetCount(ret.RedDotType_RED_DOT_DAILY_REWARD, 1)
	})
}

func (m *RedDot) OnLoad(_ bool) {
	m.recomputeClaimableQuests()
}

func (m *RedDot) recomputeClaimableQuests() {
	if m.quest == nil {
		return
	}
	var claimable int32
	for _, q := range m.quest.List() {
		if q.Completed && !q.Claimed {
			claimable++
		}
	}
	m.SetCount(ret.RedDotType_RED_DOT_QUEST_CLAIMABLE, claimable)
}

func (m *RedDot) SetCount(dotType ret.RedDotType, count int32) {
	if dotType == ret.RedDotType_RED_DOT_UNSPECIFIED {
		return
	}
	if count < 0 {
		count = 0
	}
	if prev := m.counts[dotType]; prev == count {
		return
	}
	if count == 0 {
		delete(m.counts, dotType)
	} else {
		m.counts[dotType] = count
	}
	m.dirty[dotType] = struct{}{}
}

func (m *RedDot) Clear(dotType ret.RedDotType) {
	m.SetCount(dotType, 0)
}

func (m *RedDot) Count(dotType ret.RedDotType) int32 {
	return m.counts[dotType]
}

func (m *RedDot) Snapshot() []*ret.RedDotEntry {
	if len(m.counts) == 0 {
		return nil
	}
	keys := make([]int32, 0, len(m.counts))
	for k := range m.counts {
		keys = append(keys, int32(k))
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	out := make([]*ret.RedDotEntry, 0, len(keys))
	for _, k := range keys {
		dt := ret.RedDotType(k)
		out = append(out, &ret.RedDotEntry{Type: dt, Count: m.counts[dt]})
	}
	return out
}

func (m *RedDot) FlushDirty() *ret.RedDotNotify {
	if len(m.dirty) == 0 {
		return nil
	}
	keys := make([]int32, 0, len(m.dirty))
	for k := range m.dirty {
		keys = append(keys, int32(k))
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	dots := make([]*ret.RedDotEntry, 0, len(keys))
	for _, k := range keys {
		dt := ret.RedDotType(k)
		dots = append(dots, &ret.RedDotEntry{Type: dt, Count: m.counts[dt]})
	}
	clear(m.dirty)
	return &ret.RedDotNotify{Dots: dots}
}

func (m *RedDot) GetRedDots(_ context.Context, _ *iface.ClientCall, _ *ret.GetRedDots_Request) (*ret.GetRedDots_Reply, error) {
	return &ret.GetRedDots_Reply{Dots: m.Snapshot()}, nil
}
