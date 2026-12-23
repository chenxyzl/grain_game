package iface

type IQuest interface {
	IPlayerModule
	Defs() map[string]QuestDef
	List() []QuestProgress
	Accept(questID string) (*QuestProgress, error)
	RecordKill(killEventID string, npcTemplate uint32, dropTemplate uint64) (dropped bool, completedQuests []string)
	ClaimReward(questID string) (rewardGold int64, err error)
}
