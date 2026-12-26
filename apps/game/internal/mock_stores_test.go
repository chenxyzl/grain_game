package internal

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/wordfilter"
)

func newTestGameplayHub() *GameplayHub {
	return NewGameplayHub(NewMailService(NewMemoryMailStore(), MailServiceOptions{}))
}

// MemoryCharacterStore provides an in-memory CharacterStore for unit tests only.
type MemoryCharacterStore struct {
	mu      sync.RWMutex
	byID    map[identity.CharacterID]*model.Character
	byReqID map[string]identity.CharacterID
}

func NewMemoryCharacterStore() *MemoryCharacterStore {
	return &MemoryCharacterStore{
		byID:    make(map[identity.CharacterID]*model.Character),
		byReqID: make(map[string]identity.CharacterID),
	}
}

func reqKey(owner identity.AccountID, requestID string) string {
	return strings.Join([]string{string(rune(owner)), requestID}, "\x00")
}

func cloneChar(c *model.Character) *model.Character {
	if c == nil {
		return nil
	}
	cp, err := c.Clone()
	if err != nil || cp == nil {
		cp = new(model.Character)
		cp.SetId(c.GetId())
		cp.SetOwner(c.GetOwner())
		cp.SetSchema(c.GetSchema())
		cp.SetServerId(c.GetServerId())
		cp.SetRequestId(c.GetRequestId())
		cp.SetSaveVersion(c.GetSaveVersion())
		cp.SetCreatedAt(c.GetCreatedAt())
		cp.SetDeleted(c.GetDeleted())
		cp.SetDeletedAt(c.GetDeletedAt())
		cp.SetStarterInit(c.GetStarterInit())
		cp.SetTransferring(c.GetTransferring())
		cp.SetTransferId(c.GetTransferId())
		cp.SetLastTransferAt(c.GetLastTransferAt())
		cp.SetLastRankRewardCycle(c.GetLastRankRewardCycle())
		cp.SetSeasonScore(c.GetSeasonScore())
		if b := c.GetBase(); b != nil {
			cb := cp.EnsureBase()
			cb.SetName(b.GetName())
			cb.SetNameLower(b.GetNameLower())
			cb.SetFaction(b.GetFaction())
			cb.SetMapId(b.GetMapId())
			cb.SetSceneId(b.GetSceneId())
			cb.SetPosX(b.GetPosX())
			cb.SetPosY(b.GetPosY())
		}
	}
	cp.CleanDirty()
	return cp
}

func (m *MemoryCharacterStore) ListByAccount(_ context.Context, owner identity.AccountID, serverID string) ([]*model.Character, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []*model.Character
	for _, c := range m.byID {
		if identity.AccountID(c.GetOwner()) != owner || c.GetDeleted() {
			continue
		}
		if serverID != "" && c.GetServerId() != "" && c.GetServerId() != serverID {
			continue
		}
		cp := cloneChar(c)
		if _, err := MigrateCharacterSchema(cp); err != nil {
			return nil, err
		}
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].GetId() < out[j].GetId() })
	return out, nil
}

func (m *MemoryCharacterStore) ListByServer(_ context.Context, serverID string) ([]*model.Character, error) {
	serverID = strings.TrimSpace(serverID)
	if serverID == "" {
		return nil, nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []*model.Character
	for _, c := range m.byID {
		if c.GetDeleted() || c.GetServerId() != serverID {
			continue
		}
		cp := cloneChar(c)
		if _, err := MigrateCharacterSchema(cp); err != nil {
			return nil, err
		}
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].GetId() < out[j].GetId() })
	return out, nil
}

func (m *MemoryCharacterStore) Create(ctx context.Context, owner identity.AccountID, serverID, rawName, requestID string) (*model.Character, error) {
	return m.CreateWithFaction(ctx, owner, serverID, rawName, requestID, 1)
}

func (m *MemoryCharacterStore) CreateWithFaction(_ context.Context, owner identity.AccountID, serverID, rawName, requestID string, rawFaction uint32) (*model.Character, error) {
	if owner <= 0 {
		return nil, errors.New("invalid character owner")
	}
	name, err := validateCharacterName(rawName)
	if err != nil {
		return nil, err
	}
	faction, err := normalizeFaction(rawFaction)
	if err != nil {
		return nil, err
	}
	requestID = strings.TrimSpace(requestID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if requestID != "" {
		k := reqKey(owner, requestID)
		if existingID, ok := m.byReqID[k]; ok {
			existing := m.byID[existingID]
			existingName := ""
			if b := existing.GetBase(); b != nil {
				existingName = b.GetName()
			}
			if existingName != name || (serverID != "" && existing.GetServerId() != "" && existing.GetServerId() != serverID) {
				return nil, errRequestIDConflict
			}
			return cloneChar(existing), nil
		}
	}
	normName := wordfilter.NormalizeName(name)
	for _, existing := range m.byID {
		if existing.GetDeleted() {
			continue
		}
		if b := existing.GetBase(); b != nil {
			existingNorm := b.GetNameLower()
			if existingNorm == "" {
				existingNorm = wordfilter.NormalizeName(b.GetName())
			}
			if existingNorm == normName {
				return nil, errcode.ErrCharNameTaken.WithParams(name)
			}
		}
	}
	count := 0
	for _, c := range m.byID {
		if identity.AccountID(c.GetOwner()) == owner && !c.GetDeleted() {
			count++
		}
	}
	if count >= maxCharactersPerAccount {
		return nil, errCharacterLimit
	}
	for range 3 {
		var raw [8]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return nil, err
		}
		id := identity.CharacterID(binary.BigEndian.Uint64(raw[:]) >> 1)
		if id == 0 {
			continue
		}
		if _, exists := m.byID[id]; exists {
			continue
		}
		c := new(model.Character)
		c.SetId(int64(id))
		c.SetOwner(int64(owner))
		c.SetSchema(characterSchema)
		c.SetSaveVersion(1)
		c.SetCreatedAt(time.Now().UTC().Unix())
		c.SetServerId(serverID)
		c.SetRequestId(requestID)
		base := c.EnsureBase()
		base.SetName(name)
		base.SetNameLower(normName)
		base.SetFaction(faction)
		base.SetMapId(DefaultMapID)
		base.SetSceneId(DefaultSceneID)
		c.CleanDirty()
		m.byID[id] = c
		if requestID != "" {
			m.byReqID[reqKey(owner, requestID)] = id
		}
		return cloneChar(c), nil
	}
	return nil, errors.New("character ID allocation failed")
}

func (m *MemoryCharacterStore) FindOwned(_ context.Context, owner identity.AccountID, id identity.CharacterID, serverID string) (*model.Character, error) {
	if owner <= 0 || id <= 0 {
		return nil, mongo.ErrNoDocuments
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.byID[id]
	if !ok || identity.AccountID(c.GetOwner()) != owner || c.GetDeleted() {
		return nil, mongo.ErrNoDocuments
	}
	cp := cloneChar(c)
	if _, err := MigrateCharacterSchema(cp); err != nil {
		return nil, err
	}
	if serverID != "" && cp.GetServerId() != "" && cp.GetServerId() != serverID {
		return nil, errWrongServer
	}
	return cp, nil
}

func (m *MemoryCharacterStore) FindByID(_ context.Context, id identity.CharacterID) (*model.Character, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.byID[id]
	if !ok {
		return nil, mongo.ErrNoDocuments
	}
	cp := cloneChar(c)
	if _, err := MigrateCharacterSchema(cp); err != nil {
		return nil, err
	}
	return cp, nil
}

func (m *MemoryCharacterStore) SoftDelete(_ context.Context, id identity.CharacterID, now time.Time) (*model.Character, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.byID[id]
	if !ok {
		return nil, mongo.ErrNoDocuments
	}
	c.SetDeleted(true)
	c.SetDeletedAt(now.UTC().Unix())
	if base := c.GetBase(); base != nil {
		base.SetNameLower("")
	}
	c.CleanDirty()
	return cloneChar(c), nil
}

func (m *MemoryCharacterStore) SaveCharacterDirty(_ context.Context, doc *model.Character, expectedVersion int64) (int64, error) {
	if doc == nil || doc.GetId() <= 0 {
		return 0, errors.New("invalid character document")
	}
	if !doc.IsDirty() {
		return expectedVersion, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	id := identity.CharacterID(doc.GetId())
	existing, ok := m.byID[id]
	if !ok {
		return 0, mongo.ErrNoDocuments
	}
	if existing.GetSaveVersion() != expectedVersion {
		return 0, errSaveVersionConflict
	}
	nextVer := expectedVersion + 1
	doc.SetSaveVersion(nextVer)
	delta := bson.M{}
	doc.BuildBson(delta, "")
	if len(delta) == 0 {
		doc.SetSaveVersion(expectedVersion)
		return expectedVersion, nil
	}
	m.byID[id] = cloneChar(doc)
	doc.CleanDirty()
	return nextVer, nil
}

func (m *MemoryCharacterStore) SaveCharacterFull(_ context.Context, doc *model.Character, expectedVersion int64) (int64, error) {
	if doc == nil || doc.GetId() <= 0 {
		return 0, errors.New("invalid character document")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	id := identity.CharacterID(doc.GetId())
	existing, ok := m.byID[id]
	if !ok {
		return 0, mongo.ErrNoDocuments
	}
	if existing.GetSaveVersion() != expectedVersion {
		return 0, errSaveVersionConflict
	}
	nextVer := expectedVersion + 1
	doc.SetSaveVersion(nextVer)
	if _, err := bson.Marshal(doc); err != nil {
		doc.SetSaveVersion(expectedVersion)
		return 0, err
	}
	m.byID[id] = cloneChar(doc)
	doc.CleanDirty()
	return nextVer, nil
}

// MemoryMailStore provides an in-memory MailStore for unit tests only.
type MemoryMailStore struct {
	mu              sync.Mutex
	nextMailID      atomic.Uint64
	nextGlobalID    atomic.Uint64
	badgeQueryCount atomic.Int64
	mails           map[uint64]*MailRecord
	byIdem          map[string]uint64 // "toUID:idemKey" -> mailID
	globals         map[uint64]*GlobalMailRecord
	lastGlobal      map[uint64]uint64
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

func (s *MemoryMailStore) CountBadges(_ context.Context, toUID uint64, now time.Time) (int32, int32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.badgeQueryCount.Add(1)
	var unread, unclaimed int32
	for _, m := range s.mails {
		if m.ToUID != toUID || m.Deleted || m.IsExpired(now) {
			continue
		}
		if !m.Read {
			unread++
		}
		if m.HasAttachments() && !m.Claimed {
			unclaimed++
		}
	}
	return unread, unclaimed, nil
}

// MemoryOfflineInboxStore provides an in-memory OfflineInboxStore for unit tests only.
type MemoryOfflineInboxStore struct {
	mu      sync.Mutex
	nextID  atomic.Uint64
	ops     map[uint64]*OfflineOpRecord
	byIdem  map[string]uint64
}

func NewMemoryOfflineInboxStore() *MemoryOfflineInboxStore {
	return &MemoryOfflineInboxStore{
		ops:    make(map[uint64]*OfflineOpRecord),
		byIdem: make(map[string]uint64),
	}
}

func offlineIdemKey(charID int64, key string) string {
	return fmt.Sprintf("%d:%s", charID, key)
}

func (s *MemoryOfflineInboxStore) Enqueue(_ context.Context, op *OfflineOpRecord) (*OfflineOpRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if op.IdempotencyKey != "" {
		k := offlineIdemKey(op.CharID, op.IdempotencyKey)
		if existingID, ok := s.byIdem[k]; ok {
			return s.ops[existingID].Clone(), false, nil
		}
	}
	cp := op.Clone()
	if cp.ID == 0 {
		cp.ID = s.nextID.Add(1)
	}
	s.ops[cp.ID] = cp
	if cp.IdempotencyKey != "" {
		s.byIdem[offlineIdemKey(cp.CharID, cp.IdempotencyKey)] = cp.ID
	}
	return cp.Clone(), true, nil
}

func (s *MemoryOfflineInboxStore) ListPending(_ context.Context, charID identity.CharacterID, limit int) ([]*OfflineOpRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*OfflineOpRecord
	for _, op := range s.ops {
		if op.CharID != int64(charID) || op.Status != OfflineStatusPending {
			continue
		}
		out = append(out, op.Clone())
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *MemoryOfflineInboxStore) CountPending(_ context.Context, charID identity.CharacterID) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for _, op := range s.ops {
		if op.CharID == int64(charID) && op.Status == OfflineStatusPending {
			n++
		}
	}
	return n, nil
}

func (s *MemoryOfflineInboxStore) MarkConsumed(_ context.Context, charID identity.CharacterID, opID uint64, status OfflineOpStatus, resultMsg string, now, expireAt time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, ok := s.ops[opID]
	if !ok || op.CharID != int64(charID) || op.Status != OfflineStatusPending {
		return false, nil
	}
	t := now
	op.Status = status
	op.ResultMsg = resultMsg
	op.ConsumedAt = &t
	op.ExpireAt = expireAt
	return true, nil
}

func (s *MemoryOfflineInboxStore) Get(opID uint64) *OfflineOpRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ops[opID].Clone()
}

// MemorySchedulerStore is an in-memory SchedulerStore used exclusively in unit tests.
type MemorySchedulerStore struct {
	mu      sync.Mutex
	records map[string]*ScheduledRunRecord
}

func NewMemorySchedulerStore() *MemorySchedulerStore {
	return &MemorySchedulerStore{records: make(map[string]*ScheduledRunRecord)}
}

func (s *MemorySchedulerStore) TryAcquire(_ context.Context, taskName, cycleKey string, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := schedulerRunID(taskName, cycleKey)
	if cur, exists := s.records[id]; exists {
		if cur.Status != RunStatusFailed {
			return false, nil
		}
		cur.Status = RunStatusRunning
		cur.StartedAt = now.UTC()
		cur.Error = ""
		return true, nil
	}
	s.records[id] = &ScheduledRunRecord{
		ID:        id,
		TaskName:  taskName,
		CycleKey:  cycleKey,
		Status:    RunStatusRunning,
		StartedAt: now.UTC(),
	}
	return true, nil
}

func (s *MemorySchedulerStore) MarkCompleted(_ context.Context, taskName, cycleKey, detail string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, ok := s.records[schedulerRunID(taskName, cycleKey)]; ok {
		cur.Status = RunStatusCompleted
		cur.CompletedAt = now.UTC()
		cur.Detail = detail
		cur.Error = ""
	}
	return nil
}

func (s *MemorySchedulerStore) MarkFailed(_ context.Context, taskName, cycleKey, errMsg string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, ok := s.records[schedulerRunID(taskName, cycleKey)]; ok {
		cur.Status = RunStatusFailed
		cur.CompletedAt = now.UTC()
		cur.Error = errMsg
	}
	return nil
}

func (s *MemorySchedulerStore) ListRecent(_ context.Context, taskName string, limit int) ([]ScheduledRunRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		limit = defaultRecentRunLimit
	}
	var out []ScheduledRunRecord
	for _, r := range s.records {
		if taskName != "" && r.TaskName != taskName {
			continue
		}
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
