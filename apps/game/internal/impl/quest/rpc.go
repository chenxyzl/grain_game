package quest

import (
	"context"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/rpcx"
	"grain_game/proto/gen/ret"
)

var _ rpcx.QuestServiceServer[*iface.ClientCall] = (*Quest)(nil)

func (m *Quest) ListQuests(_ context.Context, _ *iface.ClientCall, _ *ret.ListQuests_Request) (*ret.ListQuests_Reply, error) {
	rep := &ret.ListQuests_Reply{}
	defs := m.Defs()
	for _, qp := range m.List() {
		def := defs[qp.QuestID]
		rep.Quests = append(rep.Quests, &ret.QuestView{
			QuestId:       qp.QuestID,
			Title:         def.Title,
			RequiredKills: def.RequiredKills,
			Accepted:      qp.Accepted,
			Kills:         qp.Kills,
			Completed:     qp.Completed,
			Claimed:       qp.Claimed,
		})
	}
	return rep, nil
}

func (m *Quest) AcceptQuest(_ context.Context, _ *iface.ClientCall, req *ret.AcceptQuest_Request) (*ret.AcceptQuest_Reply, error) {
	if req.QuestId == "" {
		return nil, rpcx.BadRequest("quest_id required")
	}
	qp, err := m.Accept(req.QuestId)
	if err != nil {
		return nil, err
	}
	def := m.Defs()[req.QuestId]
	return &ret.AcceptQuest_Reply{
		Quest: &ret.QuestView{
			QuestId:       qp.QuestID,
			Title:         def.Title,
			Accepted:      qp.Accepted,
			Kills:         qp.Kills,
			RequiredKills: def.RequiredKills,
			Completed:     qp.Completed,
			Claimed:       qp.Claimed,
		},
	}, nil
}

func (m *Quest) ClaimQuestReward(_ context.Context, _ *iface.ClientCall, req *ret.ClaimQuestReward_Request) (*ret.ClaimQuestReward_Reply, error) {
	if req.QuestId == "" {
		return nil, rpcx.BadRequest("quest_id required")
	}
	gold, err := m.ClaimReward(req.QuestId)
	if err != nil {
		return nil, err
	}
	return &ret.ClaimQuestReward_Reply{QuestId: req.QuestId, RewardGold: gold}, nil
}
