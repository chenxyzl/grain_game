package main

import (
	"context"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/opsagent"
	"grain_game/apps/shared/runner"
	"grain_game/apps/world/internal/scene"
	"log/slog"
	"os"
	"strconv"
	"time"

	"github.com/chenxyzl/grain"
)

func main() {
	runner.Run(func(logger *slog.Logger) {
		//system
		opts := []grain.Option{
			grain.WithLogger(logger),
			runner.MemberLease(),
			grain.WithVersion(config.Get().GetVersion()),
			grain.WithEtcdEndpoints(config.Get().GetEtcd().ToList()...),

			grain.WithKind(common.AvatarKind, scene.NewAvatar, grain.WithIdleTimeout(2*time.Minute)),
			grain.WithKind(common.NPCKind, scene.NewNPC, grain.WithIdleTimeout(2*time.Minute)),
			grain.WithKind(common.CombatKind, scene.NewCombatActor, grain.WithIdleTimeout(10*time.Minute)),
		}
		var err error
		cap := 128
		if v := os.Getenv("GRAIN_CELL_CAP"); v != "" {
			cap, err = strconv.Atoi(v)
			if err != nil {
				panic(err)
			}
		}
		opts = append(opts, scene.Options(os.Getenv("GRAIN_REGION_SIDE"), cap)...)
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
		if _, err := system.Spawn(func() grain.Actor {
			return opsagent.New(opsagent.Options{
				Role: common.OpsTargetWorld,
			})
		}, grain.WithKindName(common.NodeOpsAgentKind)); err != nil {
			panic(err)
		}
		defer metrics.Start(system)()
		//
		if v := os.Getenv("GRAIN_PATROL_COUNT"); v != "" {
			n, e := strconv.Atoi(v)
			if e != nil || n < 0 || n > 1024 {
				panic("invalid patrol count")
			}
			go func() {
				ticker := time.NewTicker(2 * time.Second)
				defer ticker.Stop()
				for {
					select {
					case <-system.Done():
						return
					case <-ticker.C:
						if err := scene.StartPatrols(system, n); err != nil {
							logger.Warn("patrol refresh failed", "err", err)
						}
					}
				}
			}()
			if e = scene.StartPatrols(system, n); e != nil {
				panic(e)
			}
		}
		//wait ctrl+c
		if err = runner.WaitStop(system); err != nil {
			system.Logger().Error("system stopped with error", "err", err)
			panic(err)
		}
		//
		system.Logger().Warn("system stopped successfully")
	})
}
