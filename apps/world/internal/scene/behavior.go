package scene

import (
	"context"
	"errors"
	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/anticheat"
	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/eventlog"
	"grain_game/apps/shared/meshctrl"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	avatarCombatAskTimeout = 5 * time.Second
	defaultAvatarSpeedCm   = uint32(600)
	codeBadRequest         = int32(400)
	codeForbidden          = int32(403)
	codeNotFound           = int32(404)
	codeConflict           = int32(409)
	codeInternalError      = int32(500)
	codeUnavailable        = int32(503)
)

// behavior 是玩家 Avatar 与巡逻 NPC 共用的移动/同步行为 Actor（挂载在不同 Grain Kind 下）：
// 实体身份始终由 Actor 名称权威决定（正式角色为 "c:<characterId>"，与历史游客数字 UID 隔离），绝不信任客户端载荷。
type behavior struct {
	grain.BaseActor
	worldID    string
	npc        bool
	patrolling bool
	scheduled  bool
	ai         *NPCAgent
	observed   map[world.ID]ObservedPlayer
	statics     *world.StaticMap
	pos         point
	hasOwner    bool
	ownerCellID string
	ownerRegion point
	busy        bool
	last       time.Time
	revision   uint64
	speed      uint32
	connGen    int64
	stats      AvatarStats
	npcHP       int32
	npcMaxHP    int32
	npcDead     bool
	z           int32
	yaw         float32
	actionMask  combat.ActionFlag
	defenseMask combat.DefenseFlag
	stamina           int32
	maxStamina        int32
	poise             int32
	maxPoise          int32
	activeWeaponModel uint32
	detector          *anticheat.CharacterDetector
}

func (b *behavior) inspectPlayerMove(uid uint64, pos point, maxSpeed uint32, isTeleport bool, now time.Time) {
	if b.npc || isTeleport {
		return
	}
	tel := config.Telemetry()
	if tel.AntiCheatEnabled != nil && !*tel.AntiCheatEnabled {
		return
	}
	if b.detector == nil {
		b.detector = anticheat.NewCharacterDetector(int64(uid), anticheat.Policy{
			KickThreshold: tel.AntiCheatKickScore,
		}, nil)
	}
	vec := world.Vec3{X: pos.X, Y: pos.Y, Z: world.TerrainHeightCm(pos.X, pos.Y)}
	res := b.detector.InspectMove(vec, maxSpeed, now)
	if res.Violation != "" {
		metrics.AntiCheatAlerts.Inc()
		replayRaw, _ := b.detector.ExportReplayJSON()
		eventlog.Default().Behavior(eventlog.BehaviorEvent{
			ServerID: b.worldID,
			CharID:   int64(uid),
			Event:    anticheat.BehaviorEventAlert,
			Detail:   string(res.Violation),
			Extra: map[string]any{
				"violation":  string(res.Violation),
				"score":      res.TotalScore,
				"scoreDelta": res.ScoreDelta,
				"action":     int(res.Action),
				"replay":     string(replayRaw),
			},
		})
		if b.Self() != nil && b.Logger() != nil {
			b.Logger().Warn("anticheat movement anomaly flagged",
				"charId", uid,
				"violation", res.Violation,
				"score", res.TotalScore,
				"action", res.Action,
			)
		}
	}
}

func parseActorID(name string) (uint64, error) {
	raw := strings.TrimPrefix(name, "c:")
	return strconv.ParseUint(raw, 10, 63)
}

func (b *behavior) syncCombatPosition(uid uint64, npc bool, out *ret.Move_Reply) {
	if out == nil || b.System() == nil {
		return
	}
	ref, err := meshctrl.CombatRef(b.System(), b.worldID)
	if err != nil || ref == nil {
		return
	}
	ref.Tell(&pbi.CombatUpsertUnit{
		Uid:           uid,
		Npc:           npc,
		X:             out.X,
		Y:             out.Y,
		NonCombat:     out.NonCombat,
		UpdatePosOnly: true,
	})
}

func NewAvatar() grain.Actor { return NewAvatarForWorld("") }
func NewAvatarForWorld(worldID string) grain.Actor {
	return &behavior{worldID: worldID}
}
func NewNPC() grain.Actor { return NewNPCForWorld("") }
func NewNPCForWorld(worldID string) grain.Actor {
	b := &behavior{worldID: worldID, npc: true, npcHP: 240, npcMaxHP: 240}
	if os.Getenv("GRAIN_STATIC_COLLISION") == "1" {
		b.statics = world.DefaultStaticMap()
	}
	return b
}
func (b *behavior) Receive(ctx grain.Context) {
	id, err := parseActorID(b.Self().Name())
	if p, yes := ctx.Message().(*pbi.Patrol); yes && err == nil && p.Uid == id {
		b.patrol(p)
		return
	}
	if ns, yes := ctx.Message().(*pbi.NPCSync); yes && b.npc && err == nil && ns.Uid == id {
		if ns.MaxHp > 0 {
			b.npcMaxHP = ns.MaxHp
		} else if b.npcMaxHP <= 0 {
			b.npcMaxHP = 240
		}
		b.npcHP = ns.Hp
		if b.npcHP < 0 {
			b.npcHP = 0
		}
		if b.npcHP > b.npcMaxHP {
			b.npcHP = b.npcMaxHP
		}
		b.npcDead = ns.Dead
		if b.ai != nil {
			if b.npcDead {
				b.ai.State = NPCDead
				b.ai.DeadAt = time.Now().UTC()
				b.ai.Aggro = make(map[world.ID]int32)
				b.ai.Target = nil
			} else if b.ai.State == NPCDead {
				b.ai.State = NPCPatrol
				b.ai.Pos = b.ai.SpawnPos
				b.ai.Aggro = make(map[world.ID]int32)
				b.ai.Target = nil
				b.ai.Stats.Heal(b.ai.Stats.MaxHP())
			}
		}
		if b.busy {
			return
		}
		b.busy = true
		defer func() { b.busy = false }()
		if b.npcDead {
			if !b.last.IsZero() {
				_ = b.leave(id)
			}
			return
		}
		// Alive: push HP update (or respawn back into scene after death) so every player sees it immediately.
		move := &pbi.SceneMove{
			Uid:      id,
			Npc:      true,
			Input:    &ret.Move_Request{},
			Revision: 1,
			SpeedCm:  240,
			Faction:  3,
			Hp:       b.npcHP,
			MaxHp:    b.npcMaxHP,
		}
		if b.last.IsZero() {
			spawn := combat.MonsterSpawnPos(id)
			move.HasSpawn = true
			move.SpawnX = spawn.X
			move.SpawnY = spawn.Y
		}
		if out, rErr := b.route(move); rErr == nil {
			b.syncCombatPosition(id, true, out)
		}
		return
	}
	if cs, yes := ctx.Message().(*pbi.CombatStateSync); yes && err == nil && cs.Uid == id && cs.Npc == b.npc {
		b.actionMask = combat.ActionFlag(cs.ActionMask)
		b.defenseMask = combat.DefenseFlag(cs.DefenseMask)
		b.stamina = cs.Stamina
		b.maxStamina = cs.MaxStamina
		b.poise = cs.Poise
		b.maxPoise = cs.MaxPoise
		return
	}
	if ac, yes := ctx.Message().(*pbi.AvatarCombatRPC); yes {
		ctx.Reply(b.handleAvatarCombatRPC(id, err, ac))
		return
	}
	if lv, yes := ctx.Message().(*pbi.SceneLeave); yes {
		if err != nil || lv.Uid != id || lv.Npc != b.npc {
			ctx.ReplyError(errors.New("invalid leave intent"))
			return
		}
		if lv.ConnGen > 0 && lv.ConnGen < b.connGen {
			ctx.Reply(&pbi.SceneLeaveReply{Ok: false})
			return
		}
		if b.busy {
			ctx.ReplyError(errors.New("movement pending"))
			return
		}
		b.busy = true
		defer func() { b.busy = false }()
		if err := b.leave(id); err != nil {
			ctx.ReplyError(err)
			return
		}
		ctx.Reply(&pbi.SceneLeaveReply{Ok: true})
		return
	}
	if snap, yes := ctx.Message().(*pbi.AttrSnapshot); yes {
		if err != nil || snap.Uid != id {
			ctx.ReplyError(errors.New("invalid attribute snapshot target"))
			return
		}
		rep := b.stats.ApplySnapshot(snap)
		if rep.Applied {
			b.revision = b.stats.Revision()
			b.speed = b.stats.SpeedCm()
			// If already placed in a region and idle, immediately push a 0-delta move so nearby players see gear/mount/HP changes.
			if !b.last.IsZero() && !b.busy {
				b.busy = true
				_, _ = b.route(&pbi.SceneMove{
					Uid:         id,
					Npc:         b.npc,
					Revision:    b.revision,
					SpeedCm:     b.speed,
					Input:       &ret.Move_Request{},
					ConnGen:     b.connGen,
					WeaponModel: b.stats.WeaponModel(),
					Faction:     b.stats.Faction(),
					Hp:          b.stats.CurrentHP(),
					MaxHp:       b.stats.MaxHP(),
					MountId:     b.stats.MountID(),
				})
				b.busy = false
			}
		}
		ctx.Reply(rep)
		return
	}
	r, ok := ctx.Message().(*pbi.SceneMove)
	if !ok || err != nil || r.Uid != id || !valid(r) {
		ctx.ReplyError(errors.New("invalid movement intent"))
		return
	}
	if r.ConnGen > 0 {
		if r.ConnGen < b.connGen {
			ctx.ReplyError(errors.New("stale connection generation"))
			return
		}
		b.connGen = r.ConnGen
	}
	// If Avatar was rebuilt (e.g. after old World node shutdown during zero-downtime handover)
	// and has not received an attribute snapshot yet, pull full snapshot + authoritative saved
	// coordinates from PlayerActor so the entity seamlessly reconnects to its migrated Region
	// without teleporting back to origin (0,0).
	var pulledPos *point
	if !b.npc && b.stats.NeedsResync() && strings.HasPrefix(b.Self().Name(), "c:") {
		if ref, e := b.System().ClusterRef(common.PlayerKind, b.Self().Name()); e == nil {
			if pulled, e := b.Ask[*pbi.AttrSnapshot](ref, &pbi.AttrPullRequest{Uid: id}); e == nil && pulled != nil {
				if rep := b.stats.ApplySnapshot(pulled); rep.Applied {
					b.revision = b.stats.Revision()
					b.speed = b.stats.SpeedCm()
				}
				if pulled.HasPos {
					pt := point{X: pulled.PosX, Y: pulled.PosY}
					pulledPos = &pt
				}
			}
		}
	}
	if r.Revision > b.revision {
		b.revision = r.Revision
		b.speed = r.SpeedCm
	}
	// Authoritative atomic state movement gate: ActionNoMove rejects non-teleport player displacement.
	if !b.npc && !r.Teleport && !r.HasSpawn && (r.Input.Dx != 0 || r.Input.Dy != 0) && b.actionMask&combat.ActionNoMove != 0 {
		ctx.Reply(&ret.Move_Reply{
			X:       b.pos.X,
			Y:       b.pos.Y,
			Blocked: true,
			Radius:  Radius,
			AckSeq:  r.Input.InputSeq,
		})
		return
	}
	if b.busy {
		ctx.ReplyError(errors.New("movement pending"))
		return
	}
	b.busy = true
	defer func() { b.busy = false }()
	if r.Teleport && !b.last.IsZero() {
		_ = b.leave(id)
	}
	hasSpawn := r.HasSpawn
	spawnX := r.SpawnX
	spawnY := r.SpawnY
	if !hasSpawn && b.last.IsZero() && pulledPos != nil {
		hasSpawn = true
		spawnX = pulledPos.X
		spawnY = pulledPos.Y
	}
	weaponModel := r.WeaponModel
	faction := r.Faction
	hp := r.Hp
	maxHP := r.MaxHp
	mountID := r.MountId
	if b.stats.Revision() > 0 {
		weaponModel = b.stats.WeaponModel()
		if b.stats.Faction() > 0 {
			faction = b.stats.Faction()
		}
		hp = b.stats.CurrentHP()
		maxHP = b.stats.MaxHP()
		mountID = b.stats.MountID()
	}
	if b.activeWeaponModel > 0 {
		weaponModel = b.activeWeaponModel
	}
	noUnitCollision := r.NoUnitCollision || (b.defenseMask&combat.DefenseNoUnitCollision != 0)
	out, err := b.route(&pbi.SceneMove{
		Uid:             id,
		Npc:             b.npc,
		Revision:        b.revision,
		SpeedCm:         b.speed,
		Input:           r.Input,
		ConnGen:         b.connGen,
		HasSpawn:        hasSpawn,
		SpawnX:          spawnX,
		SpawnY:          spawnY,
		WeaponModel:     weaponModel,
		Faction:         faction,
		Hp:              hp,
		MaxHp:           maxHP,
		MountId:         mountID,
		NoUnitCollision: noUnitCollision,
		Z:               b.z,
		Yaw:             b.yaw,
		ActionMask:      uint64(b.actionMask),
		DefenseMask:     uint64(b.defenseMask),
		Poise:           b.poise,
		MaxPoise:        b.maxPoise,
		Stamina:         b.stamina,
		MaxStamina:      b.maxStamina,
	})
	if err != nil {
		ctx.ReplyError(err)
		return
	}
	b.syncCombatPosition(id, b.npc, out)
	if !out.Blocked {
		b.inspectPlayerMove(id, point{X: out.X, Y: out.Y}, b.speed, r.Teleport || hasSpawn, time.Now().UTC())
	}
	ctx.Reply(out)
}
func valid(r *pbi.SceneMove) bool {
	return r != nil && r.Input != nil && r.SpeedCm > 0 && r.SpeedCm <= 2000 && r.Revision > 0
}

// handleAvatarCombatRPC executes high-frequency ROUTE_AVATAR combat RPCs directly inside
// World AvatarActor -> same-World CombatActor with strict conn_gen generation validation.
func (b *behavior) handleAvatarCombatRPC(id uint64, idErr error, msg *pbi.AvatarCombatRPC) *ret.ReplyPack {
	req := msg.GetReq()
	reply := &ret.ReplyPack{}
	if req != nil {
		reply.Sn = req.Sn
		reply.RpcId = req.RpcId
	}
	if idErr != nil || msg == nil || req == nil || b.npc || msg.Uid != id {
		reply.Code = codeBadRequest
		reply.Msg = "invalid avatar combat request"
		return reply
	}
	if msg.ConnGen > 0 {
		if msg.ConnGen < b.connGen {
			reply.Code = codeForbidden
			reply.Msg = "stale connection generation"
			return reply
		}
		b.connGen = msg.ConnGen
	}
	sys := b.System()
	if sys == nil {
		reply.Code = codeUnavailable
		reply.Msg = "world combat actor unavailable"
		return reply
	}
	ctx, cancel := context.WithTimeout(context.Background(), avatarCombatAskTimeout)
	defer cancel()

	marshalOK := func(m proto.Message) *ret.ReplyPack {
		raw, err := proto.Marshal(m)
		if err != nil {
			reply.Code = codeInternalError
			reply.Msg = "marshal combat reply failed"
			return reply
		}
		reply.Code = 0
		reply.Data = raw
		return reply
	}

	switch req.RpcId {
	case int32(ret.Rpc_SelectTarget):
		var in ret.SelectTarget_Request
		if proto.Unmarshal(req.Data, &in) != nil || in.TargetId == 0 {
			reply.Code = codeBadRequest
			reply.Msg = "target_id required"
			return reply
		}
		rep, err := meshctrl.AskCombatWithMeshRetry[*pbi.CombatOpReply](ctx, sys, b.worldID, &pbi.CombatSelectTarget{
			Uid: id, TargetId: in.TargetId, Npc: in.Npc,
		})
		if err != nil {
			reply.Code = codeUnavailable
			reply.Msg = err.Error()
			return reply
		}
		if !rep.Ok {
			reply.Code = codeBadRequest
			reply.Msg = rep.Msg
			return reply
		}
		return marshalOK(&ret.SelectTarget_Reply{TargetId: in.TargetId, Npc: in.Npc})

	case int32(ret.Rpc_CastSkill):
		var in ret.CastSkill_Request
		if proto.Unmarshal(req.Data, &in) != nil || in.SkillId == 0 {
			reply.Code = codeBadRequest
			reply.Msg = "skill_id required"
			return reply
		}
		if b.stats.MountID() != 0 && combat.IsOffensiveSkillID(in.SkillId) {
			reply.Code = codeConflict
			reply.Msg = "cannot attack while mounted"
			return reply
		}
		if in.AimYaw != 0 {
			b.yaw = in.AimYaw
		}
		rep, err := meshctrl.AskCombatWithMeshRetry[*pbi.CombatCastReply](ctx, sys, b.worldID, &pbi.CombatCastSkill{
			Uid:         id,
			SkillId:     in.SkillId,
			CastId:      in.CastId,
			AimX:        in.AimX,
			AimY:        in.AimY,
			AimYaw:      in.AimYaw,
			ChargeMs:    in.ChargeMs,
			ClientTsMs:  in.ClientTsMs,
			ChainSlot:   in.ChainSlot,
			ClientRttMs: msg.ClientRttMs,
			FromAvatar:  true,
		})
		if err != nil {
			reply.Code = codeUnavailable
			reply.Msg = err.Error()
			return reply
		}
		if !rep.Ok || rep.Result == nil {
			reply.Code = codeBadRequest
			reply.Msg = rep.Msg
			return reply
		}
		return marshalOK(rep.Result)

	case int32(ret.Rpc_CombatAction):
		var in ret.CombatAction_Request
		if proto.Unmarshal(req.Data, &in) != nil {
			reply.Code = codeBadRequest
			reply.Msg = "invalid combat action payload"
			return reply
		}
		if in.AimYaw != 0 {
			b.yaw = in.AimYaw
		}
		rep, err := meshctrl.AskCombatWithMeshRetry[*pbi.CombatActionReply](ctx, sys, b.worldID, &pbi.CombatActionReq{
			Uid:         id,
			ActionType:  in.ActionType,
			AimYaw:      in.AimYaw,
			ClientTsMs:  in.ClientTsMs,
			ClientRttMs: msg.ClientRttMs,
		})
		if err != nil {
			reply.Code = codeUnavailable
			reply.Msg = err.Error()
			return reply
		}
		if !rep.Ok || rep.Result == nil {
			reply.Code = codeBadRequest
			reply.Msg = rep.Msg
			return reply
		}
		return marshalOK(rep.Result)

	case int32(ret.Rpc_SwitchWeapon):
		var in ret.SwitchWeapon_Request
		if proto.Unmarshal(req.Data, &in) != nil {
			reply.Code = codeBadRequest
			reply.Msg = "invalid switch weapon payload"
			return reply
		}
		if in.AimYaw != 0 {
			b.yaw = in.AimYaw
		}
		rep, err := meshctrl.AskCombatWithMeshRetry[*pbi.CombatSwitchWeaponReply](ctx, sys, b.worldID, &pbi.CombatSwitchWeaponReq{
			Uid:        id,
			TargetSlot: in.TargetSlot,
			AimYaw:     in.AimYaw,
			ClientTsMs: in.ClientTsMs,
			FromAvatar: true,
		})
		if err != nil {
			reply.Code = codeUnavailable
			reply.Msg = err.Error()
			return reply
		}
		if !rep.Ok || rep.Result == nil {
			reply.Code = codeBadRequest
			reply.Msg = rep.Msg
			return reply
		}
		if rep.Result.WeaponModel > 0 {
			b.activeWeaponModel = rep.Result.WeaponModel
			if !b.last.IsZero() && !b.busy {
				b.busy = true
				if _, rErr := b.route(&pbi.SceneMove{
					Uid:         id,
					Npc:         false,
					Revision:    max(uint64(1), b.revision),
					SpeedCm:     max(defaultAvatarSpeedCm, b.speed),
					Input:       &ret.Move_Request{},
					ConnGen:     b.connGen,
					WeaponModel: b.activeWeaponModel,
					Faction:     b.stats.Faction(),
					Hp:          b.stats.CurrentHP(),
					MaxHp:       b.stats.MaxHP(),
					MountId:     b.stats.MountID(),
				}); rErr != nil && b.Logger() != nil {
					b.Logger().Warn("switch weapon appearance route failed", "uid", id, "weaponModel", b.activeWeaponModel, "err", rErr)
				}
				b.busy = false
			}
		}
		return marshalOK(rep.Result)

	case int32(ret.Rpc_Respawn):
		spawnPos := point{X: 0, Y: 0}
		rep, err := meshctrl.AskCombatWithMeshRetry[*pbi.CombatRespawnReply](ctx, sys, b.worldID, &pbi.CombatRespawn{
			Uid: id, X: spawnPos.X, Y: spawnPos.Y,
		})
		if err != nil {
			reply.Code = codeUnavailable
			reply.Msg = err.Error()
			return reply
		}
		if !rep.Ok {
			reply.Code = codeBadRequest
			reply.Msg = rep.Msg
			return reply
		}
		rx, ry := spawnPos.X, spawnPos.Y
		if !b.busy {
			b.busy = true
			if !b.last.IsZero() {
				_ = b.leave(id)
			}
			wm := b.stats.WeaponModel()
			if b.activeWeaponModel > 0 {
				wm = b.activeWeaponModel
			}
			if out, rErr := b.route(&pbi.SceneMove{
				Uid:         id,
				Npc:         false,
				Revision:    max(uint64(1), b.revision),
				SpeedCm:     max(defaultAvatarSpeedCm, b.speed),
				Input:       &ret.Move_Request{},
				ConnGen:     b.connGen,
				HasSpawn:    true,
				SpawnX:      spawnPos.X,
				SpawnY:      spawnPos.Y,
				Teleport:    true,
				WeaponModel: wm,
				Faction:     b.stats.Faction(),
				Hp:          rep.Hp,
				MaxHp:       rep.MaxHp,
				MountId:     b.stats.MountID(),
			}); rErr == nil && out != nil {
				rx, ry = out.X, out.Y
				b.syncCombatPosition(id, false, out)
				if strings.HasPrefix(b.Self().Name(), "c:") {
					if pRef, pErr := sys.ClusterRef(common.PlayerKind, b.Self().Name()); pErr == nil {
						pRef.Tell(&pbi.MoveSync{CharacterId: int64(id), Move: out})
					}
				}
			}
			b.busy = false
		}
		return marshalOK(&ret.Respawn_Reply{Hp: rep.Hp, MaxHp: rep.MaxHp, X: rx, Y: ry})

	default:
		reply.Code = codeNotFound
		reply.Msg = "unsupported avatar combat rpc"
		return reply
	}
}
