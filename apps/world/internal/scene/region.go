package scene

import (
	"fmt"
	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"time"
)

const East = common.EastKind
const West = common.WestKind

type regionActor struct {
	grain.BaseActor
	started           bool
	worldID           string
	sceneID           string
	meshCellID        string
	meshSlotID        string
	meshEpoch         uint64
	boundsMinX        int32
	boundsMinY        int32
	boundsMaxX        int32
	boundsMaxY        int32
	handoverID        string
	handingOver       bool
	handoverCommitted bool
	handoverPending   []grain.Context
	lastCityPop       map[string]uint32
	feed              areaFeed
	index             *Scene
	sweep             time.Time
	log               journal
	ghosts            map[string]*mirror
	remoteGhosts      map[world.ID]*ghostEntry
	pushedGhosts      map[world.ID]map[string]ghostTarget
	gateInterests     map[uint64]time.Time
	knownGates        map[uint64]time.Time
	waiting           []grain.Context
	frame             uint64
	capacity          int
	policy            policy
	bodies            map[world.ID]*pbi.SpatialBody
	zones             []*pbi.SpatialZone
	queue             []waiter
	wake              bool
	token             string
	until             time.Time
}

func (a *regionActor) safeSystem() *grain.System {
	if !a.started {
		return nil
	}
	return a.System()
}

func (a *regionActor) Started() error {
	a.started = true
	a.feed.started = time.Now().UnixNano()
	if wID, scID, cellID, ok := parseMeshRegionActorName(a.Self().Name()); ok {
		if a.worldID == "" {
			a.worldID = wID
		}
		a.sceneID = scID
		a.meshCellID = cellID
		if topo := world.ActiveMeshTopology(a.worldID); topo != nil {
			if mc, exists := topo.CellByID(cellID); exists {
				a.boundsMinX, a.boundsMinY = mc.MinX, mc.MinY
				a.boundsMaxX, a.boundsMaxY = mc.MaxX, mc.MaxY
				a.meshEpoch = mc.CellEpoch
				a.feed.key = mc.CenterRegion()
			}
		}
	} else {
		addr, err := world.ParseRegionAddress(a.Self().Name())
		if err != nil {
			return err
		}
		if a.worldID == "" && addr.WorldID != "" && addr.WorldID != "world" {
			a.worldID = addr.WorldID
		}
		a.sceneID = addr.SceneID
		a.feed.key = addr.Coord
	}
	// 非大世界主场景（sceneID != "overworld"）视为副本/团本实例，自动关闭玩家间碰撞体
	if a.index != nil {
		a.index.SetInstanceMode(a.sceneID != "" && a.sceneID != defaultRegionSceneID)
	}
	if sys := a.System(); sys != nil {
		sys.Subscribe(a.Self(), &pbi.OpsRuntimeConfig{})
		sys.Subscribe(a.Self(), &pbi.RegionInterestSync{})
	}
	return nil
}
func (a *regionActor) PreStop() {
	if sys := a.safeSystem(); sys != nil {
		sys.Unsubscribe(a.Self(), &pbi.OpsRuntimeConfig{})
		sys.Unsubscribe(a.Self(), &pbi.RegionInterestSync{})
	}
	a.started = false
	for _, pctx := range a.handoverPending {
		pctx.ReplyError(errMeshRedirect)
	}
	a.handoverPending = nil
	for _, w := range a.queue {
		w.ctx.ReplyError(errBusy)
	}
	for _, ctx := range a.waiting {
		ctx.ReplyError(errBusy)
	}
}

type waiter struct {
	ctx      grain.Context
	deadline time.Time
}

func (a *regionActor) drain(now time.Time) {
	if a.handingOver || a.handoverCommitted {
		return
	}
	for len(a.queue) > 0 {
		w := a.queue[0]
		expired := !now.Before(w.deadline)
		if !expired && a.token != "" && now.Before(a.until) {
			break
		}
		a.queue[0] = waiter{}
		a.queue = a.queue[1:]
		if expired {
			metrics.Rejected.Inc()
			w.ctx.ReplyError(errBusy)
			continue
		}
		v := a.handle(w.ctx.Message().(*pbi.RegionOp), now)
		v.Node = a.System().NodeID()
		w.ctx.Reply(v)
	}
	if len(a.queue) > 0 && !a.wake {
		_, err := a.ScheduleOnce(50*time.Millisecond, &pbi.LeaseWake{})
		if err != nil {
			for _, w := range a.queue {
				w.ctx.ReplyError(err)
			}
			a.queue = nil
			return
		}
		a.wake = true
	}
}
func (a *regionActor) Receive(ctx grain.Context) {
	if _, ok := ctx.Message().(*pbi.LeaseWake); ok {
		a.wake = false
		a.drain(time.Now())
		return
	}
	if _, ok := ctx.Message().(*pbi.FrameTick); ok {
		if a.handingOver || a.handoverCommitted {
			return
		}
		a.flush(time.Now())
		a.scheduleFeed()
		return
	}
	if _, ok := ctx.Message().(*pbi.AreaFlush); ok {
		a.feed.pending = false
		a.publish(time.Now())
		return
	}
	if cfg, ok := ctx.Message().(*pbi.OpsRuntimeConfig); ok {
		if cfg != nil && (cfg.Target == "" || cfg.Target == common.OpsTargetAll || cfg.Target == common.OpsTargetWorld) {
			if cfg.HasCellCap && cfg.CellCap > 0 {
				a.capacity = int(cfg.CellCap)
				if a.index != nil {
					a.index.capacity = int(cfg.CellCap)
				}
			}
			if cfg.HasSafeCap && cfg.SafeCap > 0 {
				a.policy.safe = int(cfg.SafeCap)
				if a.index != nil {
					a.index.policy.safe = int(cfg.SafeCap)
				}
			}
		}
		return
	}
	if msg, ok := ctx.Message().(*pbi.RegionInterestSync); ok {
		a.applyGateInterest(msg, time.Now())
		return
	}
	if msg, ok := ctx.Message().(*pbi.GhostSync); ok {
		a.applyGhostSync(msg, time.Now())
		return
	}
	if req, ok := ctx.Message().(*pbi.GhostHandoverReq); ok {
		a.handleGhostHandover(ctx, req)
		return
	}
	if req, ok := ctx.Message().(*pbi.RegionHandoverExportReq); ok {
		a.handleHandoverExport(ctx, req)
		return
	}
	if req, ok := ctx.Message().(*pbi.RegionHandoverImportReq); ok {
		a.handleHandoverImport(ctx, req)
		return
	}
	if req, ok := ctx.Message().(*pbi.RegionHandoverCommitReq); ok {
		a.handleHandoverCommit(ctx, req)
		return
	}
	if req, ok := ctx.Message().(*pbi.RegionHandoverAbortReq); ok {
		a.handleHandoverAbort(ctx, req)
		return
	}
	r, ok := ctx.Message().(*pbi.RegionOp)
	if !ok {
		ctx.ReplyError(fmt.Errorf("invalid region message"))
		return
	}
	if a.handoverCommitted {
		ctx.ReplyError(errMeshRedirect)
		return
	}
	if a.handingOver && r.Phase != pbi.RegionOp_RELEASE {
		a.handoverPending = append(a.handoverPending, ctx)
		return
	}
	a.handleRegionOp(ctx, r)
}

func (a *regionActor) handleRegionOp(ctx grain.Context, r *pbi.RegionOp) {
	defer a.scheduleFeed()
	if r.Phase == pbi.RegionOp_LOCK && (len(a.queue) > 0 || a.token != "" && a.token != r.Token && time.Now().Before(a.until)) {
		if len(a.queue) >= 128 {
			metrics.Rejected.Inc()
			ctx.ReplyError(errBusy)
			return
		}
		metrics.Queued.Inc()
		a.queue = append(a.queue, waiter{ctx, time.Now().Add(500 * time.Millisecond)})
		a.drain(time.Now())
		return
	}
	if r.Phase == pbi.RegionOp_FRAME {
		a.enqueue(ctx, time.Now())
		return
	}
	if r.Phase == pbi.RegionOp_SOLVE {
		if a.token != r.Token || !time.Now().Before(a.until) {
			ctx.Reply(&pbi.RegionView{})
			return
		}
		if err := a.refresh(r); err != nil {
			ctx.ReplyError(err)
			return
		}
		v, err := a.solve(r, time.Now())
		if err != nil {
			ctx.ReplyError(err)
			return
		}
		v.Node = a.System().NodeID()
		ctx.Reply(v)
		return
	}
	v := a.handle(r, time.Now())
	v.Node = a.System().NodeID()
	ctx.Reply(v)
	if r.Phase == pbi.RegionOp_RELEASE {
		if a.feed.deferred {
			a.publish(time.Now())
		}
		a.drain(time.Now())
	}
}
func (a *regionActor) handle(r *pbi.RegionOp, now time.Time) *pbi.RegionView {
	out := &pbi.RegionView{}
	if r.Token == "" {
		return out
	}
	if r.Phase == pbi.RegionOp_LOCK {
		if a.token != "" && a.token != r.Token && now.Before(a.until) {
			return out
		}
		a.token = r.Token
		a.until = now.Add(4 * time.Second)
		a.spatial(now)
		if r.Input != nil {
			if b := a.bodies[world.ID{Number: r.Input.Uid, NPC: r.Input.Npc}]; b != nil {
				out.Bodies = append(out.Bodies, b)
			}
		}
		out.Closed = a.zones
	} else {
		if a.token != r.Token || !now.Before(a.until) {
			return out
		}
		switch r.Phase {
		case pbi.RegionOp_SYNC:
			if len(r.Peers) != 1 {
				return out
			}
			out.Delta = a.delta(r.Peers[0])
		case pbi.RegionOp_RELEASE:
			a.token = ""
		case pbi.RegionOp_APPLY:
			if b := r.Body; b != nil {
				id := world.ID{Number: b.Uid, NPC: b.Npc}
				if r.Remove {
					if a.index != nil {
						a.index.drop(id)
					}
					a.log.record(a.bodies[id], nil)
					delete(a.bodies, id)
					a.revokeEntityGhosts(id)
				} else {
					delete(a.remoteGhosts, id)
					a.log.record(a.bodies[id], b)
					a.bodies[id] = b
					if a.index != nil {
						a.index.put(b)
					}
					if a.policy.lockFreeCrossing {
						a.syncEntityGhosts(b)
					}
				}
			}
			a.zones = r.Closed
		case pbi.RegionOp_SOLVE:
			v, err := a.solve(r, now)
			if err != nil {
				return out
			}
			return v
		default:
			return out
		}
	}
	out.Ok = true
	return out
}

// solve 在已锁定邻域上执行单步移动或首次出生求解：
// 1. 首次携非零存档坐标进图时，以存档点为中心加载邻域实体，避免误按原点加载导致漏判碰撞与视野；
// 2. 存档点若被静态障碍或其他实体占用，优先在附近就近避让；越界或热点封锁时返回 errSpawnFallback 交由路由层回退原点。
func (a *regionActor) solve(r *pbi.RegionOp, now time.Time) (*pbi.RegionView, error) {
	out := &pbi.RegionView{}
	if !valid(r.Input) || r.Frame == 0 {
		return out, nil
	}
	s := New()
	s.policy = a.policy
	s.capacity = a.capacity
	idx := a.spatial(now)
	uid := world.ID{Number: r.Input.Uid, NPC: r.Input.Npc}
	existing := a.bodies[uid]
	center := point{}
	pad := int32(10000)
	if existing != nil {
		center = point{X: existing.X, Y: existing.Y}
		pad = 3800
	} else if r.Input.HasSpawn && (r.Input.SpawnX != 0 || r.Input.SpawnY != 0) {
		center = point{X: r.Input.SpawnX, Y: r.Input.SpawnY}
		pad = 3800
	}
	idx.grid.Visit(center, center, pad, func(id world.ID) bool {
		if b := a.bodies[id]; b != nil {
			s.put(b)
		} else if g := a.remoteGhosts[id]; g != nil && g.body != nil {
			s.putGhost(g.body)
		}
		return true
	})
	for _, peer := range r.Peers {
		m := a.ghosts[ghostKey(peer)]
		if m == nil {
			return out, nil
		}
		for _, b := range m.bodies {
			if a.bodies[identity(b)] == nil {
				s.put(b)
			}
		}
	}
	for _, z := range r.Closed {
		k := point{X: z.X, Y: z.Y}
		if z.Disk {
			restore(s.hot, k, s.capAt(k))
		} else {
			restore(s.cells, k, s.capAt(point{X: k.X * 3200, Y: k.Y * 3200}))
		}
	}
	input := r.Input
	if existing == nil && input.HasSpawn && (input.SpawnX != 0 || input.SpawnY != 0) {
		spot, ok := s.findNearbySpawn(uid, center)
		if !ok {
			return nil, errSpawnFallback
		}
		if spot != center {
			input = proto.CloneOf(input)
			input.SpawnX = spot.X
			input.SpawnY = spot.Y
		}
	}
	tick := frameTime(r.Frame)
	if p := s.players[uid]; p != nil && tick.Before(p.last) {
		tick = p.last
	}
	reply, err := s.move(input, tick)
	if err != nil {
		return out, nil
	}
	p := s.players[uid]
	out.Result = reply
	out.Bodies = []*pbi.SpatialBody{{
		Uid: p.ID.Number, Npc: p.ID.NPC, X: p.Position.X, Y: p.Position.Y,
		Epoch: p.Epoch, Speed: p.speed, Revision: p.revision, Credit: p.credit, Updated: p.last.UnixNano(),
		WeaponModel: p.weaponModel, Faction: p.faction, Hp: p.hp, MaxHp: p.maxHP, MountId: p.mountID,
		Z: p.z, Yaw: p.yaw, ActionMask: p.actionMask, DefenseMask: p.defenseMask,
		Poise: p.poise, MaxPoise: p.maxPoise, Stamina: p.stamina, MaxStamina: p.maxStamina,
	}}
	for disk, m := range map[bool]map[point]occupancy{true: s.hot, false: s.cells} {
		for k, v := range m {
			if v.closed {
				out.Closed = append(out.Closed, &pbi.SpatialZone{X: k.X, Y: k.Y, Disk: disk})
			}
		}
	}
	out.Ok = true
	return out, nil
}
func restore(m map[point]occupancy, k point, cap int) {
	if v := m[k]; v.count > cap*4/5 {
		v.closed = true
		m[k] = v
	}
}
func Options(side string, capacity int) []grain.Option {
	return OptionsForWorld("", side, capacity)
}

// OptionsForWorld registers East/West RegionActor Kinds scoped to worldID so multiple
// independent World deployments can coexist inside one shared Grain/etcd cluster.
func OptionsForWorld(worldID, side string, capacity int) []grain.Option {
	if capacity < 1 || capacity > 1000000 {
		panic("invalid GRAIN_CELL_CAP")
	}
	if side != "" && side != "east" && side != "west" {
		panic("invalid GRAIN_REGION_SIDE")
	}
	p := policyFromEnv(capacity)
	var opts []grain.Option
	for _, baseKind := range []string{East, West} {
		if side == "" || baseKind == "region_"+side {
			scopedKind := common.WorldScopedKind(worldID, baseKind)
			wID := worldID
			opts = append(opts, grain.WithKind(scopedKind, func() grain.Actor {
				return &regionActor{worldID: wID, capacity: capacity, policy: p, bodies: make(map[world.ID]*pbi.SpatialBody)}
			}, grain.WithIdleTimeout(2*time.Minute)))
		}
	}
	return opts
}
