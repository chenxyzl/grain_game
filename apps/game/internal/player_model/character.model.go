package player_model

import "github.com/chenxyzl/gsgen/gsmodel"

type CharItem struct {
	gsmodel.DirtyModel `bson:"-"`
	uid                int64                  `bson:"uid"`
	templateId         uint64                 `bson:"templateId"`
	count              int32                  `bson:"count"`
	bagType            int32                  `bson:"bagType,omitempty"`
	bound              bool                   `bson:"bound,omitempty"`
	locked             bool                   `bson:"locked,omitempty"`
	expireAt           int64                  `bson:"expireAt,omitempty"`
	obtainTime         int64                  `bson:"obtainTime,omitempty"`
	enhanceLevel       int32                  `bson:"enhanceLevel,omitempty"`
	enhanceBlessing    int32                  `bson:"enhanceBlessing,omitempty"`
	affixEffects       *gsmodel.DList[string] `bson:"affixEffects,omitempty"`
}

type CharQuest struct {
	gsmodel.DirtyModel `bson:"-"`
	questId            string `bson:"questId"`
	accepted           bool   `bson:"accepted"`
	kills              int32  `bson:"kills"`
	completed          bool   `bson:"completed"`
	claimed            bool   `bson:"claimed"`
}

// CharBase holds basic identity, faction, persisted spatial location, and periodic reset watermarks owned by the Base module.
type CharBase struct {
	gsmodel.DirtyModel  `bson:"-"`
	name                string `bson:"name"`
	nameLower           string `bson:"nameLower,omitempty"`
	faction             uint32 `bson:"faction,omitempty"`
	mapId               string `bson:"mapId,omitempty"`
	sceneId             string `bson:"sceneId,omitempty"`
	posX                int32  `bson:"posX"`
	posY                int32  `bson:"posY"`
	lastDailyResetDay   int32  `bson:"lastDailyResetDay,omitempty"`
	lastWeeklyResetWeek int32  `bson:"lastWeeklyResetWeek,omitempty"`
}

// CharBag holds bag item slots, per-bag capacities, persistent item cooldowns,
// and grant idempotency records owned by the Bag module.
type CharBag struct {
	gsmodel.DirtyModel `bson:"-"`
	items              *gsmodel.DMap[int64, *CharItem] `bson:"items,omitempty"`
	capacities         *gsmodel.DMap[int32, int32]     `bson:"capacities,omitempty"`
	cooldowns          *gsmodel.DMap[string, int64]    `bson:"cooldowns,omitempty"`
	seenGrantTx        *gsmodel.DMap[string, bool]     `bson:"seenGrantTx,omitempty"`
}

// CharEquip holds equipped item slots owned by the Equip module.
type CharEquip struct {
	gsmodel.DirtyModel `bson:"-"`
	slots              *gsmodel.DMap[string, *CharItem] `bson:"slots,omitempty"`
}

// CharWallet holds multi-currency balances and idempotency ledger owned by the Wallet module.
type CharWallet struct {
	gsmodel.DirtyModel `bson:"-"`
	gold               int64                       `bson:"gold,omitempty"`
	gems               int64                       `bson:"gems,omitempty"`
	seenTx             *gsmodel.DMap[string, bool] `bson:"seenTx,omitempty"`
}

// CharQuests holds quest progress and kill deduplication owned by the Quest module.
type CharQuests struct {
	gsmodel.DirtyModel `bson:"-"`
	quests             *gsmodel.DMap[string, *CharQuest] `bson:"quests,omitempty"`
	seenKills          *gsmodel.DMap[string, bool]       `bson:"seenKills,omitempty"`
}

// CharMounts holds unlocked mounts and active mount state owned by the Mount module.
type CharMounts struct {
	gsmodel.DirtyModel `bson:"-"`
	activeMount        uint32                      `bson:"activeMount,omitempty"`
	owned              *gsmodel.DMap[uint32, bool] `bson:"owned,omitempty"`
}

// CharAchievements holds unlocked achievement timestamps owned by the Achievement module.
type CharAchievements struct {
	gsmodel.DirtyModel `bson:"-"`
	unlocked           *gsmodel.DMap[string, int64] `bson:"unlocked,omitempty"`
}

// CharSkillChain holds a player-customized skill chain combo sequence for a single slot.
type CharSkillChain struct {
	gsmodel.DirtyModel `bson:"-"`
	slot               uint32                 `bson:"slot"`
	skillIds           *gsmodel.DList[uint32] `bson:"skillIds,omitempty"`
}

// CharSkills holds learned skills, active talent effect IDs, custom skill chains,
// and persistent long cooldown timestamps owned by the Skill module.
type CharSkills struct {
	gsmodel.DirtyModel `bson:"-"`
	learned            *gsmodel.DMap[uint32, uint32]          `bson:"learned,omitempty"`
	talents            *gsmodel.DMap[string, bool]            `bson:"talents,omitempty"`
	chains             *gsmodel.DMap[uint32, *CharSkillChain] `bson:"chains,omitempty"`
	longCooldowns      *gsmodel.DMap[uint32, int64]           `bson:"longCooldowns,omitempty"`
}

// CharMartialAcupoints holds selected acupoint IDs keyed by tier (1..6) for a single martial art.
type CharMartialAcupoints struct {
	gsmodel.DirtyModel `bson:"-"`
	tiers              *gsmodel.DMap[int32, string] `bson:"tiers,omitempty"`
}

// CharAcupointPreset stores a named acupoint build preset for quick out-of-combat switching.
type CharAcupointPreset struct {
	gsmodel.DirtyModel `bson:"-"`
	name               string                       `bson:"name"`
	martialId          string                       `bson:"martialId"`
	tiers              *gsmodel.DMap[int32, string] `bson:"tiers,omitempty"`
}

// CharSect holds primary sect affiliation, dual-weapon martial loadout, unlocked martials,
// per-martial acupoint selections, acupoint presets, and daily sect quest progress owned by ISect.
type CharSect struct {
	gsmodel.DirtyModel `bson:"-"`
	sectId             string                                    `bson:"sectId,omitempty"`
	reputation         int64                                     `bson:"reputation,omitempty"`
	primaryMartialId   string                                    `bson:"primaryMartialId,omitempty"`
	secondaryMartialId string                                    `bson:"secondaryMartialId,omitempty"`
	activeSlot         uint32                                    `bson:"activeSlot,omitempty"`
	unlockedMartials   *gsmodel.DMap[string, bool]               `bson:"unlockedMartials,omitempty"`
	acupoints          *gsmodel.DMap[string, *CharMartialAcupoints] `bson:"acupoints,omitempty"`
	presets            *gsmodel.DMap[string, *CharAcupointPreset]   `bson:"presets,omitempty"`
	dailyQuestId       string                                    `bson:"dailyQuestId,omitempty"`
	dailyProgress      int32                                     `bson:"dailyProgress,omitempty"`
	dailyClaimed       bool                                      `bson:"dailyClaimed,omitempty"`
	dailyResetDay      int32                                     `bson:"dailyResetDay,omitempty"`
}

// CharRaidClear records a single raid's weekly clear & reward claim status.
type CharRaidClear struct {
	gsmodel.DirtyModel `bson:"-"`
	raidId             string `bson:"raidId"`
	cleared            bool   `bson:"cleared"`
	rewardClaimed      bool   `bson:"rewardClaimed"`
	clearedAtUnix      int64  `bson:"clearedAtUnix,omitempty"`
	clearCount         int32  `bson:"clearCount,omitempty"`
}

// CharRaidProgress holds weekly raid lockout & clear records owned by IRaid (IWeeklyResettable).
type CharRaidProgress struct {
	gsmodel.DirtyModel `bson:"-"`
	weeklyClears       *gsmodel.DMap[string, *CharRaidClear] `bson:"weeklyClears,omitempty"`
	weeklyResetWeek    int32                                 `bson:"weeklyResetWeek,omitempty"`
	totalClears        int32                                 `bson:"totalClears,omitempty"`
	activeInstanceId   string                                `bson:"activeInstanceId,omitempty"`
	activeRaidId       string                                `bson:"activeRaidId,omitempty"`
}

// Character is the single-document MongoDB root aggregate for a formal character.
// Top-level fields keep indexed metadata and optimistic locking; module business state
// lives in dedicated nested sub-models bound automatically to each BasePlayerModule[M].
type Character struct {
	gsmodel.DirtyModel `bson:"-"`
	id                 int64             `bson:"_id"`
	owner              int64             `bson:"accountId"`
	schema             int               `bson:"schemaVersion"`
	serverId           string            `bson:"serverId,omitempty"`
	requestId          string            `bson:"requestId,omitempty"`
	saveVersion        int64             `bson:"saveVersion"`
	createdAt          int64             `bson:"createdAt,omitempty"`
	deleted             bool              `bson:"deleted,omitempty"`
	deletedAt           int64             `bson:"deletedAt,omitempty"`
	starterInit         bool              `bson:"starterInit,omitempty"`
	transferring        bool              `bson:"transferring,omitempty"`
	transferId          string            `bson:"transferId,omitempty"`
	lastTransferAt      int64             `bson:"lastTransferAt,omitempty"`
	lastRankRewardCycle string            `bson:"lastRankRewardCycle,omitempty"`
	seasonScore         int64             `bson:"seasonScore,omitempty"`
	base                *CharBase         `bson:"base,omitempty"`
	bag                *CharBag          `bson:"bag,omitempty"`
	equip              *CharEquip        `bson:"equip,omitempty"`
	wallet             *CharWallet       `bson:"wallet,omitempty"`
	quests             *CharQuests       `bson:"quests,omitempty"`
	mounts             *CharMounts       `bson:"mounts,omitempty"`
	achievements       *CharAchievements `bson:"achievements,omitempty"`
	skills             *CharSkills       `bson:"skills,omitempty"`
	sect               *CharSect         `bson:"sect,omitempty"`
	raid               *CharRaidProgress `bson:"raid,omitempty"`
}
