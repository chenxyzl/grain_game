package internal

import (
	"context"
	"errors"
	"strings"
	"time"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/idgen"
	"grain_game/apps/shared/identity"
)

// OfflineOpType identifies an offline mutation queued for deferred consumption by the owning PlayerActor.
type OfflineOpType string

const (
	OfflineOpGrantItem  OfflineOpType = "grant_item"
	OfflineOpRevokeItem OfflineOpType = "revoke_item"
	OfflineOpAdjustGold OfflineOpType = "adjust_gold"
	OfflineOpAdjustGems OfflineOpType = "adjust_gems"
)

// OfflineOpStatus tracks the lifecycle state of an offline_inbox record.
type OfflineOpStatus string

const (
	OfflineStatusPending      OfflineOpStatus = "pending"
	OfflineStatusApplied      OfflineOpStatus = "applied"
	OfflineStatusFallbackMail OfflineOpStatus = "fallback_mail"
	OfflineStatusFailed       OfflineOpStatus = "failed"
)

const (
	offlineInboxCollectionName = "offline_inbox"
	defaultOfflinePendingTTL   = 90 * 24 * time.Hour
	defaultOfflineConsumedTTL  = 30 * 24 * time.Hour
	defaultOfflineBatchLimit   = 100
	defaultOfflineMaxBatches   = 10
	offlineRevokeTxPrefix      = "offline_revoke:"
	offlineGrantMailTitle      = "GM Item Grant"
	offlineGrantMailContentDef = "Items granted by Game Master."
	offlineFallbackMailReason  = "bag_full_fallback_mail"
)

var (
	ErrOfflineInboxUnavailable = errors.New("offline inbox store unavailable")
	ErrOfflineOpInvalid        = errors.New("invalid offline op")
)

// OfflineOpRecord is a persisted deferred command in MongoDB collection `offline_inbox`.
// Writers enqueue commands without activating offline PlayerActors; the owning PlayerActor
// drains pending commands serially on login (or explicit drain nudge) with crash-safe idempotency.
type OfflineOpRecord struct {
	ID             uint64          `bson:"_id"`
	CharID         int64           `bson:"charId"`
	OpType         OfflineOpType   `bson:"opType"`
	IdempotencyKey string          `bson:"idempotencyKey"`
	Operator       string          `bson:"operator,omitempty"`
	Reason         string          `bson:"reason,omitempty"`
	TemplateID     uint64          `bson:"templateId,omitempty"`
	ItemUID        int64           `bson:"itemUid,omitempty"`
	Count          int32           `bson:"count,omitempty"`
	Delta          int64           `bson:"delta,omitempty"`
	Status         OfflineOpStatus `bson:"status"`
	ResultMsg      string          `bson:"resultMsg,omitempty"`
	CreatedAt      time.Time       `bson:"createdAt"`
	ConsumedAt     *time.Time      `bson:"consumedAt,omitempty"`
	ExpireAt       time.Time       `bson:"expireAt"`
}

func (r *OfflineOpRecord) Clone() *OfflineOpRecord {
	if r == nil {
		return nil
	}
	cp := *r
	if r.ConsumedAt != nil {
		t := *r.ConsumedAt
		cp.ConsumedAt = &t
	}
	return &cp
}

// OfflineInboxStore abstracts persistence for deferred per-character offline commands.
type OfflineInboxStore interface {
	Enqueue(ctx context.Context, op *OfflineOpRecord) (*OfflineOpRecord, bool, error)
	ListPending(ctx context.Context, charID identity.CharacterID, limit int) ([]*OfflineOpRecord, error)
	CountPending(ctx context.Context, charID identity.CharacterID) (int64, error)
	MarkConsumed(ctx context.Context, charID identity.CharacterID, opID uint64, status OfflineOpStatus, resultMsg string, now, expireAt time.Time) (bool, error)
}

// OfflineInboxOptions configures TTLs and clocks for OfflineInboxService.
type OfflineInboxOptions struct {
	PendingTTL  time.Duration
	ConsumedTTL time.Duration
	BatchLimit  int
	Now         func() time.Time
}

func (o OfflineInboxOptions) withDefaults() OfflineInboxOptions {
	if o.PendingTTL <= 0 {
		o.PendingTTL = defaultOfflinePendingTTL
	}
	if o.ConsumedTTL <= 0 {
		o.ConsumedTTL = defaultOfflineConsumedTTL
	}
	if o.BatchLimit <= 0 {
		o.BatchLimit = defaultOfflineBatchLimit
	}
	if o.Now == nil {
		o.Now = func() time.Time { return time.Now().UTC() }
	}
	return o
}

// OfflineConsumeReport summarizes a single PlayerActor offline_inbox drain pass.
type OfflineConsumeReport struct {
	Applied      int
	FallbackMail int
	Failed       int
}

// OfflineInboxService coordinates lock-free enqueuing and single-writer PlayerActor consumption
// of deferred offline rewards and asset adjustments.
type OfflineInboxService struct {
	store OfflineInboxStore
	opts  OfflineInboxOptions
}

func NewOfflineInboxService(store OfflineInboxStore, opts OfflineInboxOptions) (*OfflineInboxService, error) {
	if store == nil {
		return nil, ErrOfflineInboxUnavailable
	}
	return &OfflineInboxService{
		store: store,
		opts:  opts.withDefaults(),
	}, nil
}

func validateOfflineOp(op *OfflineOpRecord) error {
	if op == nil || op.CharID <= 0 || strings.TrimSpace(op.IdempotencyKey) == "" {
		return ErrOfflineOpInvalid
	}
	switch op.OpType {
	case OfflineOpGrantItem:
		if op.TemplateID == 0 || op.Count <= 0 {
			return ErrOfflineOpInvalid
		}
	case OfflineOpRevokeItem:
		if op.ItemUID <= 0 && (op.TemplateID == 0 || op.Count <= 0) {
			return ErrOfflineOpInvalid
		}
	case OfflineOpAdjustGold, OfflineOpAdjustGems:
		if op.Delta == 0 {
			return ErrOfflineOpInvalid
		}
	default:
		return ErrOfflineOpInvalid
	}
	return nil
}

// Enqueue persists a deferred offline operation idempotently without activating the target PlayerActor.
func (s *OfflineInboxService) Enqueue(ctx context.Context, op *OfflineOpRecord) (*OfflineOpRecord, bool, error) {
	if err := validateOfflineOp(op); err != nil {
		return nil, false, err
	}
	now := s.opts.Now()
	rec := op.Clone()
	rec.IdempotencyKey = strings.TrimSpace(rec.IdempotencyKey)
	rec.Status = OfflineStatusPending
	rec.ResultMsg = ""
	rec.ConsumedAt = nil
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	if rec.ExpireAt.IsZero() {
		rec.ExpireAt = now.Add(s.opts.PendingTTL)
	}
	return s.store.Enqueue(ctx, rec)
}

// CountPending returns the number of unconsumed offline operations awaiting the character's login.
func (s *OfflineInboxService) CountPending(ctx context.Context, charID identity.CharacterID) (int64, error) {
	if charID <= 0 {
		return 0, nil
	}
	return s.store.CountPending(ctx, charID)
}

// ConsumeForPlayer drains pending offline_inbox records strictly inside the owning PlayerActor.
// Crash-safety invariant: each mutation is persisted to Character (with idempotency keys in
// CharBag.seenGrantTx / CharWallet.seenTx) BEFORE marking the inbox record consumed. A crash
// between SaveDirty and MarkConsumed replays cleanly as an idempotent no-op on next login.
func (s *OfflineInboxService) ConsumeForPlayer(ctx context.Context, p *Player, mail *MailService) (OfflineConsumeReport, error) {
	var rep OfflineConsumeReport
	if p == nil || p.CharID() <= 0 {
		return rep, nil
	}
	charID := p.CharID()
	for range defaultOfflineMaxBatches {
		pending, err := s.store.ListPending(ctx, charID, s.opts.BatchLimit)
		if err != nil {
			return rep, err
		}
		if len(pending) == 0 {
			return rep, nil
		}
		for _, op := range pending {
			status, msg, shouldSave, applyErr := s.applyOfflineOp(ctx, p, mail, op)
			if applyErr != nil {
				return rep, applyErr
			}
			if shouldSave {
				if saveErr := p.Save(ctx, iface.SaveDirty); saveErr != nil {
					return rep, saveErr
				}
			}
			now := s.opts.Now()
			if _, markErr := s.store.MarkConsumed(ctx, charID, op.ID, status, msg, now, now.Add(s.opts.ConsumedTTL)); markErr != nil {
				return rep, markErr
			}
			switch status {
			case OfflineStatusApplied:
				rep.Applied++
			case OfflineStatusFallbackMail:
				rep.FallbackMail++
			case OfflineStatusFailed:
				rep.Failed++
			}
		}
		if len(pending) < s.opts.BatchLimit {
			return rep, nil
		}
	}
	return rep, nil
}

func (s *OfflineInboxService) applyOfflineOp(ctx context.Context, p *Player, mail *MailService, op *OfflineOpRecord) (OfflineOpStatus, string, bool, error) {
	bagMod := giface.GetMust[iface.IBag](p)
	walletMod := giface.GetMust[iface.IWallet](p)

	switch op.OpType {
	case OfflineOpGrantItem:
		if bagMod.HasGrantTx(op.IdempotencyKey) {
			return OfflineStatusApplied, "", false, nil
		}
		_, addErr := bagMod.AddItemIdempotent(op.IdempotencyKey, iface.BagItem{
			UID:        idgen.NextItemUID(),
			TemplateID: op.TemplateID,
			Count:      op.Count,
		})
		if addErr == nil {
			return OfflineStatusApplied, "", true, nil
		}
		if errors.Is(addErr, iface.ErrBagFull) {
			if mail == nil {
				return "", "", false, ErrMailServiceUnavailable
			}
			content := strings.TrimSpace(op.Reason)
			if content == "" {
				content = offlineGrantMailContentDef
			}
			if _, mailErr := mail.SendSystemMail(ctx, &MailRecord{
				ToUID:          uint64(p.CharID()),
				Title:          offlineGrantMailTitle,
				Content:        content,
				Items:          []MailAttachmentItem{{TemplateID: op.TemplateID, Count: op.Count}},
				IdempotencyKey: op.IdempotencyKey,
			}); mailErr != nil {
				return "", "", false, mailErr
			}
			bagMod.MarkGrantTx(op.IdempotencyKey)
			return OfflineStatusFallbackMail, offlineFallbackMailReason, true, nil
		}
		return OfflineStatusFailed, addErr.Error(), false, nil

	case OfflineOpRevokeItem:
		txKey := offlineRevokeTxPrefix + op.IdempotencyKey
		if bagMod.HasGrantTx(txKey) {
			return OfflineStatusApplied, "", false, nil
		}
		if _, remErr := bagMod.RemoveItem(identity.ItemUID(op.ItemUID), op.TemplateID, op.Count); remErr != nil {
			return OfflineStatusFailed, remErr.Error(), false, nil
		}
		bagMod.MarkGrantTx(txKey)
		return OfflineStatusApplied, "", true, nil

	case OfflineOpAdjustGold, OfflineOpAdjustGems:
		cur := iface.CurrencyGold
		if op.OpType == OfflineOpAdjustGems {
			cur = iface.CurrencyGems
		}
		var adjErr error
		if op.Delta > 0 {
			_, adjErr = walletMod.Credit(op.IdempotencyKey, cur, op.Delta)
		} else {
			_, adjErr = walletMod.Debit(op.IdempotencyKey, cur, -op.Delta)
		}
		if adjErr != nil {
			return OfflineStatusFailed, adjErr.Error(), false, nil
		}
		return OfflineStatusApplied, "", true, nil

	default:
		return OfflineStatusFailed, ErrOfflineOpInvalid.Error(), false, nil
	}
}
