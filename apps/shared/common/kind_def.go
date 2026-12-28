package common

const (
	GateKind    = "gate"
	SessionKind = "session"
	AccountKind  = "account"
	PlayerKind   = "player"
	AvatarKind   = "avatar"
	NPCKind      = "npc"
	EastKind         = "region_east"
	WestKind         = "region_west"
	EstateKind       = "estate"
	FriendKind       = "friend"
	PartyKind        = "party"
	GuildKind        = "guild"
	MatchPoolKind    = "match_pool"
	AuctionShardKind = "auction_shard"
	TradeSessionKind = "trade_session"
	AdminKind        = "game_admin"
	SeasonRankKind   = "season_rank"
	SchedulerKind    = "scheduler"
	CombatKind         = "combat"
	RaidKind           = "raid"
	BattlefieldKind    = "battlefield"
	NodeOpsAgentKind   = "node_ops_agent"
	WorldBootstrapKind = "world_bootstrap"
	MeshControllerKind = "mesh_controller"
	MeshRegionBaseKind = "mesh_region"
	MeshCombatBaseKind = "mesh_combat"

	// Ops runtime config target selectors shared across Admin, Gate, Game, and World nodes.
	OpsTargetAll   = "all"
	OpsTargetGame  = "game"
	OpsTargetGate  = "gate"
	OpsTargetWorld = "world"

	// AdminSingletonName is the canonical actor name for the singleton Game AdminActor.
	AdminSingletonName = "singleton"
	// SchedulerSingletonName is the canonical actor name for the cluster-wide singleton SchedulerActor.
	SchedulerSingletonName = "singleton"
	// SeasonRankSingletonName is the canonical actor name for the singleton SeasonRankActor.
	SeasonRankSingletonName = "global"
	// MeshControllerSingletonName is the canonical actor name for the lock-free Dynamic Server Meshing control plane.
	MeshControllerSingletonName = "singleton"

	// GateEndpointsExtKey is the Grain SetNodeExtData subKey under which each Gate publishes
	// its externally reachable multi-protocol endpoints in etcd (bound to the node's etcd lease).
	GateEndpointsExtKey = "gate_endpoints"

	// TableReleaseExtKey is the Grain SetNodeExtData subKey under which each node publishes
	// its currently loaded Excel configuration table version & SHA-256 ACK in etcd.
	TableReleaseExtKey = "table_release"

	// MeshTopologyExtKey is the Grain SetNodeExtData subKey under which the MeshController publishes
	// the authoritative Dynamic Server Meshing topology and city overflow state in etcd.
	MeshTopologyExtKey = "mesh_topology"
)

// GateEndpointRecord describes a single Gate node's advertised protocol endpoints in etcd.
type GateEndpointRecord struct {
	ServerID string `json:"serverId"`
	WS       string `json:"ws,omitempty"`
	TCP      string `json:"tcp,omitempty"`
	KCP      string `json:"kcp,omitempty"`
}

// TableNodeAckRecord describes a cluster node's active configuration table version and last reload status.
type TableNodeAckRecord struct {
	NodeID       uint64 `json:"nodeId"`
	Role         string `json:"role"`
	Version      string `json:"version"`
	SHA256       string `json:"sha256"`
	FileCount    int    `json:"fileCount"`
	LoadedAtUnix int64  `json:"loadedAtUnix"`
	LastError    string `json:"lastError,omitempty"`
}
