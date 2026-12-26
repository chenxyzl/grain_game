package social

import (
	"context"
	"strconv"
	"strings"

	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/rpcx"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func makeDirectPushDeliver(getSys func() *grain.System) DeliverFunc {
	return func(_ string, recipient identity.CharacterID, msg ChatMessage) {
		sys := getSys()
		if sys == nil {
			return
		}
		raw, err := proto.Marshal(&ret.ChatPush{
			Channel:    string(msg.Channel),
			FromId:     int64(msg.From),
			ToId:       int64(msg.To),
			GroupId:    msg.GroupID,
			Text:       msg.Text,
			SentAtUnix: msg.SentAt.Unix(),
		})
		if err == nil {
			sys.PublishGlobal(&pbi.DirectPush{
				RecipientCharId: int64(recipient),
				RpcId:           int32(ret.Rpc_ChatPush),
				Data:            raw,
			})
		}
	}
}

// FriendActor 独占单个角色的好友列表与私聊路由（无锁）。
type FriendActor struct {
	grain.BaseActor
	store SocialStore
	book  *FriendBook
	rpc   *rpcx.Dispatcher[rpcx.ServiceCall]
}

func NewFriendActor(store SocialStore) grain.Actor {
	return &FriendActor{store: store}
}

func (a *FriendActor) Started() error {
	var ownerID identity.CharacterID
	rawID := strings.TrimPrefix(a.Self().Name(), charActorPrefix)
	if cid, err := strconv.ParseInt(rawID, 10, 64); err == nil && cid > 0 {
		ownerID = identity.CharacterID(cid)
	}
	book := NewFriendBook(ownerID, makeDirectPushDeliver(a.System), nil)
	book.EnableDirectPushMode()
	if a.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), actorLoadTimeout)
		err := book.AttachStore(ctx, a.store)
		cancel()
		if err != nil && a.Logger() != nil {
			a.Logger().Error("friend store load failed", "charId", ownerID, "err", err)
		}
	}
	a.book = book
	a.rpc = newFriendRPCDispatcher(book)
	return nil
}

func (a *FriendActor) PreStop() {
	if a.book != nil {
		ctx, cancel := context.WithTimeout(context.Background(), actorFlushTimeout)
		defer cancel()
		_ = a.book.Flush(ctx)
	}
}

func (a *FriendActor) Receive(ctx grain.Context) {
	if env, ok := ctx.Message().(*pbi.ServiceRPC); ok {
		ctx.Reply(rpcx.DispatchServiceRPC(context.Background(), a.rpc, env, func(call rpcx.ServiceCall) {
			if call.GateID != "" {
				a.book.BindOnline(call.CharacterID, call.GateID)
			}
		}))
	}
}

// PartyActor 独占单支队伍的成员与队聊状态（纯内存无锁）。
type PartyActor struct {
	grain.BaseActor
	state *PartyState
	rpc   *rpcx.Dispatcher[rpcx.ServiceCall]
}

func NewPartyActor() grain.Actor {
	return &PartyActor{}
}

func (a *PartyActor) Started() error {
	partyID := common.ParsePartyActorName(a.Self().Name())
	state := NewPartyState(partyID, makeDirectPushDeliver(a.System), nil)
	state.EnableDirectPushMode()
	a.state = state
	a.rpc = newPartyRPCDispatcher(state)
	return nil
}

func (a *PartyActor) Receive(ctx grain.Context) {
	if env, ok := ctx.Message().(*pbi.ServiceRPC); ok {
		ctx.Reply(rpcx.DispatchServiceRPC(context.Background(), a.rpc, env, func(call rpcx.ServiceCall) {
			if call.GateID != "" {
				a.state.BindOnline(call.CharacterID, call.GateID)
			}
		}))
	}
}

// GuildActor 独占单个公会的持久化文档、权限与公会聊状态（无锁）。
type GuildActor struct {
	grain.BaseActor
	store SocialStore
	state *GuildState
	rpc   *rpcx.Dispatcher[rpcx.ServiceCall]
}

func NewGuildActor(store SocialStore) grain.Actor {
	return &GuildActor{store: store}
}

func (a *GuildActor) Started() error {
	guildID := common.ParseGuildActorName(a.Self().Name())
	state := NewGuildState(guildID, makeDirectPushDeliver(a.System), nil)
	state.EnableDirectPushMode()
	if a.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), actorLoadTimeout)
		err := state.AttachStore(ctx, a.store)
		cancel()
		if err != nil && a.Logger() != nil {
			a.Logger().Error("guild store load failed", "guildId", guildID, "err", err)
		}
	}
	a.state = state
	a.rpc = newGuildRPCDispatcher(state)
	return nil
}

func (a *GuildActor) PreStop() {
	if a.state != nil {
		ctx, cancel := context.WithTimeout(context.Background(), actorFlushTimeout)
		defer cancel()
		_ = a.state.Flush(ctx)
	}
}

func (a *GuildActor) Receive(ctx grain.Context) {
	if env, ok := ctx.Message().(*pbi.ServiceRPC); ok {
		ctx.Reply(rpcx.DispatchServiceRPC(context.Background(), a.rpc, env, func(call rpcx.ServiceCall) {
			if call.GateID != "" {
				a.state.BindOnline(call.CharacterID, call.GateID)
			}
		}))
	}
}
