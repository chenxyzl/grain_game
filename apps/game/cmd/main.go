package main

import (
	"context"
	"grain_game/apps/game/internal"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/eventlog"
	"grain_game/apps/shared/gameclock"
	"grain_game/apps/shared/idgen"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/opsagent"
	"grain_game/apps/shared/runner"
	"grain_game/apps/shared/table"
	pbi "grain_game/proto/gen/inner"
	"log/slog"
	"strings"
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
		if err := initGameClock(); err != nil {
			panic(err)
		}
		if _, err := table.ReloadVerified(config.TableDir(), "", ""); err != nil {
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
			grain.WithKind(common.SchedulerKind, services.NewSchedulerActor),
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
		if _, err := system.Spawn(func() grain.Actor {
			return opsagent.New(opsagent.Options{
				Role:              common.OpsTargetGame,
				EnableTableReload: true,
				DefaultTableDir:   config.TableDir,
			})
		}, grain.WithKindName(common.NodeOpsAgentKind)); err != nil {
			panic(err)
		}
		services.AttachSystem(system)
		if schedRef, err := system.ClusterRef(common.SchedulerKind, common.SchedulerSingletonName); err == nil {
			schedRef.Tell(&pbi.SchedulerBootstrap{})
		} else {
			system.Logger().Warn("failed to bootstrap cluster scheduler", "err", err)
		}
		defer metrics.Start(system, metrics.WithReadinessCheck("mongo_redis", services.Ping))()
		//wait ctrl+c
		if err = runner.WaitStop(system); err != nil {
			system.Logger().Error("system stopped with error", "err", err)
			panic(err)
		}
		//
		system.Logger().Warn("system stopped successfully")
	})
}

func initGameClock() error {
	cfg := config.Clock()
	wd := gameclock.DefaultWeeklyResetWeekday
	if cfg.WeeklyResetWeekday != 0 {
		parsed, err := gameclock.ParseISOWeekday(cfg.WeeklyResetWeekday)
		if err != nil {
			return err
		}
		wd = parsed
	}
	var initOffset time.Duration
	if raw := strings.TrimSpace(cfg.TimeOffset); raw != "" && raw != "0s" && raw != "0" {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return err
		}
		initOffset = d
	}
	clk, err := gameclock.New(gameclock.Options{
		Timezone:           cfg.Timezone,
		DailyResetHour:     cfg.DailyResetHour,
		DailyResetMinute:   cfg.DailyResetMinute,
		WeeklyResetWeekday: wd,
		AllowTimeOffset:    cfg.AllowTimeOffset,
		InitialOffset:      initOffset,
	})
	if err != nil {
		return err
	}
	gameclock.SetDefault(clk)
	return nil
}
