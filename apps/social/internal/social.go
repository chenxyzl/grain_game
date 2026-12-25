// Package social 实现好友、跨 Gate 聊天投递、队伍（含队长移交）与公会权限管理。
package social

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/chenxyzl/gsgen/gsmodel"
	"go.mongodb.org/mongo-driver/mongo"
	"grain_game/apps/shared/errcode"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/wordfilter"
	model "grain_game/apps/social/internal/social_model"
)

const (
	minGuildNameRunes = 2
	maxGuildNameRunes = 24
)

var (
	ErrNotFound         = errors.New("social entity not found")
	ErrAlreadyInParty   = errors.New("character already in a party")
	ErrNotInParty       = errors.New("character not in party")
	ErrAlreadyInGuild   = errors.New("character already in a guild")
	ErrNotInGuild       = errors.New("character not in guild")
	ErrPermissionDenied = errors.New("social permission denied")
	ErrRecipientOffline = errors.New("recipient is offline")
)

type ChatChannel string

const (
	ChannelPrivate ChatChannel = "private"
	ChannelParty   ChatChannel = "party"
	ChannelGuild   ChatChannel = "guild"
)

type ChatMessage struct {
	Channel ChatChannel
	From    identity.CharacterID
	To      identity.CharacterID // used for ChannelPrivate
	GroupID string               // partyID or guildID
	Text    string
	SentAt  time.Time
}

type GuildRole uint8

const (
	RoleMember  GuildRole = 1
	RoleOfficer GuildRole = 2
	RoleLeader  GuildRole = 3
)

type Party struct {
	ID      string
	Leader  identity.CharacterID
	Members map[identity.CharacterID]bool
}

// DeliverFunc delivers a chat message to a character on their currently bound Gate node.
type DeliverFunc func(gateID string, recipient identity.CharacterID, msg ChatMessage)

// SocialService 在所属 SocialActor 内串行管理好友关系、队伍/公会成员与在线 Gate 路由表（全程无锁）：
// 遵循 PlayerActor 单一内存模型模式，好友与公会直接以 gsgen *model.FriendListDoc / *model.GuildDoc
// 作为唯一权威内存源并经 MongoDB 增量持久化（队伍与在线路由为纯内存运行态）。
type SocialService struct {
	onlineGate map[identity.CharacterID]string
	friendDocs map[identity.CharacterID]*model.FriendListDoc
	parties        map[string]*Party
	charParty      map[identity.CharacterID]string
	guildDocs      map[string]*model.GuildDoc
	guildNameIndex map[string]string
	charGuild      map[identity.CharacterID]string
	store          SocialStore
	deliver        DeliverFunc
	directPushMode bool
	seq            uint64
	now            func() time.Time
}

// EnableDirectPushMode configures sharded social actors (FriendActor/PartyActor/GuildActor)
// to deliver chat messages directly via global DirectPush without requiring a shared onlineGate map.
func (s *SocialService) EnableDirectPushMode() {
	s.directPushMode = true
}

// AttachStoreForFriend hydrates only the single character's FriendListDoc for a sharded FriendActor.
func (s *SocialService) AttachStoreForFriend(ctx context.Context, store SocialStore, charID identity.CharacterID) error {
	s.store = store
	if store == nil || charID <= 0 {
		return nil
	}
	doc, err := store.LoadFriendByID(ctx, int64(charID))
	if err != nil {
		return err
	}
	if doc != nil {
		s.friendDocs[charID] = doc
	}
	return nil
}

// AttachStoreForGuild hydrates only the single GuildDoc for a sharded GuildActor.
func (s *SocialService) AttachStoreForGuild(ctx context.Context, store SocialStore, guildID string) error {
	s.store = store
	if store == nil || strings.TrimSpace(guildID) == "" {
		return nil
	}
	doc, err := store.LoadGuildByID(ctx, guildID)
	if err != nil {
		return err
	}
	if doc != nil {
		s.hydrateGuildDoc(doc)
	}
	return nil
}

func (s *SocialService) hydrateGuildDoc(doc *model.GuildDoc) {
	id := doc.GetId()
	s.guildDocs[id] = doc
	norm := doc.GetNameLower()
	if norm == "" {
		norm = wordfilter.NormalizeName(doc.GetName())
	}
	if norm != "" {
		s.guildNameIndex[norm] = id
	}
	if dm := doc.GetMembers(); dm != nil {
		dm.Range(func(cid int64, _ uint8) bool {
			s.charGuild[identity.CharacterID(cid)] = id
			return true
		})
	}
	if strings.HasPrefix(id, "guild_") {
		if n, err := strconv.ParseUint(strings.TrimPrefix(id, "guild_"), 10, 64); err == nil && n > s.seq {
			s.seq = n
		}
	}
}

func NewSocialService(deliver DeliverFunc, now func() time.Time) *SocialService {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &SocialService{
		onlineGate:     make(map[identity.CharacterID]string),
		friendDocs:     make(map[identity.CharacterID]*model.FriendListDoc),
		parties:        make(map[string]*Party),
		charParty:      make(map[identity.CharacterID]string),
		guildDocs:      make(map[string]*model.GuildDoc),
		guildNameIndex: make(map[string]string),
		charGuild:      make(map[identity.CharacterID]string),
		deliver:        deliver,
		now:            now,
	}
}

// AttachStore binds a SocialStore and hydrates all persisted friend lists and guilds.
func (s *SocialService) AttachStore(ctx context.Context, store SocialStore) error {
	s.store = store
	if store == nil {
		return nil
	}
	fls, guilds, err := store.LoadAll(ctx)
	if err != nil {
		return err
	}
	for _, doc := range fls {
		s.friendDocs[identity.CharacterID(doc.GetId())] = doc
	}
	for _, doc := range guilds {
		s.hydrateGuildDoc(doc)
	}
	return nil
}

// Flush saves any remaining dirty friend/guild documents (called on Actor PreStop).
func (s *SocialService) Flush(ctx context.Context) error {
	if s.store == nil {
		return nil
	}
	var firstErr error
	for _, doc := range s.friendDocs {
		if doc.IsDirty() {
			if err := s.store.SaveFriendListDirty(ctx, doc); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	for _, doc := range s.guildDocs {
		if doc.IsDirty() {
			if err := s.store.SaveGuildDirty(ctx, doc); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (s *SocialService) mutateFriendDoc(owner, peer identity.CharacterID, add bool) {
	doc, exists := s.friendDocs[owner]
	isNew := !exists
	if isNew {
		if !add {
			return
		}
		doc = new(model.FriendListDoc)
		doc.SetId(int64(owner))
		dm := gsmodel.NewDMap[int64, bool]()
		dm.Set(int64(peer), true)
		doc.SetFriends(dm)
		s.friendDocs[owner] = doc
	} else {
		dm := doc.GetFriends()
		if dm == nil {
			if !add {
				return
			}
			dm = gsmodel.NewDMap[int64, bool]()
			doc.SetFriends(dm)
		}
		if add {
			dm.Set(int64(peer), true)
		} else {
			dm.Remove(int64(peer))
		}
	}
	if s.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if isNew {
		_ = s.store.InsertFriendList(ctx, doc)
		return
	}
	_ = s.store.SaveFriendListDirty(ctx, doc)
}

func (s *SocialService) persistGuild(doc *model.GuildDoc, isNew bool) {
	if s.store == nil || doc == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if isNew {
		_ = s.store.InsertGuild(ctx, doc)
		return
	}
	_ = s.store.SaveGuildDirty(ctx, doc)
}

func (s *SocialService) BindOnline(charID identity.CharacterID, gateID string) {
	s.onlineGate[charID] = gateID
}

func (s *SocialService) UnbindOnline(charID identity.CharacterID) {
	delete(s.onlineGate, charID)
}

func (s *SocialService) AddFriend(a, b identity.CharacterID) error {
	if a <= 0 || b <= 0 || a == b {
		return ErrPermissionDenied
	}
	s.mutateFriendDoc(a, b, true)
	s.mutateFriendDoc(b, a, true)
	return nil
}

func (s *SocialService) RemoveFriend(a, b identity.CharacterID) {
	s.mutateFriendDoc(a, b, false)
	s.mutateFriendDoc(b, a, false)
}

func (s *SocialService) AreFriends(a, b identity.CharacterID) bool {
	doc := s.friendDocs[a]
	if doc == nil || doc.GetFriends() == nil {
		return false
	}
	return doc.GetFriends().Get(int64(b))
}

func (s *SocialService) CreateParty(leader identity.CharacterID) (string, error) {
	return s.CreatePartyWithID("", leader)
}

// CreatePartyWithID creates a party with an explicit sharded partyID (when non-empty) or generates a sequential ID.
func (s *SocialService) CreatePartyWithID(partyID string, leader identity.CharacterID) (string, error) {
	if _, exists := s.charParty[leader]; exists {
		return "", ErrAlreadyInParty
	}
	id := strings.TrimSpace(partyID)
	if id == "" {
		s.seq++
		id = fmt.Sprintf("party_%d", s.seq)
	}
	if _, dup := s.parties[id]; dup {
		return "", ErrAlreadyInParty
	}
	s.parties[id] = &Party{ID: id, Leader: leader, Members: map[identity.CharacterID]bool{leader: true}}
	s.charParty[leader] = id
	return id, nil
}

func (s *SocialService) JoinParty(partyID string, member identity.CharacterID) error {
	if _, exists := s.charParty[member]; exists {
		return ErrAlreadyInParty
	}
	p, ok := s.parties[partyID]
	if !ok {
		return ErrNotFound
	}
	p.Members[member] = true
	s.charParty[member] = partyID
	return nil
}

func (s *SocialService) LeaveParty(member identity.CharacterID) error {
	pid, ok := s.charParty[member]
	if !ok {
		return ErrNotInParty
	}
	delete(s.charParty, member)
	p := s.parties[pid]
	delete(p.Members, member)
	if len(p.Members) == 0 {
		delete(s.parties, pid)
		return nil
	}
	if p.Leader == member {
		ids := make([]identity.CharacterID, 0, len(p.Members))
		for id := range p.Members {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		p.Leader = ids[0]
	}
	return nil
}

func (s *SocialService) PartyLeader(partyID string) (identity.CharacterID, bool) {
	p, ok := s.parties[partyID]
	if !ok {
		return 0, false
	}
	return p.Leader, true
}

func validateGuildName(raw string) (string, string, error) {
	name := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(name)
	if n < minGuildNameRunes || n > maxGuildNameRunes {
		return "", "", errcode.ErrGuildNameInvalid
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", "", errcode.ErrGuildNameInvalid
		}
	}
	if wordfilter.Default().Contains(name) {
		return "", "", errcode.ErrGuildNameSensitive
	}
	return name, wordfilter.NormalizeName(name), nil
}

func (s *SocialService) CreateGuild(founder identity.CharacterID, rawName string) (string, error) {
	return s.CreateGuildWithID("", founder, rawName)
}

// CreateGuildWithID creates a guild using an explicit sharded guildID (when non-empty) or generates a sequential ID.
func (s *SocialService) CreateGuildWithID(guildID string, founder identity.CharacterID, rawName string) (string, error) {
	if _, exists := s.charGuild[founder]; exists {
		return "", ErrAlreadyInGuild
	}
	name, normName, err := validateGuildName(rawName)
	if err != nil {
		return "", err
	}
	if _, taken := s.guildNameIndex[normName]; taken {
		return "", errcode.ErrGuildNameTaken.WithParams(name)
	}
	id := strings.TrimSpace(guildID)
	if id == "" {
		s.seq++
		id = fmt.Sprintf("guild_%d", s.seq)
	}
	if _, dup := s.guildDocs[id]; dup {
		return "", ErrAlreadyInGuild
	}
	gDoc := new(model.GuildDoc)
	gDoc.SetId(id)
	gDoc.SetName(name)
	gDoc.SetNameLower(normName)
	dm := gsmodel.NewDMap[int64, uint8]()
	dm.Set(int64(founder), uint8(RoleLeader))
	gDoc.SetMembers(dm)
	if s.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		insErr := s.store.InsertGuild(ctx, gDoc)
		cancel()
		if insErr != nil {
			if mongo.IsDuplicateKeyError(insErr) {
				return "", errcode.ErrGuildNameTaken.WithParams(name)
			}
			return "", insErr
		}
	}
	s.guildDocs[id] = gDoc
	s.guildNameIndex[normName] = id
	s.charGuild[founder] = id
	return id, nil
}

func (s *SocialService) JoinGuild(guildID string, member identity.CharacterID) error {
	if _, exists := s.charGuild[member]; exists {
		return ErrAlreadyInGuild
	}
	gDoc, ok := s.guildDocs[guildID]
	if !ok {
		return ErrNotFound
	}
	dm := gDoc.GetMembers()
	if dm == nil {
		dm = gsmodel.NewDMap[int64, uint8]()
		gDoc.SetMembers(dm)
	}
	dm.Set(int64(member), uint8(RoleMember))
	s.charGuild[member] = guildID
	s.persistGuild(gDoc, false)
	return nil
}

func guildMemberRole(doc *model.GuildDoc, id identity.CharacterID) GuildRole {
	if doc == nil || doc.GetMembers() == nil {
		return 0
	}
	return GuildRole(doc.GetMembers().Get(int64(id)))
}

func (s *SocialService) SetGuildRole(actor, target identity.CharacterID, newRole GuildRole) error {
	gid, ok := s.charGuild[actor]
	if !ok || s.charGuild[target] != gid {
		return ErrNotInGuild
	}
	gDoc := s.guildDocs[gid]
	if guildMemberRole(gDoc, actor) != RoleLeader || actor == target || newRole >= RoleLeader || newRole < RoleMember {
		return ErrPermissionDenied
	}
	gDoc.GetMembers().Set(int64(target), uint8(newRole))
	s.persistGuild(gDoc, false)
	return nil
}

func (s *SocialService) KickFromGuild(actor, target identity.CharacterID) error {
	gid, ok := s.charGuild[actor]
	if !ok || s.charGuild[target] != gid {
		return ErrNotInGuild
	}
	gDoc := s.guildDocs[gid]
	actorRole := guildMemberRole(gDoc, actor)
	targetRole := guildMemberRole(gDoc, target)
	if actorRole < RoleOfficer || actorRole <= targetRole {
		return ErrPermissionDenied
	}
	gDoc.GetMembers().Remove(int64(target))
	delete(s.charGuild, target)
	s.persistGuild(gDoc, false)
	return nil
}

func (s *SocialService) SendPrivateChat(from, to identity.CharacterID, text string) error {
	gateID, online := s.onlineGate[to]
	if !online && !s.directPushMode {
		return ErrRecipientOffline
	}
	clean := wordfilter.Default().Mask(text)
	if s.deliver != nil {
		s.deliver(gateID, to, ChatMessage{Channel: ChannelPrivate, From: from, To: to, Text: clean, SentAt: s.now()})
	}
	return nil
}

func (s *SocialService) SendPartyChat(from identity.CharacterID, text string) error {
	pid, ok := s.charParty[from]
	if !ok {
		return ErrNotInParty
	}
	p := s.parties[pid]
	msg := ChatMessage{Channel: ChannelParty, From: from, GroupID: pid, Text: wordfilter.Default().Mask(text), SentAt: s.now()}
	if s.deliver != nil {
		for cid := range p.Members {
			if g, online := s.onlineGate[cid]; online || s.directPushMode {
				s.deliver(g, cid, msg)
			}
		}
	}
	return nil
}

func (s *SocialService) SendGuildChat(from identity.CharacterID, text string) error {
	gid, ok := s.charGuild[from]
	if !ok {
		return ErrNotInGuild
	}
	gDoc := s.guildDocs[gid]
	msg := ChatMessage{Channel: ChannelGuild, From: from, GroupID: gid, Text: wordfilter.Default().Mask(text), SentAt: s.now()}
	if s.deliver != nil && gDoc != nil && gDoc.GetMembers() != nil {
		gDoc.GetMembers().Range(func(cid int64, _ uint8) bool {
			if gID, online := s.onlineGate[identity.CharacterID(cid)]; online || s.directPushMode {
				s.deliver(gID, identity.CharacterID(cid), msg)
			}
			return true
		})
	}
	return nil
}
