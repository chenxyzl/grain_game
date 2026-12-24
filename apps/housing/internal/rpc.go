package housing

import (
	"context"

	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/rpcx"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

type housingRPC struct{ svc *HousingService }

var _ rpcx.HousingServiceServer[rpcx.ServiceCall] = housingRPC{}

// NewRPCDispatcher builds the strongly-typed external RPC dispatcher owned by the EstateActor.
func NewRPCDispatcher(svc *HousingService) *rpcx.Dispatcher[rpcx.ServiceCall] {
	d := rpcx.NewDispatcher[rpcx.ServiceCall]()
	rpcx.BindHousingService(d, housingRPC{svc: svc})
	return d
}

// DispatchServiceRPC dispatches a verified Gate ServiceRPC envelope through d.
func DispatchServiceRPC(d *rpcx.Dispatcher[rpcx.ServiceCall], env *pbi.ServiceRPC) *ret.ReplyPack {
	return rpcx.DispatchServiceRPC(context.Background(), d, env, nil)
}

func (h housingRPC) ClaimPlot(_ context.Context, call rpcx.ServiceCall, req *ret.ClaimPlot_Request) (*ret.ClaimPlot_Reply, error) {
	if req.PlotId == "" {
		return nil, rpcx.BadRequest("plot_id required")
	}
	est, err := h.svc.ClaimPlot(req.PlotId, call.CharacterID)
	if err != nil {
		return nil, err
	}
	return &ret.ClaimPlot_Reply{EstateId: est.EstateID, Version: est.Version}, nil
}

func (h housingRPC) VisitEstate(_ context.Context, call rpcx.ServiceCall, req *ret.VisitEstate_Request) (*ret.VisitEstate_Reply, error) {
	if req.EstateId == "" {
		return nil, rpcx.BadRequest("estate_id required")
	}
	est, err := h.svc.VisitEstate(req.EstateId, call.CharacterID)
	if err != nil {
		return nil, err
	}
	rep := &ret.VisitEstate_Reply{EstateId: est.EstateID, OwnerId: int64(est.Owner), Version: est.Version}
	for _, p := range est.Placements {
		rep.Structures = append(rep.Structures, &ret.StructureView{
			Id: p.ID, Kind: string(p.Kind), TemplateId: p.TemplateID,
			MinX: p.MinX, MinY: p.MinY, MaxX: p.MaxX, MaxY: p.MaxY, RotDeg: p.RotDeg,
		})
	}
	return rep, nil
}

func (h housingRPC) GrantEstateAccess(_ context.Context, call rpcx.ServiceCall, req *ret.GrantEstateAccess_Request) (*ret.GrantEstateAccess_Reply, error) {
	if req.EstateId == "" || req.GranteeId <= 0 {
		return nil, rpcx.BadRequest("estate_id and grantee_id required")
	}
	if err := h.svc.GrantAccess(req.EstateId, call.CharacterID, identity.CharacterID(req.GranteeId), AccessLevel(req.Level)); err != nil {
		return nil, err
	}
	return &ret.GrantEstateAccess_Reply{}, nil
}

func (h housingRPC) PlaceStructure(_ context.Context, call rpcx.ServiceCall, req *ret.PlaceStructure_Request) (*ret.PlaceStructure_Reply, error) {
	if req.EstateId == "" || req.Structure == nil {
		return nil, rpcx.BadRequest("estate_id and structure required")
	}
	s := req.Structure
	ver, err := h.svc.Place(req.EstateId, call.CharacterID, Placement{
		ID: s.Id, Kind: StructureKind(s.Kind), TemplateID: s.TemplateId,
		MinX: s.MinX, MinY: s.MinY, MaxX: s.MaxX, MaxY: s.MaxY, RotDeg: s.RotDeg,
	})
	if err != nil {
		return nil, err
	}
	return &ret.PlaceStructure_Reply{Version: ver, StructureId: s.Id}, nil
}

func (h housingRPC) MoveStructure(_ context.Context, call rpcx.ServiceCall, req *ret.MoveStructure_Request) (*ret.MoveStructure_Reply, error) {
	if req.EstateId == "" || req.Structure == nil {
		return nil, rpcx.BadRequest("estate_id and structure required")
	}
	s := req.Structure
	ver, err := h.svc.Move(req.EstateId, call.CharacterID, Placement{
		ID: s.Id, Kind: StructureKind(s.Kind), TemplateID: s.TemplateId,
		MinX: s.MinX, MinY: s.MinY, MaxX: s.MaxX, MaxY: s.MaxY, RotDeg: s.RotDeg,
	})
	if err != nil {
		return nil, err
	}
	return &ret.MoveStructure_Reply{Version: ver}, nil
}

func (h housingRPC) DemolishStructure(_ context.Context, call rpcx.ServiceCall, req *ret.DemolishStructure_Request) (*ret.DemolishStructure_Reply, error) {
	if req.EstateId == "" || req.StructureId == "" {
		return nil, rpcx.BadRequest("estate_id and structure_id required")
	}
	ver, err := h.svc.Demolish(req.EstateId, call.CharacterID, req.StructureId)
	if err != nil {
		return nil, err
	}
	return &ret.DemolishStructure_Reply{Version: ver}, nil
}

func (h housingRPC) ApplyBlueprint(_ context.Context, call rpcx.ServiceCall, req *ret.ApplyBlueprint_Request) (*ret.ApplyBlueprint_Reply, error) {
	if req.EstateId == "" {
		return nil, rpcx.BadRequest("estate_id required")
	}
	bp := Blueprint{Name: req.Name}
	for _, s := range req.Items {
		bp.Items = append(bp.Items, Placement{
			ID: s.Id, Kind: StructureKind(s.Kind), TemplateID: s.TemplateId,
			MinX: s.MinX, MinY: s.MinY, MaxX: s.MaxX, MaxY: s.MaxY, RotDeg: s.RotDeg,
		})
	}
	ver, err := h.svc.ApplyBlueprint(req.EstateId, call.CharacterID, bp)
	if err != nil {
		return nil, err
	}
	return &ret.ApplyBlueprint_Reply{Version: ver}, nil
}
