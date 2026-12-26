// Package meshctrl implements the lock-free Dynamic Server Meshing control plane Actor
// (MeshControllerKind) and cluster-wide Combat routing helpers.
// All state lives exclusively inside the single-threaded ControllerActor (zero mutexes).
package meshctrl

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
)

const (
	exportRetryMaxAttempts  = 12
	exportRetryBackoff      = 25 * time.Millisecond
	combatRedirectAttempts  = 6
	combatRedirectBackoff   = 15 * time.Millisecond
	cityOverflowTickPeriod  = 5 * time.Second
	topologyExtWriteTimeout = 3 * time.Second
	errSubstrMeshRedirect   = "mesh handover redirect"
	errSubstrLeaseActive    = "border lease active"
)

// Options configures optional thresholds for the MeshControllerActor.
type Options struct {
	WorldHalfCm            int32
	CityOverflowHighPct    int
	CityOverflowLowPct     int
	CityOverflowCloseDelay time.Duration
	NowFn                  func() time.Time
}

// ControllerActor is the lock-free singleton control plane for Dynamic Server Meshing:
//   - Manages explicit World mesh slot registration without Rendezvous hash churn;
//   - Orchestrates lossless live Region & CombatActor handover (DrainSlot) for zero-downtime World upgrades;
//   - Executes dynamic BSP spatial split & sibling merge across World slots;
//   - Tracks layerless multi-city population & hysteresis satellite-town overflow service activation.
type ControllerActor struct {
	grain.BaseActor
	opts         Options
	topos        map[string]*world.MeshTopology
	cityTrackers map[string]*world.CityOverflowTracker
	cancelTick   context.CancelFunc
}

func NewActor() grain.Actor {
	return NewActorWithOptions(Options{})
}

func NewActorWithOptions(opts Options) grain.Actor {
	wCfg := config.World()
	if opts.WorldHalfCm <= 0 {
		opts.WorldHalfCm = world.DefaultWorldHalfCm
	}
	if opts.CityOverflowHighPct <= 0 {
		opts.CityOverflowHighPct = wCfg.CityOverflowHighPct
		if opts.CityOverflowHighPct <= 0 {
			opts.CityOverflowHighPct = world.DefaultCityOverflowHighPct
		}
	}
	if opts.CityOverflowLowPct <= 0 {
		opts.CityOverflowLowPct = wCfg.CityOverflowLowPct
		if opts.CityOverflowLowPct <= 0 {
			opts.CityOverflowLowPct = world.DefaultCityOverflowLowPct
		}
	}
	if opts.CityOverflowCloseDelay <= 0 {
		opts.CityOverflowCloseDelay = config.ParseDurationOr(wCfg.CityOverflowCloseDelay, world.DefaultCityOverflowCloseDelay)
	}
	if opts.NowFn == nil {
		opts.NowFn = func() time.Time { return time.Now().UTC() }
	}
	return &ControllerActor{
		opts:         opts,
		topos:        make(map[string]*world.MeshTopology),
		cityTrackers: make(map[string]*world.CityOverflowTracker),
	}
}

func (a *ControllerActor) Started() error {
	if cancel, err := a.ScheduleRepeated(cityOverflowTickPeriod, cityOverflowTickPeriod, &pbi.Tick{}); err == nil {
		a.cancelTick = cancel
	}
	return nil
}

func (a *ControllerActor) PreStop() {
	if a.cancelTick != nil {
		a.cancelTick()
		a.cancelTick = nil
	}
}

func (a *ControllerActor) now() time.Time {
	return a.opts.NowFn()
}

func normalizeWorldID(id string) string {
	w := strings.TrimSpace(id)
	if w == "" {
		return common.DefaultWorldID
	}
	return w
}

func (a *ControllerActor) cityTracker(worldID string) *world.CityOverflowTracker {
	wID := normalizeWorldID(worldID)
	tr, ok := a.cityTrackers[wID]
	if !ok {
		tr = world.NewCityOverflowTracker(wID, world.DefaultCityCatalog(), a.opts.CityOverflowHighPct, a.opts.CityOverflowLowPct, a.opts.CityOverflowCloseDelay)
		a.cityTrackers[wID] = tr
	}
	return tr
}

func (a *ControllerActor) publishTopology(topo *world.MeshTopology) {
	if topo == nil {
		return
	}
	topo.UpdatedAtUnix = a.now().Unix()
	world.PublishMeshTopology(topo)
	pb := topo.ToProto()
	if sys := a.System(); sys != nil {
		sys.PublishGlobal(pb)
		if raw, err := json.Marshal(pb); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), topologyExtWriteTimeout)
			_ = sys.SetNodeExtData(ctx, common.MeshTopologyExtKey, string(raw))
			cancel()
		}
	}
}

func (a *ControllerActor) publishCityOverflow(worldID string) {
	tr := a.cityTracker(worldID)
	pb := tr.Snapshot(a.now())
	world.PublishCityOverflow(pb)
	if sys := a.System(); sys != nil {
		sys.PublishGlobal(pb)
	}
}

func (a *ControllerActor) Receive(ctx grain.Context) {
	switch msg := ctx.Message().(type) {
	case *pbi.Tick:
		now := a.now()
		for wID, tr := range a.cityTrackers {
			if tr.Tick(now) {
				a.publishCityOverflow(wID)
			}
		}

	case *pbi.MeshRegisterSlotReq:
		a.handleRegisterSlot(ctx, msg)

	case *pbi.MeshDrainSlotReq:
		a.handleDrainSlot(ctx, msg)

	case *pbi.MeshSplitCellReq:
		a.handleSplitCell(ctx, msg)

	case *pbi.MeshMergeCellsReq:
		a.handleMergeCells(ctx, msg)

	case *pbi.MeshTopologyQuery:
		wID := normalizeWorldID(msg.GetWorldId())
		if topo := a.topos[wID]; topo != nil {
			ctx.Reply(topo.ToProto())
		} else {
			ctx.Reply(&pbi.MeshTopologySnapshot{WorldId: wID})
		}

	case *pbi.CityLoadReport:
		if msg == nil || msg.CityId == "" {
			return
		}
		wID := normalizeWorldID(msg.WorldId)
		tr := a.cityTracker(wID)
		if changed, _ := tr.UpdateReporterPopulation(msg.CityId, msg.ReporterId, msg.Population, a.now()); changed {
			a.publishCityOverflow(wID)
		}

	case *pbi.CityStatusQuery:
		wID := normalizeWorldID(msg.GetWorldId())
		ctx.Reply(a.cityTracker(wID).Snapshot(a.now()))
	}
}

func (a *ControllerActor) handleRegisterSlot(ctx grain.Context, req *pbi.MeshRegisterSlotReq) {
	if req == nil || strings.TrimSpace(req.SlotId) == "" {
		ctx.Reply(&pbi.MeshRegisterSlotReply{Ok: false, Msg: "slot_id required"})
		return
	}
	wID := normalizeWorldID(req.WorldId)
	slotID := strings.TrimSpace(req.SlotId)
	topo := a.topos[wID]
	if topo == nil {
		topo = world.NewInitialMeshTopology(wID, a.opts.WorldHalfCm, slotID, "")
		a.topos[wID] = topo
		a.publishTopology(topo)
		ctx.Reply(&pbi.MeshRegisterSlotReply{Ok: true, Topology: topo.ToProto()})
		return
	}
	// Remove from draining if re-registered, add to active without perturbing existing cell ownership.
	topo.DrainingSlots = slices.DeleteFunc(topo.DrainingSlots, func(s string) bool { return s == slotID })
	if !slices.Contains(topo.ActiveSlots, slotID) {
		topo.ActiveSlots = append(topo.ActiveSlots, slotID)
		slices.Sort(topo.ActiveSlots)
		topo.TopologyEpoch++
		a.publishTopology(topo)
	}
	ctx.Reply(&pbi.MeshRegisterSlotReply{Ok: true, Topology: topo.ToProto()})
}

func (a *ControllerActor) exportRegionWithRetry(ref *grain.ActorRef, req *pbi.RegionHandoverExportReq) (*pbi.RegionHandoverExportReply, error) {
	var lastErr error
	for attempt := range exportRetryMaxAttempts {
		rep, err := a.Ask[*pbi.RegionHandoverExportReply](ref, req)
		if err == nil && rep != nil && rep.Ok {
			return rep, nil
		}
		if err != nil {
			lastErr = err
		} else if rep != nil {
			lastErr = errors.New(rep.Msg)
		} else {
			lastErr = errors.New("empty region export reply")
		}
		if !strings.Contains(lastErr.Error(), errSubstrLeaseActive) || attempt+1 == exportRetryMaxAttempts {
			break
		}
		time.Sleep(exportRetryBackoff)
	}
	return nil, lastErr
}

func (a *ControllerActor) pickTargetSlot(topo *world.MeshTopology, excludeSlot, explicitTarget string) (string, error) {
	if target := strings.TrimSpace(explicitTarget); target != "" {
		if target == excludeSlot {
			return "", errors.New("target slot must differ from source slot")
		}
		if !slices.Contains(topo.ActiveSlots, target) {
			return "", fmt.Errorf("target slot %q is not an active slot", target)
		}
		return target, nil
	}
	for _, s := range topo.ActiveSlots {
		if s != excludeSlot && !slices.Contains(topo.DrainingSlots, s) {
			return s, nil
		}
	}
	return "", errors.New("no healthy standby target slot available")
}

// handleDrainSlot executes zero-downtime live handover of all Region cells and CombatActor
// hosted on fromSlot onto a healthy target slot, rolling back cleanly on any import failure.
func (a *ControllerActor) handleDrainSlot(ctx grain.Context, req *pbi.MeshDrainSlotReq) {
	if req == nil || strings.TrimSpace(req.FromSlotId) == "" {
		ctx.Reply(&pbi.MeshDrainSlotReply{Ok: false, Msg: "from_slot_id required"})
		return
	}
	wID := normalizeWorldID(req.WorldId)
	fromSlot := strings.TrimSpace(req.FromSlotId)
	topo := a.topos[wID]
	if topo == nil {
		ctx.Reply(&pbi.MeshDrainSlotReply{Ok: false, Msg: "mesh topology not initialized for world"})
		return
	}
	toSlot, err := a.pickTargetSlot(topo, fromSlot, req.ToSlotId)
	if err != nil {
		ctx.Reply(&pbi.MeshDrainSlotReply{Ok: false, Msg: err.Error()})
		return
	}
	sys := a.System()
	if sys == nil {
		ctx.Reply(&pbi.MeshDrainSlotReply{Ok: false, Msg: "grain system unavailable"})
		return
	}

	// Mark source slot draining immediately so no new placements choose it.
	if !slices.Contains(topo.DrainingSlots, fromSlot) {
		topo.DrainingSlots = append(topo.DrainingSlots, fromSlot)
	}
	topo.ActiveSlots = slices.DeleteFunc(topo.ActiveSlots, func(s string) bool { return s == fromSlot })

	var migratedCells uint32
	for i := range topo.Cells {
		cell := topo.Cells[i]
		if cell.SlotID != fromSlot {
			continue
		}
		handoverID := rand.Text()
		srcRef, err := sys.ClusterRef(common.MeshSlotRegionKind(wID, fromSlot), cell.ActorName())
		if err != nil {
			a.restoreSlotAfterAbort(topo, fromSlot)
			ctx.Reply(&pbi.MeshDrainSlotReply{Ok: false, Msg: fmt.Sprintf("resolve source cell %s: %v", cell.CellID, err)})
			return
		}
		dstRef, err := sys.ClusterRef(common.MeshSlotRegionKind(wID, toSlot), cell.ActorName())
		if err != nil {
			a.restoreSlotAfterAbort(topo, fromSlot)
			ctx.Reply(&pbi.MeshDrainSlotReply{Ok: false, Msg: fmt.Sprintf("resolve target cell %s: %v", cell.CellID, err)})
			return
		}
		expRep, err := a.exportRegionWithRetry(srcRef, &pbi.RegionHandoverExportReq{
			HandoverId:   handoverID,
			TargetSlotId: toSlot,
			NextEpoch:    cell.CellEpoch + 1,
		})
		if err != nil || len(expRep.Snapshots) == 0 {
			_, _ = a.Ask[*pbi.RegionHandoverAck](srcRef, &pbi.RegionHandoverAbortReq{HandoverId: handoverID})
			a.restoreSlotAfterAbort(topo, fromSlot)
			ctx.Reply(&pbi.MeshDrainSlotReply{Ok: false, Msg: fmt.Sprintf("export cell %s failed: %v", cell.CellID, err)})
			return
		}
		impRep, err := a.Ask[*pbi.RegionHandoverImportReply](dstRef, &pbi.RegionHandoverImportReq{
			HandoverId: handoverID,
			Snapshot:   expRep.Snapshots[0],
		})
		if err != nil || impRep == nil || !impRep.Ok {
			_, _ = a.Ask[*pbi.RegionHandoverAck](srcRef, &pbi.RegionHandoverAbortReq{HandoverId: handoverID})
			a.restoreSlotAfterAbort(topo, fromSlot)
			msg := "import failed"
			if err != nil {
				msg = err.Error()
			} else if impRep != nil {
				msg = impRep.Msg
			}
			ctx.Reply(&pbi.MeshDrainSlotReply{Ok: false, Msg: fmt.Sprintf("import cell %s failed: %s", cell.CellID, msg)})
			return
		}
		// Atomic cutover: advance topology epoch & broadcast BEFORE committing/poisoning source.
		topo.Cells[i].SlotID = toSlot
		topo.Cells[i].CellEpoch++
		topo.TopologyEpoch++
		a.publishTopology(topo)
		_, _ = a.Ask[*pbi.RegionHandoverAck](srcRef, &pbi.RegionHandoverCommitReq{
			HandoverId:       handoverID,
			NewTopologyEpoch: topo.TopologyEpoch,
		})
		migratedCells++
	}

	combatMigrated := false
	if topo.CombatSlotID == fromSlot {
		handoverID := rand.Text()
		srcCombat, err := sys.ClusterRef(common.MeshSlotCombatKind(wID, fromSlot), common.CombatOverworldActorName)
		if err != nil {
			a.restoreSlotAfterAbort(topo, fromSlot)
			ctx.Reply(&pbi.MeshDrainSlotReply{Ok: false, Msg: fmt.Sprintf("resolve source combat: %v", err)})
			return
		}
		dstCombat, err := sys.ClusterRef(common.MeshSlotCombatKind(wID, toSlot), common.CombatOverworldActorName)
		if err != nil {
			a.restoreSlotAfterAbort(topo, fromSlot)
			ctx.Reply(&pbi.MeshDrainSlotReply{Ok: false, Msg: fmt.Sprintf("resolve target combat: %v", err)})
			return
		}
		expRep, err := a.Ask[*pbi.CombatHandoverExportReply](srcCombat, &pbi.CombatHandoverExportReq{
			HandoverId:   handoverID,
			TargetSlotId: toSlot,
			NextEpoch:    topo.CombatEpoch + 1,
		})
		if err != nil || expRep == nil || !expRep.Ok || expRep.Snapshot == nil {
			_, _ = a.Ask[*pbi.RegionHandoverAck](srcCombat, &pbi.CombatHandoverAbortReq{HandoverId: handoverID})
			a.restoreSlotAfterAbort(topo, fromSlot)
			ctx.Reply(&pbi.MeshDrainSlotReply{Ok: false, Msg: fmt.Sprintf("export combat failed: %v", err)})
			return
		}
		impRep, err := a.Ask[*pbi.RegionHandoverAck](dstCombat, &pbi.CombatHandoverImportReq{
			HandoverId: handoverID,
			Snapshot:   expRep.Snapshot,
		})
		if err != nil || impRep == nil || !impRep.Ok {
			_, _ = a.Ask[*pbi.RegionHandoverAck](srcCombat, &pbi.CombatHandoverAbortReq{HandoverId: handoverID})
			a.restoreSlotAfterAbort(topo, fromSlot)
			ctx.Reply(&pbi.MeshDrainSlotReply{Ok: false, Msg: fmt.Sprintf("import combat failed: %v", err)})
			return
		}
		topo.CombatSlotID = toSlot
		topo.CombatEpoch++
		topo.TopologyEpoch++
		a.publishTopology(topo)
		_, _ = a.Ask[*pbi.RegionHandoverAck](srcCombat, &pbi.CombatHandoverCommitReq{
			HandoverId: handoverID,
			NewEpoch:   topo.CombatEpoch,
		})
		combatMigrated = true
	}

	if migratedCells == 0 && !combatMigrated {
		topo.TopologyEpoch++
		a.publishTopology(topo)
	}
	ctx.Reply(&pbi.MeshDrainSlotReply{
		Ok:             true,
		MigratedCells:  migratedCells,
		CombatMigrated: combatMigrated,
		Topology:       topo.ToProto(),
	})
}

func (a *ControllerActor) restoreSlotAfterAbort(topo *world.MeshTopology, slotID string) {
	topo.DrainingSlots = slices.DeleteFunc(topo.DrainingSlots, func(s string) bool { return s == slotID })
	if !slices.Contains(topo.ActiveSlots, slotID) {
		topo.ActiveSlots = append(topo.ActiveSlots, slotID)
		slices.Sort(topo.ActiveSlots)
	}
}

// handleSplitCell performs live lossless BSP split of a hot cell across two slots.
func (a *ControllerActor) handleSplitCell(ctx grain.Context, req *pbi.MeshSplitCellReq) {
	if req == nil || strings.TrimSpace(req.CellId) == "" {
		ctx.Reply(&pbi.MeshSplitCellReply{Ok: false, Msg: "cell_id required"})
		return
	}
	wID := normalizeWorldID(req.WorldId)
	topo := a.topos[wID]
	if topo == nil {
		ctx.Reply(&pbi.MeshSplitCellReply{Ok: false, Msg: "mesh topology not initialized"})
		return
	}
	targetSlot := strings.TrimSpace(req.TargetSlotId)
	if targetSlot == "" {
		if cell, ok := topo.CellByID(req.CellId); ok {
			if picked, pErr := a.pickTargetSlot(topo, cell.SlotID, ""); pErr == nil {
				targetSlot = picked
			} else {
				targetSlot = cell.SlotID
			}
		}
	}
	parent, childA, childB, err := topo.PlanSplit(req.CellId, targetSlot, req.Axis, req.SplitCoord)
	if err != nil {
		ctx.Reply(&pbi.MeshSplitCellReply{Ok: false, Msg: err.Error()})
		return
	}
	sys := a.System()
	srcRef, err := sys.ClusterRef(common.MeshSlotRegionKind(wID, parent.SlotID), parent.ActorName())
	if err != nil {
		ctx.Reply(&pbi.MeshSplitCellReply{Ok: false, Msg: err.Error()})
		return
	}
	dstARef, err := sys.ClusterRef(common.MeshSlotRegionKind(wID, childA.SlotID), childA.ActorName())
	if err != nil {
		ctx.Reply(&pbi.MeshSplitCellReply{Ok: false, Msg: err.Error()})
		return
	}
	dstBRef, err := sys.ClusterRef(common.MeshSlotRegionKind(wID, childB.SlotID), childB.ActorName())
	if err != nil {
		ctx.Reply(&pbi.MeshSplitCellReply{Ok: false, Msg: err.Error()})
		return
	}

	handoverID := rand.Text()
	expRep, err := a.exportRegionWithRetry(srcRef, &pbi.RegionHandoverExportReq{
		HandoverId:   handoverID,
		TargetSlotId: childB.SlotID,
		NextEpoch:    childA.CellEpoch,
		SplitTargets: []*pbi.MeshCellProto{childA.ToProto(), childB.ToProto()},
	})
	if err != nil || len(expRep.Snapshots) != 2 {
		_, _ = a.Ask[*pbi.RegionHandoverAck](srcRef, &pbi.RegionHandoverAbortReq{HandoverId: handoverID})
		ctx.Reply(&pbi.MeshSplitCellReply{Ok: false, Msg: fmt.Sprintf("split export failed: %v", err)})
		return
	}
	impA, errA := a.Ask[*pbi.RegionHandoverImportReply](dstARef, &pbi.RegionHandoverImportReq{HandoverId: handoverID, Snapshot: expRep.Snapshots[0]})
	impB, errB := a.Ask[*pbi.RegionHandoverImportReply](dstBRef, &pbi.RegionHandoverImportReq{HandoverId: handoverID, Snapshot: expRep.Snapshots[1]})
	if errA != nil || impA == nil || !impA.Ok || errB != nil || impB == nil || !impB.Ok {
		_, _ = a.Ask[*pbi.RegionHandoverAck](srcRef, &pbi.RegionHandoverAbortReq{HandoverId: handoverID})
		ctx.Reply(&pbi.MeshSplitCellReply{Ok: false, Msg: fmt.Sprintf("split import failed: a=%v b=%v", errA, errB)})
		return
	}

	nextCells := make([]world.MeshCell, 0, len(topo.Cells)+1)
	for _, c := range topo.Cells {
		if c.CellID == parent.CellID {
			nextCells = append(nextCells, childA, childB)
		} else {
			nextCells = append(nextCells, c)
		}
	}
	topo.Cells = nextCells
	topo.TopologyEpoch++
	a.publishTopology(topo)
	_, _ = a.Ask[*pbi.RegionHandoverAck](srcRef, &pbi.RegionHandoverCommitReq{HandoverId: handoverID, NewTopologyEpoch: topo.TopologyEpoch})
	ctx.Reply(&pbi.MeshSplitCellReply{Ok: true, Topology: topo.ToProto()})
}

// handleMergeCells performs live lossless merge of two adjacent sibling cells back onto one target slot.
func (a *ControllerActor) handleMergeCells(ctx grain.Context, req *pbi.MeshMergeCellsReq) {
	if req == nil || strings.TrimSpace(req.CellAId) == "" || strings.TrimSpace(req.CellBId) == "" {
		ctx.Reply(&pbi.MeshMergeCellsReply{Ok: false, Msg: "cell_a_id and cell_b_id required"})
		return
	}
	wID := normalizeWorldID(req.WorldId)
	topo := a.topos[wID]
	if topo == nil {
		ctx.Reply(&pbi.MeshMergeCellsReply{Ok: false, Msg: "mesh topology not initialized"})
		return
	}
	cellA, cellB, merged, err := topo.PlanMerge(req.CellAId, req.CellBId, req.TargetSlotId)
	if err != nil {
		ctx.Reply(&pbi.MeshMergeCellsReply{Ok: false, Msg: err.Error()})
		return
	}
	sys := a.System()
	refA, err := sys.ClusterRef(common.MeshSlotRegionKind(wID, cellA.SlotID), cellA.ActorName())
	if err != nil {
		ctx.Reply(&pbi.MeshMergeCellsReply{Ok: false, Msg: err.Error()})
		return
	}
	refB, err := sys.ClusterRef(common.MeshSlotRegionKind(wID, cellB.SlotID), cellB.ActorName())
	if err != nil {
		ctx.Reply(&pbi.MeshMergeCellsReply{Ok: false, Msg: err.Error()})
		return
	}
	dstRef, err := sys.ClusterRef(common.MeshSlotRegionKind(wID, merged.SlotID), merged.ActorName())
	if err != nil {
		ctx.Reply(&pbi.MeshMergeCellsReply{Ok: false, Msg: err.Error()})
		return
	}

	handoverID := rand.Text()
	expA, errA := a.exportRegionWithRetry(refA, &pbi.RegionHandoverExportReq{HandoverId: handoverID, TargetSlotId: merged.SlotID, NextEpoch: merged.CellEpoch})
	if errA != nil || len(expA.Snapshots) == 0 {
		_, _ = a.Ask[*pbi.RegionHandoverAck](refA, &pbi.RegionHandoverAbortReq{HandoverId: handoverID})
		ctx.Reply(&pbi.MeshMergeCellsReply{Ok: false, Msg: fmt.Sprintf("merge export A failed: %v", errA)})
		return
	}
	expB, errB := a.exportRegionWithRetry(refB, &pbi.RegionHandoverExportReq{HandoverId: handoverID, TargetSlotId: merged.SlotID, NextEpoch: merged.CellEpoch})
	if errB != nil || len(expB.Snapshots) == 0 {
		_, _ = a.Ask[*pbi.RegionHandoverAck](refA, &pbi.RegionHandoverAbortReq{HandoverId: handoverID})
		_, _ = a.Ask[*pbi.RegionHandoverAck](refB, &pbi.RegionHandoverAbortReq{HandoverId: handoverID})
		ctx.Reply(&pbi.MeshMergeCellsReply{Ok: false, Msg: fmt.Sprintf("merge export B failed: %v", errB)})
		return
	}

	snapA := expA.Snapshots[0]
	snapA.CellId = merged.CellID
	snapA.MinX, snapA.MinY, snapA.MaxX, snapA.MaxY = merged.MinX, merged.MinY, merged.MaxX, merged.MaxY
	snapA.CellEpoch = merged.CellEpoch

	snapB := expB.Snapshots[0]
	snapB.CellId = merged.CellID
	snapB.MinX, snapB.MinY, snapB.MaxX, snapB.MaxY = merged.MinX, merged.MinY, merged.MaxX, merged.MaxY
	snapB.CellEpoch = merged.CellEpoch

	impA, errImpA := a.Ask[*pbi.RegionHandoverImportReply](dstRef, &pbi.RegionHandoverImportReq{HandoverId: handoverID, Snapshot: snapA, MergeAppend: false})
	impB, errImpB := a.Ask[*pbi.RegionHandoverImportReply](dstRef, &pbi.RegionHandoverImportReq{HandoverId: handoverID, Snapshot: snapB, MergeAppend: true})
	if errImpA != nil || impA == nil || !impA.Ok || errImpB != nil || impB == nil || !impB.Ok {
		_, _ = a.Ask[*pbi.RegionHandoverAck](refA, &pbi.RegionHandoverAbortReq{HandoverId: handoverID})
		_, _ = a.Ask[*pbi.RegionHandoverAck](refB, &pbi.RegionHandoverAbortReq{HandoverId: handoverID})
		ctx.Reply(&pbi.MeshMergeCellsReply{Ok: false, Msg: fmt.Sprintf("merge import failed: a=%v b=%v", errImpA, errImpB)})
		return
	}

	nextCells := make([]world.MeshCell, 0, len(topo.Cells)-1)
	for _, c := range topo.Cells {
		if c.CellID == cellA.CellID || c.CellID == cellB.CellID {
			continue
		}
		nextCells = append(nextCells, c)
	}
	nextCells = append(nextCells, merged)
	topo.Cells = nextCells
	topo.TopologyEpoch++
	a.publishTopology(topo)
	_, _ = a.Ask[*pbi.RegionHandoverAck](refA, &pbi.RegionHandoverCommitReq{HandoverId: handoverID, NewTopologyEpoch: topo.TopologyEpoch})
	_, _ = a.Ask[*pbi.RegionHandoverAck](refB, &pbi.RegionHandoverCommitReq{HandoverId: handoverID, NewTopologyEpoch: topo.TopologyEpoch})
	ctx.Reply(&pbi.MeshMergeCellsReply{Ok: true, Topology: topo.ToProto()})
}

// ============================================================================
// Shared Combat routing helpers (mesh-aware with transparent redirect retry)
// ============================================================================

// CombatRef resolves the authoritative CombatActor for worldID:
// routes to the slot-pinned CombatActor when Dynamic Server Meshing is active,
// or falls back to the standard world-scoped CombatKind.
func CombatRef(sys *grain.System, worldID string) (*grain.ActorRef, error) {
	if sys == nil {
		return nil, errors.New("grain system unavailable")
	}
	wID := strings.TrimSpace(worldID)
	if topo := world.ActiveMeshTopology(wID); topo != nil && topo.CombatSlotID != "" {
		return sys.ClusterRef(common.MeshSlotCombatKind(wID, topo.CombatSlotID), common.CombatOverworldActorName)
	}
	return sys.ClusterRef(common.WorldScopedKind(wID, common.CombatKind), common.CombatOverworldActorName)
}

// AskCombatWithMeshRetry invokes a CombatActor Ask with transparent retry across a live handover cutover.
func AskCombatWithMeshRetry[Resp proto.Message](ctx context.Context, sys *grain.System, worldID string, req proto.Message) (Resp, error) {
	var (
		zero    Resp
		lastErr error
	)
	for attempt := range combatRedirectAttempts {
		ref, err := CombatRef(sys, worldID)
		if err != nil {
			lastErr = err
		} else {
			rep, askErr := grain.Ask[Resp](ctx, ref, req)
			if askErr == nil {
				return rep, nil
			}
			lastErr = askErr
		}
		if lastErr == nil || !strings.Contains(lastErr.Error(), errSubstrMeshRedirect) || attempt+1 == combatRedirectAttempts {
			break
		}
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-time.After(combatRedirectBackoff):
		}
	}
	return zero, lastErr
}
