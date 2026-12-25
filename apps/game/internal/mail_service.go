package internal

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/rpcx"
	"grain_game/apps/shared/wordfilter"
	"grain_game/proto/gen/ret"
)

const (
	defaultMailTTL           = 30 * 24 * time.Hour
	defaultMailboxCapacity   = 100
	defaultPlayerMailRateMax = 5
	defaultPlayerMailWindow  = time.Minute
	maxMailTitleRunes        = 64
	maxMailContentRunes      = 2000
	maxBatchGetMails         = 100
	defaultMailPageLimit     = 50
	defaultSystemSenderName  = "System"
	mailClaimTxPrefix        = "mail_claim:"
	mailGoldTxPrefix         = "mail_gold:"
	mailGemsTxPrefix         = "mail_gems:"
	mailGlobalIdemPrefix     = "global:"
	mailPlayerIdemPrefix     = "pm:"
	mailPlayerGoldTxPrefix   = "pm_gold:"
	mailRefundTxPrefix       = "refund:"
)

var (
	ErrMailNotFound             = errors.New("mail not found")
	ErrMailExpired              = errors.New("mail has expired")
	ErrMailAlreadyClaimed       = errors.New("mail attachments already claimed")
	ErrMailNoAttachments        = errors.New("mail has no attachments")
	ErrMailUnclaimedAttachments = errors.New("cannot delete mail with unclaimed attachments")
	ErrMailboxFull              = errors.New("recipient mailbox is full")
	ErrMailRateLimited          = errors.New("mail send rate limit exceeded")
	ErrMailInvalidInput         = errors.New("invalid mail parameters")
	ErrMailSelfSend             = errors.New("cannot send mail to self")
	ErrMailServiceUnavailable   = errors.New("mail service unavailable")
)

type MailAttachmentItem struct {
	TemplateID uint64 `bson:"tid" json:"tid"`
	Count      int32  `bson:"num" json:"num"`
}

// MailRecord 表示持久化在 MongoDB 中的正式邮件文档（支持多道具/金币/钻石附件、幂等键、30 天 TTL 与原子领取）。
type MailRecord struct {
	ID             uint64               `bson:"_id"`
	ToUID          uint64               `bson:"toUid"`
	FromUID        uint64               `bson:"fromUid"`
	FromName       string               `bson:"fromName"`
	TemplateID     uint64               `bson:"templateId,omitempty"`
	Title          string               `bson:"title"`
	Content        string               `bson:"content"`
	Items          []MailAttachmentItem `bson:"items,omitempty"`
	Gold           int64                `bson:"gold,omitempty"`
	Gems           int64                `bson:"gems,omitempty"`
	Params         map[string]string    `bson:"params,omitempty"`
	IdempotencyKey string               `bson:"idempotencyKey,omitempty"`
	IsSystem       bool                 `bson:"isSystem"`
	CreateTime     time.Time            `bson:"createTime"`
	ExpireAt       time.Time            `bson:"expireAt"`
	Read           bool                 `bson:"read"`
	ReadAt         *time.Time           `bson:"readAt,omitempty"`
	Claimed        bool                 `bson:"claimed"`
	ClaimedAt      *time.Time           `bson:"claimedAt,omitempty"`
	Deleted        bool                 `bson:"deleted"`
	DeletedAt      *time.Time           `bson:"deletedAt,omitempty"`
}

func (m *MailRecord) HasAttachments() bool {
	return len(m.Items) > 0 || m.Gold > 0 || m.Gems > 0
}

func (m *MailRecord) IsExpired(now time.Time) bool {
	return !m.ExpireAt.IsZero() && !now.Before(m.ExpireAt)
}

func (m *MailRecord) Clone() *MailRecord {
	if m == nil {
		return nil
	}
	cp := *m
	if len(m.Items) > 0 {
		cp.Items = append([]MailAttachmentItem(nil), m.Items...)
	}
	if len(m.Params) > 0 {
		cp.Params = make(map[string]string, len(m.Params))
		for k, v := range m.Params {
			cp.Params[k] = v
		}
	}
	if m.ReadAt != nil {
		t := *m.ReadAt
		cp.ReadAt = &t
	}
	if m.ClaimedAt != nil {
		t := *m.ClaimedAt
		cp.ClaimedAt = &t
	}
	if m.DeletedAt != nil {
		t := *m.DeletedAt
		cp.DeletedAt = &t
	}
	return &cp
}

type GlobalMailRecord struct {
	GlobalID       uint64               `bson:"_id"`
	TemplateID     uint64               `bson:"templateId,omitempty"`
	FromName       string               `bson:"fromName"`
	Title          string               `bson:"title"`
	Content        string               `bson:"content"`
	Items          []MailAttachmentItem `bson:"items,omitempty"`
	Gold           int64                `bson:"gold,omitempty"`
	Gems           int64                `bson:"gems,omitempty"`
	Params         map[string]string    `bson:"params,omitempty"`
	ServerID       string               `bson:"serverId,omitempty"`
	MinAccountTime *time.Time           `bson:"minAccountTime,omitempty"`
	MaxAccountTime *time.Time           `bson:"maxAccountTime,omitempty"`
	CreateTime     time.Time            `bson:"createTime"`
	ExpireAt       time.Time            `bson:"expireAt"`
}

type MailboxMeta struct {
	UID              uint64 `bson:"_id"`
	LastGlobalMailID uint64 `bson:"lastGlobalMailId"`
}

// MailStore abstracts mail persistence (MemoryMailStore for tests, MongoMailStore for production).
type MailStore interface {
	InsertMail(ctx context.Context, m *MailRecord) (*MailRecord, bool, error) // returns (record, created, err)
	ListActiveMails(ctx context.Context, toUID uint64, now time.Time) ([]*MailRecord, error)
	GetMail(ctx context.Context, toUID, mailID uint64) (*MailRecord, error)
	GetMailsByIDs(ctx context.Context, toUID uint64, mailIDs []uint64) ([]*MailRecord, error)
	MarkRead(ctx context.Context, toUID, mailID uint64, now time.Time) (*MailRecord, error)
	// Atomic compare-and-set claim: succeeds ONLY if owned, not deleted, not expired, and not yet claimed.
	ClaimAttachments(ctx context.Context, toUID, mailID uint64, now time.Time) (*MailRecord, error)
	SoftDeleteMail(ctx context.Context, toUID, mailID uint64, now time.Time) error
	PurgeExpired(ctx context.Context, toUID uint64, now time.Time) (int64, error)
	InsertGlobalMail(ctx context.Context, g *GlobalMailRecord) (*GlobalMailRecord, error)
	ListGlobalMailsAfter(ctx context.Context, afterGlobalID uint64, now time.Time) ([]*GlobalMailRecord, error)
	GetLastGlobalMailID(ctx context.Context, uid uint64) (uint64, error)
	SetLastGlobalMailID(ctx context.Context, uid, globalID uint64) error
	CountBadges(ctx context.Context, toUID uint64, now time.Time) (unread int32, unclaimed int32, err error)
}

// MailServiceOptions configures limits, push notifications, online presence filtering, and clocks for MailService.
type MailServiceOptions struct {
	MailboxCapacity   int
	DefaultTTL        time.Duration
	PlayerRateMax     int
	PlayerRateWin     time.Duration
	Now               func() time.Time
	OnNewMail         func(toUID uint64, notify *ret.NewMailNotify)
	IsRecipientOnline func(toUID uint64) bool
}

func (o MailServiceOptions) withDefaults() MailServiceOptions {
	if o.MailboxCapacity <= 0 {
		o.MailboxCapacity = defaultMailboxCapacity
	}
	if o.DefaultTTL <= 0 {
		o.DefaultTTL = defaultMailTTL
	}
	if o.PlayerRateMax <= 0 {
		o.PlayerRateMax = defaultPlayerMailRateMax
	}
	if o.PlayerRateWin <= 0 {
		o.PlayerRateWin = defaultPlayerMailWindow
	}
	if o.Now == nil {
		o.Now = func() time.Time { return time.Now().UTC() }
	}
	return o
}

// MailService implements production-grade personal & global mail, atomic attachment claiming,
// bag-capacity protection, safe deletion, mailbox cap eviction, and push notifications.
// Per-character rate limiting and attachment claiming run serially inside the owning PlayerActor
// (via IMails / IBag / IWallet), so MailService holds zero business mutexes.
type mailCall struct {
	uid        uint64
	senderName string
	serverID   string
	createdAt  time.Time
	bag        iface.IBag
	wallet     iface.IWallet
	mailMod    iface.IMails
	savePlayer func(ctx context.Context) error
}

type MailService struct {
	store MailStore
	opts  MailServiceOptions
	rpc   *rpcx.Dispatcher[mailCall]
}

func NewMailService(store MailStore, opts MailServiceOptions) *MailService {
	s := &MailService{
		store: store,
		opts:  opts.withDefaults(),
	}
	s.rpc = s.buildRPCDispatcher()
	return s
}

func validateMailText(title, content string) (string, string, error) {
	title = strings.TrimSpace(title)
	content = strings.TrimSpace(content)
	if n := utf8.RuneCountInString(title); n < 1 || n > maxMailTitleRunes {
		return "", "", ErrMailInvalidInput
	}
	if utf8.RuneCountInString(content) > maxMailContentRunes {
		return "", "", ErrMailInvalidInput
	}
	return title, content, nil
}

func (s *MailService) enforceMailboxCap(ctx context.Context, toUID uint64, isSystem bool, now time.Time) error {
	_, _ = s.store.PurgeExpired(ctx, toUID, now)
	list, err := s.store.ListActiveMails(ctx, toUID, now)
	if err != nil {
		return err
	}
	if len(list) < s.opts.MailboxCapacity {
		return nil
	}
	// Evict oldest read & safely deletable (no unclaimed attachments) mails first.
	for i := len(list) - 1; i >= 0 && len(list) >= s.opts.MailboxCapacity; i-- {
		m := list[i]
		if m.Read && (!m.HasAttachments() || m.Claimed) {
			if err := s.store.SoftDeleteMail(ctx, toUID, m.ID, now); err == nil {
				list = append(list[:i], list[i+1:]...)
			}
		}
	}
	if len(list) < s.opts.MailboxCapacity {
		return nil
	}
	if isSystem {
		// System/GM compensation mails are never dropped even if player's box is packed.
		return nil
	}
	return ErrMailboxFull
}

// SendSystemMail delivers a system/GM/auction/quest mail idempotently and pushes a NewMailNotify.
func (s *MailService) SendSystemMail(ctx context.Context, req *MailRecord) (*MailRecord, error) {
	if req == nil || req.ToUID == 0 || req.Gold < 0 || req.Gems < 0 {
		return nil, ErrMailInvalidInput
	}
	title, content, err := validateMailText(req.Title, req.Content)
	if err != nil {
		return nil, err
	}
	for _, it := range req.Items {
		if it.TemplateID == 0 || it.Count <= 0 {
			return nil, ErrMailInvalidInput
		}
	}
	now := s.opts.Now()
	if err := s.enforceMailboxCap(ctx, req.ToUID, true, now); err != nil {
		return nil, err
	}
	rec := req.Clone()
	rec.Title = title
	rec.Content = content
	rec.IsSystem = true
	if rec.FromName == "" {
		rec.FromName = defaultSystemSenderName
	}
	if rec.CreateTime.IsZero() {
		rec.CreateTime = now
	}
	if rec.ExpireAt.IsZero() {
		rec.ExpireAt = now.Add(s.opts.DefaultTTL)
	}
	saved, created, err := s.store.InsertMail(ctx, rec)
	if err != nil {
		return nil, err
	}
	if created {
		s.notifyNewMail(ctx, saved, now)
	}
	return saved, nil
}

// SendPlayerMail sends a rate-limited player-to-player mail (rate window owned lock-free by sender's IMails)
// with optional atomic gold transfer.
func (s *MailService) SendPlayerMail(ctx context.Context, fromUID uint64, fromName string, toUID uint64, title, content string, gold int64, requestID string, senderWallet iface.IWallet, senderMail iface.IMails) (*MailRecord, error) {
	if fromUID == 0 || toUID == 0 || gold < 0 {
		return nil, ErrMailInvalidInput
	}
	if fromUID == toUID {
		return nil, ErrMailSelfSend
	}
	cleanTitle, cleanContent, err := validateMailText(title, content)
	if err != nil {
		return nil, err
	}
	cleanTitle = wordfilter.Default().Mask(cleanTitle)
	cleanContent = wordfilter.Default().Mask(cleanContent)
	now := s.opts.Now()
	if senderMail != nil && !senderMail.CheckSendRate(now, s.opts.PlayerRateMax, s.opts.PlayerRateWin) {
		return nil, ErrMailRateLimited
	}
	if err := s.enforceMailboxCap(ctx, toUID, false, now); err != nil {
		return nil, err
	}
	idem := ""
	if strings.TrimSpace(requestID) != "" {
		idem = fmt.Sprintf("%s%d:%s", mailPlayerIdemPrefix, fromUID, strings.TrimSpace(requestID))
	}
	debited := false
	if gold > 0 {
		if senderWallet == nil {
			return nil, iface.ErrInsufficientFunds
		}
		txID := idem
		if txID == "" {
			txID = fmt.Sprintf("%s%d:%d:%d", mailPlayerGoldTxPrefix, fromUID, toUID, now.UnixNano())
		}
		if _, err := senderWallet.Debit(txID, iface.CurrencyGold, gold); err != nil {
			return nil, err
		}
		debited = true
	}
	saved, created, err := s.store.InsertMail(ctx, &MailRecord{
		ToUID:          toUID,
		FromUID:        fromUID,
		FromName:       fromName,
		Title:          cleanTitle,
		Content:        cleanContent,
		Gold:           gold,
		IdempotencyKey: idem,
		IsSystem:       false,
		CreateTime:     now,
		ExpireAt:       now.Add(s.opts.DefaultTTL),
	})
	if err != nil {
		if debited {
			_, _ = senderWallet.Credit(mailRefundTxPrefix+idem+fmt.Sprintf(":%d", now.UnixNano()), iface.CurrencyGold, gold)
		}
		return nil, err
	}
	if created {
		s.notifyNewMail(ctx, saved, now)
	}
	return saved, nil
}

// PublishGlobalMail records a server-wide broadcast mail lazily materialized on each player's login/list.
func (s *MailService) PublishGlobalMail(ctx context.Context, g *GlobalMailRecord) (*GlobalMailRecord, error) {
	if g == nil || g.Gold < 0 || g.Gems < 0 {
		return nil, ErrMailInvalidInput
	}
	title, content, err := validateMailText(g.Title, g.Content)
	if err != nil {
		return nil, err
	}
	now := s.opts.Now()
	cp := *g
	cp.Title = title
	cp.Content = content
	if cp.FromName == "" {
		cp.FromName = defaultSystemSenderName
	}
	if cp.CreateTime.IsZero() {
		cp.CreateTime = now
	}
	if cp.ExpireAt.IsZero() {
		cp.ExpireAt = now.Add(s.opts.DefaultTTL)
	}
	return s.store.InsertGlobalMail(ctx, &cp)
}

// SyncGlobalMails pulls all eligible broadcast mails newer than uid's watermark idempotently.
func (s *MailService) SyncGlobalMails(ctx context.Context, uid uint64, accountCreatedAt time.Time, serverID string) (int, error) {
	return s.syncGlobalMails(ctx, uid, accountCreatedAt, serverID, true)
}

func (s *MailService) syncGlobalMails(ctx context.Context, uid uint64, accountCreatedAt time.Time, serverID string, notify bool) (int, error) {
	now := s.opts.Now()
	lastID, err := s.store.GetLastGlobalMailID(ctx, uid)
	if err != nil {
		return 0, err
	}
	globals, err := s.store.ListGlobalMailsAfter(ctx, lastID, now)
	if err != nil {
		return 0, err
	}
	delivered := 0
	maxSeen := lastID
	var latestSaved *MailRecord
	for _, g := range globals {
		if g.GlobalID > maxSeen {
			maxSeen = g.GlobalID
		}
		if g.ServerID != "" && serverID != "" && g.ServerID != serverID {
			continue
		}
		if !accountCreatedAt.IsZero() {
			if g.MinAccountTime != nil && accountCreatedAt.Before(*g.MinAccountTime) {
				continue
			}
			if g.MaxAccountTime != nil && accountCreatedAt.After(*g.MaxAccountTime) {
				continue
			}
		}
		saved, created, err := s.store.InsertMail(ctx, &MailRecord{
			ToUID:          uid,
			FromName:       g.FromName,
			TemplateID:     g.TemplateID,
			Title:          g.Title,
			Content:        g.Content,
			Items:          g.Items,
			Gold:           g.Gold,
			Gems:           g.Gems,
			Params:         g.Params,
			IdempotencyKey: fmt.Sprintf("%s%d", mailGlobalIdemPrefix, g.GlobalID),
			IsSystem:       true,
			CreateTime:     g.CreateTime,
			ExpireAt:       g.ExpireAt,
		})
		if err != nil {
			return delivered, err
		}
		if created {
			delivered++
			latestSaved = saved
		}
	}
	if maxSeen > lastID {
		_ = s.store.SetLastGlobalMailID(ctx, uid, maxSeen)
	}
	if notify && latestSaved != nil {
		s.notifyNewMail(ctx, latestSaved, now)
	}
	return delivered, nil
}

// AdvanceGlobalMailWatermark advances uid's lastGlobalMailId watermark to the highest active global mail ID
// applicable to targetServerID so a character transferred into targetServerID cannot retroactively claim
// historical broadcast compensation mails issued on the target server.
func (s *MailService) AdvanceGlobalMailWatermark(ctx context.Context, uid uint64, targetServerID string) (uint64, error) {
	if uid == 0 {
		return 0, nil
	}
	now := s.opts.Now()
	lastID, err := s.store.GetLastGlobalMailID(ctx, uid)
	if err != nil {
		return 0, err
	}
	globals, err := s.store.ListGlobalMailsAfter(ctx, lastID, now)
	if err != nil {
		return lastID, err
	}
	maxID := lastID
	for _, g := range globals {
		if g.ServerID != "" && targetServerID != "" && g.ServerID != targetServerID {
			continue
		}
		if g.GlobalID > maxID {
			maxID = g.GlobalID
		}
	}
	if maxID > lastID {
		if err := s.store.SetLastGlobalMailID(ctx, uid, maxID); err != nil {
			return lastID, err
		}
	}
	return maxID, nil
}

func (s *MailService) ListHeaders(ctx context.Context, uid uint64, offset, limit int, accountCreatedAt time.Time, serverID string) (*ret.ListMailHeaders_Reply, error) {
	_, _ = s.syncGlobalMails(ctx, uid, accountCreatedAt, serverID, false)
	now := s.opts.Now()
	all, err := s.store.ListActiveMails(ctx, uid, now)
	if err != nil {
		return nil, err
	}
	var unread, unclaimed int32
	for _, m := range all {
		if !m.Read {
			unread++
		}
		if m.HasAttachments() && !m.Claimed {
			unclaimed++
		}
	}
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 || limit > maxBatchGetMails {
		limit = defaultMailPageLimit
	}
	start := min(offset, len(all))
	end := min(start+limit, len(all))
	headers := make([]*ret.MailHeader, 0, end-start)
	for _, m := range all[start:end] {
		headers = append(headers, toMailHeader(m))
	}
	return &ret.ListMailHeaders_Reply{
		Headers:        headers,
		Total:          int32(len(all)),
		UnreadCount:    unread,
		UnclaimedCount: unclaimed,
	}, nil
}

func (s *MailService) ReadMail(ctx context.Context, uid, mailID uint64) (*ret.MailDetail, error) {
	now := s.opts.Now()
	m, err := s.store.MarkRead(ctx, uid, mailID, now)
	if err != nil {
		return nil, err
	}
	return toMailDetail(m), nil
}

// ClaimMail verifies bag capacity, persists Character grants idempotently FIRST (via savePlayer
// when provided), and then atomically marks attachments claimed in MailStore. This two-phase order
// eliminates reward loss on hard crashes between MailStore and Character persistence, while
// CharBag.seenGrantTx and CharWallet.seenTx prevent any duplicate grant on crash-recovery replay.
func (s *MailService) ClaimMail(ctx context.Context, uid, mailID uint64, bag iface.IBag, wallet iface.IWallet, savePlayer func(ctx context.Context) error) (*ret.ClaimMail_Reply, error) {
	now := s.opts.Now()
	preview, err := s.store.GetMail(ctx, uid, mailID)
	if err != nil {
		return nil, err
	}
	if preview.IsExpired(now) {
		return nil, ErrMailExpired
	}
	if !preview.HasAttachments() {
		return nil, ErrMailNoAttachments
	}
	if preview.Claimed {
		return nil, ErrMailAlreadyClaimed
	}
	claimTxKey := fmt.Sprintf("%s%d", mailClaimTxPrefix, preview.ID)
	itemsAlreadyGranted := bag != nil && bag.HasGrantTx(claimTxKey)

	// Pre-check exact sub-bag & stacking capacity BEFORE mutating state so bag-full never loses attachments!
	// Skip capacity check when replaying after a crash where items were already durably granted.
	var grantBatch []iface.BagItem
	if len(preview.Items) > 0 && !itemsAlreadyGranted {
		if bag == nil {
			return nil, ErrMailInvalidInput
		}
		grantBatch = make([]iface.BagItem, 0, len(preview.Items))
		for _, it := range preview.Items {
			grantBatch = append(grantBatch, iface.BagItem{
				TemplateID: it.TemplateID,
				Count:      it.Count,
			})
		}
		if err := bag.CanAddBatch(grantBatch); err != nil {
			return nil, err
		}
	}

	if wallet != nil {
		if preview.Gold > 0 {
			if _, err := wallet.Credit(fmt.Sprintf("%s%d", mailGoldTxPrefix, preview.ID), iface.CurrencyGold, preview.Gold); err != nil {
				return nil, err
			}
		}
		if preview.Gems > 0 {
			if _, err := wallet.Credit(fmt.Sprintf("%s%d", mailGemsTxPrefix, preview.ID), iface.CurrencyGems, preview.Gems); err != nil {
				return nil, err
			}
		}
	}
	if len(grantBatch) > 0 && bag != nil && !itemsAlreadyGranted {
		if _, err := bag.AddItemsBatch(grantBatch); err != nil {
			return nil, err
		}
		bag.MarkGrantTx(claimTxKey)
	}
	if savePlayer != nil {
		if err := savePlayer(ctx); err != nil {
			return nil, err
		}
	}

	claimed, err := s.store.ClaimAttachments(ctx, uid, mailID, now)
	if err != nil {
		return nil, err
	}
	outItems := make([]*ret.Item, 0, len(claimed.Items))
	for _, it := range claimed.Items {
		outItems = append(outItems, &ret.Item{Tid: int32(it.TemplateID), Num: int64(it.Count)})
	}
	return &ret.ClaimMail_Reply{
		MailId: claimed.ID,
		Items:  outItems,
		Gold:   claimed.Gold,
		Gems:   claimed.Gems,
	}, nil
}

// ClaimAllMails batch-claims all eligible unclaimed mails, skipping mails that don't fit in bag without losing them.
func (s *MailService) ClaimAllMails(ctx context.Context, uid uint64, bag iface.IBag, wallet iface.IWallet, savePlayer func(ctx context.Context) error) (*ret.ClaimAllMails_Reply, error) {
	now := s.opts.Now()
	all, err := s.store.ListActiveMails(ctx, uid, now)
	if err != nil {
		return nil, err
	}
	// Claim oldest first so soonest-expiring mails are prioritized.
	rep := &ret.ClaimAllMails_Reply{}
	for i := len(all) - 1; i >= 0; i-- {
		m := all[i]
		if !m.HasAttachments() || m.Claimed {
			continue
		}
		one, err := s.ClaimMail(ctx, uid, m.ID, bag, wallet, savePlayer)
		if err != nil {
			if errors.Is(err, iface.ErrBagFull) {
				rep.SkippedMailIds = append(rep.SkippedMailIds, m.ID)
				continue
			}
			if errors.Is(err, ErrMailAlreadyClaimed) || errors.Is(err, ErrMailExpired) {
				continue
			}
			return rep, err
		}
		rep.ClaimedMailIds = append(rep.ClaimedMailIds, one.MailId)
		rep.TotalItems = append(rep.TotalItems, one.Items...)
		rep.TotalGold += one.Gold
		rep.TotalGems += one.Gems
	}
	return rep, nil
}

// DeleteMail deletes a single mail, refusing to delete non-expired mails that have unclaimed attachments.
func (s *MailService) DeleteMail(ctx context.Context, uid, mailID uint64) error {
	now := s.opts.Now()
	m, err := s.store.GetMail(ctx, uid, mailID)
	if err != nil {
		return err
	}
	if !m.IsExpired(now) && m.HasAttachments() && !m.Claimed {
		return ErrMailUnclaimedAttachments
	}
	return s.store.SoftDeleteMail(ctx, uid, mailID, now)
}

// DeleteReadMails removes all read mails that have no unclaimed attachments (or are expired).
func (s *MailService) DeleteReadMails(ctx context.Context, uid uint64) ([]uint64, error) {
	now := s.opts.Now()
	all, err := s.store.ListActiveMails(ctx, uid, now)
	if err != nil {
		return nil, err
	}
	var deleted []uint64
	for _, m := range all {
		if m.Read && (!m.HasAttachments() || m.Claimed) {
			if err := s.store.SoftDeleteMail(ctx, uid, m.ID, now); err == nil {
				deleted = append(deleted, m.ID)
			}
		}
	}
	return deleted, nil
}

// GetMails implements legacy/batch GetMails (Rpc_GetMails = 10002), scoped strictly to uid.
func (s *MailService) GetMails(ctx context.Context, uid uint64, ids []uint64) ([]*ret.GetMails_Mail, error) {
	if len(ids) > maxBatchGetMails {
		ids = ids[:maxBatchGetMails]
	}
	records, err := s.store.GetMailsByIDs(ctx, uid, ids)
	if err != nil {
		return nil, err
	}
	out := make([]*ret.GetMails_Mail, 0, len(records))
	for _, m := range records {
		rewards := make([]*ret.Item, 0, len(m.Items))
		for _, it := range m.Items {
			rewards = append(rewards, &ret.Item{Tid: int32(it.TemplateID), Num: int64(it.Count)})
		}
		out = append(out, &ret.GetMails_Mail{
			Uid:         m.ID,
			Tid:         m.TemplateID,
			ToUid:       m.ToUID,
			FromUid:     m.FromUID,
			FromName:    m.FromName,
			Title:       m.Title,
			Content:     m.Content,
			Rewards:     rewards,
			Params:      m.Params,
			CreateTime:  m.CreateTime.Unix(),
			ReadTime:    m.Read,
			GetTime:     m.Claimed,
			DeletedTime: m.Deleted,
		})
	}
	return out, nil
}

func (s *MailService) notifyNewMail(ctx context.Context, m *MailRecord, now time.Time) {
	if s.opts.OnNewMail == nil {
		return
	}
	if s.opts.IsRecipientOnline != nil && !s.opts.IsRecipientOnline(m.ToUID) {
		return
	}
	unread, unclaimed, err := s.store.CountBadges(ctx, m.ToUID, now)
	if err != nil {
		return
	}
	s.opts.OnNewMail(m.ToUID, &ret.NewMailNotify{
		Header:         toMailHeader(m),
		UnreadCount:    unread,
		UnclaimedCount: unclaimed,
	})
}

func toMailHeader(m *MailRecord) *ret.MailHeader {
	return &ret.MailHeader{
		MailId:         m.ID,
		TemplateId:     m.TemplateID,
		FromUid:        m.FromUID,
		FromName:       m.FromName,
		Title:          m.Title,
		CreateTime:     m.CreateTime.Unix(),
		ExpireTime:     m.ExpireAt.Unix(),
		Read:           m.Read,
		Claimed:        m.Claimed,
		HasAttachments: m.HasAttachments(),
		Gold:           m.Gold,
		Gems:           m.Gems,
		IsSystem:       m.IsSystem,
	}
}

func toMailDetail(m *MailRecord) *ret.MailDetail {
	items := make([]*ret.Item, 0, len(m.Items))
	for _, it := range m.Items {
		items = append(items, &ret.Item{Tid: int32(it.TemplateID), Num: int64(it.Count)})
	}
	return &ret.MailDetail{
		Header:  toMailHeader(m),
		Content: m.Content,
		Items:   items,
		Params:  m.Params,
	}
}

func wrapMailErr(err error) error {
	if err == nil {
		return nil
	}
	code, msg := mapMailError(err)
	return rpcx.NewError(code, msg)
}

type mailServiceRPC struct{ s *MailService }

var _ rpcx.MailServiceServer[mailCall] = mailServiceRPC{}

func (m mailServiceRPC) GetMails(ctx context.Context, c mailCall, req *ret.GetMails_Request) (*ret.GetMails_Reply, error) {
	mails, err := m.s.GetMails(ctx, c.uid, req.Uids)
	if err != nil {
		return nil, wrapMailErr(err)
	}
	return &ret.GetMails_Reply{Mails: mails}, nil
}

func (m mailServiceRPC) ListMailHeaders(ctx context.Context, c mailCall, req *ret.ListMailHeaders_Request) (*ret.ListMailHeaders_Reply, error) {
	out, err := m.s.ListHeaders(ctx, c.uid, int(req.Offset), int(req.Limit), c.createdAt, c.serverID)
	if err != nil {
		return nil, wrapMailErr(err)
	}
	return out, nil
}

func (m mailServiceRPC) ReadMail(ctx context.Context, c mailCall, req *ret.ReadMail_Request) (*ret.ReadMail_Reply, error) {
	if req.MailId == 0 {
		return nil, rpcx.BadRequest("mail_id required")
	}
	detail, err := m.s.ReadMail(ctx, c.uid, req.MailId)
	if err != nil {
		return nil, wrapMailErr(err)
	}
	return &ret.ReadMail_Reply{Mail: detail}, nil
}

func (m mailServiceRPC) ClaimMail(ctx context.Context, c mailCall, req *ret.ClaimMail_Request) (*ret.ClaimMail_Reply, error) {
	if req.MailId == 0 {
		return nil, rpcx.BadRequest("mail_id required")
	}
	out, err := m.s.ClaimMail(ctx, c.uid, req.MailId, c.bag, c.wallet, c.savePlayer)
	if err != nil {
		return nil, wrapMailErr(err)
	}
	return out, nil
}

func (m mailServiceRPC) ClaimAllMails(ctx context.Context, c mailCall, _ *ret.ClaimAllMails_Request) (*ret.ClaimAllMails_Reply, error) {
	out, err := m.s.ClaimAllMails(ctx, c.uid, c.bag, c.wallet, c.savePlayer)
	if err != nil {
		return nil, wrapMailErr(err)
	}
	return out, nil
}

func (m mailServiceRPC) DeleteMail(ctx context.Context, c mailCall, req *ret.DeleteMail_Request) (*ret.DeleteMail_Reply, error) {
	if req.MailId == 0 {
		return nil, rpcx.BadRequest("mail_id required")
	}
	if err := m.s.DeleteMail(ctx, c.uid, req.MailId); err != nil {
		return nil, wrapMailErr(err)
	}
	return &ret.DeleteMail_Reply{MailId: req.MailId}, nil
}

func (m mailServiceRPC) DeleteReadMails(ctx context.Context, c mailCall, _ *ret.DeleteReadMails_Request) (*ret.DeleteReadMails_Reply, error) {
	ids, err := m.s.DeleteReadMails(ctx, c.uid)
	if err != nil {
		return nil, wrapMailErr(err)
	}
	return &ret.DeleteReadMails_Reply{DeletedMailIds: ids}, nil
}

func (m mailServiceRPC) SendPlayerMail(ctx context.Context, c mailCall, req *ret.SendPlayerMail_Request) (*ret.SendPlayerMail_Reply, error) {
	saved, err := m.s.SendPlayerMail(ctx, c.uid, c.senderName, req.ToUid, req.Title, req.Content, req.Gold, req.RequestId, c.wallet, c.mailMod)
	if err != nil {
		return nil, wrapMailErr(err)
	}
	var id uint64
	if saved != nil {
		id = saved.ID
	}
	return &ret.SendPlayerMail_Reply{MailId: id}, nil
}

type playerMailRPC struct {
	s *MailService
	p iface.IPlayer
}

var _ rpcx.MailServiceServer[*iface.ClientCall] = playerMailRPC{}

func (pm playerMailRPC) call(call *iface.ClientCall) mailCall {
	serverID := pm.p.ServerID()
	if call != nil && call.ServerID != "" {
		serverID = call.ServerID
	}
	return mailCall{
		uid:        uint64(pm.p.CharID()),
		senderName: giface.GetMust[iface.IBase](pm.p).GetName(),
		serverID:   serverID,
		createdAt:  pm.p.CreatedAt(),
		bag:        giface.GetMust[iface.IBag](pm.p),
		wallet:     giface.GetMust[iface.IWallet](pm.p),
		mailMod:    giface.GetMust[iface.IMails](pm.p),
		savePlayer: func(ctx context.Context) error {
			return pm.p.Save(ctx, iface.SaveDirty)
		},
	}
}

func (pm playerMailRPC) GetMails(ctx context.Context, c *iface.ClientCall, req *ret.GetMails_Request) (*ret.GetMails_Reply, error) {
	return mailServiceRPC{pm.s}.GetMails(ctx, pm.call(c), req)
}
func (pm playerMailRPC) ListMailHeaders(ctx context.Context, c *iface.ClientCall, req *ret.ListMailHeaders_Request) (*ret.ListMailHeaders_Reply, error) {
	return mailServiceRPC{pm.s}.ListMailHeaders(ctx, pm.call(c), req)
}
func (pm playerMailRPC) ReadMail(ctx context.Context, c *iface.ClientCall, req *ret.ReadMail_Request) (*ret.ReadMail_Reply, error) {
	return mailServiceRPC{pm.s}.ReadMail(ctx, pm.call(c), req)
}
func (pm playerMailRPC) ClaimMail(ctx context.Context, c *iface.ClientCall, req *ret.ClaimMail_Request) (*ret.ClaimMail_Reply, error) {
	return mailServiceRPC{pm.s}.ClaimMail(ctx, pm.call(c), req)
}
func (pm playerMailRPC) ClaimAllMails(ctx context.Context, c *iface.ClientCall, req *ret.ClaimAllMails_Request) (*ret.ClaimAllMails_Reply, error) {
	return mailServiceRPC{pm.s}.ClaimAllMails(ctx, pm.call(c), req)
}
func (pm playerMailRPC) DeleteMail(ctx context.Context, c *iface.ClientCall, req *ret.DeleteMail_Request) (*ret.DeleteMail_Reply, error) {
	return mailServiceRPC{pm.s}.DeleteMail(ctx, pm.call(c), req)
}
func (pm playerMailRPC) DeleteReadMails(ctx context.Context, c *iface.ClientCall, req *ret.DeleteReadMails_Request) (*ret.DeleteReadMails_Reply, error) {
	return mailServiceRPC{pm.s}.DeleteReadMails(ctx, pm.call(c), req)
}
func (pm playerMailRPC) SendPlayerMail(ctx context.Context, c *iface.ClientCall, req *ret.SendPlayerMail_Request) (*ret.SendPlayerMail_Reply, error) {
	return mailServiceRPC{pm.s}.SendPlayerMail(ctx, pm.call(c), req)
}

func (s *MailService) buildRPCDispatcher() *rpcx.Dispatcher[mailCall] {
	d := rpcx.NewDispatcher[mailCall]()
	rpcx.BindMailService(d, mailServiceRPC{s: s})
	return d
}

// RegisterPlayerRPCs binds all 8 external Mail RPCs onto a PlayerActor's ClientDispatcher.
func (s *MailService) RegisterPlayerRPCs(p iface.IPlayer) {
	if s == nil || p == nil {
		return
	}
	d := p.ClientDispatcher()
	if d.Has(ret.Rpc_ListMailHeaders) {
		return
	}
	rpcx.BindMailService(d, playerMailRPC{s: s, p: p})
}

// HandleMailRPC dispatches all external mail RPCs cleanly through MailService's typed rpcx.Dispatcher.
func (s *MailService) HandleMailRPC(ctx context.Context, uid uint64, senderName string, serverID string, bag iface.IBag, wallet iface.IWallet, mailMod iface.IMails, r *ret.ReqPack) *ret.ReplyPack {
	return s.rpc.Dispatch(ctx, mailCall{
		uid:        uid,
		senderName: senderName,
		serverID:   serverID,
		bag:        bag,
		wallet:     wallet,
		mailMod:    mailMod,
	}, r)
}

func mapMailError(err error) (int32, string) {
	switch {
	case errors.Is(err, ErrMailInvalidInput), errors.Is(err, ErrMailSelfSend), errors.Is(err, ErrMailNoAttachments):
		return 400, err.Error()
	case errors.Is(err, ErrMailNotFound):
		return 404, err.Error()
	case errors.Is(err, ErrMailAlreadyClaimed), errors.Is(err, ErrMailUnclaimedAttachments), errors.Is(err, ErrMailExpired), errors.Is(err, ErrMailboxFull), errors.Is(err, iface.ErrBagFull), errors.Is(err, iface.ErrInsufficientFunds):
		return 409, err.Error()
	case errors.Is(err, ErrMailRateLimited):
		return 429, err.Error()
	default:
		return 503, "mail service unavailable"
	}
}
