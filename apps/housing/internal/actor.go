package housing

import (
	"context"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/rpcx"
	pbi "grain_game/proto/gen/inner"
)

const (
	estateLoadTimeout  = 5 * time.Second
	estateFlushTimeout = 3 * time.Second
)

// EstateActor 独占单块家园地产的建造、蓝图、权限与增量持久化（无锁）。
type EstateActor struct {
	grain.BaseActor
	store EstateStore
	svc   *HousingService
	rpc   *rpcx.Dispatcher[rpcx.ServiceCall]
}

func NewEstateActor(store EstateStore) grain.Actor {
	return &EstateActor{store: store}
}

func (e *EstateActor) Started() error {
	svc := NewHousingService(nil)
	estateID := e.Self().Name()
	worldID, plotID := common.ParseEstateActorName(estateID)
	if tpl, ok := DefaultPlotTemplate(worldID, plotID); ok {
		svc.RegisterPlot(tpl)
	}
	if e.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), estateLoadTimeout)
		err := svc.AttachStoreForEstate(ctx, e.store, estateID)
		cancel()
		if err != nil && e.Logger() != nil {
			e.Logger().Error("housing store load failed", "estateId", estateID, "err", err)
		}
	}
	e.svc = svc
	e.rpc = NewRPCDispatcher(svc)
	return nil
}

func (e *EstateActor) PreStop() {
	if e.svc != nil {
		ctx, cancel := context.WithTimeout(context.Background(), estateFlushTimeout)
		defer cancel()
		_ = e.svc.Flush(ctx)
	}
}

func (e *EstateActor) Receive(ctx grain.Context) {
	if env, ok := ctx.Message().(*pbi.ServiceRPC); ok {
		ctx.Reply(rpcx.DispatchServiceRPC(context.Background(), e.rpc, env, nil))
	}
}
