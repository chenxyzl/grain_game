package main

import (
	"context"
	"grain_game/apps/game/internal"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/eventlog"
	"grain_game/apps/shared/idgen"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/runner"
	"grain_game/apps/shared/table"
	"log/slog"
	"time"

	"github.com/chenxyzl/grain"
)

func main() {
	runner.Run(func(logger *slog.Logger) {
		evCfg := config.EventLog()
		if evLog, evErr := eventlog.New(eventlog.Options{
			Dir:        evCfg.Dir,
			MaxSizeMB:  evCfg.MaxSizeMB,
			MaxBackups: evCfg.MaxBackups,
			MaxAgeDays: evCfg.MaxAgeDays,
		}); evErr != nil {
			panic(evErr)
		} else {
			eventlog.SetDefault(evLog)
			defer evLog.Close()
		}
		if err := table.Reload(config.TableDir()); err != nil {
			panic(err)
		}
		services, err := internal.OpenServices()
		if err != nil {
			panic(err)
		}
		defer services.Close()
		//system
		opts := []grain.Option{
			grain.WithLogger(logger),
			runner.MemberLease(),
			grain.WithVersion(config.Get().GetVersion()),
			grain.WithEtcdEndpoints(config.Get().GetEtcd().ToList()...),
			grain.WithKind(common.AccountKind, services.NewAccountActor, grain.WithIdleTimeout(5*time.Minute)),
			grain.WithKind(common.PlayerKind, services.NewPlayer, grain.WithIdleTimeout(5*time.Minute)),
			grain.WithKind(common.AdminKind, services.NewAdminActor),
			grain.WithKind(common.SeasonRankKind, services.NewSeasonRankActor),
		}
		system, err := grain.NewSystem(config.Get().GetApp(), opts...)
		if err != nil {
			panic(err)
		}
		//start
		system.Logger().Warn("system starting")
		if err = system.Start(context.Background()); err != nil {
			panic(err)
		}
		system.Logger().Warn("system started successfully")
		idTracker, err := idgen.StartEtcdWatermark(context.Background(), idgen.EtcdWatermarkConfig{
			Endpoints: config.Get().GetEtcd().ToList(),
			Prefix:    config.Get().GetApp(),
			ZoneID:    config.ZoneID(),
			NodeID:    system.NodeID(),
			Logger:    system.Logger(),
		})
		if err != nil {
			panic(err)
		}
		idgen.SetDefault(idTracker.Generator())
		defer func() {
			closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = idTracker.Close(closeCtx)
		}()
		services.AttachSystem(system)
		defer metrics.Start(system)()
		//wait ctrl+c
		if err = runner.WaitStop(system); err != nil {
			system.Logger().Error("system stopped with error", "err", err)
			panic(err)
		}
		//
		system.Logger().Warn("system stopped successfully")
	})
}
