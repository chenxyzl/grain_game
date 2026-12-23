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
	"grain_game/apps/shared/runner"
	social "grain_game/apps/social/internal"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

type socialActor struct {
	grain.BaseActor
	svc *social.SocialService
}

func (*socialActor) Started() {}
func (*socialActor) PreStop() {}
func (a *socialActor) Receive(ctx grain.Context) {
	if env, ok := ctx.Message().(*pbi.ServiceRPC); ok {
		ctx.Reply(social.HandleServiceRPC(a.svc, env))
	}
}

func main() {
	runner.Run(func(logger *slog.Logger) {
		var system *grain.System
		svc := social.NewSocialService(func(_ string, recipient identity.CharacterID, msg social.ChatMessage) {
			if system == nil {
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
				system.PublishGlobal(&pbi.DirectPush{
					RecipientCharId: int64(recipient),
					RpcId:           int32(ret.Rpc_ChatPush),
					Data:            raw,
				})
			}
		}, nil)
		var err error
		system, err = grain.NewSystem(
			config.Get().GetApp(),
			grain.WithLogger(logger),
			runner.MemberLease(),
			grain.WithVersion(config.Get().GetVersion()),
			grain.WithEtcdEndpoints(config.Get().GetEtcd().ToList()...),
			grain.WithKind(common.SocialKind, func() grain.Actor { return &socialActor{svc: svc} }, grain.WithIdleTimeout(5*time.Minute)),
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
