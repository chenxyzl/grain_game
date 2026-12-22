// Package social implements friends, cross-Gate chat delivery, parties, and guilds.
package social

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"grain_game/apps/shared/identity"
)

var (
	ErrNotFound          = errors.New("social entity not found")
	ErrAlreadyInParty    = errors.New("character already in a party")
	ErrNotInParty        = errors.New("character not in party")
	ErrAlreadyInGuild    = errors.New("character already in a guild")
	ErrNotInGuild        = errors.New("character not in guild")
	ErrPermissionDenied  = errors.New("social permission denied")
	ErrRecipientOffline  = errors.New("recipient is offline")
)

type ChatChannel string

const (
	ChannelPrivate ChatChannel = "private"
	ChannelParty   ChatChannel = "party"
	ChannelGuild   ChatChannel = "guild"
)

type ChatMessage struct {
	Channel  ChatChannel
	From     identity.CharacterID
	To       identity.CharacterID // used for ChannelPrivate
	GroupID  string               // partyID or guildID
	Text     string
	SentAt   time.Time
}

type GuildRole uint8

const (
	RoleMember GuildRole = 1
	RoleOfficer GuildRole = 2
	RoleLeader GuildRole = 3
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

type SocialService struct {
	mu           sync.RWMutex
	onlineGate   map[identity.CharacterID]string
	friends      map[identity.CharacterID]map[identity.CharacterID]bool
	parties      map[string]*Party
	charParty    map[identity.CharacterID]string
	guilds       map[string]*Guild
	charGuild    map[identity.CharacterID]string
	deliver      DeliverFunc
	seq          atomic.Uint64
	now          func() time.Time
}

func NewSocialService(deliver DeliverFunc, now func() time.Time) *SocialService {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &SocialService{
		onlineGate: make(map[identity.CharacterID]string),
		friends:    make(map[identity.CharacterID]map[identity.CharacterID]bool),
		parties:    make(map[string]*Party),
		charParty:  make(map[identity.CharacterID]string),
		guilds:     make(map[string]*Guild),
		charGuild:  make(map[identity.CharacterID]string),
		deliver:    deliver,
		now:        now,
	}
}

func (s *SocialService) BindOnline(charID identity.CharacterID, gateID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onlineGate[charID] = gateID
}

func (s *SocialService) UnbindOnline(charID identity.CharacterID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.onlineGate, charID)
}

func (s *SocialService) AddFriend(a, b identity.CharacterID) error {
	if a <= 0 || b <= 0 || a == b {
		return ErrPermissionDenied
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.friends[a] == nil {
		s.friends[a] = make(map[identity.CharacterID]bool)
	}
	if s.friends[b] == nil {
		s.friends[b] = make(map[identity.CharacterID]bool)
	}
	s.friends[a][b] = true
	s.friends[b][a] = true
	return nil
}

func (s *SocialService) RemoveFriend(a, b identity.CharacterID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.friends[a], b)
	delete(s.friends[b], a)
}

func (s *SocialService) AreFriends(a, b identity.CharacterID) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.friends[a][b]
}

func (s *SocialService) CreateParty(leader identity.CharacterID) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.charParty[leader]; exists {
		return "", ErrAlreadyInParty
	}
	id := fmt.Sprintf("party_%d", s.seq.Add(1))
	s.parties[id] = &Party{ID: id, Leader: leader, Members: map[identity.CharacterID]bool{leader: true}}
	s.charParty[leader] = id
	return id, nil
}

func (s *SocialService) JoinParty(partyID string, member identity.CharacterID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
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
	s.mu.Lock()
	defer s.mu.Unlock()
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
		// Deterministically promote lowest remaining CharacterID as new leader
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
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.parties[partyID]
	if !ok {
		return 0, false
	}
	return p.Leader, true
}

func (s *SocialService) CreateGuild(founder identity.CharacterID, name string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.charGuild[founder]; exists {
		return "", ErrAlreadyInGuild
	}
	id := fmt.Sprintf("guild_%d", s.seq.Add(1))
	s.guilds[id] = &Guild{ID: id, Name: name, Members: map[identity.CharacterID]GuildRole{founder: RoleLeader}}
	s.charGuild[founder] = id
	return id, nil
}

func (s *SocialService) JoinGuild(guildID string, member identity.CharacterID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.charGuild[member]; exists {
		return ErrAlreadyInGuild
	}
	g, ok := s.guilds[guildID]
	if !ok {
		return ErrNotFound
	}
	g.Members[member] = RoleMember
	s.charGuild[member] = guildID
	return nil
}

func (s *SocialService) SetGuildRole(actor, target identity.CharacterID, newRole GuildRole) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	gid, ok := s.charGuild[actor]
	if !ok || s.charGuild[target] != gid {
		return ErrNotInGuild
	}
	g := s.guilds[gid]
	if g.Members[actor] != RoleLeader || actor == target || newRole >= RoleLeader || newRole < RoleMember {
		return ErrPermissionDenied
	}
	g.Members[target] = newRole
	return nil
}

func (s *SocialService) KickFromGuild(actor, target identity.CharacterID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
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
	return nil
}

func (s *SocialService) SendPrivateChat(from, to identity.CharacterID, text string) error {
	s.mu.RLock()
	gateID, online := s.onlineGate[to]
	s.mu.RUnlock()
	if !online {
		return ErrRecipientOffline
	}
	if s.deliver != nil {
		s.deliver(gateID, to, ChatMessage{Channel: ChannelPrivate, From: from, To: to, Text: text, SentAt: s.now()})
	}
	return nil
}

func (s *SocialService) SendPartyChat(from identity.CharacterID, text string) error {
	s.mu.RLock()
	pid, ok := s.charParty[from]
	if !ok {
		s.mu.RUnlock()
		return ErrNotInParty
	}
	p := s.parties[pid]
	type dst struct {
		gate string
		id   identity.CharacterID
	}
	var targets []dst
	for cid := range p.Members {
		if g, online := s.onlineGate[cid]; online {
			targets = append(targets, dst{gate: g, id: cid})
		}
	}
	s.mu.RUnlock()

	msg := ChatMessage{Channel: ChannelParty, From: from, GroupID: pid, Text: text, SentAt: s.now()}
	if s.deliver != nil {
		for _, t := range targets {
			s.deliver(t.gate, t.id, msg)
		}
	}
	return nil
}

func (s *SocialService) SendGuildChat(from identity.CharacterID, text string) error {
	s.mu.RLock()
	gid, ok := s.charGuild[from]
	if !ok {
		s.mu.RUnlock()
		return ErrNotInGuild
	}
	g := s.guilds[gid]
	type dst struct {
		gate string
		id   identity.CharacterID
	}
	var targets []dst
	for cid := range g.Members {
		if gID, online := s.onlineGate[cid]; online {
			targets = append(targets, dst{gate: gID, id: cid})
		}
	}
	s.mu.RUnlock()

	msg := ChatMessage{Channel: ChannelGuild, From: from, GroupID: gid, Text: text, SentAt: s.now()}
	if s.deliver != nil {
		for _, t := range targets {
			s.deliver(t.gate, t.id, msg)
		}
	}
	return nil
}
