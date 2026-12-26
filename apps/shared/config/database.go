package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Keep credentials outside gsgen's String and JSON methods.
type snapshot struct {
	public  *Config
	private databases
}

// AuthSettings holds Auth service configuration merged from base/env/secret TOML and env vars.
type AuthSettings struct {
	Addr          string `json:"addr"`
	GateSource    string `json:"gateSource"` // "etcd" | "static"
	EtcdPrefix    string `json:"etcdPrefix"`
	Servers       string `json:"servers"`
	TLSCert       string `json:"tlsCert"`
	TLSKey        string `json:"tlsKey"`
	AdminToken     string `json:"adminToken"`
	InternalToken  string `json:"internalToken"`
	QueueMaxOnline  int    `json:"queueMaxOnline"`
	QueueCapacity   int    `json:"queueCapacity"`
	QueueTTL        string `json:"queueTTL"`
	LoginIPLimit    int    `json:"loginIPLimit"`
	RegisterIPLimit int    `json:"registerIPLimit"`
}

// String redacts secrets so accidental logging never leaks credentials.
func (a AuthSettings) String() string {
	return fmt.Sprintf("AuthSettings{Addr:%q, GateSource:%q, EtcdPrefix:%q, TLSCert:%q, TLSKey:%q, AdminToken:[REDACTED], InternalToken:[REDACTED]}",
		a.Addr, a.GateSource, a.EtcdPrefix, a.TLSCert, a.TLSKey)
}

// GateSettings holds Gate service configuration merged from base/env/secret TOML and env vars.
type GateSettings struct {
	Host             string `json:"host"`
	PublicHost       string `json:"publicHost"`
	Port             string `json:"port"`
	TCPPort          string `json:"tcpPort"`
	KCPPort          string `json:"kcpPort"`
	KCPMigratePort   string `json:"kcpMigratePort"`
	KCPFEC           string `json:"kcpFec"`
	KCPKey           string `json:"kcpKey"`
	TLSCert          string `json:"tlsCert"`
	TLSKey           string `json:"tlsKey"`
	ServerID         string `json:"serverId"`
	AuthURL          string `json:"authUrl"`
	AuthCACert       string `json:"authCaCert"`
	AllowGuest       *bool  `json:"allowGuest"`
	DirectMove       *bool  `json:"directMove"`
	HandshakeTimeout    string `json:"handshakeTimeout"`
	LeaseInterval       string `json:"leaseInterval"`
	StatsInterval       string `json:"statsInterval"`
	MaxConnections      int    `json:"maxConnections"`
	RateLimitRPS        int    `json:"rateLimitRPS"`
	RateLimitBurst       int    `json:"rateLimitBurst"`
	RateLimitMaxStrikes  int    `json:"rateLimitMaxStrikes"`
	DrainTimeout         string `json:"drainTimeout"`
	AOIBudgetBytesPerSec int    `json:"aoiBudgetBytesPerSec"`
	AOIMaxVisible        int    `json:"aoiMaxVisible"`
	AOIRegionPruning     *bool  `json:"aoiRegionPruning"`
}

// String redacts secrets so accidental logging never leaks KCP keys.
func (g GateSettings) String() string {
	return fmt.Sprintf("GateSettings{Host:%q, PublicHost:%q, Port:%q, TCPPort:%q, KCPPort:%q, KCPFEC:%q, KCPKey:[REDACTED], ServerID:%q, AuthURL:%q}",
		g.Host, g.PublicHost, g.Port, g.TCPPort, g.KCPPort, g.KCPFEC, g.ServerID, g.AuthURL)
}

// AdminSettings 保存 GM、Ops 与安全治理控制台配置（冷启动密码与会话签名密钥仅从 secret.toml/环境变量注入且 String() 自动脱敏）。
type AdminSettings struct {
	Addr                  string `json:"addr"`
	AuthURL               string `json:"authUrl"`
	AuthCACert            string `json:"authCaCert"`
	TLSCert               string `json:"tlsCert"`
	TLSKey                string `json:"tlsKey"`
	BootstrapUsername     string `json:"bootstrapUsername"`
	BootstrapPassword     string `json:"bootstrapPassword"`
	SessionSecret         string `json:"sessionSecret"`
	SessionIdleTTL        string `json:"sessionIdleTTL"`
	SessionMaxTTL         string `json:"sessionMaxTTL"`
	RequireMFA            bool   `json:"requireMfa"`
	ApprovalGoldThreshold int64  `json:"approvalGoldThreshold"`
	MetricsTargets        string `json:"metricsTargets"`
}

// String redacts secrets so accidental logging never leaks credentials.
func (a AdminSettings) String() string {
	return fmt.Sprintf("AdminSettings{Addr:%q, AuthURL:%q, TLSCert:%q, TLSKey:%q, BootstrapUsername:%q, BootstrapPassword:[REDACTED], SessionSecret:[REDACTED], RequireMFA:%v, ApprovalGoldThreshold:%d}",
		a.Addr, a.AuthURL, a.TLSCert, a.TLSKey, a.BootstrapUsername, a.RequireMFA, a.ApprovalGoldThreshold)
}

// EventLogSettings configures standalone JSONL audit/item/currency/behavior event log files
// designed for Filebeat/Vector/FluentBit shipping to ELK/ClickHouse.
type EventLogSettings struct {
	Dir        string `json:"dir"`
	MaxSizeMB  int    `json:"maxSizeMB"`
	MaxBackups int    `json:"maxBackups"`
	MaxAgeDays int    `json:"maxAgeDays"`
}

// ClockSettings configures the unified logical game clock (timezone, daily/weekly reset anchor,
// and non-production QA time-offset guard).
type ClockSettings struct {
	Timezone           string `json:"timezone"`
	DailyResetHour     int    `json:"dailyResetHour"`
	DailyResetMinute   int    `json:"dailyResetMinute"`
	WeeklyResetWeekday int    `json:"weeklyResetWeekday"` // ISO-8601: 1=Monday .. 7=Sunday
	AllowTimeOffset    bool   `json:"allowTimeOffset"`
	TimeOffset         string `json:"timeOffset"`
}

// LogSettings configures runtime operational logging (dynamic level, text/json format, stdout/file output).
type LogSettings struct {
	Level  string `json:"level"`
	Format string `json:"format"`
	Output string `json:"output"`
	Dir    string `json:"dir"`
}

// WorldSettings configures a World spatial simulation node's realm/world scope,
// Dynamic Server Meshing slot identity, layerless city traffic relief thresholds,
// and E01 Ghost Entity overlap & hysteresis lock-free crossing parameters.
type WorldSettings struct {
	WorldID                string `json:"worldId"`
	MeshSlot               string `json:"meshSlot"`
	CityNoPlayerCollision  *bool  `json:"cityNoPlayerCollision"`
	CityBroadcastInterval  string `json:"cityBroadcastInterval"`
	CityOverflowHighPct    int    `json:"cityOverflowHighPct"`
	CityOverflowLowPct     int    `json:"cityOverflowLowPct"`
	CityOverflowCloseDelay string `json:"cityOverflowCloseDelay"`
	GhostOverlapCm         int    `json:"ghostOverlapCm"`
	HysteresisCm           int    `json:"hysteresisCm"`
	LockFreeCrossing       *bool  `json:"lockFreeCrossing"`
	RegionInterestPruning  *bool  `json:"regionInterestPruning"`
}

// TelemetrySettings configures E06 OpenTelemetry OTLP export and anti-cheat risk scoring thresholds.
type TelemetrySettings struct {
	OTLPEndpoint       string  `json:"otlpEndpoint"`
	SampleRate         float64 `json:"sampleRate"`
	ServiceNamespace   string  `json:"serviceNamespace"`
	AntiCheatEnabled   *bool   `json:"antiCheatEnabled"`
	AntiCheatKickScore int     `json:"antiCheatKickScore"`
}

type databases struct {
	Mongo     struct{ URI, Username, Password string }
	Redis     struct{ Addr, Username, Password string }
	Auth      AuthSettings
	Gate      GateSettings
	Admin     AdminSettings
	EventLog  EventLogSettings
	Clock     ClockSettings
	Log       LogSettings
	World     WorldSettings
	Telemetry TelemetrySettings
}

func (d *databases) applyEnv() {
	for name, dst := range map[string]*string{
		"GRAIN_MONGO_URI":              &d.Mongo.URI,
		"GRAIN_MONGO_USERNAME":         &d.Mongo.Username,
		"GRAIN_MONGO_PASSWORD":         &d.Mongo.Password,
		"GRAIN_REDIS_ADDR":             &d.Redis.Addr,
		"GRAIN_REDIS_USERNAME":         &d.Redis.Username,
		"GRAIN_REDIS_PASSWORD":         &d.Redis.Password,
		"GRAIN_AUTH_ADDR":              &d.Auth.Addr,
		"GRAIN_AUTH_GATE_SOURCE":       &d.Auth.GateSource,
		"GRAIN_AUTH_ETCD_PREFIX":       &d.Auth.EtcdPrefix,
		"GRAIN_AUTH_SERVERS":           &d.Auth.Servers,
		"GRAIN_AUTH_TLS_CERT":          &d.Auth.TLSCert,
		"GRAIN_AUTH_TLS_KEY":           &d.Auth.TLSKey,
		"GRAIN_AUTH_ADMIN_TOKEN":       &d.Auth.AdminToken,
		"GRAIN_AUTH_INTERNAL_TOKEN":    &d.Auth.InternalToken,
		"GRAIN_AUTH_QUEUE_TTL":         &d.Auth.QueueTTL,
		"GRAIN_GATE_HOST":              &d.Gate.Host,
		"GRAIN_GATE_PUBLIC_HOST":       &d.Gate.PublicHost,
		"GRAIN_GATE_PORT":              &d.Gate.Port,
		"GRAIN_GATE_TCP_PORT":          &d.Gate.TCPPort,
		"GRAIN_GATE_KCP_PORT":          &d.Gate.KCPPort,
		"GRAIN_GATE_KCP_MIGRATE_PORT":  &d.Gate.KCPMigratePort,
		"GRAIN_GATE_KCP_FEC":           &d.Gate.KCPFEC,
		"GRAIN_GATE_KCP_KEY":           &d.Gate.KCPKey,
		"GRAIN_GATE_TLS_CERT":          &d.Gate.TLSCert,
		"GRAIN_GATE_TLS_KEY":           &d.Gate.TLSKey,
		"GRAIN_GATE_SERVER_ID":         &d.Gate.ServerID,
		"GRAIN_AUTH_URL":               &d.Gate.AuthURL,
		"GRAIN_AUTH_CA_CERT":           &d.Gate.AuthCACert,
		"GRAIN_GATE_HANDSHAKE_TIMEOUT": &d.Gate.HandshakeTimeout,
		"GRAIN_GATE_LEASE_INTERVAL":    &d.Gate.LeaseInterval,
		"GRAIN_GATE_STATS_INTERVAL":    &d.Gate.StatsInterval,
		"GRAIN_GATE_DRAIN_TIMEOUT":     &d.Gate.DrainTimeout,
		"GRAIN_ADMIN_ADDR":               &d.Admin.Addr,
		"GRAIN_ADMIN_AUTH_URL":           &d.Admin.AuthURL,
		"GRAIN_ADMIN_AUTH_CA_CERT":       &d.Admin.AuthCACert,
		"GRAIN_ADMIN_TLS_CERT":           &d.Admin.TLSCert,
		"GRAIN_ADMIN_TLS_KEY":            &d.Admin.TLSKey,
		"GRAIN_ADMIN_BOOTSTRAP_USERNAME": &d.Admin.BootstrapUsername,
		"GRAIN_ADMIN_BOOTSTRAP_PASSWORD": &d.Admin.BootstrapPassword,
		"GRAIN_ADMIN_SESSION_SECRET":     &d.Admin.SessionSecret,
		"GRAIN_ADMIN_SESSION_IDLE_TTL":   &d.Admin.SessionIdleTTL,
		"GRAIN_ADMIN_SESSION_MAX_TTL":    &d.Admin.SessionMaxTTL,
		"GRAIN_ADMIN_METRICS_TARGETS":    &d.Admin.MetricsTargets,
		"GRAIN_EVENTLOG_DIR":           &d.EventLog.Dir,
		"GRAIN_CLOCK_TIMEZONE":         &d.Clock.Timezone,
		"GRAIN_CLOCK_TIME_OFFSET":      &d.Clock.TimeOffset,
		"GRAIN_LOG_LEVEL":              &d.Log.Level,
		"GRAIN_LOG_FORMAT":             &d.Log.Format,
		"GRAIN_LOG_OUTPUT":             &d.Log.Output,
		"GRAIN_LOG_DIR":                &d.Log.Dir,
		"GRAIN_WORLD_ID":                        &d.World.WorldID,
		"GRAIN_WORLD_MESH_SLOT":                 &d.World.MeshSlot,
		"GRAIN_WORLD_CITY_BROADCAST_INTERVAL":   &d.World.CityBroadcastInterval,
		"GRAIN_WORLD_CITY_OVERFLOW_CLOSE_DELAY": &d.World.CityOverflowCloseDelay,
		"GRAIN_OTLP_ENDPOINT":                   &d.Telemetry.OTLPEndpoint,
		"GRAIN_OTLP_SERVICE_NAMESPACE":          &d.Telemetry.ServiceNamespace,
	} {
		if v, ok := os.LookupEnv(name); ok {
			*dst = v
		}
	}
	for name, dst := range map[string]*int{
		"GRAIN_EVENTLOG_MAX_SIZE_MB":       &d.EventLog.MaxSizeMB,
		"GRAIN_EVENTLOG_MAX_BACKUPS":       &d.EventLog.MaxBackups,
		"GRAIN_EVENTLOG_MAX_AGE_DAYS":      &d.EventLog.MaxAgeDays,
		"GRAIN_CLOCK_DAILY_RESET_HOUR":     &d.Clock.DailyResetHour,
		"GRAIN_CLOCK_DAILY_RESET_MINUTE":   &d.Clock.DailyResetMinute,
		"GRAIN_CLOCK_WEEKLY_RESET_WEEKDAY": &d.Clock.WeeklyResetWeekday,
		"GRAIN_GATE_MAX_CONNECTIONS":       &d.Gate.MaxConnections,
		"GRAIN_GATE_RATE_LIMIT_RPS":        &d.Gate.RateLimitRPS,
		"GRAIN_GATE_RATE_LIMIT_BURST":        &d.Gate.RateLimitBurst,
		"GRAIN_GATE_RATE_LIMIT_STRIKES":      &d.Gate.RateLimitMaxStrikes,
		"GRAIN_GATE_AOI_BUDGET_BYTES_PER_SEC": &d.Gate.AOIBudgetBytesPerSec,
		"GRAIN_GATE_AOI_MAX_VISIBLE":         &d.Gate.AOIMaxVisible,
		"GRAIN_AUTH_QUEUE_MAX_ONLINE":        &d.Auth.QueueMaxOnline,
		"GRAIN_AUTH_QUEUE_CAPACITY":          &d.Auth.QueueCapacity,
		"GRAIN_AUTH_LOGIN_IP_LIMIT":          &d.Auth.LoginIPLimit,
		"GRAIN_AUTH_REGISTER_IP_LIMIT":       &d.Auth.RegisterIPLimit,
		"GRAIN_WORLD_CITY_OVERFLOW_HIGH_PCT": &d.World.CityOverflowHighPct,
		"GRAIN_WORLD_CITY_OVERFLOW_LOW_PCT":  &d.World.CityOverflowLowPct,
		"GRAIN_WORLD_GHOST_OVERLAP_CM":       &d.World.GhostOverlapCm,
		"GRAIN_WORLD_HYSTERESIS_CM":          &d.World.HysteresisCm,
		"GRAIN_ANTICHEAT_KICK_SCORE":         &d.Telemetry.AntiCheatKickScore,
	} {
		if raw, ok := os.LookupEnv(name); ok {
			if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
				*dst = n
			}
		}
	}
	if raw, ok := os.LookupEnv("GRAIN_CLOCK_ALLOW_TIME_OFFSET"); ok {
		if b, err := strconv.ParseBool(raw); err == nil {
			d.Clock.AllowTimeOffset = b
		}
	}
	if raw, ok := os.LookupEnv("GRAIN_GATE_ALLOW_GUEST"); ok {
		if b, err := strconv.ParseBool(raw); err == nil {
			d.Gate.AllowGuest = &b
		}
	}
	if raw, ok := os.LookupEnv("GRAIN_GATE_DIRECT_MOVE"); ok {
		if b, err := strconv.ParseBool(raw); err == nil {
			d.Gate.DirectMove = &b
		}
	}
	if raw, ok := os.LookupEnv("GRAIN_GATE_AOI_REGION_PRUNING"); ok {
		if b, err := strconv.ParseBool(raw); err == nil {
			d.Gate.AOIRegionPruning = &b
		}
	}
	if raw, ok := os.LookupEnv("GRAIN_ADMIN_REQUIRE_MFA"); ok {
		if b, err := strconv.ParseBool(raw); err == nil {
			d.Admin.RequireMFA = b
		}
	}
	if raw, ok := os.LookupEnv("GRAIN_WORLD_CITY_NO_PLAYER_COLLISION"); ok {
		if b, err := strconv.ParseBool(raw); err == nil {
			d.World.CityNoPlayerCollision = &b
		}
	}
	if raw, ok := os.LookupEnv("GRAIN_WORLD_LOCKFREE_CROSSING"); ok {
		if b, err := strconv.ParseBool(raw); err == nil {
			d.World.LockFreeCrossing = &b
		}
	}
	if raw, ok := os.LookupEnv("GRAIN_WORLD_REGION_INTEREST_PRUNING"); ok {
		if b, err := strconv.ParseBool(raw); err == nil {
			d.World.RegionInterestPruning = &b
		}
	}
	if raw, ok := os.LookupEnv("GRAIN_ANTICHEAT_ENABLED"); ok {
		if b, err := strconv.ParseBool(raw); err == nil {
			d.Telemetry.AntiCheatEnabled = &b
		}
	}
	if raw, ok := os.LookupEnv("GRAIN_OTLP_SAMPLE_RATE"); ok {
		if f, err := strconv.ParseFloat(raw, 64); err == nil && f >= 0 && f <= 1 {
			d.Telemetry.SampleRate = f
		}
	}
	if raw, ok := os.LookupEnv("GRAIN_ADMIN_APPROVAL_GOLD_THRESHOLD"); ok {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			d.Admin.ApprovalGoldThreshold = n
		}
	}
}

// Mongo returns connection parameters after a successful Reload.
func Mongo() (uri, username, password string) {
	m := globalConfig.Load().private.Mongo
	return m.URI, m.Username, m.Password
}

// Redis returns connection parameters after a successful Reload.
func Redis() (addr, username, password string) {
	r := globalConfig.Load().private.Redis
	return r.Addr, r.Username, r.Password
}

// Auth returns Auth service parameters after a successful Reload.
func Auth() AuthSettings {
	return globalConfig.Load().private.Auth
}

// GateConfig returns Gate service parameters after a successful Reload.
func GateConfig() GateSettings {
	s := globalConfig.Load()
	if s == nil {
		return GateSettings{}
	}
	g := s.private.Gate
	if g.AllowGuest != nil {
		v := *g.AllowGuest
		g.AllowGuest = &v
	}
	if g.DirectMove != nil {
		v := *g.DirectMove
		g.DirectMove = &v
	}
	if g.AOIRegionPruning != nil {
		v := *g.AOIRegionPruning
		g.AOIRegionPruning = &v
	}
	return g
}

// Admin returns GM/Ops management console settings after a successful Reload.
func Admin() AdminSettings {
	s := globalConfig.Load()
	if s == nil {
		return AdminSettings{}
	}
	return s.private.Admin
}

// EventLog returns standalone JSONL audit/telemetry log settings after a successful Reload.
func EventLog() EventLogSettings {
	s := globalConfig.Load()
	if s == nil {
		return EventLogSettings{}
	}
	return s.private.EventLog
}

// Clock returns unified game logic clock settings after a successful Reload.
func Clock() ClockSettings {
	s := globalConfig.Load()
	if s == nil {
		return ClockSettings{}
	}
	return s.private.Clock
}

// Log returns runtime operational log settings after a successful Reload.
func Log() LogSettings {
	s := globalConfig.Load()
	if s == nil {
		return LogSettings{}
	}
	return s.private.Log
}

// World returns World spatial simulation settings after a successful Reload.
func World() WorldSettings {
	s := globalConfig.Load()
	if s == nil {
		return WorldSettings{}
	}
	w := s.private.World
	if w.CityNoPlayerCollision != nil {
		v := *w.CityNoPlayerCollision
		w.CityNoPlayerCollision = &v
	}
	if w.LockFreeCrossing != nil {
		v := *w.LockFreeCrossing
		w.LockFreeCrossing = &v
	}
	if w.RegionInterestPruning != nil {
		v := *w.RegionInterestPruning
		w.RegionInterestPruning = &v
	}
	return w
}

// Telemetry returns OpenTelemetry OTLP and anti-cheat risk configuration after a successful Reload.
func Telemetry() TelemetrySettings {
	s := globalConfig.Load()
	if s == nil {
		return TelemetrySettings{}
	}
	t := s.private.Telemetry
	if t.AntiCheatEnabled != nil {
		v := *t.AntiCheatEnabled
		t.AntiCheatEnabled = &v
	}
	return t
}

// ZoneID returns the realm/zone ID (0..31) used to partition 63-bit Snowflake IDs across realms.
// Environment variable GRAIN_ZONE_ID overrides the TOML zoneId setting when set.
func ZoneID() uint64 {
	if raw, ok := os.LookupEnv("GRAIN_ZONE_ID"); ok {
		if n, err := strconv.ParseUint(raw, 10, 64); err == nil {
			return n
		}
	}
	if cfg := Get(); cfg != nil {
		return cfg.GetZoneId()
	}
	return 0
}

// TableDir returns the Excel configuration table directory.
// Environment variable GRAIN_TABLE_DIR overrides the TOML tableDir setting when set.
// Relative paths are checked against CWD first, then resolved relative to the repo root
// of the loaded config file (e.g. when launching bin/game from bin/).
func TableDir() string {
	dir := "table"
	if raw, ok := os.LookupEnv("GRAIN_TABLE_DIR"); ok && strings.TrimSpace(raw) != "" {
		dir = strings.TrimSpace(raw)
	} else if cfg := Get(); cfg != nil && strings.TrimSpace(cfg.GetTableDir()) != "" {
		dir = strings.TrimSpace(cfg.GetTableDir())
	}
	if filepath.IsAbs(dir) {
		return dir
	}
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		return dir
	}
	for _, cfgFile := range globalConfigFiles {
		if cfgFile == "" {
			continue
		}
		// Config files typically live under <root>/config/*.toml -> check <root>/<dir>.
		candidate := filepath.Join(filepath.Dir(filepath.Dir(cfgFile)), dir)
		if st, err := os.Stat(candidate); err == nil && st.IsDir() {
			return candidate
		}
	}
	parentCandidate := filepath.Join("..", dir)
	if st, err := os.Stat(parentCandidate); err == nil && st.IsDir() {
		return parentCandidate
	}
	return dir
}

// ParseDurationOr parses a positive Go duration string, returning fallback when empty or invalid.
func ParseDurationOr(raw string, fallback time.Duration) time.Duration {
	if s := strings.TrimSpace(raw); s != "" {
		if d, err := time.ParseDuration(s); err == nil && d > 0 {
			return d
		}
	}
	return fallback
}
