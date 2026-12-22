package scene

import (
	"errors"
	"github.com/chenxyzl/grain"
	"grain_game/apps/shared/common"
	pbi "grain_game/proto/gen/inner"
	"strconv"
	"strings"
	"time"
)

// Avatar and NPC share movement behavior but have separate Grain kinds.
// The actor name determines identity, never the client payload.
// Formal character avatars use the "c:<characterId>" actor name to isolate
// runtime actors from legacy guest numeric UIDs.
type behavior struct {
	grain.BaseActor
	npc        bool
	patrolling bool
	scheduled  bool
	leg, steps int
	pos        point
	busy       bool
	last       time.Time
	revision   uint64
	speed      uint32
	connGen    int64
	stats      AvatarStats
}

func parseActorID(name string) (uint64, error) {
	raw := strings.TrimPrefix(name, "c:")
	return strconv.ParseUint(raw, 10, 63)
}

func NewAvatar() grain.Actor { return &behavior{} }
func NewNPC() grain.Actor    { return &behavior{npc: true} }
func (*behavior) Started()   {}
func (*behavior) PreStop()   {}
func (b *behavior) Receive(ctx grain.Context) {
	id, err := parseActorID(b.Self().Name())
	if p, yes := ctx.Message().(*pbi.Patrol); yes && err == nil && p.Uid == id {
		b.patrol(p)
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
	// If Avatar was rebuilt and has not received an attribute snapshot yet, pull full snapshot from Player.
	if !b.npc && b.stats.NeedsResync() && strings.HasPrefix(b.Self().Name(), "c:") {
		if ref, e := b.System().ClusterRef(common.PlayerKind, b.Self().Name()); e == nil {
			if pulled, e := b.Ask[*pbi.AttrSnapshot](ref, &pbi.AttrPullRequest{Uid: id}); e == nil && pulled != nil {
				if rep := b.stats.ApplySnapshot(pulled); rep.Applied {
					b.revision = b.stats.Revision()
					b.speed = b.stats.SpeedCm()
				}
			}
		}
	}
	if r.Revision > b.revision {
		b.revision = r.Revision
		b.speed = r.SpeedCm
	}
	if b.busy {
		ctx.ReplyError(errors.New("movement pending"))
		return
	}
	b.busy = true
	defer func() { b.busy = false }()
	out, err := b.route(&pbi.SceneMove{
		Uid:      id,
		Npc:      b.npc,
		Revision: b.revision,
		SpeedCm:  b.speed,
		Input:    r.Input,
		ConnGen:  b.connGen,
		HasSpawn: r.HasSpawn,
		SpawnX:   r.SpawnX,
		SpawnY:   r.SpawnY,
	})
	if err != nil {
		ctx.ReplyError(err)
		return
	}
	ctx.Reply(out)
}
func valid(r *pbi.SceneMove) bool {
	return r != nil && r.Input != nil && r.SpeedCm > 0 && r.SpeedCm <= 2000 && r.Revision > 0
}
