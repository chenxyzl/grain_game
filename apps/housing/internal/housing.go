// Package housing 实现开放世界庄园（Plot/Estate）归属、离线访问/编辑 ACL、建筑家具放置与蓝图应用。
package housing

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/chenxyzl/gsgen/gsmodel"
	model "grain_game/apps/housing/internal/housing_model"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/identity"
)

var (
	ErrPlotNotFound       = errors.New("plot not found")
	ErrPlotAlreadyClaimed = errors.New("plot already claimed")
	ErrEstateNotFound     = errors.New("estate not found")
	ErrNoVisitPermission  = errors.New("no visit permission")
	ErrNoEditPermission   = errors.New("no edit permission")
	ErrOutOfPlotBounds    = errors.New("placement out of plot bounds")
	ErrStructureOverlap   = errors.New("structure overlaps existing placement")
	ErrStructureNotFound  = errors.New("structure not found")
)

type AccessLevel uint8

const (
	AccessNone  AccessLevel = 0
	AccessVisit AccessLevel = 1
	AccessEdit  AccessLevel = 2
)

type StructureKind string

const (
	KindBuilding  StructureKind = "building"
	KindFurniture StructureKind = "furniture"

	// DefaultPlotClaimRefundGold is refunded when an open-world estate is reclaimed on server transfer.
	DefaultPlotClaimRefundGold int64 = 1000
	// DefaultStructureRefundGold is refunded per placed structure packaged into a transfer blueprint.
	DefaultStructureRefundGold int64 = 100
)

// Plot describes a claimable open-world land parcel in world coordinates (cm).
type Plot struct {
	PlotID  string `json:"plotId"`
	WorldID string `json:"worldId"`
	SceneID string `json:"sceneId"`
	MinX    int32  `json:"minX"`
	MinY    int32  `json:"minY"`
	MaxX    int32  `json:"maxX"`
	MaxY    int32  `json:"maxY"`
}

// Placement is a placed building or furniture footprint inside an estate.
type Placement struct {
	ID         string        `json:"id"`
	Kind       StructureKind `json:"kind"`
	TemplateID uint32        `json:"templateId"`
	MinX       int32         `json:"minX"`
	MinY       int32         `json:"minY"`
	MaxX       int32         `json:"maxX"`
	MaxY       int32         `json:"maxY"`
	RotDeg     int32         `json:"rotDeg"`
}

// Blueprint stores placements relative to plot origin (MinX, MinY) for portable export/apply.
type Blueprint struct {
	Name  string      `json:"name"`
	Items []Placement `json:"items"`
}

// Estate is an immutable read-only snapshot view projected from *model.EstateDoc.
type Estate struct {
	EstateID    string                               `json:"estateId"`
	Plot        Plot                                 `json:"plot"`
	Owner       identity.CharacterID                 `json:"owner"`
	PublicVisit bool                                 `json:"publicVisit"`
	ACL         map[identity.CharacterID]AccessLevel `json:"acl"`
	Version     uint64                               `json:"version"`
	Placements  map[string]Placement                 `json:"placements"`
	UpdatedAt   time.Time                            `json:"updatedAt"`
}

// HousingService 在所属 EstateActor 内串行管理地块与庄园状态（全程无锁）：
// 遵循 PlayerActor 单一内存模型模式，直接以 gsgen *model.EstateDoc 作为唯一权威内存源，
// 变更自动标脏并经 MongoDB 增量落盘，对外仅返回不可变快照视图。
type HousingService struct {
	plots        map[string]Plot
	plotToEstate map[string]string
	docs         map[string]*model.EstateDoc
	store        EstateStore
	seq          uint64
	now          func() time.Time
}

func NewHousingService(now func() time.Time) *HousingService {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &HousingService{
		plots:        make(map[string]Plot),
		plotToEstate: make(map[string]string),
		docs:         make(map[string]*model.EstateDoc),
		now:          now,
	}
}

func parseSeqSuffix(id, prefix string) uint64 {
	if !strings.HasPrefix(id, prefix) {
		return 0
	}
	rest := strings.TrimPrefix(id, prefix)
	if idx := strings.IndexByte(rest, '_'); idx >= 0 {
		rest = rest[:idx]
	}
	n, _ := strconv.ParseUint(rest, 10, 64)
	return n
}

// DefaultPlotTemplate returns a standard open-world plot template scoped to worldID.
func DefaultPlotTemplate(worldID, plotID string) (Plot, bool) {
	w := strings.TrimSpace(worldID)
	if w == "" {
		w = common.DefaultWorldID
	}
	switch strings.TrimSpace(plotID) {
	case "plot_frontier_1":
		return Plot{PlotID: "plot_frontier_1", WorldID: w, SceneID: "overworld", MinX: -600, MinY: 200, MaxX: 600, MaxY: 1400}, true
	case "plot_frontier_2":
		return Plot{PlotID: "plot_frontier_2", WorldID: w, SceneID: "overworld", MinX: 800, MinY: 200, MaxX: 2000, MaxY: 1400}, true
	default:
		return Plot{}, false
	}
}

func (h *HousingService) hydrateDoc(doc *model.EstateDoc) {
	if doc == nil {
		return
	}
	id := doc.GetId()
	h.docs[id] = doc
	h.plots[doc.GetPlotId()] = Plot{
		PlotID:  doc.GetPlotId(),
		WorldID: doc.GetWorldId(),
		SceneID: doc.GetSceneId(),
		MinX:    doc.GetPlotMinX(),
		MinY:    doc.GetPlotMinY(),
		MaxX:    doc.GetPlotMaxX(),
		MaxY:    doc.GetPlotMaxY(),
	}
	h.plotToEstate[doc.GetPlotId()] = id
	if pls := doc.GetPlacements(); pls != nil {
		pls.Range(func(pid string, _ *model.PlacementDoc) bool {
			if n := parseSeqSuffix(pid, "st_"); n > h.seq {
				h.seq = n
			}
			if n := parseSeqSuffix(pid, "bp_"); n > h.seq {
				h.seq = n
			}
			return true
		})
	}
}

// AttachStoreForEstate binds an EstateStore and hydrates only the single EstateDoc owned by this sharded EstateActor.
func (h *HousingService) AttachStoreForEstate(ctx context.Context, store EstateStore, estateID string) error {
	h.store = store
	if store == nil || strings.TrimSpace(estateID) == "" {
		return nil
	}
	doc, err := store.LoadByID(ctx, estateID)
	if err != nil {
		return err
	}
	h.hydrateDoc(doc)
	return nil
}

// AttachStore binds an EstateStore and hydrates all persisted *model.EstateDoc into memory.
func (h *HousingService) AttachStore(ctx context.Context, store EstateStore) error {
	h.store = store
	if store == nil {
		return nil
	}
	loaded, err := store.LoadAll(ctx)
	if err != nil {
		return err
	}
	for _, doc := range loaded {
		h.hydrateDoc(doc)
	}
	return nil
}

// Flush persists any remaining dirty EstateDoc records (called on Actor PreStop).
func (h *HousingService) Flush(ctx context.Context) error {
	if h.store == nil {
		return nil
	}
	var firstErr error
	for _, doc := range h.docs {
		if doc.IsDirty() {
			if err := h.store.SaveDirty(ctx, doc); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func placementToDoc(p Placement) *model.PlacementDoc {
	d := new(model.PlacementDoc)
	d.SetId(p.ID)
	d.SetKind(string(p.Kind))
	d.SetTemplateId(p.TemplateID)
	d.SetMinX(p.MinX)
	d.SetMinY(p.MinY)
	d.SetMaxX(p.MaxX)
	d.SetMaxY(p.MaxY)
	d.SetRotDeg(p.RotDeg)
	return d
}

func placementFromDoc(p *model.PlacementDoc) Placement {
	return Placement{
		ID:         p.GetId(),
		Kind:       StructureKind(p.GetKind()),
		TemplateID: p.GetTemplateId(),
		MinX:       p.GetMinX(),
		MinY:       p.GetMinY(),
		MaxX:       p.GetMaxX(),
		MaxY:       p.GetMaxY(),
		RotDeg:     p.GetRotDeg(),
	}
}

func estateSnapshot(doc *model.EstateDoc) *Estate {
	est := &Estate{
		EstateID: doc.GetId(),
		Plot: Plot{
			PlotID:  doc.GetPlotId(),
			WorldID: doc.GetWorldId(),
			SceneID: doc.GetSceneId(),
			MinX:    doc.GetPlotMinX(),
			MinY:    doc.GetPlotMinY(),
			MaxX:    doc.GetPlotMaxX(),
			MaxY:    doc.GetPlotMaxY(),
		},
		Owner:       identity.CharacterID(doc.GetOwner()),
		PublicVisit: doc.GetPublicVisit(),
		ACL:         make(map[identity.CharacterID]AccessLevel),
		Version:     doc.GetVersion(),
		Placements:  make(map[string]Placement),
		UpdatedAt:   time.Unix(doc.GetUpdatedAt(), 0).UTC(),
	}
	if acl := doc.GetAcl(); acl != nil {
		acl.Range(func(cid int64, lvl uint8) bool {
			est.ACL[identity.CharacterID(cid)] = AccessLevel(lvl)
			return true
		})
	}
	if pls := doc.GetPlacements(); pls != nil {
		pls.Range(func(id string, p *model.PlacementDoc) bool {
			if p != nil {
				est.Placements[id] = placementFromDoc(p)
			}
			return true
		})
	}
	return est
}

func (h *HousingService) persistEstate(doc *model.EstateDoc, isNew bool) {
	if h.store == nil || doc == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if isNew {
		_ = h.store.Insert(ctx, doc)
		return
	}
	_ = h.store.SaveDirty(ctx, doc)
}

func (h *HousingService) RegisterPlot(p Plot) {
	h.plots[p.PlotID] = p
}

// ClaimPlot awards an unclaimed plot to at most ONE claimant (serialized in EstateActor).
func (h *HousingService) ClaimPlot(plotID string, claimant identity.CharacterID) (*Estate, error) {
	if claimant <= 0 {
		return nil, ErrNoEditPermission
	}
	plot, ok := h.plots[plotID]
	if !ok {
		return nil, ErrPlotNotFound
	}
	if _, taken := h.plotToEstate[plotID]; taken {
		return nil, ErrPlotAlreadyClaimed
	}
	estateID := common.EstateActorName(plot.WorldID, plot.PlotID)
	doc := new(model.EstateDoc)
	doc.SetId(estateID)
	doc.SetPlotId(plot.PlotID)
	doc.SetWorldId(plot.WorldID)
	doc.SetSceneId(plot.SceneID)
	doc.SetPlotMinX(plot.MinX)
	doc.SetPlotMinY(plot.MinY)
	doc.SetPlotMaxX(plot.MaxX)
	doc.SetPlotMaxY(plot.MaxY)
	doc.SetOwner(int64(claimant))
	doc.SetPublicVisit(true)
	doc.SetAcl(gsmodel.NewDMap[int64, uint8]())
	doc.SetVersion(1)
	doc.SetPlacements(gsmodel.NewDMap[string, *model.PlacementDoc]())
	doc.SetUpdatedAt(h.now().Unix())

	h.plotToEstate[plotID] = estateID
	h.docs[estateID] = doc
	h.persistEstate(doc, true)
	return estateSnapshot(doc), nil
}

func (h *HousingService) GrantAccess(estateID string, actor, grantee identity.CharacterID, level AccessLevel) error {
	doc, ok := h.docs[estateID]
	if !ok {
		return ErrEstateNotFound
	}
	if identity.CharacterID(doc.GetOwner()) != actor {
		return ErrNoEditPermission
	}
	acl := doc.GetAcl()
	if acl == nil {
		acl = gsmodel.NewDMap[int64, uint8]()
		doc.SetAcl(acl)
	}
	if level == AccessNone {
		acl.Remove(int64(grantee))
	} else {
		acl.Set(int64(grantee), uint8(level))
	}
	h.persistEstate(doc, false)
	return nil
}

func (h *HousingService) SetPublicVisit(estateID string, actor identity.CharacterID, public bool) error {
	doc, ok := h.docs[estateID]
	if !ok {
		return ErrEstateNotFound
	}
	if identity.CharacterID(doc.GetOwner()) != actor {
		return ErrNoEditPermission
	}
	doc.SetPublicVisit(public)
	h.persistEstate(doc, false)
	return nil
}

func aclLevel(doc *model.EstateDoc, actor identity.CharacterID) AccessLevel {
	if acl := doc.GetAcl(); acl != nil {
		return AccessLevel(acl.Get(int64(actor)))
	}
	return AccessNone
}

// VisitEstate works independently of owner online status, enforcing visit permissions.
func (h *HousingService) VisitEstate(estateID string, visitor identity.CharacterID) (*Estate, error) {
	doc, ok := h.docs[estateID]
	if !ok {
		return nil, ErrEstateNotFound
	}
	if identity.CharacterID(doc.GetOwner()) != visitor && !doc.GetPublicVisit() && aclLevel(doc, visitor) < AccessVisit {
		return nil, ErrNoVisitPermission
	}
	return estateSnapshot(doc), nil
}

func canEdit(doc *model.EstateDoc, actor identity.CharacterID) bool {
	return identity.CharacterID(doc.GetOwner()) == actor || aclLevel(doc, actor) >= AccessEdit
}

func validatePlacement(doc *model.EstateDoc, p Placement, ignoreID string) error {
	if p.MinX >= p.MaxX || p.MinY >= p.MaxY {
		return ErrOutOfPlotBounds
	}
	if p.MinX < doc.GetPlotMinX() || p.MaxX > doc.GetPlotMaxX() || p.MinY < doc.GetPlotMinY() || p.MaxY > doc.GetPlotMaxY() {
		return ErrOutOfPlotBounds
	}
	var overlapErr error
	if pls := doc.GetPlacements(); pls != nil {
		pls.Range(func(id string, other *model.PlacementDoc) bool {
			if id == ignoreID || other == nil {
				return true
			}
			if rectsOverlap(p.MinX, p.MinY, p.MaxX, p.MaxY, other.GetMinX(), other.GetMinY(), other.GetMaxX(), other.GetMaxY()) {
				overlapErr = ErrStructureOverlap
				return false
			}
			return true
		})
	}
	return overlapErr
}

func rectsOverlap(ax0, ay0, ax1, ay1, bx0, by0, bx1, by1 int32) bool {
	return ax0 < bx1 && ax1 > bx0 && ay0 < by1 && ay1 > by0
}

// PreviewPlacement checks bounds & overlap without mutating estate state.
func (h *HousingService) PreviewPlacement(estateID string, actor identity.CharacterID, p Placement) error {
	doc, ok := h.docs[estateID]
	if !ok {
		return ErrEstateNotFound
	}
	if !canEdit(doc, actor) {
		return ErrNoEditPermission
	}
	return validatePlacement(doc, p, p.ID)
}

// Place validates edit permission, plot bounds, and non-overlap, then commits the structure.
func (h *HousingService) Place(estateID string, actor identity.CharacterID, p Placement) (uint64, error) {
	doc, ok := h.docs[estateID]
	if !ok {
		return 0, ErrEstateNotFound
	}
	if !canEdit(doc, actor) {
		return 0, ErrNoEditPermission
	}
	if p.ID == "" {
		h.seq++
		p.ID = fmt.Sprintf("st_%d", h.seq)
	}
	if err := validatePlacement(doc, p, ""); err != nil {
		return 0, err
	}
	pls := doc.GetPlacements()
	if pls == nil {
		pls = gsmodel.NewDMap[string, *model.PlacementDoc]()
		doc.SetPlacements(pls)
	}
	pls.Set(p.ID, placementToDoc(p))
	nextVer := doc.GetVersion() + 1
	doc.SetVersion(nextVer)
	doc.SetUpdatedAt(h.now().Unix())
	h.persistEstate(doc, false)
	return nextVer, nil
}

// Move relocates an existing structure after checking bounds and overlap.
func (h *HousingService) Move(estateID string, actor identity.CharacterID, p Placement) (uint64, error) {
	doc, ok := h.docs[estateID]
	if !ok {
		return 0, ErrEstateNotFound
	}
	if !canEdit(doc, actor) {
		return 0, ErrNoEditPermission
	}
	pls := doc.GetPlacements()
	if pls == nil || pls.Get(p.ID) == nil {
		return 0, ErrStructureNotFound
	}
	if err := validatePlacement(doc, p, p.ID); err != nil {
		return 0, err
	}
	pls.Set(p.ID, placementToDoc(p))
	nextVer := doc.GetVersion() + 1
	doc.SetVersion(nextVer)
	doc.SetUpdatedAt(h.now().Unix())
	h.persistEstate(doc, false)
	return nextVer, nil
}

// Demolish removes a structure and increments estate version.
func (h *HousingService) Demolish(estateID string, actor identity.CharacterID, placementID string) (uint64, error) {
	doc, ok := h.docs[estateID]
	if !ok {
		return 0, ErrEstateNotFound
	}
	if !canEdit(doc, actor) {
		return 0, ErrNoEditPermission
	}
	pls := doc.GetPlacements()
	if pls == nil || pls.Get(placementID) == nil {
		return 0, ErrStructureNotFound
	}
	pls.Remove(placementID)
	nextVer := doc.GetVersion() + 1
	doc.SetVersion(nextVer)
	doc.SetUpdatedAt(h.now().Unix())
	h.persistEstate(doc, false)
	return nextVer, nil
}

// ExportBlueprint exports the current layout relative to plot origin.
func (h *HousingService) ExportBlueprint(estateID, name string) (Blueprint, error) {
	doc, ok := h.docs[estateID]
	if !ok {
		return Blueprint{}, ErrEstateNotFound
	}
	pls := doc.GetPlacements()
	bp := Blueprint{Name: name}
	if pls == nil {
		return bp, nil
	}
	bp.Items = make([]Placement, 0, pls.Len())
	minX, minY := doc.GetPlotMinX(), doc.GetPlotMinY()
	pls.Range(func(_ string, p *model.PlacementDoc) bool {
		if p == nil {
			return true
		}
		rel := placementFromDoc(p)
		rel.MinX -= minX
		rel.MaxX -= minX
		rel.MinY -= minY
		rel.MaxY -= minY
		bp.Items = append(bp.Items, rel)
		return true
	})
	return bp, nil
}

// ReclaimForTransfer exports the estate's relative blueprint, computes full plot+structure refund gold,
// and releases the open-world plot so it can be reclaimed on the source world. Idempotent when already reclaimed.
func (h *HousingService) ReclaimForTransfer(ctx context.Context, estateID string, owner identity.CharacterID) (Blueprint, int64, bool, error) {
	doc, ok := h.docs[estateID]
	if !ok {
		return Blueprint{}, 0, false, nil
	}
	if identity.CharacterID(doc.GetOwner()) != owner {
		return Blueprint{}, 0, false, ErrNoEditPermission
	}
	bp, err := h.ExportBlueprint(estateID, "transfer_"+estateID)
	if err != nil {
		return Blueprint{}, 0, false, err
	}
	refundGold := DefaultPlotClaimRefundGold + int64(len(bp.Items))*DefaultStructureRefundGold
	if h.store != nil {
		if err := h.store.Delete(ctx, estateID); err != nil {
			return Blueprint{}, 0, false, err
		}
	}
	delete(h.plotToEstate, doc.GetPlotId())
	delete(h.docs, estateID)
	return bp, refundGold, true, nil
}

// ApplyBlueprint validates all blueprint items atomically before applying them.
func (h *HousingService) ApplyBlueprint(estateID string, actor identity.CharacterID, bp Blueprint) (uint64, error) {
	doc, ok := h.docs[estateID]
	if !ok {
		return 0, ErrEstateNotFound
	}
	if !canEdit(doc, actor) {
		return 0, ErrNoEditPermission
	}
	minX, minY := doc.GetPlotMinX(), doc.GetPlotMinY()
	maxX, maxY := doc.GetPlotMaxX(), doc.GetPlotMaxY()
	next := make(map[string]Placement, len(bp.Items))
	for i, rel := range bp.Items {
		h.seq++
		abs := rel
		abs.ID = fmt.Sprintf("bp_%d_%d", h.seq, i)
		abs.MinX += minX
		abs.MaxX += minX
		abs.MinY += minY
		abs.MaxY += minY
		if abs.MinX >= abs.MaxX || abs.MinY >= abs.MaxY ||
			abs.MinX < minX || abs.MaxX > maxX ||
			abs.MinY < minY || abs.MaxY > maxY {
			return 0, ErrOutOfPlotBounds
		}
		for _, prev := range next {
			if rectsOverlap(abs.MinX, abs.MinY, abs.MaxX, abs.MaxY, prev.MinX, prev.MinY, prev.MaxX, prev.MaxY) {
				return 0, ErrStructureOverlap
			}
		}
		next[abs.ID] = abs
	}
	pls := gsmodel.NewDMap[string, *model.PlacementDoc]()
	for id, pl := range next {
		pls.Set(id, placementToDoc(pl))
	}
	doc.SetPlacements(pls)
	nextVer := doc.GetVersion() + 1
	doc.SetVersion(nextVer)
	doc.SetUpdatedAt(h.now().Unix())
	h.persistEstate(doc, false)
	return nextVer, nil
}
