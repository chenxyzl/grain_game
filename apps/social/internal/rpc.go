package social

import (
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

// HandleServiceRPC dispatches verified Social RPCs from Gate to SocialService.
func HandleServiceRPC(svc *SocialService, env *pbi.ServiceRPC) *ret.ReplyPack {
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
	if env.GateId != "" {
		svc.BindOnline(actor, env.GateId)
	}
	var out proto.Message
	var err error

	switch ret.Rpc_Id(env.Req.RpcId) {
	case ret.Rpc_AddFriend:
		var req ret.FriendOp_Request
		if proto.Unmarshal(env.Req.Data, &req) != nil || req.TargetId <= 0 {
			reply.Code = 400
			return reply
		}
		err = svc.AddFriend(actor, identity.CharacterID(req.TargetId))
		out = &ret.FriendOp_Reply{}

	case ret.Rpc_RemoveFriend:
		var req ret.FriendOp_Request
		if proto.Unmarshal(env.Req.Data, &req) != nil || req.TargetId <= 0 {
			reply.Code = 400
			return reply
		}
		svc.RemoveFriend(actor, identity.CharacterID(req.TargetId))
		out = &ret.FriendOp_Reply{}

	case ret.Rpc_SendChat:
		var req ret.SendChat_Request
		if proto.Unmarshal(env.Req.Data, &req) != nil || req.Text == "" {
			reply.Code = 400
			return reply
		}
		switch ChatChannel(req.Channel) {
		case ChannelPrivate:
			err = svc.SendPrivateChat(actor, identity.CharacterID(req.ToId), req.Text)
		case ChannelParty:
			err = svc.SendPartyChat(actor, req.Text)
		case ChannelGuild:
			err = svc.SendGuildChat(actor, req.Text)
		default:
			reply.Code = 400
			return reply
		}
		out = &ret.SendChat_Reply{}

	case ret.Rpc_CreateParty:
		var pid string
		pid, err = svc.CreateParty(actor)
		out = &ret.PartyOp_Reply{PartyId: pid, LeaderId: int64(actor)}

	case ret.Rpc_JoinParty:
		var req ret.PartyOp_Request
		if proto.Unmarshal(env.Req.Data, &req) != nil || req.PartyId == "" {
			reply.Code = 400
			return reply
		}
		err = svc.JoinParty(req.PartyId, actor)
		leader, _ := svc.PartyLeader(req.PartyId)
		out = &ret.PartyOp_Reply{PartyId: req.PartyId, LeaderId: int64(leader)}

	case ret.Rpc_LeaveParty:
		err = svc.LeaveParty(actor)
		out = &ret.PartyOp_Reply{}

	case ret.Rpc_CreateGuild:
		var req ret.GuildCreate_Request
		if proto.Unmarshal(env.Req.Data, &req) != nil || req.Name == "" {
			reply.Code = 400
			return reply
		}
		var gid string
		gid, err = svc.CreateGuild(actor, req.Name)
		out = &ret.GuildCreate_Reply{GuildId: gid}

	case ret.Rpc_JoinGuild:
		var req ret.GuildJoin_Request
		if proto.Unmarshal(env.Req.Data, &req) != nil || req.GuildId == "" {
			reply.Code = 400
			return reply
		}
		err = svc.JoinGuild(req.GuildId, actor)
		out = &ret.GuildJoin_Reply{}

	case ret.Rpc_ManageGuild:
		var req ret.GuildManage_Request
		if proto.Unmarshal(env.Req.Data, &req) != nil || req.TargetId <= 0 {
			reply.Code = 400
			return reply
		}
		switch req.Action {
		case "set_role":
			err = svc.SetGuildRole(actor, identity.CharacterID(req.TargetId), GuildRole(req.Role))
		case "kick":
			err = svc.KickFromGuild(actor, identity.CharacterID(req.TargetId))
		default:
			reply.Code = 400
			return reply
		}
		out = &ret.GuildManage_Reply{}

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
