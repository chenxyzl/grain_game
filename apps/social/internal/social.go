// Package social 实现好友、跨 Gate 聊天投递、队伍（含队长移交）与公会权限管理。
// 各子域严格按 Actor 粒度拆分：FriendBook（归属 FriendActor）、PartyState（归属 PartyActor）、
// GuildState（归属 GuildActor），全程无锁且互不携带无关状态。
package social

import (
	"errors"
	"time"

	"grain_game/apps/shared/identity"
)

const (
	minGuildNameRunes = 2
	maxGuildNameRunes = 24

	storeOpTimeout    = 3 * time.Second
	actorLoadTimeout  = 5 * time.Second
	actorFlushTimeout = 3 * time.Second

	guildActionSetRole = "set_role"
	guildActionKick    = "kick"

	charActorPrefix = "c:"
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

func defaultClock(now func() time.Time) func() time.Time {
	if now != nil {
		return now
	}
	return func() time.Time { return time.Now().UTC() }
}
