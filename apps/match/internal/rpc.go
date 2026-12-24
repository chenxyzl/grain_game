package match

import (
	"context"

	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/rpcx"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

type matchRPC struct{ svc *MatchService }

var _ rpcx.MatchServiceServer[rpcx.ServiceCall] = matchRPC{}

// NewRPCDispatcher builds the strongly-typed external RPC dispatcher owned by the MatchActor.
func NewRPCDispatcher(svc *MatchService) *rpcx.Dispatcher[rpcx.ServiceCall] {
	d := rpcx.NewDispatcher[rpcx.ServiceCall]()
	rpcx.BindMatchService(d, matchRPC{svc: svc})
	return d
}

// DispatchServiceRPC dispatches a verified Gate ServiceRPC envelope through d.
func DispatchServiceRPC(d *rpcx.Dispatcher[rpcx.ServiceCall], env *pbi.ServiceRPC) *ret.ReplyPack {
	return rpcx.DispatchServiceRPC(context.Background(), d, env, nil)
}

func (m matchRPC) EnqueueMatch(_ context.Context, call rpcx.ServiceCall, req *ret.EnqueueMatch_Request) (*ret.EnqueueMatch_Reply, error) {
	if req.Mode == "" || req.MapId == "" {
		return nil, rpcx.BadRequest("mode and map_id required")
	}
	rec, err := m.svc.Enqueue(call.CharacterID, Mode(req.Mode), req.MapId)
	if err != nil {
		return nil, err
	}
	rep := &ret.EnqueueMatch_Reply{}
	if rec != nil {
		rep.MatchId = rec.MatchID
		rep.SceneId = rec.SceneID
		rep.Matched = true
	}
	return rep, nil
}

func (m matchRPC) CancelMatch(_ context.Context, call rpcx.ServiceCall, _ *ret.CancelMatch_Request) (*ret.CancelMatch_Reply, error) {
	if err := m.svc.CancelQueue(call.CharacterID); err != nil {
		return nil, err
	}
	return &ret.CancelMatch_Reply{}, nil
}

func (m matchRPC) SettleMatch(_ context.Context, _ rpcx.ServiceCall, req *ret.SettleMatch_Request) (*ret.SettleMatch_Reply, error) {
	if req.MatchId == "" {
		return nil, rpcx.BadRequest("match_id required")
	}
	rec, err := m.svc.SettleMatch(req.MatchId, identity.CharacterID(req.WinnerId))
	if err != nil {
		return nil, err
	}
	return &ret.SettleMatch_Reply{Status: string(rec.Status)}, nil
}
