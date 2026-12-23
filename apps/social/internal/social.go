// Package social implements friends, cross-Gate chat delivery, parties, and guilds.
package social

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chenxyzl/gsgen/gsmodel"
	"grain_game/apps/shared/identity"
	model "grain_game/apps/social/internal/social_model"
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

type Guild struct {
	ID      string
	Name    string
	Members map[identity.CharacterID]GuildRole
}

// DeliverFunc delivers a chat message to a character on their currently bound Gate node.
type DeliverFunc func(gateID string, recipient identity.CharacterID, msg ChatMessage)

// SocialService runs serially inside its owning SocialActor (lock-free).
type SocialService struct {
	onlineGate map[identity.CharacterID]string
	friends    map[identity.CharacterID]map[identity.CharacterID]bool
	friendDocs map[identity.CharacterID]*model.FriendListDoc
	parties    map[string]*Party
	charParty  map[identity.CharacterID]string
	guilds     map[string]*Guild
	guildDocs  map[string]*model.GuildDoc
	charGuild  map[identity.CharacterID]string
	store      SocialStore
	deliver    DeliverFunc
	seq        uint64
	now        func() time.Time
}

func NewSocialService(deliver DeliverFunc, now func() time.Time) *SocialService {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &SocialService{
		onlineGate: make(map[identity.CharacterID]string),
		friends:    make(map[identity.CharacterID]map[identity.CharacterID]bool),
		friendDocs: make(map[identity.CharacterID]*model.FriendListDoc),
		parties:    make(map[string]*Party),
		charParty:  make(map[identity.CharacterID]string),
		guilds:     make(map[string]*Guild),
		guildDocs:  make(map[string]*model.GuildDoc),
		charGuild:  make(map[identity.CharacterID]string),
		deliver:    deliver,
		now:        now,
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
		cid := identity.CharacterID(doc.GetId())
		m := make(map[identity.CharacterID]bool)
		if dm := doc.GetFriends(); dm != nil {
			dm.Range(func(fid int64, ok bool) bool {
				if ok {
					m[identity.CharacterID(fid)] = true
				}
				return true
			})
		}
		s.friends[cid] = m
		s.friendDocs[cid] = doc
	}
	for _, doc := range guilds {
		members := make(map[identity.CharacterID]GuildRole)
		if dm := doc.GetMembers(); dm != nil {
			dm.Range(func(cid int64, role uint8) bool {
				members[identity.CharacterID(cid)] = GuildRole(role)
				s.charGuild[identity.CharacterID(cid)] = doc.GetId()
				return true
			})
		}
		s.guilds[doc.GetId()] = &Guild{ID: doc.GetId(), Name: doc.GetName(), Members: members}
		s.guildDocs[doc.GetId()] = doc
		if strings.HasPrefix(doc.GetId(), "guild_") {
			if n, err := strconv.ParseUint(strings.TrimPrefix(doc.GetId(), "guild_"), 10, 64); err == nil && n > s.seq {
				s.seq = n
			}
		}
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

func (s *SocialService) syncFriendDoc(owner, peer identity.CharacterID, add bool) {
	doc, exists := s.friendDocs[owner]
	isNew := !exists
	if isNew {
		doc = new(model.FriendListDoc)
		doc.SetId(int64(owner))
		dm := gsmodel.NewDMap[int64, bool]()
		for fid := range s.friends[owner] {
			dm.Set(int64(fid), true)
		}
		doc.SetFriends(dm)
		s.friendDocs[owner] = doc
	} else {
		dm := doc.GetFriends()
		if dm == nil {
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
	if s.friends[a] == nil {
		s.friends[a] = make(map[identity.CharacterID]bool)
	}
	if s.friends[b] == nil {
		s.friends[b] = make(map[identity.CharacterID]bool)
	}
	s.friends[a][b] = true
	s.friends[b][a] = true
	s.syncFriendDoc(a, b, true)
	s.syncFriendDoc(b, a, true)
	return nil
}

func (s *SocialService) RemoveFriend(a, b identity.CharacterID) {
	delete(s.friends[a], b)
	delete(s.friends[b], a)
	s.syncFriendDoc(a, b, false)
	s.syncFriendDoc(b, a, false)
}

func (s *SocialService) AreFriends(a, b identity.CharacterID) bool {
	return s.friends[a][b]
}

func (s *SocialService) CreateParty(leader identity.CharacterID) (string, error) {
	if _, exists := s.charParty[leader]; exists {
		return "", ErrAlreadyInParty
	}
	s.seq++
	id := fmt.Sprintf("party_%d", s.seq)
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

func (s *SocialService) CreateGuild(founder identity.CharacterID, name string) (string, error) {
	if _, exists := s.charGuild[founder]; exists {
		return "", ErrAlreadyInGuild
	}
	s.seq++
	id := fmt.Sprintf("guild_%d", s.seq)
	s.guilds[id] = &Guild{ID: id, Name: name, Members: map[identity.CharacterID]GuildRole{founder: RoleLeader}}
	s.charGuild[founder] = id
	gDoc := new(model.GuildDoc)
	gDoc.SetId(id)
	gDoc.SetName(name)
	dm := gsmodel.NewDMap[int64, uint8]()
	dm.Set(int64(founder), uint8(RoleLeader))
	gDoc.SetMembers(dm)
	s.guildDocs[id] = gDoc
	s.persistGuild(gDoc, true)
	return id, nil
}

func (s *SocialService) JoinGuild(guildID string, member identity.CharacterID) error {
	if _, exists := s.charGuild[member]; exists {
		return ErrAlreadyInGuild
	}
	g, ok := s.guilds[guildID]
	if !ok {
		return ErrNotFound
	}
	g.Members[member] = RoleMember
	s.charGuild[member] = guildID
	if gDoc := s.guildDocs[guildID]; gDoc != nil {
		if gDoc.GetMembers() == nil {
			gDoc.SetMembers(gsmodel.NewDMap[int64, uint8]())
		}
		gDoc.GetMembers().Set(int64(member), uint8(RoleMember))
		s.persistGuild(gDoc, false)
	}
	return nil
}

func (s *SocialService) SetGuildRole(actor, target identity.CharacterID, newRole GuildRole) error {
	gid, ok := s.charGuild[actor]
	if !ok || s.charGuild[target] != gid {
		return ErrNotInGuild
	}
	g := s.guilds[gid]
	if g.Members[actor] != RoleLeader || actor == target || newRole >= RoleLeader || newRole < RoleMember {
		return ErrPermissionDenied
	}
	g.Members[target] = newRole
	if gDoc := s.guildDocs[gid]; gDoc != nil && gDoc.GetMembers() != nil {
		gDoc.GetMembers().Set(int64(target), uint8(newRole))
		s.persistGuild(gDoc, false)
	}
	return nil
}

func (s *SocialService) KickFromGuild(actor, target identity.CharacterID) error {
	gid, ok := s.charGuild[actor]
	if !ok || s.charGuild[target] != gid {
		return ErrNotInGuild
	}
	g := s.guilds[gid]
	if g.Members[actor] < RoleOfficer || g.Members[actor] <= g.Members[target] {
		return ErrPermissionDenied
	}
	delete(g.Members, target)
	delete(s.charGuild, target)
	if gDoc := s.guildDocs[gid]; gDoc != nil && gDoc.GetMembers() != nil {
		gDoc.GetMembers().Remove(int64(target))
		s.persistGuild(gDoc, false)
	}
	return nil
}

func (s *SocialService) SendPrivateChat(from, to identity.CharacterID, text string) error {
	gateID, online := s.onlineGate[to]
	if !online {
		return ErrRecipientOffline
	}
	if s.deliver != nil {
		s.deliver(gateID, to, ChatMessage{Channel: ChannelPrivate, From: from, To: to, Text: text, SentAt: s.now()})
	}
	return nil
}

func (s *SocialService) SendPartyChat(from identity.CharacterID, text string) error {
	pid, ok := s.charParty[from]
	if !ok {
		return ErrNotInParty
	}
	p := s.parties[pid]
	msg := ChatMessage{Channel: ChannelParty, From: from, GroupID: pid, Text: text, SentAt: s.now()}
	if s.deliver != nil {
		for cid := range p.Members {
			if g, online := s.onlineGate[cid]; online {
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
	g := s.guilds[gid]
	msg := ChatMessage{Channel: ChannelGuild, From: from, GroupID: gid, Text: text, SentAt: s.now()}
	if s.deliver != nil {
		for cid := range g.Members {
			if gID, online := s.onlineGate[cid]; online {
				s.deliver(gID, cid, msg)
			}
		}
	}
	return nil
}
