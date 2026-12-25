package common

const (
	GateKind    = "gate"
	SessionKind = "session"
	AccountKind  = "account"
	PlayerKind   = "player"
	AvatarKind   = "avatar"
	NPCKind      = "npc"
	EastKind     = "region_east"
	WestKind     = "region_west"
	EstateKind   = "estate"
	SocialKind   = "social"
	MatchKind    = "match"
	TradeKind      = "trade"
	AdminKind      = "game_admin"
	SeasonRankKind = "season_rank"
	SchedulerKind  = "scheduler"
	CombatKind     = "combat"

	// AdminSingletonName is the canonical actor name for the singleton Game AdminActor.
	AdminSingletonName = "singleton"
	// SchedulerSingletonName is the canonical actor name for the cluster-wide singleton SchedulerActor.
	SchedulerSingletonName = "singleton"
	// SeasonRankSingletonName is the canonical actor name for the singleton SeasonRankActor.
	SeasonRankSingletonName = "global"

	// GateEndpointsExtKey is the Grain SetNodeExtData subKey under which each Gate publishes
	// its externally reachable multi-protocol endpoints in etcd (bound to the node's etcd lease).
	GateEndpointsExtKey = "gate_endpoints"
)

// GateEndpointRecord describes a single Gate node's advertised protocol endpoints in etcd.
type GateEndpointRecord struct {
	ServerID string `json:"serverId"`
	WS       string `json:"ws,omitempty"`
	TCP      string `json:"tcp,omitempty"`
	KCP      string `json:"kcp,omitempty"`
}
