package iface

import (
	"context"

	"grain_game/apps/shared/errcode"
	"grain_game/proto/gen/ret"
)

// P6 M04 帮会战与阵营据点攻防战命名常量（严禁魔法字面量）。
const (
	TxPrefixBattlefieldReward = "bf_reward:"
	BattleModeGuildWar        = "guild_war"
	BattleModeFactionSiege    = "faction_siege"
	DefaultBattlePrefix       = "bf_public_"
)

var (
	ErrBattlefieldNotFound        = errcode.ErrBattlefieldNotFound
	ErrBattlefieldFull            = errcode.ErrBattlefieldFull
	ErrBattlefieldAlreadyFinished = errcode.ErrBattlefieldAlreadyFinished
	ErrBattlefieldNotInMatch      = errcode.ErrBattlefieldNotInMatch
	ErrBattlefieldInvalidFaction  = errcode.ErrBattlefieldInvalidFaction
	ErrBattlefieldBlockedByGate   = errcode.ErrBattlefieldBlockedByGate
	ErrBattlefieldUnavailable     = errcode.ErrBattlefieldUnavailable
	ErrBattlefieldModeNotFound    = errcode.ErrBattlefieldModeNotFound
)

// BattlefieldJoinResult 封装加入 World BattlefieldActor 的权威出生点与态势快照。
type BattlefieldJoinResult struct {
	State  *ret.BattlefieldStateView
	SpawnX int32
	SpawnY int32
}

// BattlefieldMoveResult 封装战场内权威移动（含穿人破阵状态）结果。
type BattlefieldMoveResult struct {
	Moved         bool
	PhasedThrough bool
	X             int32
	Y             int32
	State         *ret.BattlefieldStateView
}

// BattlefieldProxy 封装 PlayerActor 到 World BattlefieldActor 的无状态跨服转发边界。
type BattlefieldProxy interface {
	JoinBattlefield(ctx context.Context, battleID, modeID, guildID string) (*BattlefieldJoinResult, error)
	LeaveBattlefield(ctx context.Context, battleID string) error
	GetBattlefieldState(ctx context.Context, battleID string) (*ret.BattlefieldStateView, error)
	MoveUnit(ctx context.Context, battleID string, targetX, targetY int32, usePhaseStep bool) (*BattlefieldMoveResult, error)
}

// IBattlefield 归属 PlayerActor 独占的无锁战场会话与结算奖励模块（纯内存 BasePlayerModule[NoModel]），
// 其外部 BattlefieldService RPC 由实现包经 rpcx.BindAuto 自动注册至 PlayerActor.ClientDispatcher。
type IBattlefield interface {
	IPlayerModule
	ActiveBattleID() string
	OnBattlefieldSettled(battleID string, won bool, rewardGold, seasonScoreDelta, guildHonor int64) (rewarded bool)
}
