package rpcx

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/protobuf/proto"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func TestDispatcherTypedHandleAndErrors(t *testing.T) {
	d := NewDispatcher[ServiceCall]()
	Handle(d, ret.Rpc_ClaimPlot, func(_ context.Context, call ServiceCall, req *ret.ClaimPlot_Request) (*ret.ClaimPlot_Reply, error) {
		if req.PlotId == "" {
			return nil, BadRequest("plot_id required")
		}
		if req.PlotId == "taken" {
			return nil, errors.New("plot already owned")
		}
		return &ret.ClaimPlot_Reply{EstateId: req.PlotId + "_ok", Version: uint64(call.CharacterID)}, nil
	})

	raw, _ := proto.Marshal(&ret.ClaimPlot_Request{PlotId: "p1"})
	rep := DispatchServiceRPC(context.Background(), d, &pbi.ServiceRPC{
		CharacterId: 42,
		Req:         &ret.ReqPack{Sn: 7, RpcId: int32(ret.Rpc_ClaimPlot), Data: raw},
	}, nil)
	if rep.Code != 0 || rep.Sn != 7 {
		t.Fatalf("unexpected reply: %+v", rep)
	}
	var out ret.ClaimPlot_Reply
	if err := proto.Unmarshal(rep.Data, &out); err != nil || out.EstateId != "p1_ok" || out.Version != 42 {
		t.Fatalf("unexpected payload: %+v err=%v", &out, err)
	}

	// BadRequest error mapping (400)
	rep400 := DispatchServiceRPC(context.Background(), d, &pbi.ServiceRPC{
		CharacterId: 42,
		Req:         &ret.ReqPack{Sn: 8, RpcId: int32(ret.Rpc_ClaimPlot)},
	}, nil)
	if rep400.Code != 400 {
		t.Fatalf("expected 400, got %+v", rep400)
	}

	// Plain domain error defaults to 409
	rawTaken, _ := proto.Marshal(&ret.ClaimPlot_Request{PlotId: "taken"})
	rep409 := DispatchServiceRPC(context.Background(), d, &pbi.ServiceRPC{
		CharacterId: 42,
		Req:         &ret.ReqPack{Sn: 9, RpcId: int32(ret.Rpc_ClaimPlot), Data: rawTaken},
	}, nil)
	if rep409.Code != 409 || rep409.Msg != "plot already owned" {
		t.Fatalf("expected 409, got %+v", rep409)
	}

	// Malformed protobuf wire payload rejected with 400
	repBadWire := DispatchServiceRPC(context.Background(), d, &pbi.ServiceRPC{
		CharacterId: 42,
		Req:         &ret.ReqPack{Sn: 10, RpcId: int32(ret.Rpc_ClaimPlot), Data: []byte{0xff, 0xff, 0xff}},
	}, nil)
	if repBadWire.Code != 400 {
		t.Fatalf("expected 400 on malformed protobuf, got %+v", repBadWire)
	}

	// Unselected character rejected with 403
	rep403 := DispatchServiceRPC(context.Background(), d, &pbi.ServiceRPC{
		CharacterId: 0,
		Req:         &ret.ReqPack{Sn: 11, RpcId: int32(ret.Rpc_ClaimPlot)},
	}, nil)
	if rep403.Code != 403 {
		t.Fatalf("expected 403, got %+v", rep403)
	}
}

type fakeMultiService struct{}

func (fakeMultiService) GetUserInfo(_ context.Context, call ServiceCall, _ *ret.GetUserInfo_Request) (*ret.GetUserInfo_Reply, error) {
	return &ret.GetUserInfo_Reply{Base: &ret.GetUserInfo_Base{Uid: uint64(call.CharacterID), Name: "hero"}}, nil
}

func (fakeMultiService) EnqueueMatch(_ context.Context, _ ServiceCall, req *ret.EnqueueMatch_Request) (*ret.EnqueueMatch_Reply, error) {
	return &ret.EnqueueMatch_Reply{MatchId: "m_" + req.Mode, SceneId: "arena_1", Matched: true}, nil
}

func (fakeMultiService) CancelMatch(_ context.Context, _ ServiceCall, _ *ret.CancelMatch_Request) (*ret.CancelMatch_Reply, error) {
	return &ret.CancelMatch_Reply{}, nil
}

func (fakeMultiService) SettleMatch(_ context.Context, _ ServiceCall, req *ret.SettleMatch_Request) (*ret.SettleMatch_Reply, error) {
	return &ret.SettleMatch_Reply{Status: "settled_" + req.MatchId}, nil
}

func TestGeneratedServiceServerAndBindAuto(t *testing.T) {
	d := NewDispatcher[ServiceCall]()
	bound := BindAuto(d, fakeMultiService{})
	if bound != 2 {
		t.Fatalf("expected 2 services auto-bound, got %d", bound)
	}
	if !d.Has(ret.Rpc_GetUserInfo) || !d.Has(ret.Rpc_EnqueueMatch) || !d.Has(ret.Rpc_CancelMatch) || !d.Has(ret.Rpc_SettleMatch) {
		t.Fatalf("expected all methods of both services to be registered")
	}

	// Non-service object binds nothing cleanly
	if n := BindAuto(d, struct{}{}); n != 0 {
		t.Fatalf("expected 0 services for non-service struct, got %d", n)
	}

	// Dispatch GetUserInfo via BindAuto
	repInfo := DispatchServiceRPC(context.Background(), d, &pbi.ServiceRPC{
		CharacterId: 99,
		Req:         &ret.ReqPack{Sn: 1, RpcId: int32(ret.Rpc_GetUserInfo)},
	}, nil)
	if repInfo.Code != 0 {
		t.Fatalf("unexpected GetUserInfo reply: %+v", repInfo)
	}
	var info ret.GetUserInfo_Reply
	if err := proto.Unmarshal(repInfo.Data, &info); err != nil || info.GetBase().GetUid() != 99 || info.GetBase().GetName() != "hero" {
		t.Fatalf("unexpected GetUserInfo payload: %+v err=%v", &info, err)
	}

	// Dispatch EnqueueMatch via BindAuto
	rawReq, _ := proto.Marshal(&ret.EnqueueMatch_Request{Mode: "3v3"})
	repMatch := DispatchServiceRPC(context.Background(), d, &pbi.ServiceRPC{
		CharacterId: 99,
		Req:         &ret.ReqPack{Sn: 2, RpcId: int32(ret.Rpc_EnqueueMatch), Data: rawReq},
	}, nil)
	if repMatch.Code != 0 {
		t.Fatalf("unexpected EnqueueMatch reply: %+v", repMatch)
	}
	var matchOut ret.EnqueueMatch_Reply
	if err := proto.Unmarshal(repMatch.Data, &matchOut); err != nil || matchOut.MatchId != "m_3v3" || matchOut.SceneId != "arena_1" || !matchOut.Matched {
		t.Fatalf("unexpected EnqueueMatch payload: %+v err=%v", &matchOut, err)
	}
}
