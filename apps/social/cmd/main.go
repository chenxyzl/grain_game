package main

import (
	"context"
	"log/slog"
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

type socialActor struct {
	grain.BaseActor
	store social.SocialStore
	svc   *social.SocialService
	rpc   *rpcx.Dispatcher[rpcx.ServiceCall]
}

func (a *socialActor) Started() error {
	svc := social.NewSocialService(func(_ string, recipient identity.CharacterID, msg social.ChatMessage) {
		sys := a.System()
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
	}, nil)
	if a.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := svc.AttachStore(ctx, a.store); err != nil && a.Logger() != nil {
			a.Logger().Error("social store load failed", "err", err)
		}
	}
	a.svc = svc
	a.rpc = social.NewRPCDispatcher(svc)
	return nil
}
func (a *socialActor) PreStop() {
	if a.svc != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = a.svc.Flush(ctx)
	}
}
func (a *socialActor) Receive(ctx grain.Context) {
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
			grain.WithKind(common.SocialKind, func() grain.Actor { return &socialActor{store: store} }, grain.WithIdleTimeout(5*time.Minute)),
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
