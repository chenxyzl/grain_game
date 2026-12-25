package iface

import (
	"time"

	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/identity"
)

// Domain event name constants (single source of truth; no magic strings in modules).
const (
	EventNameLogin               = "player.login"
	EventNameDailyReset          = "player.daily_reset"
	EventNameWeeklyReset         = "player.weekly_reset"
	EventNameItemChanged         = "player.item_changed"
	EventNameCurrencyChanged     = "player.currency_changed"
	EventNameEquipChanged        = "player.equip_changed"
	EventNameMountChanged        = "player.mount_changed"
	EventNameMonsterKilled       = "player.monster_killed"
	EventNameQuestCompleted      = "player.quest_completed"
	EventNameQuestClaimed        = "player.quest_claimed"
	EventNameAchievementUnlocked = "player.achievement_unlocked"
)

// Compile-time checks guaranteeing all domain events satisfy giface.Event.
var (
	_ giface.Event = EventLogin{}
	_ giface.Event = EventDailyReset{}
	_ giface.Event = EventWeeklyReset{}
	_ giface.Event = EventItemChanged{}
	_ giface.Event = EventCurrencyChanged{}
	_ giface.Event = EventEquipChanged{}
	_ giface.Event = EventMountChanged{}
	_ giface.Event = EventMonsterKilled{}
	_ giface.Event = EventQuestCompleted{}
	_ giface.Event = EventQuestClaimed{}
	_ giface.Event = EventAchievementUnlocked{}
)

// EventLogin is emitted once a formal character finishes loading and enters the world in PlayerPrepare.
type EventLogin struct {
	CharID    identity.CharacterID
	AccountID identity.AccountID
	ServerID  string
	IsNew     bool
	At        time.Time
}

func (EventLogin) EventName() string { return EventNameLogin }

// EventDailyReset is emitted when a character crosses a game logic day boundary (reserved for I02).
type EventDailyReset struct {
	CharID  identity.CharacterID
	PrevDay int32
	CurDay  int32
	At      time.Time
}

func (EventDailyReset) EventName() string { return EventNameDailyReset }

// EventWeeklyReset is emitted when a character crosses a game logic week boundary (reserved for I02).
type EventWeeklyReset struct {
	CharID   identity.CharacterID
	PrevWeek int32
	CurWeek  int32
	At       time.Time
}

func (EventWeeklyReset) EventName() string { return EventNameWeeklyReset }

// EventItemChanged is emitted whenever Bag adds or removes items.
type EventItemChanged struct {
	Action     string
	TxID       string
	ItemUID    identity.ItemUID
	TemplateID uint64
	Delta      int32
	Before     int32
	After      int32
}

func (EventItemChanged) EventName() string { return EventNameItemChanged }

// EventCurrencyChanged is emitted whenever Wallet credits or debits currency.
type EventCurrencyChanged struct {
	TxID     string
	Currency CurrencyType
	Delta    int64
	Before   int64
	After    int64
}

func (EventCurrencyChanged) EventName() string { return EventNameCurrencyChanged }

// EventEquipChanged is emitted whenever an equipment slot is equipped, unequipped, or revoked.
type EventEquipChanged struct {
	Slot       EquipSlot
	ItemUID    identity.ItemUID
	TemplateID uint64
	Equipped   bool
	At         time.Time
}

func (EventEquipChanged) EventName() string { return EventNameEquipChanged }

// EventMountChanged is emitted whenever the character mounts or dismounts.
type EventMountChanged struct {
	MountID uint32
	Mounted bool
}

func (EventMountChanged) EventName() string { return EventNameMountChanged }

// EventMonsterKilled is emitted when the character kills a hostile NPC in combat.
type EventMonsterKilled struct {
	KillEventID  string
	TargetID     uint64
	NPCTemplate  uint32
	DropTemplate uint64
	At           time.Time
}

func (EventMonsterKilled) EventName() string { return EventNameMonsterKilled }

// EventQuestCompleted is emitted when a quest transitions to completed state.
type EventQuestCompleted struct {
	QuestID string
}

func (EventQuestCompleted) EventName() string { return EventNameQuestCompleted }

// EventQuestClaimed is emitted when a quest reward is successfully claimed.
type EventQuestClaimed struct {
	QuestID            string
	RewardGold         int64
	RewardItemTemplate uint64
	RewardItemCount    int32
}

func (EventQuestClaimed) EventName() string { return EventNameQuestClaimed }

// EventAchievementUnlocked is emitted when a character unlocks an achievement for the first time.
type EventAchievementUnlocked struct {
	AchievementID string
	RewardGold    int64
	At            time.Time
}

func (EventAchievementUnlocked) EventName() string { return EventNameAchievementUnlocked }
