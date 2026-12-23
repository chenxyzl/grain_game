package internal

import (
	"context"
	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
	"strconv"
	"strings"
	"time"
)

func (s *Services) NewPlayer() grain.Actor {
	p := NewPlayer()
	var syncer *AttrSyncer
	var cache *CharacterCache
	getSyncer := func(uid uint64) *AttrSyncer {
		if syncer == nil {
			syncer = NewAttrSyncer(uid, DefaultAttrProfile())
		}
		return syncer
	}
	p.onFlush = func(force bool) {
		if cache == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = cache.FlushIfDue(ctx, time.Now().UTC(), force)
	}
	p.Handle(func(_ grain.Context, sync *pbi.MoveSync) {
		if sync == nil || sync.Move == nil || sync.CharacterId <= 0 {
			return
		}
		charID := identity.CharacterID(sync.CharacterId)
		if p.Self().Name() != FormalActorName(charID) {
			return
		}
		if s.gameplay != nil {
			s.gameplay.SyncMovement(charID, sync.Move)
		}
		if !sync.Move.Blocked && !sync.Move.EntryDenied {
			if cache == nil && sync.AccountId > 0 {
				cache = NewCharacterCache(s.charStore, identity.AccountID(sync.AccountId), charID, 5*time.Second)
			}
			if cache != nil {
				reqCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				if c, err := cache.Load(reqCtx); err == nil {
					cache.MarkLocationDirty(c.GetMapId(), c.GetSceneId(), sync.Move.X, sync.Move.Y)
				}
			}
		}
	})
	p.HandleAsk(func(_ grain.Context, pull *pbi.AttrPullRequest) (*pbi.AttrSnapshot, error) {
		if pull == nil || pull.Uid == 0 {
			return nil, nil
		}
		if s.gameplay != nil {
			charID := identity.CharacterID(pull.Uid)
			if s.charStore != nil {
				reqCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				if ch, err := s.charStore.FindByID(reqCtx, charID); err == nil && ch != nil {
					return s.gameplay.ConfigureCharacter(charID, ch.GetName(), ch.GetFaction()).Syncer.Snapshot(), nil
				}
			}
			return s.gameplay.Runtime(charID, "").Syncer.Snapshot(), nil
		}
		return getSyncer(pull.Uid).Snapshot(), nil
	})
	p.HandleAsk(func(_ grain.Context, r *ret.ReqPack) (*ret.ReplyPack, error) {
		if strings.HasPrefix(p.Self().Name(), "c:") {
			return &ret.ReplyPack{Sn: r.Sn, RpcId: r.RpcId, Code: 403, Msg: "verified character envelope required"}, nil
		}
		uid, err := strconv.ParseUint(p.Self().Name(), 10, 63)
		if err != nil {
			return nil, err
		}
		if r.RpcId == int32(ret.Rpc_Move) {
			return p.move(uid, r), nil
		}
		return s.dispatch(uid, r), nil
	})
	p.HandleAsk(func(_ grain.Context, env *pbi.CharacterRPC) (*ret.ReplyPack, error) {
		if env == nil || env.Req == nil {
			return &ret.ReplyPack{Code: 400, Msg: "invalid request"}, nil
		}
		charID := identity.CharacterID(env.CharacterId)
		if charID <= 0 || env.AccountId <= 0 || p.Self().Name() != FormalActorName(charID) {
			return &ret.ReplyPack{Sn: env.Req.Sn, RpcId: env.Req.RpcId, Code: 403, Msg: "character identity mismatch"}, nil
		}
		reqCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if cache == nil {
			cache = NewCharacterCache(s.charStore, identity.AccountID(env.AccountId), charID, 5*time.Second)
		}
		c, err := cache.Load(reqCtx)
		if err != nil {
			return &ret.ReplyPack{Sn: env.Req.Sn, RpcId: env.Req.RpcId, Code: 403, Msg: "character not found or forbidden"}, nil
		}
		if s.online != nil {
			if err := s.online.CheckWrite(identity.AccountID(env.AccountId), charID, env.ConnGen); err != nil {
				return &ret.ReplyPack{Sn: env.Req.Sn, RpcId: env.Req.RpcId, Code: 401, Msg: err.Error()}, nil
			}
		}
		if env.Req.RpcId == int32(ret.Rpc_Move) {
			var snap *pbi.AttrSnapshot
			if s.gameplay != nil {
				rt := s.gameplay.ConfigureCharacter(charID, c.GetName(), c.GetFaction())
				snap = rt.Syncer.Snapshot()
			}
			rep := p.moveWithSnapshot(uint64(charID), env.ConnGen, snap, env.Req)
			if rep.Code == 0 && len(rep.Data) > 0 {
				var mv ret.Move_Reply
				if proto.Unmarshal(rep.Data, &mv) == nil {
					if s.gameplay != nil {
						s.gameplay.SyncMovement(charID, &mv)
					}
					if !mv.Blocked && !mv.EntryDenied {
						cache.MarkLocationDirty(c.GetMapId(), c.GetSceneId(), mv.X, mv.Y)
					}
				}
			}
			return rep, nil
		}
		pushAttr := func(pushCtx context.Context, snap *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error) {
			ref, refErr := p.System().ClusterRef(common.AvatarKind, p.Self().Name())
			if refErr != nil {
				return nil, refErr
			}
			return p.AskContext[*pbi.AttrSyncReply](pushCtx, ref, snap)
		}
		return s.dispatchFormal(reqCtx, c, env.Req, pushAttr), nil
	})
	return p
}

func (s *Services) dispatchFormal(ctx context.Context, c interface {
	GetId() int64
	GetName() string
	GetServerId() string
	GetFaction() uint32
}, r *ret.ReqPack, pushAttr func(context.Context, *pbi.AttrSnapshot) (*pbi.AttrSyncReply, error)) *ret.ReplyPack {
	reply := &ret.ReplyPack{Sn: r.Sn, RpcId: r.RpcId}
	switch ret.Rpc_Id(r.RpcId) {
	case ret.Rpc_GetUserInfo:
		if len(r.Data) != 0 {
			reply.Code = 400
			return reply
		}
		raw, err := proto.Marshal(&ret.GetUserInfo_Reply{Base: &ret.GetUserInfo_Base{Uid: uint64(c.GetId()), Name: c.GetName()}})
		if err != nil {
			reply.Code = 500
			return reply
		}
		reply.Data = raw
		return reply
	case ret.Rpc_GetRank:
		if len(r.Data) != 0 {
			reply.Code = 400
			return reply
		}
		if s.board == nil {
			reply.Code = 503
			return reply
		}
		rows, err := s.board.GetRankList(attendanceBoard, 1, 10)
		if err != nil {
			reply.Code = 503
			return reply
		}
		list := &ret.GetRank_Reply{}
		for _, row := range rows {
			list.Entries = append(list.Entries, &ret.GetRank_Entry{Uid: row.Uid, Days: row.Score, Position: row.Rank})
		}
		raw, err := proto.Marshal(list)
		if err != nil {
			reply.Code = 500
			return reply
		}
		reply.Data = raw
		return reply
	default:
		if s.gameplay != nil {
			charID := identity.CharacterID(c.GetId())
			s.gameplay.ConfigureCharacter(charID, c.GetName(), c.GetFaction())
			return s.gameplay.HandleRPC(ctx, charID, c.GetName(), c.GetServerId(), r, pushAttr)
		}
		reply.Code = 404
		return reply
	}
}

func (s *Services) dispatch(uid uint64, r *ret.ReqPack) *ret.ReplyPack {
	reply := &ret.ReplyPack{Sn: r.Sn, RpcId: r.RpcId}
	// All three request types currently have empty payloads.
	if len(r.Data) != 0 {
		reply.Code = 400
		return reply
	}
	var out proto.Message
	switch ret.Rpc_Id(r.RpcId) {
	case ret.Rpc_GetUserInfo, ret.Rpc_CheckIn:
		check := r.RpcId == int32(ret.Rpc_CheckIn)
		data, err := s.load(uid, check)
		if err != nil {
			reply.Code = 503
			return reply
		}
		if check {
			_, err = s.board.UpdateScore(attendanceBoard, uid, data.GetDays(), nil)
			out = &ret.CheckIn_Reply{Days: data.GetDays(), RankPending: err != nil}
		} else {
			out = &ret.GetUserInfo_Reply{Base: &ret.GetUserInfo_Base{Uid: uid, Name: data.GetBase().GetName()}}
		}
	case ret.Rpc_GetRank:
		rows, err := s.board.GetRankList(attendanceBoard, 1, 10)
		if err != nil {
			reply.Code = 503
			return reply
		}
		list := &ret.GetRank_Reply{}
		for _, row := range rows {
			list.Entries = append(list.Entries, &ret.GetRank_Entry{Uid: row.Uid, Days: row.Score, Position: row.Rank})
		}
		out = list
	default:
		reply.Code = 404
		return reply
	}
	var err error
	reply.Data, err = proto.Marshal(out)
	if err != nil {
		reply.Code = 500
	}
	return reply
}

// The player owns derived stats. Only send simulation inputs to the scene.
// Revision 1 is the base profile until equipment modifiers are available.
func (p *Player) move(uid uint64, r *ret.ReqPack) *ret.ReplyPack {
	return p.moveWithGen(uid, 0, r)
}

func (p *Player) moveWithGen(uid uint64, connGen int64, r *ret.ReqPack) *ret.ReplyPack {
	return p.moveWithSnapshot(uid, connGen, nil, r)
}

func (p *Player) moveWithSnapshot(uid uint64, connGen int64, snap *pbi.AttrSnapshot, r *ret.ReqPack) *ret.ReplyPack {
	result := &ret.ReplyPack{Sn: r.Sn, RpcId: r.RpcId}
	input := new(ret.Move_Request)
	if proto.Unmarshal(r.Data, input) != nil {
		result.Code = 400
		return result
	}
	ref, err := p.System().ClusterRef(common.AvatarKind, p.Self().Name())
	if err != nil {
		result.Code = 503
		return result
	}
	msg := &pbi.SceneMove{Uid: uid, Input: input, Revision: 1, SpeedCm: 600, ConnGen: connGen}
	if snap != nil {
		if snap.Revision > 0 {
			msg.Revision = snap.Revision
		}
		if snap.SpeedCm > 0 {
			msg.SpeedCm = snap.SpeedCm
		}
		msg.WeaponModel = snap.WeaponModel
		msg.Faction = snap.Faction
		msg.Hp = snap.CurrentHp
		msg.MaxHp = snap.MaxHp
		msg.MountId = snap.MountId
	}
	out, err := p.Ask[*ret.Move_Reply](ref, msg)
	if err != nil {
		result.Code = 503
		return result
	}
	result.Data, err = proto.Marshal(out)
	if err != nil {
		result.Code = 500
	}
	return result
}
