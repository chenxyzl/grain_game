package housing

import (
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

// HandleServiceRPC dispatches verified Housing RPCs from Gate to HousingService.
func HandleServiceRPC(svc *HousingService, env *pbi.ServiceRPC) *ret.ReplyPack {
	if env == nil || env.Req == nil {
		return &ret.ReplyPack{Code: 400, Msg: "invalid request"}
	}
	reply := &ret.ReplyPack{Sn: env.Req.Sn, RpcId: env.Req.RpcId}
	actor := identity.CharacterID(env.CharacterId)
	if actor <= 0 {
		reply.Code = 403
		reply.Msg = "character not selected"
		return reply
	}
	var out proto.Message
	var err error

	switch ret.Rpc_Id(env.Req.RpcId) {
	case ret.Rpc_ClaimPlot:
		var req ret.ClaimPlot_Request
		if proto.Unmarshal(env.Req.Data, &req) != nil || req.PlotId == "" {
			reply.Code = 400
			return reply
		}
		var est *Estate
		est, err = svc.ClaimPlot(req.PlotId, actor)
		if err == nil {
			out = &ret.ClaimPlot_Reply{EstateId: est.EstateID, Version: est.Version}
		}

	case ret.Rpc_VisitEstate:
		var req ret.VisitEstate_Request
		if proto.Unmarshal(env.Req.Data, &req) != nil || req.EstateId == "" {
			reply.Code = 400
			return reply
		}
		var est *Estate
		est, err = svc.VisitEstate(req.EstateId, actor)
		if err == nil {
			rep := &ret.VisitEstate_Reply{EstateId: est.EstateID, OwnerId: int64(est.Owner), Version: est.Version}
			for _, p := range est.Placements {
				rep.Structures = append(rep.Structures, &ret.StructureView{
					Id: p.ID, Kind: string(p.Kind), TemplateId: p.TemplateID,
					MinX: p.MinX, MinY: p.MinY, MaxX: p.MaxX, MaxY: p.MaxY, RotDeg: p.RotDeg,
				})
			}
			out = rep
		}

	case ret.Rpc_GrantEstateAccess:
		var req ret.GrantEstateAccess_Request
		if proto.Unmarshal(env.Req.Data, &req) != nil || req.EstateId == "" || req.GranteeId <= 0 {
			reply.Code = 400
			return reply
		}
		err = svc.GrantAccess(req.EstateId, actor, identity.CharacterID(req.GranteeId), AccessLevel(req.Level))
		out = &ret.GrantEstateAccess_Reply{}

	case ret.Rpc_PlaceStructure:
		var req ret.PlaceStructure_Request
		if proto.Unmarshal(env.Req.Data, &req) != nil || req.EstateId == "" || req.Structure == nil {
			reply.Code = 400
			return reply
		}
		s := req.Structure
		var ver uint64
		ver, err = svc.Place(req.EstateId, actor, Placement{
			ID: s.Id, Kind: StructureKind(s.Kind), TemplateID: s.TemplateId,
			MinX: s.MinX, MinY: s.MinY, MaxX: s.MaxX, MaxY: s.MaxY, RotDeg: s.RotDeg,
		})
		if err == nil {
			out = &ret.PlaceStructure_Reply{Version: ver, StructureId: s.Id}
		}

	case ret.Rpc_MoveStructure:
		var req ret.MoveStructure_Request
		if proto.Unmarshal(env.Req.Data, &req) != nil || req.EstateId == "" || req.Structure == nil {
			reply.Code = 400
			return reply
		}
		s := req.Structure
		var ver uint64
		ver, err = svc.Move(req.EstateId, actor, Placement{
			ID: s.Id, Kind: StructureKind(s.Kind), TemplateID: s.TemplateId,
			MinX: s.MinX, MinY: s.MinY, MaxX: s.MaxX, MaxY: s.MaxY, RotDeg: s.RotDeg,
		})
		if err == nil {
			out = &ret.MoveStructure_Reply{Version: ver}
		}

	case ret.Rpc_DemolishStructure:
		var req ret.DemolishStructure_Request
		if proto.Unmarshal(env.Req.Data, &req) != nil || req.EstateId == "" || req.StructureId == "" {
			reply.Code = 400
			return reply
		}
		var ver uint64
		ver, err = svc.Demolish(req.EstateId, actor, req.StructureId)
		if err == nil {
			out = &ret.DemolishStructure_Reply{Version: ver}
		}

	case ret.Rpc_ApplyBlueprint:
		var req ret.ApplyBlueprint_Request
		if proto.Unmarshal(env.Req.Data, &req) != nil || req.EstateId == "" {
			reply.Code = 400
			return reply
		}
		bp := Blueprint{Name: req.Name}
		for _, s := range req.Items {
			bp.Items = append(bp.Items, Placement{
				ID: s.Id, Kind: StructureKind(s.Kind), TemplateID: s.TemplateId,
				MinX: s.MinX, MinY: s.MinY, MaxX: s.MaxX, MaxY: s.MaxY, RotDeg: s.RotDeg,
			})
		}
		var ver uint64
		ver, err = svc.ApplyBlueprint(req.EstateId, actor, bp)
		if err == nil {
			out = &ret.ApplyBlueprint_Reply{Version: ver}
		}

	default:
		reply.Code = 404
		return reply
	}

	if err != nil {
		reply.Code = 409
		reply.Msg = err.Error()
		return reply
	}
	raw, mErr := proto.Marshal(out)
	if mErr != nil {
		reply.Code = 500
		return reply
	}
	reply.Data = raw
	return reply
}
