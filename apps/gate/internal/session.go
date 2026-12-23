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
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

// The websocket reader waits for each reply, preserving request order even
// when Grain permits reentry during a remote Ask.
type session struct {
	grain.BaseActor
	player     grain.ActorRef
	avatar     grain.ActorRef
	auth       *VerifiedSession
	directMove bool
}

func isAccountRPC(id int32) bool {
	switch ret.Rpc_Id(id) {
	case ret.Rpc_ListCharacters, ret.Rpc_CreateCharacter, ret.Rpc_SelectCharacter, ret.Rpc_LeaveWorld:
		return true
	default:
		return false
	}
}

func targetServiceKind(id int32) (kind, actorName string, ok bool) {
	switch ret.Rpc_Id(id) {
	case ret.Rpc_ClaimPlot, ret.Rpc_VisitEstate, ret.Rpc_GrantEstateAccess,
		ret.Rpc_PlaceStructure, ret.Rpc_MoveStructure, ret.Rpc_DemolishStructure, ret.Rpc_ApplyBlueprint:
		return common.EstateKind, "global", true
	case ret.Rpc_AddFriend, ret.Rpc_RemoveFriend, ret.Rpc_SendChat,
		ret.Rpc_CreateParty, ret.Rpc_JoinParty, ret.Rpc_LeaveParty,
		ret.Rpc_CreateGuild, ret.Rpc_JoinGuild, ret.Rpc_ManageGuild:
		return common.SocialKind, "global", true
	case ret.Rpc_EnqueueMatch, ret.Rpc_CancelMatch, ret.Rpc_SettleMatch:
		return common.MatchKind, "global", true
	case ret.Rpc_ListAuction, ret.Rpc_CancelAuction, ret.Rpc_BuyoutAuction, ret.Rpc_DirectTrade:
		return common.TradeKind, "global", true
	default:
		return "", "", false
	}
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
	if p.auth != nil {
		ctx.Reply(p.handleFormal(req))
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

func (p *session) handleFormal(req *ret.ReqPack) *ret.ReplyPack {
	reply := &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId}
	if isAccountRPC(req.RpcId) {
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
			BoundCharacterId: int64(p.auth.CharacterID),
			Req:              req,
		})
		if err != nil || out == nil || out.Reply == nil {
			metrics.Failures.Inc()
			reply.Code = 503
			return reply
		}
		if out.BoundCharacterId > 0 {
			p.auth.CharacterID = identity.CharacterID(out.BoundCharacterId)
			charName := "c:" + strconv.FormatInt(out.BoundCharacterId, 10)
			if ref, err := p.System().ClusterRef(common.PlayerKind, charName); err == nil {
				p.player = ref
			}
			if ref, err := p.System().ClusterRef(common.AvatarKind, charName); err == nil {
				p.avatar = ref
			}
		} else if out.LeftWorld {
			p.auth.CharacterID = 0
			p.player = nil
			p.avatar = nil
		}
		return out.Reply
	}
	if p.auth.CharacterID <= 0 {
		reply.Code = 403
		reply.Msg = "character not selected"
		return reply
	}
	if kind, name, ok := targetServiceKind(req.RpcId); ok {
		ref, err := p.System().ClusterRef(kind, name)
		if err != nil {
			metrics.Failures.Inc()
			reply.Code = 503
			return reply
		}
		deadline, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		out, err := p.AskContext[*ret.ReplyPack](deadline, ref, &pbi.ServiceRPC{
			AccountId:   int64(p.auth.AccountID),
			CharacterId: int64(p.auth.CharacterID),
			SessionId:   string(p.auth.SessionID),
			ConnGen:     p.auth.ConnGen,
			GateId:      strconv.FormatUint(p.System().NodeID(), 10),
			Req:         req,
		})
		if err != nil || out == nil {
			metrics.Failures.Inc()
			reply.Code = 503
			return reply
		}
		return out
	}
	charActorName := "c:" + strconv.FormatInt(int64(p.auth.CharacterID), 10)
	if p.directMove && req.RpcId == int32(ret.Rpc_Move) {
		return p.forwardDirectMove(charActorName, req)
	}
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
		CharacterId: int64(p.auth.CharacterID),
		SessionId:   string(p.auth.SessionID),
		ConnGen:     p.auth.ConnGen,
		Req:         req,
	}
	deadline, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	attempts := 1
	if retryable(req) {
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

// forwardDirectMove sends Move directly from Gate to World AvatarActor, bypassing Game/PlayerActor.
// Invalid routes invalidate p.avatar and re-resolve ClusterRef on retry or next request.
func (p *session) forwardDirectMove(charActorName string, req *ret.ReqPack) *ret.ReplyPack {
	reply := &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId}
	var input ret.Move_Request
	if proto.Unmarshal(req.Data, &input) != nil {
		reply.Code = 400
		return reply
	}
	moveMsg := &pbi.SceneMove{
		Uid:      uint64(p.auth.CharacterID),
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
			ref, err := p.System().ClusterRef(common.AvatarKind, charActorName)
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
					CharacterId: int64(p.auth.CharacterID),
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
	deadline, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	attempts := 1
	if retryable(req) {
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
func (*session) Started() {}
func (*session) PreStop() {}

func retryable(r *ret.ReqPack) bool {
	switch ret.Rpc_Id(r.RpcId) {
	case ret.Rpc_GetUserInfo, ret.Rpc_GetRank:
		return true
	case ret.Rpc_Move:
		var d ret.Move_Request
		return proto.Unmarshal(r.Data, &d) == nil && d.Dx == 0 && d.Dy == 0
	}
	return false
}
