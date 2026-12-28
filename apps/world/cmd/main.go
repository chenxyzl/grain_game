package main

import (
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/eventlog"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/opsagent"
	"grain_game/apps/shared/runner"
	"grain_game/apps/shared/table"
	"grain_game/apps/world/internal/scene"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/chenxyzl/grain"
)

const (
	defaultWorldCellCap = 128
	maxPatrolCount      = 1024
	avatarIdleTimeout      = 2 * time.Minute
	combatIdleTimeout      = 10 * time.Minute
	raidIdleTimeout        = 15 * time.Minute
	battlefieldIdleTimeout = 15 * time.Minute
)

func main() {
	runner.Run(func(logger *slog.Logger) {
		if evLog, err := eventlog.OpenFromConfig(logger); err == nil {
			eventlog.SetDefault(evLog)
			defer evLog.Close()
		}
		if _, err := table.ReloadVerified(config.TableDir(), "", ""); err != nil {
			logger.Warn("world initial Excel table load skipped, using defaults", "dir", config.TableDir(), "err", err)
		}
		worldID := strings.TrimSpace(config.World().WorldID)
		if worldID == "" {
			worldID = config.Get().GetApp()
		}
		meshSlot := strings.TrimSpace(config.World().MeshSlot)
		opts := []grain.Option{
			grain.WithKind(common.WorldScopedKind(worldID, common.AvatarKind), func() grain.Actor { return scene.NewAvatarForWorld(worldID) }, grain.WithIdleTimeout(avatarIdleTimeout)),
			grain.WithKind(common.WorldScopedKind(worldID, common.NPCKind), func() grain.Actor { return scene.NewNPCForWorld(worldID) }, grain.WithIdleTimeout(avatarIdleTimeout)),
			grain.WithKind(common.WorldScopedKind(worldID, common.RaidKind), func() grain.Actor { return scene.NewRaidActorForWorld(worldID) }, grain.WithIdleTimeout(raidIdleTimeout)),
			grain.WithKind(common.WorldScopedKind(worldID, common.BattlefieldKind), func() grain.Actor { return scene.NewBattlefieldActorForWorld(worldID) }, grain.WithIdleTimeout(battlefieldIdleTimeout)),
		}
		if meshSlot == "" {
			opts = append(opts, grain.WithKind(common.WorldScopedKind(worldID, common.CombatKind), func() grain.Actor { return scene.NewCombatActorForWorld(worldID, 0) }, grain.WithIdleTimeout(combatIdleTimeout)))
		}
		cellCap := defaultWorldCellCap
		if v := os.Getenv("GRAIN_CELL_CAP"); v != "" {
			var err error
			cellCap, err = strconv.Atoi(v)
			if err != nil {
				panic(err)
			}
		}
		if meshSlot != "" {
			opts = append(opts, scene.OptionsForWorldMesh(worldID, meshSlot, cellCap)...)
		} else {
			opts = append(opts, scene.OptionsForWorld(worldID, os.Getenv("GRAIN_REGION_SIDE"), cellCap)...)
		}
		system, err := runner.StartSystem(logger, opts...)
		if err != nil {
			panic(err)
		}
		if _, err := system.Spawn(func() grain.Actor {
			return opsagent.New(opsagent.Options{
				Role:              common.OpsTargetWorld,
				EnableTableReload: true,
				DefaultTableDir:   config.TableDir,
			})
		}, grain.WithKindName(common.NodeOpsAgentKind)); err != nil {
			panic(err)
		}
		patrolCount := 0
		if v := os.Getenv("GRAIN_PATROL_COUNT"); v != "" {
			n, e := strconv.Atoi(v)
			if e != nil || n < 0 || n > maxPatrolCount {
				panic("invalid patrol count")
			}
			patrolCount = n
			if e = scene.StartPatrolsForWorld(system, worldID, patrolCount); e != nil {
				panic(e)
			}
		}
		if meshSlot != "" || patrolCount > 0 {
			if _, err := system.Spawn(func() grain.Actor {
				return scene.NewWorldBootstrapActor(scene.WorldBootstrapOptions{
					WorldID:     worldID,
					MeshSlot:    meshSlot,
					PatrolCount: patrolCount,
					Logger:      logger,
				})
			}, grain.WithKindName(common.WorldBootstrapKind)); err != nil {
				panic(err)
			}
		}
		defer metrics.Start(system)()
		if err = runner.WaitStop(system); err != nil {
			system.Logger().Error("system stopped with error", "err", err)
			panic(err)
		}
		system.Logger().Warn("system stopped successfully")
	})
}
