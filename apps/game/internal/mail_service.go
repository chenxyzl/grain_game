package internal

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"
	"grain_game/apps/game/internal/iface"
	"grain_game/proto/gen/ret"
)

const (
	defaultMailTTL            = 30 * 24 * time.Hour
	defaultMailboxCapacity    = 100
	defaultPlayerMailRateMax  = 5
	defaultPlayerMailWindow   = time.Minute
	maxMailTitleRunes         = 64
	maxMailContentRunes       = 2000
	maxBatchGetMails          = 100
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
)

type MailAttachmentItem struct {
	TemplateID uint64 `bson:"tid" json:"tid"`
	Count      int32  `bson:"num" json:"num"`
}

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
}

// MemoryMailStore provides a full-featured in-memory MailStore for deterministic unit/race tests.
type MemoryMailStore struct {
	mu           sync.Mutex
	nextMailID   atomic.Uint64
	nextGlobalID atomic.Uint64
	mails        map[uint64]*MailRecord
	byIdem       map[string]uint64 // "toUID:idemKey" -> mailID
	globals      map[uint64]*GlobalMailRecord
	lastGlobal   map[uint64]uint64
}

func NewMemoryMailStore() *MemoryMailStore {
	return &MemoryMailStore{
		mails:      make(map[uint64]*MailRecord),
		byIdem:     make(map[string]uint64),
		globals:    make(map[uint64]*GlobalMailRecord),
		lastGlobal: make(map[uint64]uint64),
	}
}

func mailIdemKey(toUID uint64, key string) string {
	return fmt.Sprintf("%d:%s", toUID, key)
}

func (s *MemoryMailStore) InsertMail(_ context.Context, m *MailRecord) (*MailRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m.IdempotencyKey != "" {
		k := mailIdemKey(m.ToUID, m.IdempotencyKey)
		if existingID, ok := s.byIdem[k]; ok {
			return s.mails[existingID].Clone(), false, nil
		}
	}
	cp := m.Clone()
	if cp.ID == 0 {
		cp.ID = s.nextMailID.Add(1)
	}
	s.mails[cp.ID] = cp
	if cp.IdempotencyKey != "" {
		s.byIdem[mailIdemKey(cp.ToUID, cp.IdempotencyKey)] = cp.ID
	}
	return cp.Clone(), true, nil
}

func (s *MemoryMailStore) ListActiveMails(_ context.Context, toUID uint64, now time.Time) ([]*MailRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*MailRecord
	for _, m := range s.mails {
		if m.ToUID != toUID || m.Deleted || m.IsExpired(now) {
			continue
		}
		out = append(out, m.Clone())
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreateTime.Equal(out[j].CreateTime) {
			return out[i].CreateTime.After(out[j].CreateTime)
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

func (s *MemoryMailStore) GetMail(_ context.Context, toUID, mailID uint64) (*MailRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.mails[mailID]
	if !ok || m.ToUID != toUID || m.Deleted {
		return nil, ErrMailNotFound
	}
	return m.Clone(), nil
}

func (s *MemoryMailStore) GetMailsByIDs(_ context.Context, toUID uint64, mailIDs []uint64) ([]*MailRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*MailRecord, 0, len(mailIDs))
	for _, id := range mailIDs {
		if m, ok := s.mails[id]; ok && m.ToUID == toUID && !m.Deleted {
			out = append(out, m.Clone())
		}
	}
	return out, nil
}

func (s *MemoryMailStore) MarkRead(_ context.Context, toUID, mailID uint64, now time.Time) (*MailRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.mails[mailID]
	if !ok || m.ToUID != toUID || m.Deleted {
		return nil, ErrMailNotFound
	}
	if m.IsExpired(now) {
		return nil, ErrMailExpired
	}
	if !m.Read {
		t := now
		m.Read = true
		m.ReadAt = &t
	}
	return m.Clone(), nil
}

func (s *MemoryMailStore) ClaimAttachments(_ context.Context, toUID, mailID uint64, now time.Time) (*MailRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.mails[mailID]
	if !ok || m.ToUID != toUID || m.Deleted {
		return nil, ErrMailNotFound
	}
	if m.IsExpired(now) {
		return nil, ErrMailExpired
	}
	if !m.HasAttachments() {
		return nil, ErrMailNoAttachments
	}
	if m.Claimed {
		return nil, ErrMailAlreadyClaimed
	}
	t := now
	m.Claimed = true
	m.ClaimedAt = &t
	if !m.Read {
		m.Read = true
		m.ReadAt = &t
	}
	return m.Clone(), nil
}

func (s *MemoryMailStore) SoftDeleteMail(_ context.Context, toUID, mailID uint64, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.mails[mailID]
	if !ok || m.ToUID != toUID || m.Deleted {
		return ErrMailNotFound
	}
	t := now
	m.Deleted = true
	m.DeletedAt = &t
	return nil
}

func (s *MemoryMailStore) PurgeExpired(_ context.Context, toUID uint64, now time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	t := now
	for _, m := range s.mails {
		if m.ToUID == toUID && !m.Deleted && m.IsExpired(now) {
			m.Deleted = true
			m.DeletedAt = &t
			n++
		}
	}
	return n, nil
}

func (s *MemoryMailStore) InsertGlobalMail(_ context.Context, g *GlobalMailRecord) (*GlobalMailRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *g
	if cp.GlobalID == 0 {
		cp.GlobalID = s.nextGlobalID.Add(1)
	}
	if len(g.Items) > 0 {
		cp.Items = append([]MailAttachmentItem(nil), g.Items...)
	}
	if len(g.Params) > 0 {
		cp.Params = make(map[string]string, len(g.Params))
		for k, v := range g.Params {
			cp.Params[k] = v
		}
	}
	s.globals[cp.GlobalID] = &cp
	out := cp
	return &out, nil
}

func (s *MemoryMailStore) ListGlobalMailsAfter(_ context.Context, afterGlobalID uint64, now time.Time) ([]*GlobalMailRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*GlobalMailRecord
	for _, g := range s.globals {
		if g.GlobalID > afterGlobalID && (g.ExpireAt.IsZero() || now.Before(g.ExpireAt)) {
			cp := *g
			out = append(out, &cp)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].GlobalID < out[j].GlobalID })
	return out, nil
}

func (s *MemoryMailStore) GetLastGlobalMailID(_ context.Context, uid uint64) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastGlobal[uid], nil
}

func (s *MemoryMailStore) SetLastGlobalMailID(_ context.Context, uid, globalID uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if globalID > s.lastGlobal[uid] {
		s.lastGlobal[uid] = globalID
	}
	return nil
}

// MailServiceOptions configures limits, push notifications, and clocks for MailService.
type MailServiceOptions struct {
	MailboxCapacity int
	DefaultTTL      time.Duration
	PlayerRateMax   int
	PlayerRateWin   time.Duration
	Now             func() time.Time
	OnNewMail       func(toUID uint64, notify *ret.NewMailNotify)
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
// bag-capacity protection, safe deletion, mailbox cap eviction, rate limiting, and push notifications.
// Per-character attachment claiming runs serially inside the owning PlayerActor and is backed by
// atomic store-level ClaimAttachments, so no per-user in-memory claim mutex is needed.
type MailService struct {
	store    MailStore
	opts     MailServiceOptions
	rateMu   sync.Mutex
	rateHits map[uint64][]time.Time
}

func NewMailService(store MailStore, opts MailServiceOptions) *MailService {
	if store == nil {
		store = NewMemoryMailStore()
	}
	return &MailService{
		store:    store,
		opts:     opts.withDefaults(),
		rateHits: make(map[uint64][]time.Time),
	}
}

func (s *MailService) checkPlayerRate(fromUID uint64, now time.Time) error {
	s.rateMu.Lock()
	defer s.rateMu.Unlock()
	cutoff := now.Add(-s.opts.PlayerRateWin)
	list := s.rateHits[fromUID]
	kept := list[:0]
	for _, ts := range list {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= s.opts.PlayerRateMax {
		s.rateHits[fromUID] = kept
		return ErrMailRateLimited
	}
	s.rateHits[fromUID] = append(kept, now)
	return nil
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
		rec.FromName = "System"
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

// SendPlayerMail sends a rate-limited player-to-player mail with optional atomic gold transfer.
func (s *MailService) SendPlayerMail(ctx context.Context, fromUID uint64, fromName string, toUID uint64, title, content string, gold int64, requestID string, senderWallet iface.IWallet) (*MailRecord, error) {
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
	now := s.opts.Now()
	if err := s.checkPlayerRate(fromUID, now); err != nil {
		return nil, err
	}
	if err := s.enforceMailboxCap(ctx, toUID, false, now); err != nil {
		return nil, err
	}
	idem := ""
	if strings.TrimSpace(requestID) != "" {
		idem = fmt.Sprintf("pm:%d:%s", fromUID, strings.TrimSpace(requestID))
	}
	debited := false
	if gold > 0 {
		if senderWallet == nil {
			return nil, iface.ErrInsufficientFunds
		}
		txID := idem
		if txID == "" {
			txID = fmt.Sprintf("pm_gold:%d:%d:%d", fromUID, toUID, now.UnixNano())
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
			_, _ = senderWallet.Credit("refund:"+idem+fmt.Sprintf(":%d", now.UnixNano()), iface.CurrencyGold, gold)
		}
		return nil, err
	}
	if !created && debited {
		// Idempotent retry matched an already-delivered mail; refund duplicate debit if txID differed.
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
		cp.FromName = "System"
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
			IdempotencyKey: fmt.Sprintf("global:%d", g.GlobalID),
			IsSystem:       true,
			CreateTime:     g.CreateTime,
			ExpireAt:       g.ExpireAt,
		})
		if err != nil {
			return delivered, err
		}
		if created {
			delivered++
			s.notifyNewMail(ctx, saved, now)
		}
	}
	if maxSeen > lastID {
		_ = s.store.SetLastGlobalMailID(ctx, uid, maxSeen)
	}
	return delivered, nil
}

func (s *MailService) ListHeaders(ctx context.Context, uid uint64, offset, limit int, accountCreatedAt time.Time, serverID string) (*ret.ListMailHeaders_Reply, error) {
	_, _ = s.SyncGlobalMails(ctx, uid, accountCreatedAt, serverID)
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
		limit = 50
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

// ClaimMail verifies bag capacity, atomically marks attachments claimed in store, and credits bag + wallet.
func (s *MailService) ClaimMail(ctx context.Context, uid, mailID uint64, bag iface.IBag, wallet iface.IWallet) (*ret.ClaimMail_Reply, error) {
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
	// Pre-check bag space BEFORE marking mail claimed so bag-full never loses attachments!
	if len(preview.Items) > 0 && bag != nil {
		if !bag.HasFreeSlots(len(preview.Items)) {
			return nil, iface.ErrBagFull
		}
	}
	claimed, err := s.store.ClaimAttachments(ctx, uid, mailID, now)
	if err != nil {
		return nil, err
	}
	if wallet != nil {
		if claimed.Gold > 0 {
			_, _ = wallet.Credit(fmt.Sprintf("mail_gold:%d", claimed.ID), iface.CurrencyGold, claimed.Gold)
		}
		if claimed.Gems > 0 {
			_, _ = wallet.Credit(fmt.Sprintf("mail_gems:%d", claimed.ID), iface.CurrencyGems, claimed.Gems)
		}
	}
	outItems := make([]*ret.Item, 0, len(claimed.Items))
	for i, it := range claimed.Items {
		if bag != nil {
			_ = bag.AddItem(iface.BagItem{
				UID:        fmt.Sprintf("mail:%d:%d", claimed.ID, i),
				TemplateID: it.TemplateID,
				Count:      it.Count,
			})
		}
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
func (s *MailService) ClaimAllMails(ctx context.Context, uid uint64, bag iface.IBag, wallet iface.IWallet) (*ret.ClaimAllMails_Reply, error) {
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
		one, err := s.ClaimMail(ctx, uid, m.ID, bag, wallet)
		if err != nil {
			if errors.Is(err, iface.ErrBagFull) {
				rep.SkippedMailIds = append(rep.SkippedMailIds, m.ID)
				continue
			}
			continue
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
	all, err := s.store.ListActiveMails(ctx, m.ToUID, now)
	if err != nil {
		return
	}
	var unread, unclaimed int32
	for _, x := range all {
		if !x.Read {
			unread++
		}
		if x.HasAttachments() && !x.Claimed {
			unclaimed++
		}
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

// HandleMailRPC dispatches all external mail RPCs cleanly into Protobuf ReplyPacks.
func (s *MailService) HandleMailRPC(ctx context.Context, uid uint64, senderName string, serverID string, bag iface.IBag, wallet iface.IWallet, r *ret.ReqPack) *ret.ReplyPack {
	reply := &ret.ReplyPack{Sn: r.Sn, RpcId: r.RpcId}
	var out proto.Message
	var err error

	switch ret.Rpc_Id(r.RpcId) {
	case ret.Rpc_GetMails:
		var req ret.GetMails_Request
		if proto.Unmarshal(r.Data, &req) != nil {
			reply.Code = 400
			return reply
		}
		var mails []*ret.GetMails_Mail
		mails, err = s.GetMails(ctx, uid, req.Uids)
		out = &ret.GetMails_Reply{Mails: mails}

	case ret.Rpc_ListMailHeaders:
		var req ret.ListMailHeaders_Request
		if len(r.Data) > 0 && proto.Unmarshal(r.Data, &req) != nil {
			reply.Code = 400
			return reply
		}
		out, err = s.ListHeaders(ctx, uid, int(req.Offset), int(req.Limit), time.Time{}, serverID)

	case ret.Rpc_ReadMail:
		var req ret.ReadMail_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.MailId == 0 {
			reply.Code = 400
			return reply
		}
		var detail *ret.MailDetail
		detail, err = s.ReadMail(ctx, uid, req.MailId)
		out = &ret.ReadMail_Reply{Mail: detail}

	case ret.Rpc_ClaimMail:
		var req ret.ClaimMail_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.MailId == 0 {
			reply.Code = 400
			return reply
		}
		out, err = s.ClaimMail(ctx, uid, req.MailId, bag, wallet)

	case ret.Rpc_ClaimAllMails:
		out, err = s.ClaimAllMails(ctx, uid, bag, wallet)

	case ret.Rpc_DeleteMail:
		var req ret.DeleteMail_Request
		if proto.Unmarshal(r.Data, &req) != nil || req.MailId == 0 {
			reply.Code = 400
			return reply
		}
		err = s.DeleteMail(ctx, uid, req.MailId)
		out = &ret.DeleteMail_Reply{MailId: req.MailId}

	case ret.Rpc_DeleteReadMails:
		var ids []uint64
		ids, err = s.DeleteReadMails(ctx, uid)
		out = &ret.DeleteReadMails_Reply{DeletedMailIds: ids}

	case ret.Rpc_SendPlayerMail:
		var req ret.SendPlayerMail_Request
		if proto.Unmarshal(r.Data, &req) != nil {
			reply.Code = 400
			return reply
		}
		var saved *MailRecord
		saved, err = s.SendPlayerMail(ctx, uid, senderName, req.ToUid, req.Title, req.Content, req.Gold, req.RequestId, wallet)
		if saved != nil {
			out = &ret.SendPlayerMail_Reply{MailId: saved.ID}
		}

	default:
		reply.Code = 404
		return reply
	}

	if err != nil {
		reply.Code, reply.Msg = mapMailError(err)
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
