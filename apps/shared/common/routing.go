package common

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	// DefaultWorldID is the fallback world identifier when no explicit worldId is configured.
	DefaultWorldID = "w1"
	// DefaultTradeScope is the default auction scope when no per-server scope is specified.
	DefaultTradeScope = "global"
	// DefaultMatchMode is the fallback match pool mode when omitted.
	DefaultMatchMode = "arena"
	// AuctionShardCount defines the fixed shard count per trade scope for horizontal auction scaling.
	AuctionShardCount = 16

	// CombatOverworldActorName is the canonical actor name for the overworld CombatActor inside a World scope.
	CombatOverworldActorName = "overworld"
	combatRegionActorPrefix  = "region:"
	raidActorPrefix          = "raid:"
	battlefieldActorPrefix   = "bf:"

	charActorPrefix      = "c:"
	partyActorPrefix     = "party:"
	guildActorPrefix     = "guild:"
	matchPoolActorPrefix = "pool:"
	tradeSessionPrefix   = "ts:"
	auctionShardInfix    = ":shard:"
	worldKindSep         = ":"
	meshSlotKindInfix    = ":mesh:"
	estateIDSep          = ":"
	listingRouteSep      = "|"
	listingShardPrefix   = "s"
	listingSeqPrefix     = "auc_"
	matchIDSep           = "_"
)

// WorldScopedKind resolves the Grain Actor Kind for a world-bound entity (Avatar/NPC/Region/Combat).
// When worldID is empty (single-world test or default unscoped mode), baseKind is returned unchanged;
// when worldID is non-empty (e.g. "s1", "s2"), "<worldID>:<baseKind>" isolates multiple World
// instances sharing one Grain/etcd cluster with zero cross-world routing collision.
func WorldScopedKind(worldID, baseKind string) string {
	w := strings.TrimSpace(worldID)
	if w == "" {
		return baseKind
	}
	return w + worldKindSep + baseKind
}

// MeshSlotKind resolves the explicit slot-pinned Grain Actor Kind for Dynamic Server Meshing
// ("<worldID>:mesh:<slotID>:<baseKind>"), ensuring newly started World nodes never perturb
// existing slots via Rendezvous hash churn and allowing controlled live state handover.
func MeshSlotKind(worldID, slotID, baseKind string) string {
	w := strings.TrimSpace(worldID)
	if w == "" {
		w = DefaultWorldID
	}
	s := strings.TrimSpace(slotID)
	return w + meshSlotKindInfix + s + worldKindSep + baseKind
}

// MeshSlotRegionKind returns the slot-pinned RegionActor Kind hosted by a specific World mesh slot.
func MeshSlotRegionKind(worldID, slotID string) string {
	return MeshSlotKind(worldID, slotID, MeshRegionBaseKind)
}

// MeshSlotCombatKind returns the slot-pinned CombatActor Kind hosted by a specific World mesh slot.
func MeshSlotCombatKind(worldID, slotID string) string {
	return MeshSlotKind(worldID, slotID, MeshCombatBaseKind)
}

// CombatRegionActorName builds the region-sharded CombatActor name ("region:<regionID>")
// reserved for horizontal overworld combat scaling beyond a single overworld CombatActor.
func CombatRegionActorName(regionID string) string {
	id := strings.TrimSpace(regionID)
	if id == "" {
		return CombatOverworldActorName
	}
	if strings.HasPrefix(id, combatRegionActorPrefix) {
		return id
	}
	return combatRegionActorPrefix + id
}

// RaidActorName returns the canonical isolated actor name ("raid:<instanceID>") for a World RaidActor.
func RaidActorName(instanceID string) string {
	id := strings.TrimSpace(instanceID)
	if id == "" {
		return ""
	}
	if strings.HasPrefix(id, raidActorPrefix) {
		return id
	}
	return raidActorPrefix + id
}

// BattlefieldActorName returns the canonical isolated actor name ("bf:<battleID>") for a World BattlefieldActor.
func BattlefieldActorName(battleID string) string {
	id := strings.TrimSpace(battleID)
	if id == "" {
		return ""
	}
	if strings.HasPrefix(id, battlefieldActorPrefix) {
		return id
	}
	return battlefieldActorPrefix + id
}

// FormalCharActorName returns the canonical actor name ("c:<charID>") for character-owned actors.
func FormalCharActorName(charID int64) string {
	return charActorPrefix + strconv.FormatInt(charID, 10)
}

// EstateActorName builds the deterministic sharded EstateActor name ("<worldId>:<plotId>").
// If plotOrEstateID already contains a "<worldId>:" prefix, it is returned normalized as-is.
func EstateActorName(worldID, plotOrEstateID string) string {
	id := strings.TrimSpace(plotOrEstateID)
	if id == "" {
		return ""
	}
	if strings.Contains(id, estateIDSep) {
		return id
	}
	w := strings.TrimSpace(worldID)
	if w == "" {
		w = DefaultWorldID
	}
	return w + estateIDSep + id
}

// ParseEstateActorName extracts (worldID, plotID) from an EstateActor name ("<worldId>:<plotId>").
func ParseEstateActorName(actorName string) (worldID, plotID string) {
	w, p, ok := strings.Cut(strings.TrimSpace(actorName), estateIDSep)
	if !ok {
		return DefaultWorldID, strings.TrimSpace(actorName)
	}
	if w == "" {
		w = DefaultWorldID
	}
	return w, p
}

// FriendActorName returns the sharded FriendActor name for a character ("c:<charID>").
func FriendActorName(charID int64) string {
	return FormalCharActorName(charID)
}

// PartyActorName returns the sharded PartyActor name ("party:<partyID>").
func PartyActorName(partyID string) string {
	id := strings.TrimSpace(partyID)
	if strings.HasPrefix(id, partyActorPrefix) {
		return id
	}
	return partyActorPrefix + id
}

// ParsePartyActorName strips the "party:" prefix to yield the canonical party ID.
func ParsePartyActorName(actorName string) string {
	return strings.TrimPrefix(strings.TrimSpace(actorName), partyActorPrefix)
}

// GuildActorName returns the sharded GuildActor name ("guild:<guildID>").
func GuildActorName(guildID string) string {
	id := strings.TrimSpace(guildID)
	if strings.HasPrefix(id, guildActorPrefix) {
		return id
	}
	return guildActorPrefix + id
}

// ParseGuildActorName strips the "guild:" prefix to yield the canonical guild ID.
func ParseGuildActorName(actorName string) string {
	return strings.TrimPrefix(strings.TrimSpace(actorName), guildActorPrefix)
}

// MatchPoolActorName returns the sharded MatchPoolActor name ("pool:<mode>").
func MatchPoolActorName(mode string) string {
	m := strings.TrimSpace(mode)
	if m == "" {
		m = DefaultMatchMode
	}
	if strings.HasPrefix(m, matchPoolActorPrefix) {
		return m
	}
	return matchPoolActorPrefix + m
}

// ParseMatchPoolActorName strips the "pool:" prefix to yield the pool mode.
func ParseMatchPoolActorName(actorName string) string {
	m := strings.TrimPrefix(strings.TrimSpace(actorName), matchPoolActorPrefix)
	if m == "" {
		return DefaultMatchMode
	}
	return m
}

// FormatMatchID embeds the mode prefix into a match ID ("<mode>_<seq>") for O(1) pool routing.
func FormatMatchID(mode string, seq uint64) string {
	m := strings.TrimSpace(mode)
	if m == "" {
		m = DefaultMatchMode
	}
	return fmt.Sprintf("%s%s%d", m, matchIDSep, seq)
}

// ModeFromMatchID extracts the match pool mode from a match ID ("<mode>_<seq>").
func ModeFromMatchID(matchID string) string {
	prefix, _, ok := strings.Cut(strings.TrimSpace(matchID), matchIDSep)
	if !ok || prefix == "" {
		return DefaultMatchMode
	}
	return prefix
}

// AuctionShardForItem computes a deterministic shard bucket [0, AuctionShardCount) from category or item UID.
func AuctionShardForItem(category uint32, itemUID int64) int {
	if category > 0 {
		return int(category % AuctionShardCount)
	}
	if itemUID < 0 {
		itemUID = -itemUID
	}
	return int(itemUID % AuctionShardCount)
}

// AuctionShardActorName returns the sharded AuctionShardActor name ("<scope>:shard:<N>").
func AuctionShardActorName(scopeID string, shard int) string {
	scope := strings.TrimSpace(scopeID)
	if scope == "" {
		scope = DefaultTradeScope
	}
	if shard < 0 {
		shard = -shard
	}
	shard %= AuctionShardCount
	return scope + auctionShardInfix + strconv.Itoa(shard)
}

// ParseAuctionShardActorName extracts (scopeID, shard) from an AuctionShardActor name.
func ParseAuctionShardActorName(actorName string) (scopeID string, shard int, ok bool) {
	scope, rest, found := strings.Cut(strings.TrimSpace(actorName), auctionShardInfix)
	if !found || scope == "" {
		return DefaultTradeScope, 0, false
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n < 0 || n >= AuctionShardCount {
		return scope, 0, false
	}
	return scope, n, true
}

// FormatAuctionListingID encodes scope and shard into a listing ID ("<scope>|s<N>|auc_<seq>")
// so CancelAuction and BuyoutAuction route directly to the owning AuctionShardActor in O(1).
func FormatAuctionListingID(scopeID string, shard int, seq uint64) string {
	scope := strings.TrimSpace(scopeID)
	if scope == "" {
		scope = DefaultTradeScope
	}
	if shard < 0 {
		shard = -shard
	}
	shard %= AuctionShardCount
	return fmt.Sprintf("%s%s%s%d%s%s%d", scope, listingRouteSep, listingShardPrefix, shard, listingRouteSep, listingSeqPrefix, seq)
}

// ParseAuctionListingRoute extracts (scopeID, shard) from an auction listing ID.
func ParseAuctionListingRoute(listingID string) (scopeID string, shard int, ok bool) {
	parts := strings.Split(strings.TrimSpace(listingID), listingRouteSep)
	if len(parts) != 3 || parts[0] == "" || !strings.HasPrefix(parts[1], listingShardPrefix) {
		return DefaultTradeScope, 0, false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(parts[1], listingShardPrefix))
	if err != nil || n < 0 || n >= AuctionShardCount {
		return DefaultTradeScope, 0, false
	}
	return parts[0], n, true
}

// TradeSessionActorName returns the deterministic actor name ("ts:<minChar>_<maxChar>") for a direct 1v1 trade pair.
func TradeSessionActorName(charA, charB int64) string {
	if charA > charB {
		charA, charB = charB, charA
	}
	return fmt.Sprintf("%s%d_%d", tradeSessionPrefix, charA, charB)
}
