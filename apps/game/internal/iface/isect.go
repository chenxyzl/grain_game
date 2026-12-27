package iface

import (
	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/errcode"
)

// 门派、双武器心法与奇穴配置常量（零魔法值）。
const (
	DefaultSectID           = "sect_wuming"
	DefaultPrimaryMartialID = "ma_wuming_sword"
	MaxAcupointPresets      = 6
	MaxPresetNameLen        = 32
	TxPrefixSectDailyGold   = "sect_daily:"
)

var (
	ErrSectNotFound                 = errcode.ErrSectNotFound
	ErrMartialNotFound              = errcode.ErrMartialNotFound
	ErrMartialNotUnlocked           = errcode.ErrMartialNotUnlocked
	ErrPrimaryMustMatchSect         = errcode.ErrPrimaryMustMatchSect
	ErrDuplicateDualMartial         = errcode.ErrDuplicateDualMartial
	ErrAcupointNotFound             = errcode.ErrAcupointNotFound
	ErrAcupointTierMismatch         = errcode.ErrAcupointTierMismatch
	ErrAcupointMartialMismatch      = errcode.ErrAcupointMartialMismatch
	ErrAcupointPresetNotFound       = errcode.ErrAcupointPresetNotFound
	ErrAcupointPresetLimit          = errcode.ErrAcupointPresetLimit
	ErrInvalidPresetName            = errcode.ErrInvalidPresetName
	ErrSectDailyNotCompleted        = errcode.ErrSectDailyNotCompleted
	ErrSectDailyAlreadyClaimed      = errcode.ErrSectDailyAlreadyClaimed
	ErrCannotChangeAcupointInCombat = errcode.ErrCannotChangeAcupointInCombat
)

// SectDailySnapshot 是门派日常任务的不可变值快照。
type SectDailySnapshot struct {
	QuestID     string
	Title       string
	Progress    int32
	TargetCount int32
	Completed   bool
	Claimed     bool
	RewardGold  int64
	RewardRep   int64
}

// AcupointPresetSnapshot 是奇穴预设方案的不可变值快照。
type AcupointPresetSnapshot struct {
	PresetName string
	MartialID  string
	Tiers      map[int32]string
}

// SectProfileSnapshot 是角色门派归属、双武器心法、奇穴构筑与门派日常的不可变值快照（禁止泄漏可变模型指针）。
type SectProfileSnapshot struct {
	SectID             string
	SectName           string
	Reputation         int64
	PrimaryMartialID   string
	SecondaryMartialID string
	ActiveSlot         uint32
	UnlockedMartials   []string
	Acupoints          map[string]map[int32]string // martialID -> tier -> acupointID
	Presets            []AcupointPresetSnapshot
	Daily              SectDailySnapshot
}

// ISect 归属 PlayerActor 独占的无锁门派与双武器心法奇穴模块（自动绑定 *player_model.CharSect），
// 其外部 SectService RPC 由实现包通过 rpcx.BindAuto 自动注册至 PlayerActor.ClientDispatcher。
type ISect interface {
	IPlayerModule
	IDailyResettable
	EnsureDefaultSect()
	SyncActiveSlot(slot uint32)
	BuildCombatLoadout() combat.WeaponLoadout
	ProfileSnapshot() SectProfileSnapshot
}
