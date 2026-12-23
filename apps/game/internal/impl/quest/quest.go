package quest

import (
	"sort"

	"github.com/chenxyzl/gsgen/gsmodel"
	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/giface"
)

var _ iface.IQuest = (*Quest)(nil)

// Quest manages quest acceptance, kill deduplication, loot drops, and reward claims directly on *player_model.Character.
// Collaborates with IBag and IWallet via interfaces. Lock-free inside PlayerActor.
type Quest struct {
	iface.BasePlayerModule
	QuestDefs map[string]iface.QuestDef
	bag       iface.IBag
	wallet    iface.IWallet
}

func (m *Quest) OnInit() {
	if m.QuestDefs == nil {
		m.QuestDefs = iface.DefaultQuestDefs()
	}
}

func (m *Quest) OnStarted() {
	m.bag, _ = giface.Get[iface.IBag](m.GetEntity())
	m.wallet, _ = giface.Get[iface.IWallet](m.GetEntity())
}

func (m *Quest) Defs() map[string]iface.QuestDef {
	return m.QuestDefs
}

func (m *Quest) questMap(create bool) *gsmodel.DMap[string, *model.CharQuest] {
	ch := m.GetEntity().Character()
	if ch == nil {
		return nil
	}
	qm := ch.GetQuests()
	if qm == nil && create {
		qm = gsmodel.NewDMap[string, *model.CharQuest]()
		ch.SetQuests(qm)
	}
	return qm
}

func (m *Quest) seenKillsMap(create bool) *gsmodel.DMap[string, bool] {
	ch := m.GetEntity().Character()
	if ch == nil {
		return nil
	}
	sk := ch.GetSeenKills()
	if sk == nil && create {
		sk = gsmodel.NewDMap[string, bool]()
		ch.SetSeenKills(sk)
	}
	return sk
}

func (m *Quest) List() []iface.QuestProgress {
	keys := make([]string, 0, len(m.QuestDefs))
	for id := range m.QuestDefs {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	qm := m.questMap(false)
	out := make([]iface.QuestProgress, 0, len(keys))
	for _, id := range keys {
		qp := iface.QuestProgress{QuestID: id}
		if qm != nil {
			if p := qm.Get(iface.EncodeBsonKey(id)); p != nil {
				qp.Accepted = p.GetAccepted()
				qp.Kills = p.GetKills()
				qp.Completed = p.GetCompleted()
				qp.Claimed = p.GetClaimed()
			}
		}
		out = append(out, qp)
	}
	return out
}

func (m *Quest) Accept(questID string) (*iface.QuestProgress, error) {
	if _, ok := m.QuestDefs[questID]; !ok {
		return nil, iface.ErrQuestNotFound
	}
	key := iface.EncodeBsonKey(questID)
	qm := m.questMap(true)
	if cur := qm.Get(key); cur != nil {
		return &iface.QuestProgress{
			QuestID:   cur.GetQuestId(),
			Accepted:  cur.GetAccepted(),
			Kills:     cur.GetKills(),
			Completed: cur.GetCompleted(),
			Claimed:   cur.GetClaimed(),
		}, nil
	}
	cq := new(model.CharQuest)
	cq.SetQuestId(questID)
	cq.SetAccepted(true)
	qm.Set(key, cq)
	return &iface.QuestProgress{QuestID: questID, Accepted: true}, nil
}

func (m *Quest) RecordKill(killEventID string, npcTemplate uint32, dropTemplate uint64) (dropped bool, completedQuests []string) {
	if killEventID == "" {
		return false, nil
	}
	killKey := iface.EncodeBsonKey(killEventID)
	if sk := m.seenKillsMap(false); sk != nil && sk.Get(killKey) {
		return false, nil
	}
	m.seenKillsMap(true).Set(killKey, true)

	if dropTemplate > 0 && m.bag != nil {
		if err := m.bag.AddItem(iface.BagItem{UID: "drop:" + killEventID, TemplateID: dropTemplate, Count: 1}); err == nil {
			dropped = true
		}
	}
	qm := m.questMap(false)
	if qm == nil {
		return dropped, nil
	}
	qm.Range(func(_ string, p *model.CharQuest) bool {
		if p == nil || !p.GetAccepted() || p.GetCompleted() {
			return true
		}
		def, ok := m.QuestDefs[p.GetQuestId()]
		if !ok || def.TargetNPCTemplate != npcTemplate {
			return true
		}
		nextKills := p.GetKills() + 1
		if nextKills >= def.RequiredKills {
			p.SetKills(def.RequiredKills)
			p.SetCompleted(true)
			completedQuests = append(completedQuests, p.GetQuestId())
		} else {
			p.SetKills(nextKills)
		}
		return true
	})
	return dropped, completedQuests
}

func (m *Quest) ClaimReward(questID string) (int64, error) {
	def, ok := m.QuestDefs[questID]
	if !ok {
		return 0, iface.ErrQuestNotFound
	}
	qm := m.questMap(false)
	if qm == nil {
		return 0, iface.ErrQuestNotAccepted
	}
	p := qm.Get(iface.EncodeBsonKey(questID))
	if p == nil || !p.GetAccepted() {
		return 0, iface.ErrQuestNotAccepted
	}
	if !p.GetCompleted() {
		return 0, iface.ErrQuestNotCompleted
	}
	if p.GetClaimed() {
		return 0, iface.ErrQuestAlreadyClaimed
	}
	if def.RewardItemTemplate > 0 && m.bag != nil {
		cnt := def.RewardItemCount
		if cnt <= 0 {
			cnt = 1
		}
		if err := m.bag.AddItem(iface.BagItem{UID: "quest:" + questID, TemplateID: def.RewardItemTemplate, Count: cnt}); err != nil {
			return 0, err
		}
	}
	p.SetClaimed(true)
	if def.RewardGold > 0 && m.wallet != nil {
		_, _ = m.wallet.Credit("quest_gold:"+questID, iface.CurrencyGold, def.RewardGold)
	}
	return def.RewardGold, nil
}
