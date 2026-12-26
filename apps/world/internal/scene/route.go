package scene

import (
	"crypto/rand"
	"errors"
	"fmt"
	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
	"strings"
	"time"
)

const defaultRegionSceneID = "overworld"

var (
	errBusy          = errors.New("region busy or expired")
	errSpawnFallback = errors.New("spawn fallback to origin")
)

type participant struct {
	key    point
	cellID string
	cell   world.MeshCell
	isMesh bool
	ref    *grain.ActorRef
	view   *pbi.RegionView
}

func (b *behavior) request(ref *grain.ActorRef, r *pbi.RegionOp) (*pbi.RegionView, error) {
	v, e := b.Ask[*pbi.RegionView](ref, r)
	if e != nil {
		return nil, e
	}
	if !v.Ok {
		return nil, errBusy
	}
	return v, nil
}
func zoneOwner(z *pbi.SpatialZone) point {
	p := point{X: z.X, Y: z.Y}
	if !z.Disk {
		p.X *= 3200
		p.Y *= 3200
	}
	return p.Region()
}

// route 按坐标顺序仅锁定与本次查询相交的 Region（或 Dynamic Server Meshing 的动态 MeshCell）。
// 若命中热移交切流瞬间的 errMeshRedirect，毫秒级透明重试以实现 World 零停服无感切换；
// 若首次携非零历史存档坐标进图时目标点越界、满员或被封锁（errSpawnFallback），自动回退到原点安全出生。
func (b *behavior) route(input *pbi.SceneMove) (*ret.Move_Reply, error) {
	var (
		out *ret.Move_Reply
		err error
	)
	for attempt := range meshRedirectMaxAttempts {
		out, err = b.routeOnce(input)
		if !isMeshRedirectErr(err) {
			break
		}
		b.hasOwner = false
		b.ownerCellID = ""
		if attempt+1 < meshRedirectMaxAttempts {
			time.Sleep(meshRedirectBackoff)
		}
	}
	if err != nil && b.last.IsZero() && input.HasSpawn && (input.SpawnX != 0 || input.SpawnY != 0) && strings.Contains(err.Error(), errSpawnFallback.Error()) {
		fallback := proto.CloneOf(input)
		fallback.HasSpawn = false
		fallback.SpawnX = 0
		fallback.SpawnY = 0
		b.pos = point{}
		return b.routeOnce(fallback)
	}
	return out, err
}

func (b *behavior) routeOnce(input *pbi.SceneMove) (*ret.Move_Reply, error) {
	if time.Since(b.last) >= lease {
		b.pos = point{}
		b.last = time.Time{}
		b.hasOwner = false
		b.ownerCellID = ""
	}
	// 区分首次出生（b.last 为零值）与已入图后坐标过期：首次携非零存档坐标进图时，
	// 目标 Region 尚未有该实体记录属于正常状态，不应误判为 expired location；失败时重置未落地的 b.pos。
	spawning := b.last.IsZero()
	if spawning && input.HasSpawn {
		b.pos = point{X: input.SpawnX, Y: input.SpawnY}
		b.hasOwner = false
		b.ownerCellID = ""
	}
	var retErr error
	defer func() {
		if retErr != nil && spawning && b.last.IsZero() {
			b.pos = point{}
			b.hasOwner = false
			b.ownerCellID = ""
		}
	}()
	token := rand.Text()
	topo := world.ActiveMeshTopology(b.worldID)
	var (
		source     *grain.ActorRef
		sourceCell world.MeshCell
		useMesh    bool
		err        error
	)
	if topo != nil {
		if b.hasOwner && b.ownerCellID != "" {
			if mc, ok := topo.CellByID(b.ownerCellID); ok {
				source, err = meshCellRef(b.System(), b.worldID, mc)
				sourceCell = mc
				useMesh = true
			}
		}
		if !useMesh {
			if mc, ok := topo.ResolvePoint(b.pos); ok {
				source, err = meshCellRef(b.System(), b.worldID, mc)
				sourceCell = mc
				useMesh = true
			}
		}
	}
	if !useMesh {
		if b.hasOwner && b.ownerCellID == "" {
			source, err = regionRef(b.System(), b.worldID, b.ownerRegion)
		} else {
			source, err = regionRef(b.System(), b.worldID, b.pos.Region())
		}
	}
	if err != nil {
		retErr = err
		return nil, err
	}
	frame, err := b.request(source, &pbi.RegionOp{Phase: pbi.RegionOp_FRAME, Input: input})
	if err != nil {
		retErr = err
		return nil, err
	}
	if frame.Result != nil {
		b.pos = point{X: frame.Result.X, Y: frame.Result.Y}
		b.last = time.Now()
		if frame.HasOwner {
			b.hasOwner = true
			b.ownerCellID = frame.OwnerCellId
			b.ownerRegion = point{X: frame.OwnerRx, Y: frame.OwnerRy}
		}
		return frame.Result, nil
	}
	pad := int32(3800)
	if b.pos == (point{}) {
		pad = 10000
	}
	boxLo := point{X: b.pos.X - pad, Y: b.pos.Y - pad}
	boxHi := point{X: b.pos.X + pad, Y: b.pos.Y + pad}
	var parts []participant
	defer func() {
		for _, p := range parts {
			_, _ = b.request(p.ref, &pbi.RegionOp{Token: token, Phase: pbi.RegionOp_RELEASE})
		}
	}()
	solve := &pbi.RegionOp{Token: token, Phase: pbi.RegionOp_SOLVE, Input: input, Frame: frame.Frame, Rx: b.pos.Region().X, Ry: b.pos.Region().Y}

	var previous *pbi.SpatialBody
	if useMesh {
		cells := topo.CellsInBox(boxLo, boxHi)
		for _, mc := range cells {
			ref, err := meshCellRef(b.System(), b.worldID, mc)
			if err != nil {
				retErr = err
				return nil, err
			}
			view, err := b.request(ref, &pbi.RegionOp{Token: token, Input: input})
			if err != nil {
				retErr = err
				return nil, err
			}
			key := mc.CenterRegion()
			parts = append(parts, participant{key: key, cellID: mc.CellID, cell: mc, isMesh: true, ref: ref, view: view})
			if mc.CellID != sourceCell.CellID {
				solve.Peers = append(solve.Peers, &pbi.RegionCursor{X: key.X, Y: key.Y, Generation: mc.CellID})
			}
			for _, v := range view.Bodies {
				if v.Uid == input.Uid && v.Npc == input.Npc {
					previous = v
				}
			}
			solve.Closed = append(solve.Closed, view.Closed...)
		}
	} else {
		lo := boxLo.Region()
		hi := boxHi.Region()
		for x := lo.X; x <= hi.X; x++ {
			for y := lo.Y; y <= hi.Y; y++ {
				key := point{X: x, Y: y}
				ref, err := regionRef(b.System(), b.worldID, key)
				if err != nil {
					retErr = err
					return nil, err
				}
				view, err := b.request(ref, &pbi.RegionOp{Token: token, Input: input})
				if err != nil {
					retErr = err
					return nil, err
				}
				parts = append(parts, participant{key: key, ref: ref, view: view})
				if key != b.pos.Region() {
					solve.Peers = append(solve.Peers, &pbi.RegionCursor{X: x, Y: y})
				}
				for _, v := range view.Bodies {
					if v.Uid == input.Uid && v.Npc == input.Npc {
						previous = v
					}
				}
				solve.Closed = append(solve.Closed, view.Closed...)
			}
		}
	}
	if previous == nil && !spawning && b.pos != (point{}) {
		b.pos = point{}
		b.last = time.Time{}
		return nil, errors.New("expired location; retry join")
	}
	v, err := b.request(source, solve)
	if err != nil {
		retErr = err
		return nil, err
	}
	body := v.Bodies[0]
	next := point{X: body.X, Y: body.Y}
	var dest *participant
	for i := range parts {
		if parts[i].isMesh {
			if parts[i].cell.Contains(next, topo.WorldHalfCm) {
				dest = &parts[i]
				break
			}
		} else if parts[i].key == next.Region() {
			dest = &parts[i]
			break
		}
	}
	if dest == nil {
		retErr = errors.New("destination outside neighborhood")
		return nil, retErr
	}
	apply := func(p participant, rollback bool) error {
		op := &pbi.RegionOp{Token: token, Phase: pbi.RegionOp_APPLY}
		isDest := p.key == next.Region()
		isSrc := p.key == b.pos.Region()
		if p.isMesh {
			isDest = p.cellID == dest.cellID
			isSrc = p.cellID == sourceCell.CellID
		}
		if isDest || isSrc {
			op.Body = body
			op.Remove = !isDest
			if rollback {
				op.Remove = previous == nil || !isSrc
				if previous != nil {
					op.Body = previous
				}
			}
		}
		// Preserve hysteresis outside the area affected by this move.
		affected := func(z *pbi.SpatialZone) bool {
			k := point{X: z.X, Y: z.Y}
			if z.Disk {
				return inside(next, k) || previous != nil && inside(b.pos, k)
			}
			return next.Cell() == k || previous != nil && b.pos.Cell() == k
		}
		op.Closed = nil
		for _, z := range p.view.Closed {
			if !affected(z) {
				op.Closed = append(op.Closed, z)
			}
		}
		for _, z := range v.Closed {
			if affected(z) {
				if p.isMesh {
					pt := point{X: z.X, Y: z.Y}
					if !z.Disk {
						pt.X *= 3200
						pt.Y *= 3200
					}
					if p.cell.Contains(pt, topo.WorldHalfCm) {
						op.Closed = append(op.Closed, z)
					}
				} else if zoneOwner(z) == p.key {
					op.Closed = append(op.Closed, z)
				}
			}
		}
		if op.Body == nil && len(op.Closed) == 0 && len(p.view.Closed) == 0 {
			return nil
		}
		if rollback {
			op.Closed = p.view.Closed
		}
		_, e := b.request(p.ref, op)
		return e
	}
	for i, p := range parts {
		if err := apply(p, false); err != nil {
			for _, done := range parts[:i+1] {
				_ = apply(done, true)
			}
			retErr = err
			return nil, err
		}
	}
	b.pos = next
	b.last = time.Now()
	b.hasOwner = true
	if dest.isMesh {
		b.ownerCellID = dest.cellID
		b.ownerRegion = dest.key
	} else {
		b.ownerCellID = ""
		b.ownerRegion = dest.key
	}
	out := proto.CloneOf(v.Result)
	out.RegionNode = dest.view.Node
	return out, nil
}

// leave removes the entity from its current region immediately when exiting
// the world or rolling back a failed spawn.
func (b *behavior) leave(uid uint64) error {
	if b.last.IsZero() {
		return nil
	}
	var (
		ref *grain.ActorRef
		err error
	)
	if b.hasOwner {
		if b.ownerCellID != "" {
			if topo := world.ActiveMeshTopology(b.worldID); topo != nil {
				if mc, ok := topo.CellByID(b.ownerCellID); ok {
					ref, err = meshCellRef(b.System(), b.worldID, mc)
				}
			}
		} else {
			ref, err = regionRef(b.System(), b.worldID, b.ownerRegion)
		}
	}
	if ref == nil && err == nil {
		ref, err = regionRefForPoint(b.System(), b.worldID, b.pos)
	}
	if err != nil {
		return err
	}
	token := rand.Text()
	view, err := b.request(ref, &pbi.RegionOp{Token: token, Input: &pbi.SceneMove{Uid: uid, Npc: b.npc}})
	if err != nil {
		return err
	}
	defer func() {
		_, _ = b.request(ref, &pbi.RegionOp{Token: token, Phase: pbi.RegionOp_RELEASE})
	}()
	_, err = b.request(ref, &pbi.RegionOp{
		Token:  token,
		Phase:  pbi.RegionOp_APPLY,
		Body:   &pbi.SpatialBody{Uid: uid, Npc: b.npc},
		Remove: true,
		Closed: view.Closed,
	})
	if err != nil {
		return err
	}
	b.pos = point{}
	b.last = time.Time{}
	b.hasOwner = false
	b.ownerCellID = ""
	return nil
}

func meshCellRef(sys *grain.System, worldID string, mc world.MeshCell) (*grain.ActorRef, error) {
	return sys.ClusterRef(common.MeshSlotRegionKind(worldID, mc.SlotID), mc.ActorName())
}

func regionRefForPoint(sys *grain.System, worldID string, p point) (*grain.ActorRef, error) {
	if topo := world.ActiveMeshTopology(worldID); topo != nil {
		if mc, ok := topo.ResolvePoint(p); ok {
			return meshCellRef(sys, worldID, mc)
		}
	}
	return regionRef(sys, worldID, p.Region())
}

func regionRef(sys *grain.System, worldID string, k point) (*grain.ActorRef, error) {
	kind := East
	if k.X < 0 {
		kind = West
	}
	scopedKind := common.WorldScopedKind(worldID, kind)
	actorName := world.RegionName(k)
	if w := strings.TrimSpace(worldID); w != "" {
		actorName = world.RegionAddress{WorldID: w, SceneID: defaultRegionSceneID, Coord: k}.String()
	}
	return sys.ClusterRef(scopedKind, actorName)
}
func ghostKey(peer *pbi.RegionCursor) string {
	if peer != nil && peer.Generation != "" {
		return "m:" + peer.Generation
	}
	if peer == nil {
		return ""
	}
	return fmt.Sprintf("r:%d:%d", peer.X, peer.Y)
}

func (a *regionActor) refresh(r *pbi.RegionOp) error {
	if a.ghosts == nil {
		a.ghosts = make(map[string]*mirror)
	}
	topo := world.ActiveMeshTopology(a.worldID)
	for _, peer := range r.Peers {
		key := point{X: peer.X, Y: peer.Y}
		gKey := ghostKey(peer)
		var (
			ref *grain.ActorRef
			err error
		)
		if topo != nil && peer.Generation != "" {
			if mc, ok := topo.CellByID(peer.Generation); ok {
				ref, err = meshCellRef(a.System(), a.worldID, mc)
			}
		}
		if ref == nil && err == nil {
			ref, err = regionRef(a.System(), a.worldID, key)
		}
		if err != nil {
			return err
		}
		m := a.ghosts[gKey]
		if m == nil {
			m = &mirror{}
			a.ghosts[gKey] = m
		}
		c := m.cursor
		if c == nil {
			c = &pbi.RegionCursor{X: r.Rx, Y: r.Ry}
		}
		v, err := a.Ask[*pbi.RegionView](ref, &pbi.RegionOp{Token: r.Token, Phase: pbi.RegionOp_SYNC, Peers: []*pbi.RegionCursor{c}})
		if err != nil {
			return err
		}
		if a.token != r.Token || !time.Now().Before(a.until) || !v.Ok || !m.merge(v.Delta) {
			return errBusy
		}
	}
	return nil
}
