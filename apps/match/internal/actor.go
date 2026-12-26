package match

import (
	"context"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/rpcx"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
)

const (
	defaultMatchTimeout    = 30 * time.Second
	instanceMapHalfCm      = 6400
	arenaMapID             = "arena_1"
	arenaMapName           = "Arena"
	arenaMaxPlayers        = 4
	cryptMapID             = "crypt_1"
	cryptMapName           = "Crypt"
	cryptMaxPlayers        = 5
)

// MatchPoolActor 独占单个玩法模式（Arena/Dungeon 等）的匹配队列与副本实例生命周期（无锁）。
type MatchPoolActor struct {
	grain.BaseActor
	mode string
	svc  *MatchService
	rpc  *rpcx.Dispatcher[rpcx.ServiceCall]
}

func NewMatchPoolActor() grain.Actor {
	return &MatchPoolActor{}
}

func (a *MatchPoolActor) Started() error {
	a.mode = common.ParseMatchPoolActorName(a.Self().Name())
	mgr := world.NewInstanceManager(nil)
	mgr.RegisterMap(world.MapTemplate{MapID: arenaMapID, Name: arenaMapName, HalfCm: instanceMapHalfCm, MaxPlayers: arenaMaxPlayers, IsInstance: true})
	mgr.RegisterMap(world.MapTemplate{MapID: cryptMapID, Name: cryptMapName, HalfCm: instanceMapHalfCm, MaxPlayers: cryptMaxPlayers, IsInstance: true})
	a.svc = NewMatchService(mgr, common.DefaultWorldID, defaultMatchTimeout, nil)
	a.rpc = NewRPCDispatcher(a.svc)
	return nil
}

func (a *MatchPoolActor) Receive(ctx grain.Context) {
	if env, ok := ctx.Message().(*pbi.ServiceRPC); ok {
		ctx.Reply(rpcx.DispatchServiceRPC(context.Background(), a.rpc, env, nil))
	}
}
