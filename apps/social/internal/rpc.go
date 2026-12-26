package social

import (
	"context"

	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/rpcx"
	"grain_game/proto/gen/ret"
)

var errUnsupportedSocialActorRPC = rpcx.BadRequest("social rpc not supported by target actor")

type unsupportedSocialRPC struct{}

func (unsupportedSocialRPC) AddFriend(context.Context, rpcx.ServiceCall, *ret.FriendOp_Request) (*ret.FriendOp_Reply, error) {
	return nil, errUnsupportedSocialActorRPC
}
func (unsupportedSocialRPC) RemoveFriend(context.Context, rpcx.ServiceCall, *ret.FriendOp_Request) (*ret.FriendOp_Reply, error) {
	return nil, errUnsupportedSocialActorRPC
}
func (unsupportedSocialRPC) SendChat(context.Context, rpcx.ServiceCall, *ret.SendChat_Request) (*ret.SendChat_Reply, error) {
	return nil, errUnsupportedSocialActorRPC
}
func (unsupportedSocialRPC) CreateParty(context.Context, rpcx.ServiceCall, *ret.PartyOp_Request) (*ret.PartyOp_Reply, error) {
	return nil, errUnsupportedSocialActorRPC
}
func (unsupportedSocialRPC) JoinParty(context.Context, rpcx.ServiceCall, *ret.PartyOp_Request) (*ret.PartyOp_Reply, error) {
	return nil, errUnsupportedSocialActorRPC
}
func (unsupportedSocialRPC) LeaveParty(context.Context, rpcx.ServiceCall, *ret.PartyOp_Request) (*ret.PartyOp_Reply, error) {
	return nil, errUnsupportedSocialActorRPC
}
func (unsupportedSocialRPC) CreateGuild(context.Context, rpcx.ServiceCall, *ret.GuildCreate_Request) (*ret.GuildCreate_Reply, error) {
	return nil, errUnsupportedSocialActorRPC
}
func (unsupportedSocialRPC) JoinGuild(context.Context, rpcx.ServiceCall, *ret.GuildJoin_Request) (*ret.GuildJoin_Reply, error) {
	return nil, errUnsupportedSocialActorRPC
}
func (unsupportedSocialRPC) ManageGuild(context.Context, rpcx.ServiceCall, *ret.GuildManage_Request) (*ret.GuildManage_Reply, error) {
	return nil, errUnsupportedSocialActorRPC
}

// --- FriendActor RPC ---

type friendRPC struct {
	unsupportedSocialRPC
	book *FriendBook
}

var _ rpcx.SocialServiceServer[rpcx.ServiceCall] = friendRPC{}

func newFriendRPCDispatcher(book *FriendBook) *rpcx.Dispatcher[rpcx.ServiceCall] {
	d := rpcx.NewDispatcher[rpcx.ServiceCall]()
	rpcx.BindSocialService(d, friendRPC{book: book})
	return d
}

func (f friendRPC) AddFriend(_ context.Context, call rpcx.ServiceCall, req *ret.FriendOp_Request) (*ret.FriendOp_Reply, error) {
	if req.TargetId <= 0 {
		return nil, rpcx.BadRequest("target_id required")
	}
	if err := f.book.AddFriend(call.CharacterID, identity.CharacterID(req.TargetId)); err != nil {
		return nil, err
	}
	return &ret.FriendOp_Reply{}, nil
}

func (f friendRPC) RemoveFriend(_ context.Context, call rpcx.ServiceCall, req *ret.FriendOp_Request) (*ret.FriendOp_Reply, error) {
	if req.TargetId <= 0 {
		return nil, rpcx.BadRequest("target_id required")
	}
	f.book.RemoveFriend(call.CharacterID, identity.CharacterID(req.TargetId))
	return &ret.FriendOp_Reply{}, nil
}

func (f friendRPC) SendChat(_ context.Context, call rpcx.ServiceCall, req *ret.SendChat_Request) (*ret.SendChat_Reply, error) {
	if req.Text == "" {
		return nil, rpcx.BadRequest("text required")
	}
	if ChatChannel(req.Channel) != ChannelPrivate {
		return nil, rpcx.BadRequest("invalid chat channel for friend actor")
	}
	if err := f.book.SendPrivateChat(call.CharacterID, identity.CharacterID(req.ToId), req.Text); err != nil {
		return nil, err
	}
	return &ret.SendChat_Reply{}, nil
}

// --- PartyActor RPC ---

type partyRPC struct {
	unsupportedSocialRPC
	state *PartyState
}

var _ rpcx.SocialServiceServer[rpcx.ServiceCall] = partyRPC{}

func newPartyRPCDispatcher(state *PartyState) *rpcx.Dispatcher[rpcx.ServiceCall] {
	d := rpcx.NewDispatcher[rpcx.ServiceCall]()
	rpcx.BindSocialService(d, partyRPC{state: state})
	return d
}

func (p partyRPC) CreateParty(_ context.Context, call rpcx.ServiceCall, _ *ret.PartyOp_Request) (*ret.PartyOp_Reply, error) {
	pid, err := p.state.Create(call.CharacterID)
	if err != nil {
		return nil, err
	}
	return &ret.PartyOp_Reply{PartyId: pid, LeaderId: int64(call.CharacterID)}, nil
}

func (p partyRPC) JoinParty(_ context.Context, call rpcx.ServiceCall, req *ret.PartyOp_Request) (*ret.PartyOp_Reply, error) {
	if req.PartyId == "" {
		return nil, rpcx.BadRequest("party_id required")
	}
	if err := p.state.Join(req.PartyId, call.CharacterID); err != nil {
		return nil, err
	}
	leader, _ := p.state.Leader()
	return &ret.PartyOp_Reply{PartyId: req.PartyId, LeaderId: int64(leader)}, nil
}

func (p partyRPC) LeaveParty(_ context.Context, call rpcx.ServiceCall, _ *ret.PartyOp_Request) (*ret.PartyOp_Reply, error) {
	if err := p.state.Leave(call.CharacterID); err != nil {
		return nil, err
	}
	return &ret.PartyOp_Reply{}, nil
}

func (p partyRPC) SendChat(_ context.Context, call rpcx.ServiceCall, req *ret.SendChat_Request) (*ret.SendChat_Reply, error) {
	if req.Text == "" {
		return nil, rpcx.BadRequest("text required")
	}
	if ChatChannel(req.Channel) != ChannelParty {
		return nil, rpcx.BadRequest("invalid chat channel for party actor")
	}
	if err := p.state.SendPartyChat(call.CharacterID, req.Text); err != nil {
		return nil, err
	}
	return &ret.SendChat_Reply{}, nil
}

// --- GuildActor RPC ---

type guildRPC struct {
	unsupportedSocialRPC
	state *GuildState
}

var _ rpcx.SocialServiceServer[rpcx.ServiceCall] = guildRPC{}

func newGuildRPCDispatcher(state *GuildState) *rpcx.Dispatcher[rpcx.ServiceCall] {
	d := rpcx.NewDispatcher[rpcx.ServiceCall]()
	rpcx.BindSocialService(d, guildRPC{state: state})
	return d
}

func (g guildRPC) CreateGuild(_ context.Context, call rpcx.ServiceCall, req *ret.GuildCreate_Request) (*ret.GuildCreate_Reply, error) {
	if req.Name == "" {
		return nil, rpcx.BadRequest("guild name required")
	}
	gid, err := g.state.Create(call.CharacterID, req.Name)
	if err != nil {
		return nil, err
	}
	return &ret.GuildCreate_Reply{GuildId: gid}, nil
}

func (g guildRPC) JoinGuild(_ context.Context, call rpcx.ServiceCall, req *ret.GuildJoin_Request) (*ret.GuildJoin_Reply, error) {
	if req.GuildId == "" {
		return nil, rpcx.BadRequest("guild_id required")
	}
	if err := g.state.Join(req.GuildId, call.CharacterID); err != nil {
		return nil, err
	}
	return &ret.GuildJoin_Reply{}, nil
}

func (g guildRPC) ManageGuild(_ context.Context, call rpcx.ServiceCall, req *ret.GuildManage_Request) (*ret.GuildManage_Reply, error) {
	if req.TargetId <= 0 {
		return nil, rpcx.BadRequest("target_id required")
	}
	var err error
	switch req.Action {
	case guildActionSetRole:
		err = g.state.SetRole(call.CharacterID, identity.CharacterID(req.TargetId), GuildRole(req.Role))
	case guildActionKick:
		err = g.state.Kick(call.CharacterID, identity.CharacterID(req.TargetId))
	default:
		return nil, rpcx.BadRequest("invalid guild action")
	}
	if err != nil {
		return nil, err
	}
	return &ret.GuildManage_Reply{}, nil
}

func (g guildRPC) SendChat(_ context.Context, call rpcx.ServiceCall, req *ret.SendChat_Request) (*ret.SendChat_Reply, error) {
	if req.Text == "" {
		return nil, rpcx.BadRequest("text required")
	}
	if ChatChannel(req.Channel) != ChannelGuild {
		return nil, rpcx.BadRequest("invalid chat channel for guild actor")
	}
	if err := g.state.SendGuildChat(call.CharacterID, req.Text); err != nil {
		return nil, err
	}
	return &ret.SendChat_Reply{}, nil
}
