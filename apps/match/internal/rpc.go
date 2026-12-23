package match

import (
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func HandleServiceRPC(svc *MatchService, env *pbi.ServiceRPC) *ret.ReplyPack {
	if env == nil || env.Req == nil {
		return &ret.ReplyPack{Code: 400, Msg: "invalid request"}
	}
	reply := &ret.ReplyPack{Sn: env.Req.Sn, RpcId: env.Req.RpcId}
	actor := identity.CharacterID(env.CharacterId)
	if actor <= 0 {
		reply.Code = 403
		reply.Msg = "character not selected"
		return reply
	}
	var out proto.Message
	var err error
	switch ret.Rpc_Id(env.Req.RpcId) {
	case ret.Rpc_EnqueueMatch:
		var req ret.EnqueueMatch_Request
		if proto.Unmarshal(env.Req.Data, &req) != nil || req.Mode == "" || req.MapId == "" {
			reply.Code = 400
			return reply
		}
		var rec *MatchRecord
		rec, err = svc.Enqueue(actor, Mode(req.Mode), req.MapId)
		if err == nil {
			rep := &ret.EnqueueMatch_Reply{}
			if rec != nil {
				rep.MatchId = rec.MatchID
				rep.SceneId = rec.SceneID
				rep.Matched = true
			}
			out = rep
		}
	case ret.Rpc_CancelMatch:
		err = svc.CancelQueue(actor)
		out = &ret.CancelMatch_Reply{}
	case ret.Rpc_SettleMatch:
		var req ret.SettleMatch_Request
		if proto.Unmarshal(env.Req.Data, &req) != nil || req.MatchId == "" {
			reply.Code = 400
			return reply
		}
		var rec *MatchRecord
		rec, err = svc.SettleMatch(req.MatchId, identity.CharacterID(req.WinnerId))
		if err == nil {
			out = &ret.SettleMatch_Reply{Status: string(rec.Status)}
		}
	default:
		reply.Code = 404
		return reply
	}
	if err != nil {
		reply.Code = 409
		reply.Msg = err.Error()
		return reply
	}
	raw, mErr := proto.Marshal(out)
	if mErr != nil {
		reply.Code = 500
		return reply
	}
	reply.Data = raw
	return reply
}
