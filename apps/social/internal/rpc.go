package social

import (
	"context"

	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/rpcx"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

type socialRPC struct {
	svc      *SocialService
	entityID string
}

var _ rpcx.SocialServiceServer[rpcx.ServiceCall] = socialRPC{}

// NewRPCDispatcher builds the strongly-typed external RPC dispatcher owned by a social actor.
func NewRPCDispatcher(svc *SocialService) *rpcx.Dispatcher[rpcx.ServiceCall] {
	return NewRPCDispatcherForEntity(svc, "")
}

// NewRPCDispatcherForEntity binds a sharded social actor's canonical entityID (partyID / guildID)
// so CreateParty and CreateGuild deterministically match their routed Actor name.
func NewRPCDispatcherForEntity(svc *SocialService, entityID string) *rpcx.Dispatcher[rpcx.ServiceCall] {
	d := rpcx.NewDispatcher[rpcx.ServiceCall]()
	rpcx.BindSocialService(d, socialRPC{svc: svc, entityID: entityID})
	return d
}

// DispatchServiceRPC binds online gate routing and dispatches a verified Gate ServiceRPC.
func DispatchServiceRPC(svc *SocialService, d *rpcx.Dispatcher[rpcx.ServiceCall], env *pbi.ServiceRPC) *ret.ReplyPack {
	return rpcx.DispatchServiceRPC(context.Background(), d, env, func(call rpcx.ServiceCall) {
		if call.GateID != "" {
			svc.BindOnline(call.CharacterID, call.GateID)
		}
	})
}

func (s socialRPC) AddFriend(_ context.Context, call rpcx.ServiceCall, req *ret.FriendOp_Request) (*ret.FriendOp_Reply, error) {
	if req.TargetId <= 0 {
		return nil, rpcx.BadRequest("target_id required")
	}
	if err := s.svc.AddFriend(call.CharacterID, identity.CharacterID(req.TargetId)); err != nil {
		return nil, err
	}
	return &ret.FriendOp_Reply{}, nil
}

func (s socialRPC) RemoveFriend(_ context.Context, call rpcx.ServiceCall, req *ret.FriendOp_Request) (*ret.FriendOp_Reply, error) {
	if req.TargetId <= 0 {
		return nil, rpcx.BadRequest("target_id required")
	}
	s.svc.RemoveFriend(call.CharacterID, identity.CharacterID(req.TargetId))
	return &ret.FriendOp_Reply{}, nil
}

func (s socialRPC) SendChat(_ context.Context, call rpcx.ServiceCall, req *ret.SendChat_Request) (*ret.SendChat_Reply, error) {
	if req.Text == "" {
		return nil, rpcx.BadRequest("text required")
	}
	var err error
	switch ChatChannel(req.Channel) {
	case ChannelPrivate:
		err = s.svc.SendPrivateChat(call.CharacterID, identity.CharacterID(req.ToId), req.Text)
	case ChannelParty:
		err = s.svc.SendPartyChat(call.CharacterID, req.Text)
	case ChannelGuild:
		err = s.svc.SendGuildChat(call.CharacterID, req.Text)
	default:
		return nil, rpcx.BadRequest("invalid chat channel")
	}
	if err != nil {
		return nil, err
	}
	return &ret.SendChat_Reply{}, nil
}

func (s socialRPC) CreateParty(_ context.Context, call rpcx.ServiceCall, req *ret.PartyOp_Request) (*ret.PartyOp_Reply, error) {
	targetID := s.entityID
	if targetID == "" && req != nil {
		targetID = req.PartyId
	}
	pid, err := s.svc.CreatePartyWithID(targetID, call.CharacterID)
	if err != nil {
		return nil, err
	}
	return &ret.PartyOp_Reply{PartyId: pid, LeaderId: int64(call.CharacterID)}, nil
}

func (s socialRPC) JoinParty(_ context.Context, call rpcx.ServiceCall, req *ret.PartyOp_Request) (*ret.PartyOp_Reply, error) {
	if req.PartyId == "" {
		return nil, rpcx.BadRequest("party_id required")
	}
	if err := s.svc.JoinParty(req.PartyId, call.CharacterID); err != nil {
		return nil, err
	}
	leader, _ := s.svc.PartyLeader(req.PartyId)
	return &ret.PartyOp_Reply{PartyId: req.PartyId, LeaderId: int64(leader)}, nil
}

func (s socialRPC) LeaveParty(_ context.Context, call rpcx.ServiceCall, _ *ret.PartyOp_Request) (*ret.PartyOp_Reply, error) {
	if err := s.svc.LeaveParty(call.CharacterID); err != nil {
		return nil, err
	}
	return &ret.PartyOp_Reply{}, nil
}

func (s socialRPC) CreateGuild(_ context.Context, call rpcx.ServiceCall, req *ret.GuildCreate_Request) (*ret.GuildCreate_Reply, error) {
	if req.Name == "" {
		return nil, rpcx.BadRequest("guild name required")
	}
	gid, err := s.svc.CreateGuildWithID(s.entityID, call.CharacterID, req.Name)
	if err != nil {
		return nil, err
	}
	return &ret.GuildCreate_Reply{GuildId: gid}, nil
}

func (s socialRPC) JoinGuild(_ context.Context, call rpcx.ServiceCall, req *ret.GuildJoin_Request) (*ret.GuildJoin_Reply, error) {
	if req.GuildId == "" {
		return nil, rpcx.BadRequest("guild_id required")
	}
	if err := s.svc.JoinGuild(req.GuildId, call.CharacterID); err != nil {
		return nil, err
	}
	return &ret.GuildJoin_Reply{}, nil
}

func (s socialRPC) ManageGuild(_ context.Context, call rpcx.ServiceCall, req *ret.GuildManage_Request) (*ret.GuildManage_Reply, error) {
	if req.TargetId <= 0 {
		return nil, rpcx.BadRequest("target_id required")
	}
	var err error
	switch req.Action {
	case "set_role":
		err = s.svc.SetGuildRole(call.CharacterID, identity.CharacterID(req.TargetId), GuildRole(req.Role))
	case "kick":
		err = s.svc.KickFromGuild(call.CharacterID, identity.CharacterID(req.TargetId))
	default:
		return nil, rpcx.BadRequest("invalid guild action")
	}
	if err != nil {
		return nil, err
	}
	return &ret.GuildManage_Reply{}, nil
}
