package main

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/mongo_helper"
	"grain_game/apps/shared/rpcx"
	"grain_game/apps/shared/runner"
	social "grain_game/apps/social/internal"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func makeDirectPushDeliver(getSys func() *grain.System) social.DeliverFunc {
	return func(_ string, recipient identity.CharacterID, msg social.ChatMessage) {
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

type friendActor struct {
	grain.BaseActor
	store social.SocialStore
	svc   *social.SocialService
	rpc   *rpcx.Dispatcher[rpcx.ServiceCall]
}

func (a *friendActor) Started() error {
	svc := social.NewSocialService(makeDirectPushDeliver(a.System), nil)
	svc.EnableDirectPushMode()
	if a.store != nil {
		rawID := strings.TrimPrefix(a.Self().Name(), "c:")
		if cid, err := strconv.ParseInt(rawID, 10, 64); err == nil && cid > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := svc.AttachStoreForFriend(ctx, a.store, identity.CharacterID(cid)); err != nil && a.Logger() != nil {
				a.Logger().Error("friend store load failed", "charId", cid, "err", err)
			}
		}
	}
	a.svc = svc
	a.rpc = social.NewRPCDispatcher(svc)
	return nil
}

func (a *friendActor) PreStop() {
	if a.svc != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = a.svc.Flush(ctx)
	}
}

func (a *friendActor) Receive(ctx grain.Context) {
	if env, ok := ctx.Message().(*pbi.ServiceRPC); ok {
		ctx.Reply(social.DispatchServiceRPC(a.svc, a.rpc, env))
	}
}

type partyActor struct {
	grain.BaseActor
	svc *social.SocialService
	rpc *rpcx.Dispatcher[rpcx.ServiceCall]
}

func (a *partyActor) Started() error {
	partyID := common.ParsePartyActorName(a.Self().Name())
	svc := social.NewSocialService(makeDirectPushDeliver(a.System), nil)
	svc.EnableDirectPushMode()
	a.svc = svc
	a.rpc = social.NewRPCDispatcherForEntity(svc, partyID)
	return nil
}

func (a *partyActor) Receive(ctx grain.Context) {
	if env, ok := ctx.Message().(*pbi.ServiceRPC); ok {
		ctx.Reply(social.DispatchServiceRPC(a.svc, a.rpc, env))
	}
}

type guildActor struct {
	grain.BaseActor
	store social.SocialStore
	svc   *social.SocialService
	rpc   *rpcx.Dispatcher[rpcx.ServiceCall]
}

func (a *guildActor) Started() error {
	guildID := common.ParseGuildActorName(a.Self().Name())
	svc := social.NewSocialService(makeDirectPushDeliver(a.System), nil)
	svc.EnableDirectPushMode()
	if a.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := svc.AttachStoreForGuild(ctx, a.store, guildID); err != nil && a.Logger() != nil {
			a.Logger().Error("guild store load failed", "guildId", guildID, "err", err)
		}
	}
	a.svc = svc
	a.rpc = social.NewRPCDispatcherForEntity(svc, guildID)
	return nil
}

func (a *guildActor) PreStop() {
	if a.svc != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = a.svc.Flush(ctx)
	}
}

func (a *guildActor) Receive(ctx grain.Context) {
	if env, ok := ctx.Message().(*pbi.ServiceRPC); ok {
		ctx.Reply(social.DispatchServiceRPC(a.svc, a.rpc, env))
	}
}

func main() {
	runner.Run(func(logger *slog.Logger) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		client, db, err := mongo_helper.ConnectOptional(ctx)
		cancel()
		if err != nil {
			panic(err)
		}
		var store social.SocialStore
		if client != nil {
			defer func() { _ = client.Disconnect(context.Background()) }()
			mongoStore := social.NewMongoSocialStore(db)
			idxCtx, idxCancel := context.WithTimeout(context.Background(), 5*time.Second)
			idxErr := mongoStore.EnsureIndexes(idxCtx)
			idxCancel()
			if idxErr != nil {
				panic(idxErr)
			}
			store = mongoStore
		}
		system, err := grain.NewSystem(
			config.Get().GetApp(),
			grain.WithLogger(logger),
			runner.MemberLease(),
			grain.WithVersion(config.Get().GetVersion()),
			grain.WithEtcdEndpoints(config.Get().GetEtcd().ToList()...),
			grain.WithKind(common.FriendKind, func() grain.Actor { return &friendActor{store: store} }, grain.WithIdleTimeout(5*time.Minute)),
			grain.WithKind(common.PartyKind, func() grain.Actor { return &partyActor{} }, grain.WithIdleTimeout(5*time.Minute)),
			grain.WithKind(common.GuildKind, func() grain.Actor { return &guildActor{store: store} }, grain.WithIdleTimeout(5*time.Minute)),
		)
		if err != nil {
			panic(err)
		}
		if err = system.Start(context.Background()); err != nil {
			panic(err)
		}
		defer metrics.Start(system)()
		if err = runner.WaitStop(system); err != nil {
			panic(err)
		}
	})
}
