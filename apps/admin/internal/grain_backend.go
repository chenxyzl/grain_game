package internal

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/chenxyzl/grain"
	clientv3 "go.etcd.io/etcd/client/v3"
	"grain_game/apps/shared/common"
	pbi "grain_game/proto/gen/inner"
)

// GrainClusterBackend connects the Admin/Ops console to the live Grain cluster and etcd directory.
type GrainClusterBackend struct {
	sys        *grain.System
	etcd       *clientv3.Client
	gatePrefix string
}

func NewGrainClusterBackend(sys *grain.System, etcdEndpoints []string, app string) (*GrainClusterBackend, error) {
	cli, err := clientv3.New(clientv3.Config{
		Endpoints:   etcdEndpoints,
		DialTimeout: 5 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	return &GrainClusterBackend{
		sys:        sys,
		etcd:       cli,
		gatePrefix: "/" + app + "/member_ext/" + common.GateEndpointsExtKey + "/",
	}, nil
}

func (b *GrainClusterBackend) Close() error {
	if b.etcd != nil {
		return b.etcd.Close()
	}
	return nil
}

func (b *GrainClusterBackend) GameAdminCall(ctx context.Context, cmd *pbi.AdminCommand) (*pbi.AdminReply, error) {
	if b.sys == nil {
		return nil, errors.New("grain system unavailable")
	}
	ref, err := b.sys.ClusterRef(common.AdminKind, "singleton")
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

func (b *GrainClusterBackend) GateEndpoints(ctx context.Context) ([]GateEndpointView, error) {
	if b.etcd == nil {
		return nil, errors.New("etcd client unavailable")
	}
	qCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	resp, err := b.etcd.Get(qCtx, b.gatePrefix, clientv3.WithPrefix())
	if err != nil {
		return nil, err
	}
	out := make([]GateEndpointView, 0, len(resp.Kvs))
	for _, kv := range resp.Kvs {
		var rec common.GateEndpointRecord
		if json.Unmarshal(kv.Value, &rec) == nil {
			out = append(out, GateEndpointView{Key: string(kv.Key), Rec: rec})
		}
	}
	return out, nil
}
