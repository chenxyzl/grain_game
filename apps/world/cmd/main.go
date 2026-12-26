package main

import (
	"context"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/eventlog"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/opsagent"
	"grain_game/apps/shared/runner"
	"grain_game/apps/shared/table"
	"grain_game/apps/shared/world"
	"grain_game/apps/world/internal/scene"
	pbi "grain_game/proto/gen/inner"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/chenxyzl/grain"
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
			grain.WithKind(common.WorldScopedKind(worldID, common.AvatarKind), func() grain.Actor { return scene.NewAvatarForWorld(worldID) }, grain.WithIdleTimeout(2*time.Minute)),
			grain.WithKind(common.WorldScopedKind(worldID, common.NPCKind), func() grain.Actor { return scene.NewNPCForWorld(worldID) }, grain.WithIdleTimeout(2*time.Minute)),
		}
		if meshSlot == "" {
			opts = append(opts, grain.WithKind(common.WorldScopedKind(worldID, common.CombatKind), func() grain.Actor { return scene.NewCombatActorForWorld(worldID, 0) }, grain.WithIdleTimeout(10*time.Minute)))
		}
		var err error
		cap := 128
		if v := os.Getenv("GRAIN_CELL_CAP"); v != "" {
			cap, err = strconv.Atoi(v)
			if err != nil {
				panic(err)
			}
		}
		if meshSlot != "" {
			opts = append(opts, scene.OptionsForWorldMesh(worldID, meshSlot, cap)...)
		} else {
			opts = append(opts, scene.OptionsForWorld(worldID, os.Getenv("GRAIN_REGION_SIDE"), cap)...)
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
		if meshSlot != "" {
			go func() {
				const maxAttempts = 20
				const retryDelay = 500 * time.Millisecond
				for attempt := range maxAttempts {
					if ctrlRef, cErr := system.ClusterRef(common.MeshControllerKind, common.MeshControllerSingletonName); cErr == nil {
						regCtx, regCancel := context.WithTimeout(context.Background(), 3*time.Second)
						rep, askErr := grain.Ask[*pbi.MeshRegisterSlotReply](regCtx, ctrlRef, &pbi.MeshRegisterSlotReq{
							WorldId: worldID,
							SlotId:  meshSlot,
							NodeId:  system.NodeID(),
						})
						regCancel()
						if askErr == nil && rep != nil && rep.Ok && rep.Topology != nil {
							world.PublishMeshTopology(world.MeshTopologyFromProto(rep.Topology))
							logger.Warn("registered world mesh slot", "worldId", worldID, "meshSlot", meshSlot, "topologyEpoch", rep.Topology.TopologyEpoch)
							return
						}
						if attempt+1 == maxAttempts {
							logger.Error("world mesh slot registration exhausted retries", "worldId", worldID, "meshSlot", meshSlot, "err", askErr)
							return
						}
					}
					select {
					case <-system.Done():
						return
					case <-time.After(retryDelay):
					}
				}
			}()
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
						if err := scene.StartPatrolsForWorld(system, worldID, n); err != nil {
							logger.Warn("patrol refresh failed", "err", err)
						}
					}
				}
			}()
			if e = scene.StartPatrolsForWorld(system, worldID, n); e != nil {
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
