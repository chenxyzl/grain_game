package opsagent

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/hotscript"
	"grain_game/apps/shared/runner"
	"grain_game/apps/shared/table"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
)

const (
	extDataWriteTimeout = 5 * time.Second
)

// Options configures a per-node local ops agent Actor.
type Options struct {
	Role              string
	EnableTableReload bool
	DefaultTableDir   func() string
}

// Agent is a lightweight per-node local Actor that subscribes to cluster-wide OpsRuntimeConfig
// broadcasts (dynamic log level + verified configuration table hot-reload) and publishes
// per-node table version ACKs to etcd via Grain SetNodeExtData.
// All state is owned exclusively by this Actor (zero mutexes).
type Agent struct {
	grain.BaseActor
	started           bool
	role              string
	enableTableReload bool
	defaultTableDir   func() string
}

// New creates a per-node ops agent Actor.
func New(opts Options) *Agent {
	dirFn := opts.DefaultTableDir
	if dirFn == nil {
		dirFn = config.TableDir
	}
	role := strings.TrimSpace(opts.Role)
	if role == "" {
		role = common.OpsTargetAll
	}
	return &Agent{
		role:              role,
		enableTableReload: opts.EnableTableReload,
		defaultTableDir:   dirFn,
	}
}

func (a *Agent) Started() error {
	a.started = true
	if sys := a.System(); sys != nil {
		sys.Subscribe(a.Self(), &pbi.OpsRuntimeConfig{})
		sys.Subscribe(a.Self(), &pbi.MeshTopologySnapshot{})
		sys.Subscribe(a.Self(), &pbi.CityOverflowUpdate{})
		if a.enableTableReload {
			if meta := table.ActiveRelease(); meta != nil {
				a.publishAck(a.buildAck(meta, ""))
			}
		}
	}
	return nil
}

func (a *Agent) PreStop() {
	if a.started {
		if sys := a.System(); sys != nil {
			sys.Unsubscribe(a.Self(), &pbi.OpsRuntimeConfig{})
			sys.Unsubscribe(a.Self(), &pbi.MeshTopologySnapshot{})
			sys.Unsubscribe(a.Self(), &pbi.CityOverflowUpdate{})
		}
	}
	a.started = false
}

func (a *Agent) Receive(ctx grain.Context) {
	switch msg := ctx.Message().(type) {
	case *pbi.OpsRuntimeConfig:
		if msg != nil {
			a.ApplyOpsConfig(msg)
		}
	case *pbi.MeshTopologySnapshot:
		if msg != nil {
			world.PublishMeshTopology(world.MeshTopologyFromProto(msg))
		}
	case *pbi.CityOverflowUpdate:
		if msg != nil {
			world.PublishCityOverflow(msg)
		}
	}
}

// ReloadHotScript verifies and atomically hot-reloads the process-wide declarative rule sandbox.
func (a *Agent) ReloadHotScript(raw []byte, expectedSHA256 string) (*hotscript.CompiledBundle, error) {
	compiled, err := hotscript.Default().ReloadJSON(raw, expectedSHA256)
	if err != nil {
		a.logWarn("ops hotscript reload rejected", "role", a.role, "err", err)
		return nil, err
	}
	a.logWarn("ops hotscript reloaded", "role", a.role, "version", compiled.Version, "sha256", compiled.SHA256)
	return compiled, nil
}

// ApplyOpsConfig processes a single OpsRuntimeConfig broadcast synchronously inside the Actor.
// It returns the resulting TableNodeAckRecord and whether a table reload was executed.
func (a *Agent) ApplyOpsConfig(msg *pbi.OpsRuntimeConfig) (common.TableNodeAckRecord, bool) {
	if msg == nil || !a.matchesTarget(msg.Target) {
		return common.TableNodeAckRecord{}, false
	}
	if msg.HasLogLevel {
		if err := runner.SetLogLevel(msg.LogLevel); err != nil {
			a.logWarn("ops runtime config rejected log level", "role", a.role, "level", msg.LogLevel, "err", err)
		} else {
			a.logWarn("ops runtime config updated log level", "role", a.role, "level", runner.LogLevel())
		}
	}
	if msg.HasReloadHotscript {
		_, _ = a.ReloadHotScript(msg.HotscriptJson, msg.HotscriptSha256)
	}
	if !msg.HasReloadTable || !a.enableTableReload {
		return common.TableNodeAckRecord{}, false
	}
	dir := strings.TrimSpace(msg.TableDir)
	if dir == "" {
		dir = a.defaultTableDir()
	}
	meta, err := table.ReloadVerified(dir, msg.TableVersion, msg.TableSha256)
	var ack common.TableNodeAckRecord
	if err != nil {
		// Reload failed: active table snapshot stays intact; report old version + error in ACK.
		ack = a.buildAck(table.ActiveRelease(), err.Error())
		a.logError("ops table reload failed; preserved previous snapshot",
			"role", a.role,
			"dir", dir,
			"requestedVersion", msg.TableVersion,
			"requestedSha256", msg.TableSha256,
			"activeVersion", ack.Version,
			"err", err,
		)
	} else {
		ack = a.buildAck(meta, "")
		a.logWarn("ops table reload succeeded",
			"role", a.role,
			"version", ack.Version,
			"sha256", ack.SHA256,
			"files", ack.FileCount,
		)
	}
	a.publishAck(ack)
	return ack, true
}

func (a *Agent) matchesTarget(raw string) bool {
	target := strings.TrimSpace(raw)
	return target == "" || target == common.OpsTargetAll || target == a.role
}

func (a *Agent) buildAck(meta *table.TableReleaseMeta, lastErr string) common.TableNodeAckRecord {
	var nodeID uint64
	if sys := a.safeSystem(); sys != nil {
		nodeID = sys.NodeID()
	}
	ack := common.TableNodeAckRecord{
		NodeID:    nodeID,
		Role:      a.role,
		LastError: lastErr,
	}
	if meta != nil {
		ack.Version = meta.Version
		ack.SHA256 = meta.SHA256
		ack.FileCount = meta.FileCount
		ack.LoadedAtUnix = meta.LoadedAtUnix
	}
	return ack
}

func (a *Agent) publishAck(ack common.TableNodeAckRecord) {
	sys := a.safeSystem()
	if sys == nil {
		return
	}
	raw, err := json.Marshal(ack)
	if err != nil {
		a.logError("marshal table release ack failed", "err", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), extDataWriteTimeout)
	defer cancel()
	if err := sys.SetNodeExtData(ctx, common.TableReleaseExtKey, string(raw)); err != nil {
		a.logError("publish table release ack to etcd failed", "err", err)
	}
}

func (a *Agent) safeSystem() *grain.System {
	if !a.started {
		return nil
	}
	return a.System()
}

func (a *Agent) logWarn(msg string, args ...any) {
	if a.started {
		a.Logger().Warn(msg, args...)
	}
}

func (a *Agent) logError(msg string, args ...any) {
	if a.started {
		a.Logger().Error(msg, args...)
	}
}
