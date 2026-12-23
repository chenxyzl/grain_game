package internal

import (
	"encoding/json"
	"errors"
	"sync"
)

var (
	ErrQuestNotFound       = errors.New("quest not defined")
	ErrQuestNotAccepted    = errors.New("quest not accepted")
	ErrQuestNotCompleted   = errors.New("quest objective not completed")
	ErrQuestAlreadyClaimed = errors.New("quest reward already claimed")
)

type QuestDef struct {
	QuestID            string
	Title              string
	TargetNPCTemplate  uint32
	RequiredKills      int32
	RewardGold         int64
	RewardItemTemplate uint64
	RewardItemCount    int32
}

type QuestProgress struct {
	QuestID   string `json:"questId"`
	Accepted  bool   `json:"accepted"`
	Kills     int32  `json:"kills"`
	Completed bool   `json:"completed"`
	Claimed   bool   `json:"claimed"`
}

type QuestLogSnapshot struct {
	Quests    map[string]QuestProgress `json:"quests"`
	SeenKills []string                 `json:"seenKills"`
}

// QuestLog tracks quest acceptance, idempotent kill/drop credit, reward claims, and persistence.
type QuestLog struct {
	mu        sync.Mutex
	defs      map[string]QuestDef
	progress  map[string]*QuestProgress
	seenKills map[string]bool
}

func NewQuestLog(defs map[string]QuestDef) *QuestLog {
	return &QuestLog{
		defs:      defs,
		progress:  make(map[string]*QuestProgress),
		seenKills: make(map[string]bool),
	}
}

func (q *QuestLog) Accept(questID string) (*QuestProgress, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, ok := q.defs[questID]; !ok {
		return nil, ErrQuestNotFound
	}
	if cur, ok := q.progress[questID]; ok {
		cp := *cur
		return &cp, nil
	}
	p := &QuestProgress{QuestID: questID, Accepted: true}
	q.progress[questID] = p
	cp := *p
	return &cp, nil
}

// RecordKill applies a kill event idempotently by killEventID, awarding loot drops and quest progress once.
func (q *QuestLog) RecordKill(killEventID string, npcTemplate uint32, dropTemplate uint64, inv *InventoryState) (dropped bool, completedQuests []string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if killEventID == "" || q.seenKills[killEventID] {
		return false, nil
	}
	q.seenKills[killEventID] = true

	if dropTemplate > 0 && inv != nil {
		if err := inv.AddItem(BagItem{UID: "drop:" + killEventID, TemplateID: dropTemplate, Count: 1}); err == nil {
			dropped = true
		}
	}
	for id, p := range q.progress {
		if !p.Accepted || p.Completed {
			continue
		}
		def := q.defs[id]
		if def.TargetNPCTemplate != npcTemplate {
			continue
		}
		p.Kills++
		if p.Kills >= def.RequiredKills {
			p.Kills = def.RequiredKills
			p.Completed = true
			completedQuests = append(completedQuests, id)
		}
	}
	return dropped, completedQuests
}

// ClaimReward atomically marks a completed quest claimed and grants gold + item reward exactly once.
func (q *QuestLog) ClaimReward(questID string, inv *InventoryState, grantGold func(int64)) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	def, ok := q.defs[questID]
	if !ok {
		return ErrQuestNotFound
	}
	p, ok := q.progress[questID]
	if !ok || !p.Accepted {
		return ErrQuestNotAccepted
	}
	if !p.Completed {
		return ErrQuestNotCompleted
	}
	if p.Claimed {
		return ErrQuestAlreadyClaimed
	}
	if def.RewardItemTemplate > 0 && inv != nil {
		cnt := def.RewardItemCount
		if cnt <= 0 {
			cnt = 1
		}
		if err := inv.AddItem(BagItem{UID: "quest:" + questID, TemplateID: def.RewardItemTemplate, Count: cnt}); err != nil {
			return err
		}
	}
	p.Claimed = true
	if def.RewardGold > 0 && grantGold != nil {
		grantGold(def.RewardGold)
	}
	return nil
}

func (q *QuestLog) MarshalSnapshot() ([]byte, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	snap := QuestLogSnapshot{
		Quests:    make(map[string]QuestProgress, len(q.progress)),
		SeenKills: make([]string, 0, len(q.seenKills)),
	}
	for id, p := range q.progress {
		snap.Quests[id] = *p
	}
	for k := range q.seenKills {
		snap.SeenKills = append(snap.SeenKills, k)
	}
	return json.Marshal(snap)
}

func (q *QuestLog) UnmarshalSnapshot(raw []byte) error {
	var snap QuestLogSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return err
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.progress = make(map[string]*QuestProgress, len(snap.Quests))
	for id, p := range snap.Quests {
		cp := p
		q.progress[id] = &cp
	}
	q.seenKills = make(map[string]bool, len(snap.SeenKills))
	for _, k := range snap.SeenKills {
		q.seenKills[k] = true
	}
	return nil
}

// ExportState returns a thread-safe snapshot of quest progress and seen kill event IDs.
func (q *QuestLog) ExportState() (map[string]QuestProgress, map[string]bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	prog := make(map[string]QuestProgress, len(q.progress))
	for id, p := range q.progress {
		if p != nil {
			prog[id] = *p
		}
	}
	kills := make(map[string]bool, len(q.seenKills))
	for k, v := range q.seenKills {
		if v {
			kills[k] = true
		}
	}
	return prog, kills
}

// RestoreState restores quest progress and seen kill event IDs from persistence.
func (q *QuestLog) RestoreState(progress map[string]QuestProgress, seenKills map[string]bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.progress = make(map[string]*QuestProgress, len(progress))
	for id, p := range progress {
		cp := p
		q.progress[id] = &cp
	}
	q.seenKills = make(map[string]bool, len(seenKills))
	for k, v := range seenKills {
		if v {
			q.seenKills[k] = true
		}
	}
}
