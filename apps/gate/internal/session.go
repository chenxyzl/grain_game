package internal

import (
	"context"
	"strconv"
	"time"

	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/rpcmeta"
	"grain_game/apps/shared/traceid"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

const directAvatarCombatTimeout = 5 * time.Second

// The connection reader waits for each reply, preserving request order even
// when Grain permits reentry during a remote Ask.
type session struct {
	grain.BaseActor
	player     *grain.ActorRef
	avatar     *grain.ActorRef
	auth       *VerifiedSession
	directMove bool
	isDisabled func(int32) bool
}

func (p *session) Receive(ctx grain.Context) {
	req, ok := ctx.Message().(*ret.ReqPack)
	if !ok {
		return
	}
	reply := &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId}
	if req.RpcId == int32(ret.Rpc_Heartbeat) {
		if len(req.Data) > 0 {
			reply.Code = 400
		}
		ctx.Reply(reply)
		return
	}
	if p.isDisabled != nil && p.isDisabled(req.RpcId) {
		reply.Code = 503
		reply.Msg = "feature temporarily disabled"
		ctx.Reply(reply)
		return
	}
	if p.auth != nil {
		start := time.Now()
		tid := traceid.New()
		out := p.handleFormal(req, tid)
		dur := time.Since(start)
		metrics.ObserveRPC("gate", req.RpcId, out.Code, dur)
		traceid.RecordSpan(p.Logger(), "gate", strconv.FormatInt(int64(req.RpcId), 10), tid, dur, nil)
		ctx.Reply(out)
		return
	}
	if p.player == nil {
		reply.Code = 403
		reply.Msg = "character not selected"
		ctx.Reply(reply)
		return
	}
	ctx.Reply(p.forwardGuest(req))
}

// handleFormal routes verified client RPCs strictly via the rpcgen-generated rpcmeta table.
func (p *session) handleFormal(req *ret.ReqPack, tid string) *ret.ReplyPack {
	reply := &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId}
	spec, ok := rpcmeta.Lookup(req.RpcId)
	if !ok || spec.IsPush {
		reply.Code = 404
		return reply
	}
	if spec.Target == ret.RouteTarget_ROUTE_ACCOUNT {
		return p.forwardAccount(req, tid)
	}
	charID := p.auth.CharacterID()
	if spec.Auth == ret.AuthScope_AUTH_CHARACTER && charID <= 0 {
		reply.Code = 403
		reply.Msg = "character not selected"
		return reply
	}

	switch spec.Target {
	case ret.RouteTarget_ROUTE_ESTATE,
		ret.RouteTarget_ROUTE_FRIEND,
		ret.RouteTarget_ROUTE_PARTY,
		ret.RouteTarget_ROUTE_GUILD,
		ret.RouteTarget_ROUTE_MATCH_POOL,
		ret.RouteTarget_ROUTE_AUCTION_SHARD,
		ret.RouteTarget_ROUTE_TRADE_SESSION:
		return p.forwardService(spec, charID, req, tid)
	case ret.RouteTarget_ROUTE_AVATAR:
		charActorName := "c:" + strconv.FormatInt(int64(charID), 10)
		if p.directMove {
			if req.RpcId == int32(ret.Rpc_Move) {
				return p.forwardDirectMove(charActorName, req)
			}
			return p.forwardDirectAvatarRPC(charActorName, charID, req, tid)
		}
		return p.forwardPlayer(spec, charID, req, tid)
	case ret.RouteTarget_ROUTE_PLAYER:
		return p.forwardPlayer(spec, charID, req, tid)
	default:
		reply.Code = 404
		return reply
	}
}

func (p *session) forwardAccount(req *ret.ReqPack, tid string) *ret.ReplyPack {
	reply := &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId}
	accRef, err := p.System().ClusterRef(common.AccountKind, strconv.FormatInt(int64(p.auth.AccountID), 10))
	if err != nil {
		metrics.Failures.Inc()
		reply.Code = 503
		return reply
	}
	deadline, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	out, err := p.AskContext[*pbi.AccountRPCReply](deadline, accRef, &pbi.AccountRPC{
		AccountId:        int64(p.auth.AccountID),
		SessionId:        string(p.auth.SessionID),
		ConnGen:          p.auth.ConnGen,
		ServerId:         p.auth.ServerID,
		BoundCharacterId: int64(p.auth.CharacterID()),
		Req:              req,
		TraceId:          tid,
	})
	if err != nil || out == nil || out.Reply == nil {
		metrics.Failures.Inc()
		reply.Code = 503
		return reply
	}
	if out.BoundCharacterId > 0 {
		p.auth.SetCharacterID(identity.CharacterID(out.BoundCharacterId))
		charName := "c:" + strconv.FormatInt(out.BoundCharacterId, 10)
		if ref, err := p.System().ClusterRef(common.PlayerKind, charName); err == nil {
			p.player = ref
		}
		if ref, err := p.System().ClusterRef(common.WorldScopedKind(p.auth.ServerID, common.AvatarKind), charName); err == nil {
			p.avatar = ref
		}
	} else if out.LeftWorld {
		p.auth.SetCharacterID(0)
		p.player = nil
		p.avatar = nil
	}
	return out.Reply
}

func (p *session) forwardService(spec rpcmeta.RouteSpec, charID identity.CharacterID, req *ret.ReqPack, tid string) *ret.ReplyPack {
	reply := &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId}
	targetKind, actorName, errCode, errMsg := resolveServiceRoute(spec, charID, p.auth.ServerID, req)
	if errCode != 0 {
		reply.Code = errCode
		reply.Msg = errMsg
		return reply
	}
	ref, err := p.System().ClusterRef(targetKind, actorName)
	if err != nil {
		metrics.Failures.Inc()
		reply.Code = 503
		return reply
	}
	deadline, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	out, err := p.AskContext[*ret.ReplyPack](deadline, ref, &pbi.ServiceRPC{
		AccountId:   int64(p.auth.AccountID),
		CharacterId: int64(charID),
		SessionId:   string(p.auth.SessionID),
		ConnGen:     p.auth.ConnGen,
		GateId:      strconv.FormatUint(p.System().NodeID(), 10),
		Req:         req,
		TraceId:     tid,
	})
	if err != nil || out == nil {
		metrics.Failures.Inc()
		reply.Code = 503
		return reply
	}
	return out
}

func (p *session) forwardPlayer(spec rpcmeta.RouteSpec, charID identity.CharacterID, req *ret.ReqPack, tid string) *ret.ReplyPack {
	reply := &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId}
	charActorName := "c:" + strconv.FormatInt(int64(charID), 10)
	if p.player == nil {
		ref, err := p.System().ClusterRef(common.PlayerKind, charActorName)
		if err != nil {
			metrics.Failures.Inc()
			reply.Code = 503
			return reply
		}
		p.player = ref
	}
	env := &pbi.CharacterRPC{
		AccountId:   int64(p.auth.AccountID),
		CharacterId: int64(charID),
		SessionId:   string(p.auth.SessionID),
		ConnGen:     p.auth.ConnGen,
		Req:         req,
		TraceId:     tid,
	}
	deadline, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	attempts := 1
	if isRetryable(spec, req) {
		attempts = 3
	}
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-deadline.Done():
				reply.Code = 503
				metrics.Failures.Inc()
				return reply
			case <-time.After(time.Duration(i) * 200 * time.Millisecond):
			}
			metrics.Retry.Inc()
			if ref, e := p.System().ClusterRef(common.PlayerKind, charActorName); e == nil {
				p.player = ref
			}
		}
		attempt, stop := context.WithTimeout(deadline, 8*time.Second/time.Duration(attempts))
		result, err := p.AskContext[*ret.ReplyPack](attempt, p.player, env)
		stop()
		if err == nil {
			reply = result
			if result.Code != 503 {
				break
			}
		} else {
			reply = &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId, Code: 503}
		}
	}
	if reply.Code == 503 {
		metrics.Failures.Inc()
	}
	return reply
}

// forwardDirectAvatarRPC sends high-frequency ROUTE_AVATAR combat RPCs (SelectTarget / CastSkill /
// CombatAction / Respawn) directly from Gate to World AvatarActor, bypassing Game/PlayerActor.
func (p *session) forwardDirectAvatarRPC(charActorName string, charID identity.CharacterID, req *ret.ReqPack, tid string) *ret.ReplyPack {
	reply := &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId}
	if p.avatar == nil {
		ref, err := p.System().ClusterRef(common.WorldScopedKind(p.auth.ServerID, common.AvatarKind), charActorName)
		if err != nil {
			metrics.Failures.Inc()
			reply.Code = 503
			return reply
		}
		p.avatar = ref
	}
	env := &pbi.AvatarCombatRPC{
		Uid:     uint64(charID),
		ConnGen: p.auth.ConnGen,
		Req:     req,
		TraceId: tid,
	}
	deadline, cancel := context.WithTimeout(context.Background(), directAvatarCombatTimeout)
	defer cancel()
	out, err := p.AskContext[*ret.ReplyPack](deadline, p.avatar, env)
	if err != nil || out == nil {
		// Invalidate potentially stale Avatar route so the next request re-resolves cleanly.
		p.avatar = nil
		metrics.Failures.Inc()
		reply.Code = 503
		return reply
	}
	return out
}

// forwardDirectMove sends Move directly from Gate to World AvatarActor, bypassing Game/PlayerActor.
// Invalid routes invalidate p.avatar and re-resolve ClusterRef on retry or next request.
func (p *session) forwardDirectMove(charActorName string, req *ret.ReqPack) *ret.ReplyPack {
	reply := &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId}
	var input ret.Move_Request
	if proto.Unmarshal(req.Data, &input) != nil {
		reply.Code = 400
		return reply
	}
	charID := p.auth.CharacterID()
	moveMsg := &pbi.SceneMove{
		Uid:      uint64(charID),
		Input:    &input,
		Revision: 1,
		SpeedCm:  600,
		ConnGen:  p.auth.ConnGen,
	}
	deadline, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	attempts := 1
	if input.Dx == 0 && input.Dy == 0 {
		attempts = 3
	}
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-deadline.Done():
				reply.Code = 503
				metrics.Failures.Inc()
				return reply
			case <-time.After(time.Duration(i) * 200 * time.Millisecond):
			}
			metrics.Retry.Inc()
			p.avatar = nil
		}
		if p.avatar == nil {
			ref, err := p.System().ClusterRef(common.WorldScopedKind(p.auth.ServerID, common.AvatarKind), charActorName)
			if err != nil {
				reply.Code = 503
				continue
			}
			p.avatar = ref
		}
		attempt, stop := context.WithTimeout(deadline, 8*time.Second/time.Duration(attempts))
		out, err := p.AskContext[*ret.Move_Reply](attempt, p.avatar, moveMsg)
		stop()
		if err == nil && out != nil {
			// Asynchronously sync authoritative movement & NonCombat safe-zone flag to Game/PlayerActor
			// so combat distance, safe-zone PvP guard, NPC positions, and location persistence stay live.
			if p.player == nil {
				if ref, rErr := p.System().ClusterRef(common.PlayerKind, charActorName); rErr == nil {
					p.player = ref
				}
			}
			if p.player != nil {
				p.player.Tell(&pbi.MoveSync{
					AccountId:   int64(p.auth.AccountID),
					CharacterId: int64(charID),
					Move:        out,
				})
			}
			raw, mErr := proto.Marshal(out)
			if mErr != nil {
				reply.Code = 500
				return reply
			}
			reply.Code = 0
			reply.Data = raw
			return reply
		}
		// Invalidate potentially stale Avatar route so next attempt/move re-resolves.
		p.avatar = nil
		reply.Code = 503
	}
	if reply.Code == 503 {
		metrics.Failures.Inc()
	}
	return reply
}

func (p *session) forwardGuest(req *ret.ReqPack) *ret.ReplyPack {
	reply := &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId}
	spec, _ := rpcmeta.Lookup(req.RpcId)
	deadline, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	attempts := 1
	if isRetryable(spec, req) {
		attempts = 3
	}
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-deadline.Done():
				reply.Code = 503
				metrics.Failures.Inc()
				return reply
			case <-time.After(time.Duration(i) * 200 * time.Millisecond):
			}
			metrics.Retry.Inc()
			ref, e := p.System().ClusterRef(common.PlayerKind, p.player.Name())
			if e == nil {
				p.player = ref
			}
		}
		attempt, stop := context.WithTimeout(deadline, 8*time.Second/time.Duration(attempts))
		result, err := p.AskContext[*ret.ReplyPack](attempt, p.player, req)
		stop()
		if err == nil {
			reply = result
			if result.Code != 503 {
				break
			}
		} else {
			reply = &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId, Code: 503}
		}
	}
	if reply.Code == 503 {
		metrics.Failures.Inc()
	}
	return reply
}

func isRetryable(spec rpcmeta.RouteSpec, r *ret.ReqPack) bool {
	if spec.Retryable {
		return true
	}
	if r.RpcId == int32(ret.Rpc_Move) {
		var d ret.Move_Request
		return proto.Unmarshal(r.Data, &d) == nil && d.Dx == 0 && d.Dy == 0
	}
	return false
}
