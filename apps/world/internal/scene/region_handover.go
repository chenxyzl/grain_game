package scene

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
)

const (
	meshRedirectMaxAttempts = 6
	meshRedirectBackoff     = 15 * time.Millisecond
)

var (
	errMeshRedirect        = errors.New("mesh handover redirect")
	errHandoverConflict    = errors.New("region handover already in progress")
	errHandoverLeaseActive = errors.New("region border lease active; retry export")
)

func isMeshRedirectErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), errMeshRedirect.Error())
}

// parseMeshRegionActorName parses "<worldID>:<sceneID>:<cellID>" for slot-pinned Dynamic Server Meshing regions.
func parseMeshRegionActorName(name string) (worldID, sceneID, cellID string, ok bool) {
	parts := strings.Split(name, ":")
	if len(parts) == 3 && parts[0] != "" && parts[1] != "" && parts[2] != "" {
		return parts[0], parts[1], parts[2], true
	}
	return "", "", "", false
}

func (a *regionActor) handleHandoverExport(ctx grain.Context, req *pbi.RegionHandoverExportReq) {
	if req == nil || strings.TrimSpace(req.HandoverId) == "" {
		ctx.Reply(&pbi.RegionHandoverExportReply{Ok: false, Msg: "handover_id required"})
		return
	}
	if a.handingOver && a.handoverID != req.HandoverId {
		ctx.Reply(&pbi.RegionHandoverExportReply{Ok: false, Msg: errHandoverConflict.Error()})
		return
	}
	now := time.Now()
	if a.token != "" && now.Before(a.until) {
		ctx.Reply(&pbi.RegionHandoverExportReply{Ok: false, Msg: errHandoverLeaseActive.Error()})
		return
	}
	// Flush any queued interior frame requests before freezing so in-flight steps finish cleanly.
	if len(a.waiting) > 0 {
		a.flush(now)
	}
	a.handingOver = true
	a.handoverID = req.HandoverId

	snaps := a.exportSnapshots(req, now)
	ctx.Reply(&pbi.RegionHandoverExportReply{Ok: true, Snapshots: snaps})
}

func (a *regionActor) exportSnapshots(req *pbi.RegionHandoverExportReq, now time.Time) []*pbi.RegionSnapshot {
	// Expire stale leases before exporting clean authoritative state.
	a.spatial(now)

	sceneID := a.sceneID
	if sceneID == "" {
		sceneID = defaultRegionSceneID
	}
	worldHalf := a.policy.half
	if worldHalf <= 0 {
		worldHalf = world.DefaultWorldHalfCm
	}

	if len(req.SplitTargets) == 0 {
		snap := &pbi.RegionSnapshot{
			WorldId:        a.worldID,
			SceneId:        sceneID,
			CellId:         a.meshCellID,
			MinX:           a.boundsMinX,
			MinY:           a.boundsMinY,
			MaxX:           a.boundsMaxX,
			MaxY:           a.boundsMaxY,
			CellEpoch:      req.NextEpoch,
			FeedStarted:    a.feed.started,
			JournalVersion: a.log.version,
			Bodies:         make([]*pbi.SpatialBody, 0, len(a.bodies)),
			Closed:         make([]*pbi.SpatialZone, 0, len(a.zones)),
		}
		for _, b := range a.bodies {
			if b != nil {
				snap.Bodies = append(snap.Bodies, proto.CloneOf(b))
			}
		}
		for _, z := range a.zones {
			if z != nil {
				snap.Closed = append(snap.Closed, proto.CloneOf(z))
			}
		}
		return []*pbi.RegionSnapshot{snap}
	}

	// Dynamic BSP split: partition all bodies and closed hysteresis zones strictly into target child bounds.
	targets := make([]world.MeshCell, 0, len(req.SplitTargets))
	snaps := make([]*pbi.RegionSnapshot, 0, len(req.SplitTargets))
	for _, tc := range req.SplitTargets {
		mc := world.MeshCellFromProto(tc)
		targets = append(targets, mc)
		snaps = append(snaps, &pbi.RegionSnapshot{
			WorldId:        a.worldID,
			SceneId:        sceneID,
			CellId:         mc.CellID,
			MinX:           mc.MinX,
			MinY:           mc.MinY,
			MaxX:           mc.MaxX,
			MaxY:           mc.MaxY,
			CellEpoch:      mc.CellEpoch,
			FeedStarted:    a.feed.started,
			JournalVersion: a.log.version,
		})
	}
	for _, b := range a.bodies {
		if b == nil {
			continue
		}
		pt := point{X: b.X, Y: b.Y}
		placed := false
		for i, mc := range targets {
			if mc.Contains(pt, worldHalf) {
				snaps[i].Bodies = append(snaps[i].Bodies, proto.CloneOf(b))
				placed = true
				break
			}
		}
		if !placed && len(snaps) > 0 {
			snaps[0].Bodies = append(snaps[0].Bodies, proto.CloneOf(b))
		}
	}
	for _, z := range a.zones {
		if z == nil {
			continue
		}
		pt := point{X: z.X, Y: z.Y}
		if !z.Disk {
			pt.X *= 3200
			pt.Y *= 3200
		}
		for i, mc := range targets {
			if mc.Contains(pt, worldHalf) {
				snaps[i].Closed = append(snaps[i].Closed, proto.CloneOf(z))
				break
			}
		}
	}
	return snaps
}

func (a *regionActor) handleHandoverImport(ctx grain.Context, req *pbi.RegionHandoverImportReq) {
	if req == nil || req.Snapshot == nil {
		ctx.Reply(&pbi.RegionHandoverImportReply{Ok: false, Msg: "snapshot required"})
		return
	}
	a.applyImport(req)
	a.scheduleFeed()
	ctx.Reply(&pbi.RegionHandoverImportReply{Ok: true})
}

func (a *regionActor) applyImport(req *pbi.RegionHandoverImportReq) {
	snap := req.Snapshot
	if !req.MergeAppend {
		a.bodies = make(map[world.ID]*pbi.SpatialBody, len(snap.Bodies))
		a.zones = make([]*pbi.SpatialZone, 0, len(snap.Closed))
	} else if a.bodies == nil {
		a.bodies = make(map[world.ID]*pbi.SpatialBody, len(snap.Bodies))
	}
	for _, b := range snap.Bodies {
		if b == nil {
			continue
		}
		cp := proto.CloneOf(b)
		a.bodies[identity(cp)] = cp
	}
	for _, z := range snap.Closed {
		if z != nil {
			a.zones = append(a.zones, proto.CloneOf(z))
		}
	}
	if snap.WorldId != "" {
		a.worldID = snap.WorldId
	}
	if snap.SceneId != "" {
		a.sceneID = snap.SceneId
	}
	if snap.CellId != "" {
		a.meshCellID = snap.CellId
	}
	if snap.MaxX > snap.MinX && snap.MaxY > snap.MinY {
		a.boundsMinX = snap.MinX
		a.boundsMinY = snap.MinY
		a.boundsMaxX = snap.MaxX
		a.boundsMaxY = snap.MaxY
		mc := world.MeshCell{MinX: snap.MinX, MinY: snap.MinY, MaxX: snap.MaxX, MaxY: snap.MaxY}
		a.feed.key = mc.CenterRegion()
	}
	if snap.CellEpoch > a.meshEpoch {
		a.meshEpoch = snap.CellEpoch
	}
	if snap.JournalVersion > a.log.version {
		a.log.version = snap.JournalVersion
	}
	if snap.FeedStarted > a.feed.started {
		a.feed.started = snap.FeedStarted
	}
	// Reset spatial index so next access rebuilds accurately from imported bodies + closed zones.
	a.index = nil
	a.feed.cursor = nil
	a.handingOver = false
	a.handoverID = ""
}

func (a *regionActor) handleHandoverCommit(ctx grain.Context, req *pbi.RegionHandoverCommitReq) {
	if req == nil || !a.handingOver || req.HandoverId != a.handoverID {
		ctx.Reply(&pbi.RegionHandoverAck{Ok: false, Msg: "no matching active handover"})
		return
	}
	pending := a.handoverPending
	a.handoverPending = nil
	for _, pctx := range pending {
		pctx.ReplyError(errMeshRedirect)
	}
	for _, w := range a.queue {
		w.ctx.ReplyError(errMeshRedirect)
	}
	a.queue = nil
	a.bodies = make(map[world.ID]*pbi.SpatialBody)
	a.zones = nil
	a.index = nil
	a.handoverCommitted = true
	ctx.Reply(&pbi.RegionHandoverAck{Ok: true})
	if sys := a.System(); sys != nil && a.Self() != nil {
		sys.Poison(a.Self())
	}
}

func (a *regionActor) handleHandoverAbort(ctx grain.Context, req *pbi.RegionHandoverAbortReq) {
	if req == nil || !a.handingOver || req.HandoverId != a.handoverID {
		ctx.Reply(&pbi.RegionHandoverAck{Ok: true, Msg: "already clean"})
		return
	}
	pending := a.handoverPending
	a.handoverPending = nil
	a.handingOver = false
	a.handoverID = ""
	ctx.Reply(&pbi.RegionHandoverAck{Ok: true})
	for _, pctx := range pending {
		a.handleRegionOp(pctx, pctx.Message().(*pbi.RegionOp))
	}
	a.scheduleFeed()
}

// OptionsForWorldMesh registers explicit slot-pinned RegionActor and CombatActor Kinds for a World
// node participating in Dynamic Server Meshing and zero-downtime live state handover.
func OptionsForWorldMesh(worldID, slotID string, capacity int) []grain.Option {
	if capacity < 1 || capacity > 1000000 {
		panic("invalid GRAIN_CELL_CAP")
	}
	slot := strings.TrimSpace(slotID)
	if slot == "" {
		panic("mesh slotID required for OptionsForWorldMesh")
	}
	wID := strings.TrimSpace(worldID)
	if wID == "" {
		wID = common.DefaultWorldID
	}
	p := policyFromEnv(capacity)
	return []grain.Option{
		grain.WithKind(common.MeshSlotRegionKind(wID, slot), func() grain.Actor {
			return &regionActor{
				worldID:    wID,
				meshSlotID: slot,
				capacity:   capacity,
				policy:     p,
				bodies:     make(map[world.ID]*pbi.SpatialBody),
			}
		}, grain.WithIdleTimeout(10*time.Minute)),
		grain.WithKind(common.MeshSlotCombatKind(wID, slot), func() grain.Actor {
			return NewCombatActorForWorldSlot(wID, slot, 0)
		}, grain.WithIdleTimeout(10*time.Minute)),
	}
}

// CombatRefForWorld resolves the active CombatActor for worldID:
// when Dynamic Server Meshing has an authoritative CombatSlotID, routes to that slot-pinned CombatActor;
// otherwise routes to the default world-scoped CombatKind.
func CombatRefForWorld(sys *grain.System, worldID string) (*grain.ActorRef, error) {
	if sys == nil {
		return nil, fmt.Errorf("grain system unavailable")
	}
	wID := strings.TrimSpace(worldID)
	if topo := world.ActiveMeshTopology(wID); topo != nil && topo.CombatSlotID != "" {
		return sys.ClusterRef(common.MeshSlotCombatKind(wID, topo.CombatSlotID), common.CombatOverworldActorName)
	}
	return sys.ClusterRef(common.WorldScopedKind(wID, common.CombatKind), common.CombatOverworldActorName)
}
