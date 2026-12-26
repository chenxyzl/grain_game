package scene

import (
	"context"
	"crypto/rand"
	"time"

	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
)

const (
	regionSideCm         int32 = 25600
	ghostStaleTTL              = 10 * time.Second
	ghostHandoverTimeout       = 2 * time.Second
)

// ghostEntry holds a read-only ghost entity replicated asynchronously from an adjacent Region/MeshCell.
type ghostEntry struct {
	sourceKey string
	body      *pbi.SpatialBody
	seenAt    time.Time
}

// ghostTarget identifies a neighbor Region or Dynamic MeshCell to receive async GhostSync or GhostHandoverReq.
type ghostTarget struct {
	key    string
	isMesh bool
	cell   world.MeshCell
	region point
}

func (a *regionActor) selfGhostKey() string {
	return a.canonicalInterestKey()
}

func (a *regionActor) effectiveBounds() (minX, minY, maxX, maxY int32) {
	if a.meshCellID != "" && a.boundsMaxX > a.boundsMinX && a.boundsMaxY > a.boundsMinY {
		return a.boundsMinX, a.boundsMinY, a.boundsMaxX, a.boundsMaxY
	}
	minX = a.feed.key.X * regionSideCm
	minY = a.feed.key.Y * regionSideCm
	return minX, minY, minX + regionSideCm, minY + regionSideCm
}

func (a *regionActor) worldHalfBound() int32 {
	if a.policy.half > 0 {
		return a.policy.half
	}
	return limit
}

// containsGeom reports whether p lies within this region/cell's strict geometric authority bounds.
func (a *regionActor) containsGeom(p point) bool {
	minX, minY, maxX, maxY := a.effectiveBounds()
	half := a.worldHalfBound()
	inX := p.X >= minX && (p.X < maxX || (maxX >= half && p.X <= maxX))
	inY := p.Y >= minY && (p.Y < maxY || (maxY >= half && p.Y <= maxY))
	return inX && inY
}

// exceedsHysteresis reports whether p has moved strictly beyond the +hysteresisCm band outside
// this region/cell's geometric bounds, indicating a real crossing (not boundary ping-pong).
func (a *regionActor) exceedsHysteresis(p point) bool {
	minX, minY, maxX, maxY := a.effectiveBounds()
	half := a.worldHalfBound()
	h := a.policy.hysteresisCm
	if h < 0 {
		h = 0
	}
	if p.X < minX-h && minX > -half {
		return true
	}
	if p.X >= maxX+h && maxX < half {
		return true
	}
	if p.Y < minY-h && minY > -half {
		return true
	}
	if p.Y >= maxY+h && maxY < half {
		return true
	}
	return false
}

// inHysteresisBand reports whether p has stepped across the geometric boundary line while still
// within the +hysteresisCm buffer where ownership stays on the current region to prevent ping-pong.
func (a *regionActor) inHysteresisBand(p point) bool {
	return !a.containsGeom(p) && !a.exceedsHysteresis(p)
}

func (a *regionActor) resolveTargetRef(t ghostTarget) (*grain.ActorRef, error) {
	sys := a.safeSystem()
	if sys == nil {
		return nil, errBusy
	}
	if t.isMesh {
		return meshCellRef(sys, a.worldID, t.cell)
	}
	return regionRef(sys, a.worldID, t.region)
}

// overlapNeighborTargets finds all adjacent Regions or Dynamic MeshCells whose bounds intersect
// the entity's ±ghostOverlapCm overlap halo, excluding self.
func (a *regionActor) overlapNeighborTargets(p point) []ghostTarget {
	overlap := a.policy.ghostOverlapCm
	if overlap <= 0 {
		overlap = defaultGhostOverlapCm
	}
	// Extend halo by hysteresisCm so entities in the hysteresis buffer keep syncing to adjacent cells.
	pad := overlap + max(int32(0), a.policy.hysteresisCm)
	half := a.worldHalfBound()
	lo := point{X: max(-half, p.X-pad), Y: max(-half, p.Y-pad)}
	hi := point{X: min(half, p.X+pad), Y: min(half, p.Y+pad)}
	selfKey := a.selfGhostKey()

	if topo := world.ActiveMeshTopology(a.worldID); topo != nil && a.meshCellID != "" {
		cells := topo.CellsInBox(lo, hi)
		out := make([]ghostTarget, 0, len(cells))
		for _, mc := range cells {
			k := world.CanonicalMeshCellKey(mc.CellID)
			if k == selfKey {
				continue
			}
			out = append(out, ghostTarget{key: k, isMesh: true, cell: mc})
		}
		return out
	}

	rLo := lo.Region()
	rHi := hi.Region()
	out := make([]ghostTarget, 0, 4)
	for rx := rLo.X; rx <= rHi.X; rx++ {
		for ry := rLo.Y; ry <= rHi.Y; ry++ {
			rk := point{X: rx, Y: ry}
			k := world.CanonicalRegionKey(rk)
			if k == selfKey {
				continue
			}
			out = append(out, ghostTarget{key: k, region: rk})
		}
	}
	return out
}

// resolveDestinationTarget locates the target Region or Dynamic MeshCell that geometrically owns point p.
func (a *regionActor) resolveDestinationTarget(p point) (ghostTarget, bool) {
	selfKey := a.selfGhostKey()
	if topo := world.ActiveMeshTopology(a.worldID); topo != nil && a.meshCellID != "" {
		mc, ok := topo.ResolvePoint(p)
		if !ok {
			return ghostTarget{}, false
		}
		k := world.CanonicalMeshCellKey(mc.CellID)
		if k == selfKey {
			return ghostTarget{}, false
		}
		return ghostTarget{key: k, isMesh: true, cell: mc}, true
	}
	rk := p.Region()
	k := world.CanonicalRegionKey(rk)
	if k == selfKey {
		return ghostTarget{}, false
	}
	return ghostTarget{key: k, region: rk}, true
}

// syncEntityGhosts asynchronously pushes read-only Ghost copies to all adjacent Regions/MeshCells
// whose overlap zone intersects b, and revokes ghosts from neighbors b has moved away from.
func (a *regionActor) syncEntityGhosts(b *pbi.SpatialBody) {
	if b == nil || a.safeSystem() == nil {
		return
	}
	id := identity(b)
	targets := a.overlapNeighborTargets(point{X: b.X, Y: b.Y})
	if a.pushedGhosts == nil {
		a.pushedGhosts = make(map[world.ID]map[string]ghostTarget)
	}
	prev := a.pushedGhosts[id]
	next := make(map[string]ghostTarget, len(targets))
	selfKey := a.selfGhostKey()
	for _, t := range targets {
		next[t.key] = t
		if ref, err := a.resolveTargetRef(t); err == nil {
			ref.Tell(&pbi.GhostSync{
				SourceKey: selfKey,
				Changed:   []*pbi.SpatialBody{proto.CloneOf(b)},
			})
			metrics.GhostSyncs.Inc()
		}
	}
	for oldKey, oldTarget := range prev {
		if _, stillNear := next[oldKey]; stillNear {
			continue
		}
		if ref, err := a.resolveTargetRef(oldTarget); err == nil {
			ref.Tell(&pbi.GhostSync{
				SourceKey: selfKey,
				Removed:   []*pbi.SpatialBody{{Uid: id.Number, Npc: id.NPC}},
			})
		}
	}
	if len(next) == 0 {
		delete(a.pushedGhosts, id)
	} else {
		a.pushedGhosts[id] = next
	}
}

// revokeEntityGhosts asynchronously revokes all read-only Ghosts previously pushed for id.
func (a *regionActor) revokeEntityGhosts(id world.ID) {
	if a.pushedGhosts == nil {
		return
	}
	prev := a.pushedGhosts[id]
	delete(a.pushedGhosts, id)
	if len(prev) == 0 || a.safeSystem() == nil {
		return
	}
	selfKey := a.selfGhostKey()
	for _, t := range prev {
		if ref, err := a.resolveTargetRef(t); err == nil {
			ref.Tell(&pbi.GhostSync{
				SourceKey: selfKey,
				Removed:   []*pbi.SpatialBody{{Uid: id.Number, Npc: id.NPC}},
			})
		}
	}
}

// applyGhostSync ingests an async read-only GhostSync batch from a neighbor Region/MeshCell.
func (a *regionActor) applyGhostSync(msg *pbi.GhostSync, now time.Time) {
	if msg == nil || msg.SourceKey == "" {
		return
	}
	if a.remoteGhosts == nil {
		a.remoteGhosts = make(map[world.ID]*ghostEntry)
	}
	for _, rem := range msg.Removed {
		if rem == nil {
			continue
		}
		id := identity(rem)
		if cur, ok := a.remoteGhosts[id]; ok && cur.sourceKey == msg.SourceKey {
			delete(a.remoteGhosts, id)
			if a.index != nil {
				a.index.dropGhost(id)
			}
		}
	}
	for _, ch := range msg.Changed {
		if ch == nil {
			continue
		}
		id := identity(ch)
		if a.bodies[id] != nil {
			// Local authoritative entity always wins over remote ghost.
			continue
		}
		if cur, ok := a.remoteGhosts[id]; ok && cur.body != nil {
			if cur.body.Epoch > ch.Epoch || (cur.body.Epoch == ch.Epoch && cur.body.Updated > ch.Updated) {
				continue
			}
		}
		cp := proto.CloneOf(ch)
		a.remoteGhosts[id] = &ghostEntry{sourceKey: msg.SourceKey, body: cp, seenAt: now}
		if a.index != nil {
			a.index.putGhost(cp)
		}
	}
}

func (a *regionActor) sweepRemoteGhosts(now time.Time) {
	for id, g := range a.remoteGhosts {
		if g == nil || now.Sub(g.seenAt) >= ghostStaleTTL {
			delete(a.remoteGhosts, id)
			if a.index != nil {
				a.index.dropGhost(id)
			}
		}
	}
}

// handleGhostHandover receives a lock-free one-way authority handover from a neighbor Region/MeshCell.
func (a *regionActor) handleGhostHandover(ctx grain.Context, req *pbi.GhostHandoverReq) {
	if req == nil || req.Body == nil || req.HandoverToken == "" {
		ctx.Reply(&pbi.GhostHandoverReply{Ok: false, Msg: "invalid ghost handover request"})
		return
	}
	if a.handingOver || a.handoverCommitted {
		ctx.Reply(&pbi.GhostHandoverReply{Ok: false, Msg: errMeshRedirect.Error()})
		return
	}
	now := time.Now()
	s := a.spatial(now)
	b := proto.CloneOf(req.Body)
	id := identity(b)

	// Monotonic Epoch idempotency guard: ignore stale/reordered handover retries.
	if existing := a.bodies[id]; existing != nil && existing.Epoch >= b.Epoch {
		var nodeID uint64
		if sys := a.safeSystem(); sys != nil {
			nodeID = sys.NodeID()
		}
		ctx.Reply(&pbi.GhostHandoverReply{
			Ok:           true,
			TargetNode:   nodeID,
			TargetCellId: a.meshCellID,
			TargetRx:     a.feed.key.X,
			TargetRy:     a.feed.key.Y,
		})
		return
	}

	// Preserve cell & hotspot admission protection on lock-free crossing.
	pos := point{X: b.X, Y: b.Y}
	if !id.NPC && (s.cells[pos.Cell()].closed || s.heated(pos)) {
		metrics.EntryDenied.Inc()
		ctx.Reply(&pbi.GhostHandoverReply{Ok: false, EntryDenied: true, Msg: "target cell or hotspot closed"})
		return
	}

	// Promote entity to authoritative on this region and drop any remote ghost shadow.
	delete(a.remoteGhosts, id)
	s.dropGhost(id)
	prev := a.bodies[id]
	a.bodies[id] = b
	s.put(b)
	a.log.record(prev, b)
	a.updateZones(s, pos, pos)
	a.scheduleFeed()

	// Immediately push read-only Ghost back into overlap neighbors (including the old owner)
	// so border bystanders experience zero visual flicker.
	a.syncEntityGhosts(b)

	var nodeID uint64
	if sys := a.safeSystem(); sys != nil {
		nodeID = sys.NodeID()
	}
	ctx.Reply(&pbi.GhostHandoverReply{
		Ok:           true,
		TargetNode:   nodeID,
		TargetCellId: a.meshCellID,
		TargetRx:     a.feed.key.X,
		TargetRy:     a.feed.key.Y,
	})
}

// executeLockFreeHandover attempts a single-hop, lock-free authority transfer to the destination
// Region/MeshCell once an entity steps beyond +hysteresisCm.
// On success, the local authoritative body is instantly downgraded to a read-only Ghost.
func (a *regionActor) executeLockFreeHandover(prev, next *pbi.SpatialBody, now time.Time) (rep *pbi.GhostHandoverReply, ok bool) {
	dst, found := a.resolveDestinationTarget(point{X: next.X, Y: next.Y})
	if !found {
		return nil, false
	}
	ref, err := a.resolveTargetRef(dst)
	if err != nil {
		return nil, false
	}
	handoverBody := proto.CloneOf(next)
	handoverBody.Epoch = max(prev.Epoch+1, handoverBody.Epoch)

	askCtx, cancel := context.WithTimeout(context.Background(), ghostHandoverTimeout)
	reply, err := a.AskContext[*pbi.GhostHandoverReply](askCtx, ref, &pbi.GhostHandoverReq{
		HandoverToken: rand.Text(),
		FromKey:       a.selfGhostKey(),
		Body:          handoverBody,
	})
	cancel()
	if err != nil || reply == nil || !reply.Ok {
		return reply, false
	}

	// Authority accepted by destination: downgrade local body to a read-only Ghost immediately.
	id := identity(handoverBody)
	if a.index != nil {
		a.index.drop(id)
	}
	a.log.record(next, nil)
	delete(a.bodies, id)
	a.revokeEntityGhosts(id)

	if a.remoteGhosts == nil {
		a.remoteGhosts = make(map[world.ID]*ghostEntry)
	}
	a.remoteGhosts[id] = &ghostEntry{sourceKey: dst.key, body: handoverBody, seenAt: now}
	if a.index != nil {
		a.index.putGhost(handoverBody)
	}

	metrics.GhostHandovers.Inc()
	metrics.Migrations.Inc()
	return reply, true
}
