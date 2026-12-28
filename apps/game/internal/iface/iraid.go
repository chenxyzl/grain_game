package iface

import (
	"context"

	"grain_game/apps/shared/errcode"
	"grain_game/proto/gen/ret"
)

const (
	TxPrefixRaidWeeklyGold = "raid_weekly_gold:"
	TxPrefixRaidWeeklyItem = "raid_weekly_item:"
)

var (
	ErrRaidNotFound             = errcode.ErrRaidNotFound
	ErrRaidInstanceNotFound     = errcode.ErrRaidInstanceNotFound
	ErrRaidFull                 = errcode.ErrRaidFull
	ErrRaidNotInInstance        = errcode.ErrRaidNotInInstance
	ErrRaidMechanismNotFound    = errcode.ErrRaidMechanismNotFound
	ErrRaidMechanismOnCooldown  = errcode.ErrRaidMechanismOnCooldown
	ErrRaidNotCleared           = errcode.ErrRaidNotCleared
	ErrRaidRewardAlreadyClaimed = errcode.ErrRaidRewardAlreadyClaimed
	ErrRaidServiceUnavailable   = errcode.ErrRaidServiceUnavailable
)

// RaidClearSnapshot 是单个团本本周通关与领奖状态的不可变值快照。
type RaidClearSnapshot struct {
	RaidID        string
	Cleared       bool
	RewardClaimed bool
	ClearedAtUnix int64
	ClearCount    int32
}

// RaidProgressSnapshot 是角色周常团本进度的不可变值快照（禁止泄漏可变模型指针）。
type RaidProgressSnapshot struct {
	WeeklyResetWeek  int32
	TotalClears      int32
	ActiveInstanceID string
	ActiveRaidID     string
	WeeklyClears     []RaidClearSnapshot
}

// RaidMechanismInteractReply 封装 World RaidActor 场景机关交互返回。
type RaidMechanismInteractReply struct {
	Healed           int32
	BossShieldBroken int32
	BossPoiseDamaged int32
	Instance         *ret.RaidInstanceView
}

// RaidProxy 封装 PlayerActor 到 World RaidActor 的无状态 RPC 转发边界。
type RaidProxy interface {
	CreateRaid(ctx context.Context, instanceID, raidID string) (*ret.RaidInstanceView, error)
	JoinRaid(ctx context.Context, instanceID, raidID string) (*ret.RaidInstanceView, error)
	LeaveRaid(ctx context.Context, instanceID string) error
	GetRaidState(ctx context.Context, instanceID string) (*ret.RaidInstanceView, error)
	InteractMechanism(ctx context.Context, instanceID, mechanismID string) (*RaidMechanismInteractReply, error)
}

// IRaid 归属 PlayerActor 独占的无锁团本进度与周常 CD 模块（自动绑定 *player_model.CharRaidProgress），
// 其外部 RaidService RPC 由实现包通过 rpcx.BindAuto 自动注册至 PlayerActor.ClientDispatcher。
type IRaid interface {
	IPlayerModule
	IWeeklyResettable
	RecordBossClear(raidID string, nowUnix int64)
	ActiveInstance() (instanceID, raidID string)
	ProgressSnapshot() RaidProgressSnapshot
}
