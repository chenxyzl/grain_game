package internal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/eventlog"
	"grain_game/apps/shared/gameclock"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/idgen"
)

// TransferState enumerates the crash-safe four-stage character transfer state machine.
type TransferState string

const (
	TransferStateIdle      TransferState = "idle"
	TransferStateLocking   TransferState = "locking"
	TransferStateSettling  TransferState = "settling"
	TransferStateSwitching TransferState = "switching"
	TransferStateUnlocking TransferState = "unlocking"
	TransferStateCompleted TransferState = "completed"
	TransferStateAborted   TransferState = "aborted"
)

// TransferMode distinguishes player self-service transfer from official batch soft-merge.
type TransferMode string

const (
	TransferModeSelfService TransferMode = "self_service"
	TransferModeSoftMerge   TransferMode = "soft_merge"
)

const (
	// DefaultSelfTransferCooldown prevents rapid server-hopping on self-service transfers.
	DefaultSelfTransferCooldown = 7 * 24 * time.Hour
	// DefaultSettlementFreezeWindow blocks self-service transfers right before weekly rank settlement (anti-snipe).
	DefaultSettlementFreezeWindow = 2 * time.Hour
	// DefaultSoftMergeRatePerSec throttles official batch soft-merge to protect DB and Actor throughput.
	DefaultSoftMergeRatePerSec = 50

	transferIDPrefix          = "txf_"
	transferMailSender        = "ServerTransfer"
	transferHousingMailPrefix = "transfer_housing:"
	transferTradeMailPrefix   = "transfer_trade:"
	transferKickReason        = "character_transfer"
	transferFlushReason       = "character_transfer"
)

// HousingReclaimResult captures the blueprint and refund emitted when an open-world estate is reclaimed on transfer.
type HousingReclaimResult struct {
	Reclaimed     bool   `json:"reclaimed"`
	EstateID      string `json:"estateId,omitempty"`
	BlueprintJSON string `json:"blueprintJson,omitempty"`
	RefundGold    int64  `json:"refundGold,omitempty"`
}

// TradeRefundItem represents a single auction item returned during soft-merge forced cancellation.
type TradeRefundItem struct {
	ListingID  string `json:"listingId"`
	TemplateID uint64 `json:"templateId"`
	Count      int32  `json:"count"`
}

// TransferRecord persists the idempotent state machine progress for a single character transfer.
type TransferRecord struct {
	TransferID         string               `bson:"_id" json:"transferId"`
	CharacterID        identity.CharacterID `bson:"characterId" json:"characterId"`
	AccountID          identity.AccountID   `bson:"accountId" json:"accountId"`
	Mode               TransferMode         `bson:"mode" json:"mode"`
	FromServerID       string               `bson:"fromServerId" json:"fromServerId"`
	ToServerID         string               `bson:"toServerId" json:"toServerId"`
	State              TransferState        `bson:"state" json:"state"`
	HousingSettled     bool                 `bson:"housingSettled,omitempty" json:"housingSettled,omitempty"`
	HousingRefundGold  int64                `bson:"housingRefundGold,omitempty" json:"housingRefundGold,omitempty"`
	TradeSettled       bool                 `bson:"tradeSettled,omitempty" json:"tradeSettled,omitempty"`
	CanceledListings   int                  `bson:"canceledListings,omitempty" json:"canceledListings,omitempty"`
	RankSettled        bool                 `bson:"rankSettled,omitempty" json:"rankSettled,omitempty"`
	PreservedRankScore int64                `bson:"preservedRankScore,omitempty" json:"preservedRankScore,omitempty"`
	SourceMailsSettled bool                 `bson:"sourceMailsSettled,omitempty" json:"sourceMailsSettled,omitempty"`
	TargetMailCursor   uint64               `bson:"targetMailCursor,omitempty" json:"targetMailCursor,omitempty"`
	Operator           string               `bson:"operator,omitempty" json:"operator,omitempty"`
	Reason             string               `bson:"reason,omitempty" json:"reason,omitempty"`
	LastError          string               `bson:"lastError,omitempty" json:"lastError,omitempty"`
	CreatedAtUnix      int64                `bson:"createdAtUnix" json:"createdAtUnix"`
	UpdatedAtUnix      int64                `bson:"updatedAtUnix" json:"updatedAtUnix"`
}

// TransferStore persists TransferRecord documents for crash recovery and active-transfer locking.
type TransferStore interface {
	Save(ctx context.Context, rec *TransferRecord) error
	FindByID(ctx context.Context, transferID string) (*TransferRecord, error)
	FindActiveByChar(ctx context.Context, charID identity.CharacterID) (*TransferRecord, error)
}

// TransferRequest specifies a single character transfer or crash-resume retry.
type TransferRequest struct {
	TransferID  string
	CharacterID identity.CharacterID
	ToServerID  string
	Mode        TransferMode
	Operator    string
	Reason      string
}

// BatchMergeRequest configures an official low-population server soft-merge into a target main server.
type BatchMergeRequest struct {
	SourceServerID string `json:"sourceServerId"`
	TargetServerID string `json:"targetServerId"`
	RatePerSec     int    `json:"ratePerSec,omitempty"`
	Operator       string `json:"operator,omitempty"`
	Reason         string `json:"reason,omitempty"`
}

// BatchMergeItemResult summarizes one character's outcome during batch soft-merge.
type BatchMergeItemResult struct {
	CharacterID identity.CharacterID `json:"characterId"`
	TransferID  string               `json:"transferId,omitempty"`
	State       TransferState        `json:"state"`
	Error       string               `json:"error,omitempty"`
}

// BatchMergeReport summarizes a completed batch soft-merge execution.
type BatchMergeReport struct {
	SourceServerID string                 `json:"sourceServerId"`
	TargetServerID string                 `json:"targetServerId"`
	Total          int                    `json:"total"`
	Succeeded      int                    `json:"succeeded"`
	Failed         int                    `json:"failed"`
	Results        []BatchMergeItemResult `json:"results"`
}

// TransferDeps supplies downstream cluster operations used by TransferSaga (lock-free, no mock fallbacks).
type TransferDeps struct {
	CharStore            CharacterStore
	Store                TransferStore
	Mail                 *MailService
	Clock                *gameclock.Clock
	Events               *eventlog.Logger
	SelfCooldown         time.Duration
	SettleFreezeWindow   time.Duration
	KickAccount          func(ctx context.Context, accID identity.AccountID, reason string) error
	FlushPlayer          func(ctx context.Context, charID identity.CharacterID, reason string) error
	LeaveWorld           func(ctx context.Context, worldID string, charID identity.CharacterID) error
	ReclaimHousing       func(ctx context.Context, fromServerID string, charID identity.CharacterID) (HousingReclaimResult, error)
	HasOpenTradeEscrow   func(ctx context.Context, fromServerID string, charID identity.CharacterID) (bool, error)
	ForceCancelTrade     func(ctx context.Context, fromServerID string, charID identity.CharacterID) ([]TradeRefundItem, error)
	FreezeTradeScope     func(ctx context.Context, fromServerID string, frozen bool) error
	RemoveFromSourceRank func(ctx context.Context, fromServerID string, charID identity.CharacterID) (int64, error)
}

// TransferSaga executes the unified Lock -> Settle -> Switch -> Unlock state machine
// shared by player self-service transfers and official batch soft-merges (0 business locks).
type TransferSaga struct {
	deps TransferDeps
}

// NewTransferSaga constructs a TransferSaga with explicit required stores.
func NewTransferSaga(deps TransferDeps) (*TransferSaga, error) {
	if deps.CharStore == nil {
		return nil, errors.New("transfer saga requires non-nil CharacterStore")
	}
	if deps.Store == nil {
		return nil, errors.New("transfer saga requires non-nil TransferStore")
	}
	if deps.Clock == nil {
		deps.Clock = gameclock.Default()
	}
	if deps.SelfCooldown <= 0 {
		deps.SelfCooldown = DefaultSelfTransferCooldown
	}
	if deps.SettleFreezeWindow <= 0 {
		deps.SettleFreezeWindow = DefaultSettlementFreezeWindow
	}
	return &TransferSaga{deps: deps}, nil
}

// Execute runs or resumes a single character transfer idempotently across Lock -> Settle -> Switch -> Unlock.
func (s *TransferSaga) Execute(ctx context.Context, req TransferRequest) (*TransferRecord, error) {
	if req.CharacterID <= 0 {
		return nil, errors.New("valid characterId required")
	}
	targetServer := strings.TrimSpace(req.ToServerID)
	if targetServer == "" {
		return nil, errors.New("target serverId required")
	}
	mode := req.Mode
	if mode == "" {
		mode = TransferModeSelfService
	}
	now := s.deps.Clock.Now().UTC()

	var rec *TransferRecord
	if id := strings.TrimSpace(req.TransferID); id != "" {
		existing, err := s.deps.Store.FindByID(ctx, id)
		if err != nil {
			return nil, err
		}
		rec = existing
	}
	if rec == nil {
		active, err := s.deps.Store.FindActiveByChar(ctx, req.CharacterID)
		if err != nil {
			return nil, err
		}
		if active != nil {
			if active.ToServerID != targetServer {
				return nil, errcode.ErrCharTransferring
			}
			rec = active
		}
	}
	if rec != nil && rec.State == TransferStateCompleted {
		return rec, nil
	}

	ch, err := s.deps.CharStore.FindByID(ctx, req.CharacterID)
	if err != nil {
		return nil, err
	}
	if ch.GetDeleted() {
		return nil, errors.New("cannot transfer deleted character")
	}

	if rec == nil {
		fromServer := strings.TrimSpace(ch.GetServerId())
		if fromServer == targetServer {
			return nil, errcode.ErrTransferSameServer
		}
		if mode == TransferModeSelfService {
			if err := s.validateSelfServiceGuards(ctx, ch, fromServer, now); err != nil {
				return nil, err
			}
		}
		tid := strings.TrimSpace(req.TransferID)
		if tid == "" {
			tid = fmt.Sprintf("%s%d", transferIDPrefix, int64(idgen.Next()))
		}
		rec = &TransferRecord{
			TransferID:    tid,
			CharacterID:   req.CharacterID,
			AccountID:     identity.AccountID(ch.GetOwner()),
			Mode:          mode,
			FromServerID:  fromServer,
			ToServerID:    targetServer,
			State:         TransferStateLocking,
			Operator:      req.Operator,
			Reason:        req.Reason,
			CreatedAtUnix: now.Unix(),
			UpdatedAtUnix: now.Unix(),
		}
		if err := s.deps.Store.Save(ctx, rec); err != nil {
			return nil, err
		}
	}

	if rec.State == TransferStateLocking {
		if err := s.stageLocking(ctx, rec, ch, now); err != nil {
			return s.failStep(ctx, rec, err)
		}
		rec.State = TransferStateSettling
		rec.LastError = ""
		rec.UpdatedAtUnix = s.deps.Clock.Now().UTC().Unix()
		if err := s.deps.Store.Save(ctx, rec); err != nil {
			return nil, err
		}
		ch, err = s.deps.CharStore.FindByID(ctx, rec.CharacterID)
		if err != nil {
			return nil, err
		}
	}

	if rec.State == TransferStateSettling {
		if err := s.stageSettling(ctx, rec, ch); err != nil {
			return s.failStep(ctx, rec, err)
		}
		rec.State = TransferStateSwitching
		rec.LastError = ""
		rec.UpdatedAtUnix = s.deps.Clock.Now().UTC().Unix()
		if err := s.deps.Store.Save(ctx, rec); err != nil {
			return nil, err
		}
	}

	if rec.State == TransferStateSwitching {
		if err := s.stageSwitching(ctx, rec, ch); err != nil {
			return s.failStep(ctx, rec, err)
		}
		rec.State = TransferStateUnlocking
		rec.LastError = ""
		rec.UpdatedAtUnix = s.deps.Clock.Now().UTC().Unix()
		if err := s.deps.Store.Save(ctx, rec); err != nil {
			return nil, err
		}
		ch, err = s.deps.CharStore.FindByID(ctx, rec.CharacterID)
		if err != nil {
			return nil, err
		}
	}

	if rec.State == TransferStateUnlocking {
		if err := s.stageUnlocking(ctx, rec, ch); err != nil {
			return s.failStep(ctx, rec, err)
		}
		rec.State = TransferStateCompleted
		rec.LastError = ""
		rec.UpdatedAtUnix = s.deps.Clock.Now().UTC().Unix()
		if err := s.deps.Store.Save(ctx, rec); err != nil {
			return nil, err
		}
		s.emitAudit(rec)
	}
	return rec, nil
}

// BatchSoftMerge migrates all non-deleted characters on sourceServerId to targetServerId
// using the exact same idempotent TransferSaga (single-character failures are isolated).
func (s *TransferSaga) BatchSoftMerge(ctx context.Context, req BatchMergeRequest) (*BatchMergeReport, error) {
	src := strings.TrimSpace(req.SourceServerID)
	dst := strings.TrimSpace(req.TargetServerID)
	if src == "" || dst == "" {
		return nil, errors.New("sourceServerId and targetServerId required")
	}
	if src == dst {
		return nil, errcode.ErrTransferSameServer
	}
	if s.deps.FreezeTradeScope != nil {
		if err := s.deps.FreezeTradeScope(ctx, src, true); err != nil {
			return nil, fmt.Errorf("freeze source trade scope %s: %w", src, err)
		}
	}
	chars, err := s.deps.CharStore.ListByServer(ctx, src)
	if err != nil {
		return nil, err
	}
	report := &BatchMergeReport{
		SourceServerID: src,
		TargetServerID: dst,
		Total:          len(chars),
		Results:        make([]BatchMergeItemResult, 0, len(chars)),
	}
	var interval time.Duration
	if req.RatePerSec > 0 {
		interval = time.Second / time.Duration(req.RatePerSec)
	}
	for i, ch := range chars {
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		if i > 0 && interval > 0 {
			select {
			case <-ctx.Done():
				return report, ctx.Err()
			case <-time.After(interval):
			}
		}
		charID := identity.CharacterID(ch.GetId())
		rec, execErr := s.Execute(ctx, TransferRequest{
			CharacterID: charID,
			ToServerID:  dst,
			Mode:        TransferModeSoftMerge,
			Operator:    req.Operator,
			Reason:      req.Reason,
		})
		item := BatchMergeItemResult{CharacterID: charID}
		if rec != nil {
			item.TransferID = rec.TransferID
			item.State = rec.State
		}
		if execErr != nil {
			item.Error = execErr.Error()
			report.Failed++
		} else {
			report.Succeeded++
		}
		report.Results = append(report.Results, item)
	}
	return report, nil
}

func (s *TransferSaga) validateSelfServiceGuards(ctx context.Context, ch interface {
	GetLastTransferAt() int64
	GetId() int64
}, fromServer string, now time.Time) error {
	if last := ch.GetLastTransferAt(); last > 0 {
		if now.Sub(time.Unix(last, 0).UTC()) < s.deps.SelfCooldown {
			return errcode.ErrTransferCooldown
		}
	}
	nextReset := s.deps.Clock.NextWeeklyReset(now)
	if !nextReset.IsZero() && nextReset.Sub(now) <= s.deps.SettleFreezeWindow {
		return errcode.ErrTransferSettleWindow
	}
	if s.deps.HasOpenTradeEscrow != nil {
		open, err := s.deps.HasOpenTradeEscrow(ctx, fromServer, identity.CharacterID(ch.GetId()))
		if err != nil {
			return err
		}
		if open {
			return errcode.ErrTransferOpenEscrow
		}
	}
	return nil
}

func (s *TransferSaga) stageLocking(ctx context.Context, rec *TransferRecord, ch interface {
	GetTransferring() bool
	GetTransferId() string
	SetTransferring(bool)
	SetTransferId(string)
	GetSaveVersion() int64
}, _ time.Time) error {
	doc, err := s.deps.CharStore.FindByID(ctx, rec.CharacterID)
	if err != nil {
		return err
	}
	if !doc.GetTransferring() || doc.GetTransferId() != rec.TransferID {
		expectedVer := doc.GetSaveVersion()
		doc.SetTransferring(true)
		doc.SetTransferId(rec.TransferID)
		if _, err := s.deps.CharStore.SaveCharacterDirty(ctx, doc, expectedVer); err != nil {
			return err
		}
	}
	if s.deps.KickAccount != nil && rec.AccountID > 0 {
		if err := s.deps.KickAccount(ctx, rec.AccountID, transferKickReason); err != nil {
			return err
		}
	}
	if s.deps.FlushPlayer != nil {
		if err := s.deps.FlushPlayer(ctx, rec.CharacterID, transferFlushReason); err != nil {
			return err
		}
	}
	if s.deps.LeaveWorld != nil {
		if err := s.deps.LeaveWorld(ctx, rec.FromServerID, rec.CharacterID); err != nil {
			return err
		}
	}
	_ = ch
	return nil
}

func (s *TransferSaga) stageSettling(ctx context.Context, rec *TransferRecord, ch interface {
	GetCreatedAt() int64
}) error {
	if !rec.HousingSettled {
		if s.deps.ReclaimHousing != nil {
			res, err := s.deps.ReclaimHousing(ctx, rec.FromServerID, rec.CharacterID)
			if err != nil {
				return err
			}
			if res.Reclaimed {
				rec.HousingRefundGold = res.RefundGold
				if s.deps.Mail != nil {
					_, err := s.deps.Mail.SendSystemMail(ctx, &MailRecord{
						ToUID:          uint64(rec.CharacterID),
						FromName:       transferMailSender,
						Title:          fmt.Sprintf("Housing Transfer Blueprint & Refund (%s)", rec.FromServerID),
						Content:        fmt.Sprintf("Your open-world estate %s on %s was reclaimed for server transfer. Blueprint: %s", res.EstateID, rec.FromServerID, res.BlueprintJSON),
						Gold:           res.RefundGold,
						IdempotencyKey: transferHousingMailPrefix + rec.TransferID,
					})
					if err != nil {
						return err
					}
				}
			}
		}
		rec.HousingSettled = true
		rec.UpdatedAtUnix = s.deps.Clock.Now().UTC().Unix()
		if err := s.deps.Store.Save(ctx, rec); err != nil {
			return err
		}
	}

	if !rec.TradeSettled {
		if rec.Mode == TransferModeSoftMerge && s.deps.ForceCancelTrade != nil {
			refunds, err := s.deps.ForceCancelTrade(ctx, rec.FromServerID, rec.CharacterID)
			if err != nil {
				return err
			}
			rec.CanceledListings = len(refunds)
			if len(refunds) > 0 && s.deps.Mail != nil {
				items := make([]MailAttachmentItem, 0, len(refunds))
				for _, r := range refunds {
					if r.TemplateID > 0 {
						cnt := r.Count
						if cnt <= 0 {
							cnt = 1
						}
						items = append(items, MailAttachmentItem{TemplateID: r.TemplateID, Count: cnt})
					}
				}
				if len(items) > 0 {
					_, err := s.deps.Mail.SendSystemMail(ctx, &MailRecord{
						ToUID:          uint64(rec.CharacterID),
						FromName:       transferMailSender,
						Title:          fmt.Sprintf("Auction Listings Returned (%s)", rec.FromServerID),
						Content:        fmt.Sprintf("Your %d active auction listing(s) on %s were canceled and returned for server merge.", len(refunds), rec.FromServerID),
						Items:          items,
						IdempotencyKey: transferTradeMailPrefix + rec.TransferID,
					})
					if err != nil {
						return err
					}
				}
			}
		} else if s.deps.HasOpenTradeEscrow != nil {
			open, err := s.deps.HasOpenTradeEscrow(ctx, rec.FromServerID, rec.CharacterID)
			if err != nil {
				return err
			}
			if open {
				return errcode.ErrTransferOpenEscrow
			}
		}
		rec.TradeSettled = true
		rec.UpdatedAtUnix = s.deps.Clock.Now().UTC().Unix()
		if err := s.deps.Store.Save(ctx, rec); err != nil {
			return err
		}
	}

	if !rec.RankSettled {
		if s.deps.RemoveFromSourceRank != nil {
			score, err := s.deps.RemoveFromSourceRank(ctx, rec.FromServerID, rec.CharacterID)
			if err != nil {
				return err
			}
			if score > 0 {
				rec.PreservedRankScore = score
			}
		}
		rec.RankSettled = true
		rec.UpdatedAtUnix = s.deps.Clock.Now().UTC().Unix()
		if err := s.deps.Store.Save(ctx, rec); err != nil {
			return err
		}
	}

	if !rec.SourceMailsSettled {
		if s.deps.Mail != nil {
			var createdAt time.Time
			if sec := ch.GetCreatedAt(); sec > 0 {
				createdAt = time.Unix(sec, 0).UTC()
			}
			if _, err := s.deps.Mail.SyncGlobalMails(ctx, uint64(rec.CharacterID), createdAt, rec.FromServerID); err != nil {
				return err
			}
		}
		rec.SourceMailsSettled = true
		rec.UpdatedAtUnix = s.deps.Clock.Now().UTC().Unix()
		if err := s.deps.Store.Save(ctx, rec); err != nil {
			return err
		}
	}
	return nil
}

func (s *TransferSaga) stageSwitching(ctx context.Context, rec *TransferRecord, _ any) error {
	if s.deps.Mail != nil {
		cursor, err := s.deps.Mail.AdvanceGlobalMailWatermark(ctx, uint64(rec.CharacterID), rec.ToServerID)
		if err != nil {
			return err
		}
		rec.TargetMailCursor = cursor
	}
	doc, err := s.deps.CharStore.FindByID(ctx, rec.CharacterID)
	if err != nil {
		return err
	}
	expectedVer := doc.GetSaveVersion()
	doc.SetServerId(rec.ToServerID)
	doc.SetLastTransferAt(s.deps.Clock.Now().UTC().Unix())
	if rec.PreservedRankScore > doc.GetSeasonScore() {
		doc.SetSeasonScore(rec.PreservedRankScore)
	}
	base := doc.EnsureBase()
	base.SetMapId(DefaultMapID)
	base.SetSceneId(DefaultSceneID)
	base.SetPosX(0)
	base.SetPosY(0)
	_, err = s.deps.CharStore.SaveCharacterDirty(ctx, doc, expectedVer)
	return err
}

func (s *TransferSaga) stageUnlocking(ctx context.Context, rec *TransferRecord, _ any) error {
	doc, err := s.deps.CharStore.FindByID(ctx, rec.CharacterID)
	if err != nil {
		return err
	}
	if !doc.GetTransferring() && doc.GetTransferId() == "" {
		return nil
	}
	expectedVer := doc.GetSaveVersion()
	doc.SetTransferring(false)
	doc.SetTransferId("")
	_, err = s.deps.CharStore.SaveCharacterDirty(ctx, doc, expectedVer)
	return err
}

func (s *TransferSaga) failStep(ctx context.Context, rec *TransferRecord, err error) (*TransferRecord, error) {
	rec.LastError = err.Error()
	rec.UpdatedAtUnix = s.deps.Clock.Now().UTC().Unix()
	_ = s.deps.Store.Save(ctx, rec)
	return rec, err
}

func (s *TransferSaga) emitAudit(rec *TransferRecord) {
	evLog := s.deps.Events
	if evLog == nil {
		evLog = eventlog.Default()
	}
	if evLog == nil {
		return
	}
	detail, _ := json.Marshal(rec)
	evLog.Audit(eventlog.AuditEvent{
		Role:     "ops",
		Operator: rec.Operator,
		Action:   "character_transfer:" + string(rec.Mode),
		Target:   fmt.Sprintf("char:%d:%s->%s", rec.CharacterID, rec.FromServerID, rec.ToServerID),
		Detail:   string(detail),
		Reason:   rec.Reason,
		OK:       true,
	})
}
