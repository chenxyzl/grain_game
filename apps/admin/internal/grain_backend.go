package internal

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/common"
	pbi "grain_game/proto/gen/inner"
)

// GrainClusterBackend connects the Admin/Ops console to the live Grain cluster,
// reusing the Grain System's etcd watch for Gate endpoints instead of opening a second etcd client.
type GrainClusterBackend struct {
	sys       *grain.System
	cancel    context.CancelFunc
	mu        sync.RWMutex
	endpoints map[string]common.GateEndpointRecord
	tableAcks map[string]common.TableNodeAckRecord
}

func NewGrainClusterBackend(sys *grain.System) *GrainClusterBackend {
	ctx, cancel := context.WithCancel(context.Background())
	b := &GrainClusterBackend{
		sys:       sys,
		cancel:    cancel,
		endpoints: make(map[string]common.GateEndpointRecord),
		tableAcks: make(map[string]common.TableNodeAckRecord),
	}
	if sys != nil {
		go b.watchGateEndpoints(ctx)
		go b.watchTableAcks(ctx)
	}
	return b
}

func (b *GrainClusterBackend) watchGateEndpoints(ctx context.Context) {
	for ctx.Err() == nil {
		err := b.sys.WatchNodeExtData(ctx, common.GateEndpointsExtKey, func(ev grain.NodeEvent) {
			b.mu.Lock()
			defer b.mu.Unlock()
			switch ev.Type {
			case grain.NodePut:
				var rec common.GateEndpointRecord
				if json.Unmarshal([]byte(ev.Value), &rec) == nil {
					b.endpoints[ev.Key] = rec
				}
			case grain.NodeDelete:
				delete(b.endpoints, ev.Key)
			}
		})
		if err == nil || ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (b *GrainClusterBackend) watchTableAcks(ctx context.Context) {
	for ctx.Err() == nil {
		err := b.sys.WatchNodeExtData(ctx, common.TableReleaseExtKey, func(ev grain.NodeEvent) {
			b.mu.Lock()
			defer b.mu.Unlock()
			switch ev.Type {
			case grain.NodePut:
				var rec common.TableNodeAckRecord
				if json.Unmarshal([]byte(ev.Value), &rec) == nil {
					b.tableAcks[ev.Key] = rec
				}
			case grain.NodeDelete:
				delete(b.tableAcks, ev.Key)
			}
		})
		if err == nil || ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (b *GrainClusterBackend) Close() error {
	if b.cancel != nil {
		b.cancel()
	}
	return nil
}

func (b *GrainClusterBackend) GameAdminCall(ctx context.Context, cmd *pbi.AdminCommand) (*pbi.AdminReply, error) {
	if b.sys == nil {
		return nil, errors.New("grain system unavailable")
	}
	ref, err := b.sys.ClusterRef(common.AdminKind, common.AdminSingletonName)
	if err != nil {
		return nil, err
	}
	askCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return grain.Ask[*pbi.AdminReply](askCtx, ref, cmd)
}

func (b *GrainClusterBackend) PublishOpsConfig(cfg *pbi.OpsRuntimeConfig) error {
	if b.sys == nil {
		return errors.New("grain system unavailable")
	}
	b.sys.PublishGlobal(cfg)
	return nil
}

func (b *GrainClusterBackend) ClusterNodes(_ context.Context) ([]ClusterNodeInfo, error) {
	if b.sys == nil {
		return nil, errors.New("grain system unavailable")
	}
	members := b.sys.Members()
	out := make([]ClusterNodeInfo, 0, len(members))
	for _, m := range members {
		out = append(out, ClusterNodeInfo{
			NodeID: m.NodeID,
			Addr:   m.Address,
			Kinds:  m.Kinds,
		})
	}
	return out, nil
}

func (b *GrainClusterBackend) GateEndpoints(_ context.Context) ([]GateEndpointView, error) {
	if b.sys == nil {
		return nil, errors.New("grain system unavailable")
	}
	b.mu.RLock()
	out := make([]GateEndpointView, 0, len(b.endpoints))
	for k, rec := range b.endpoints {
		out = append(out, GateEndpointView{Key: k, Rec: rec})
	}
	b.mu.RUnlock()
	slices.SortFunc(out, func(a, b GateEndpointView) int {
		if a.Key < b.Key {
			return -1
		}
		if a.Key > b.Key {
			return 1
		}
		return 0
	})
	return out, nil
}

func (b *GrainClusterBackend) TableVersions(_ context.Context) ([]TableNodeAckView, error) {
	if b.sys == nil {
		return nil, errors.New("grain system unavailable")
	}
	b.mu.RLock()
	out := make([]TableNodeAckView, 0, len(b.tableAcks))
	for k, rec := range b.tableAcks {
		out = append(out, TableNodeAckView{Key: k, Ack: rec})
	}
	b.mu.RUnlock()
	slices.SortFunc(out, func(a, b TableNodeAckView) int {
		if a.Key < b.Key {
			return -1
		}
		if a.Key > b.Key {
			return 1
		}
		return 0
	})
	return out, nil
}

func (b *GrainClusterBackend) meshControllerRef() (*grain.ActorRef, error) {
	if b.sys == nil {
		return nil, errors.New("grain system unavailable")
	}
	return b.sys.ClusterRef(common.MeshControllerKind, common.MeshControllerSingletonName)
}

func (b *GrainClusterBackend) MeshTopology(ctx context.Context, worldID string) (*pbi.MeshTopologySnapshot, error) {
	ref, err := b.meshControllerRef()
	if err != nil {
		return nil, err
	}
	askCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return grain.Ask[*pbi.MeshTopologySnapshot](askCtx, ref, &pbi.MeshTopologyQuery{WorldId: worldID})
}

func (b *GrainClusterBackend) MeshDrainSlot(ctx context.Context, req *pbi.MeshDrainSlotReq) (*pbi.MeshDrainSlotReply, error) {
	ref, err := b.meshControllerRef()
	if err != nil {
		return nil, err
	}
	askCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return grain.Ask[*pbi.MeshDrainSlotReply](askCtx, ref, req)
}

func (b *GrainClusterBackend) MeshSplitCell(ctx context.Context, req *pbi.MeshSplitCellReq) (*pbi.MeshSplitCellReply, error) {
	ref, err := b.meshControllerRef()
	if err != nil {
		return nil, err
	}
	askCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return grain.Ask[*pbi.MeshSplitCellReply](askCtx, ref, req)
}

func (b *GrainClusterBackend) MeshMergeCells(ctx context.Context, req *pbi.MeshMergeCellsReq) (*pbi.MeshMergeCellsReply, error) {
	ref, err := b.meshControllerRef()
	if err != nil {
		return nil, err
	}
	askCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return grain.Ask[*pbi.MeshMergeCellsReply](askCtx, ref, req)
}

func (b *GrainClusterBackend) CityStatus(ctx context.Context, worldID string) (*pbi.CityOverflowUpdate, error) {
	ref, err := b.meshControllerRef()
	if err != nil {
		return nil, err
	}
	askCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return grain.Ask[*pbi.CityOverflowUpdate](askCtx, ref, &pbi.CityStatusQuery{WorldId: worldID})
}
