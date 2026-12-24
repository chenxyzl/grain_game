package config

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestDatabaseConfig(t *testing.T) {
	old, files := globalConfig.Load(), globalConfigFiles
	defer func() { globalConfig.Store(old); Init(files...) }()
	for _, key := range []string{
		"GRAIN_MONGO_URI", "GRAIN_MONGO_USERNAME", "GRAIN_MONGO_PASSWORD",
		"GRAIN_REDIS_ADDR", "GRAIN_REDIS_USERNAME", "GRAIN_REDIS_PASSWORD",
		"GRAIN_AUTH_ADDR", "GRAIN_AUTH_GATE_SOURCE", "GRAIN_AUTH_ETCD_PREFIX", "GRAIN_AUTH_SERVERS",
		"GRAIN_AUTH_TLS_CERT", "GRAIN_AUTH_TLS_KEY", "GRAIN_AUTH_ADMIN_TOKEN", "GRAIN_AUTH_INTERNAL_TOKEN",
		"GRAIN_GATE_HOST", "GRAIN_GATE_PUBLIC_HOST", "GRAIN_GATE_PORT", "GRAIN_GATE_TCP_PORT",
		"GRAIN_GATE_KCP_PORT", "GRAIN_GATE_KCP_FEC", "GRAIN_GATE_KCP_KEY",
		"GRAIN_GATE_TLS_CERT", "GRAIN_GATE_TLS_KEY", "GRAIN_GATE_SERVER_ID",
		"GRAIN_AUTH_URL", "GRAIN_AUTH_CA_CERT", "GRAIN_GATE_ALLOW_GUEST", "GRAIN_GATE_DIRECT_MOVE",
		"GRAIN_GATE_HANDSHAKE_TIMEOUT", "GRAIN_GATE_LEASE_INTERVAL", "GRAIN_GATE_STATS_INTERVAL",
		"GRAIN_ADMIN_ADDR", "GRAIN_ADMIN_AUTH_URL", "GRAIN_ADMIN_AUTH_CA_CERT",
		"GRAIN_ADMIN_TLS_CERT", "GRAIN_ADMIN_TLS_KEY",
		"GRAIN_ADMIN_BOOTSTRAP_USERNAME", "GRAIN_ADMIN_BOOTSTRAP_PASSWORD", "GRAIN_ADMIN_SESSION_SECRET",
		"GRAIN_ADMIN_SESSION_IDLE_TTL", "GRAIN_ADMIN_SESSION_MAX_TTL",
		"GRAIN_ADMIN_REQUIRE_MFA", "GRAIN_ADMIN_APPROVAL_GOLD_THRESHOLD",
		"GRAIN_ADMIN_METRICS_TARGETS",
	} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GRAIN_MONGO_PASSWORD", "env-secret")
	t.Setenv("GRAIN_AUTH_ADMIN_TOKEN", "env-admin-secret")
	t.Setenv("GRAIN_AUTH_GATE_SOURCE", "static")
	t.Setenv("GRAIN_GATE_KCP_KEY", "env-kcp-secret")
	t.Setenv("GRAIN_ADMIN_BOOTSTRAP_USERNAME", "root_admin")
	t.Setenv("GRAIN_ADMIN_BOOTSTRAP_PASSWORD", "env-bootstrap-secret")
	t.Setenv("GRAIN_ADMIN_SESSION_SECRET", "env-session-secret")
	path := t.TempDir() + "/secret.toml"
	write := func(data string) {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`[mongo]
uri="test-uri"
username="user"
password="file-secret"
[redis]
addr="localhost:6379"
username="default"
password="redis-secret"
[auth]
addr="127.0.0.1:9443"
tlsCert="/tmp/cert.pem"
tlsKey="/tmp/key.pem"
adminToken="file-admin-secret"
internalToken="file-internal-secret"`)
	Init("../../../config/base.toml", "../../../config/dev.toml", path)
	if err := Reload(); err != nil {
		t.Fatal(err)
	}
	u, n, p := Mongo()
	a, r, q := Redis()
	authCfg := Auth()
	gateCfg := GateConfig()
	if u != "test-uri" || n != "user" || p != "env-secret" || a != "localhost:6379" || r != "default" || q != "redis-secret" || Get().GetApp() != "grain_game_dev" {
		t.Fatal("unexpected merged settings")
	}
	if authCfg.Addr != "127.0.0.1:9443" || authCfg.TLSCert != "/tmp/cert.pem" || authCfg.TLSKey != "/tmp/key.pem" || authCfg.AdminToken != "env-admin-secret" || authCfg.InternalToken != "file-internal-secret" || authCfg.GateSource != "static" {
		t.Fatalf("unexpected auth settings: %+v", authCfg)
	}
	if gateCfg.KCPKey != "env-kcp-secret" {
		t.Fatalf("unexpected gate kcp key: %q", gateCfg.KCPKey)
	}
	if strings.Contains(fmt.Sprintf("%v", Get()), "secret") {
		t.Fatal("credentials in public config")
	}
	if strings.Contains(authCfg.String(), "secret") {
		t.Fatal("auth secrets leaked in String()")
	}
	if strings.Contains(gateCfg.String(), "secret") {
		t.Fatal("gate secrets leaked in String()")
	}
	if Admin().BootstrapUsername != "root_admin" || Admin().BootstrapPassword != "env-bootstrap-secret" || Admin().SessionSecret != "env-session-secret" || strings.Contains(Admin().String(), "secret") {
		t.Fatalf("admin secret redaction or env override failed: %+v", Admin().String())
	}

	// Verify base + dev defaults and base + release overrides without env overrides.
	if err := os.Unsetenv("GRAIN_AUTH_GATE_SOURCE"); err != nil {
		t.Fatal(err)
	}
	Init("../../../config/base.toml", "../../../config/dev.toml")
	if err := Reload(); err != nil {
		t.Fatal(err)
	}
	if Auth().GateSource != "etcd" || Auth().Addr != "127.0.0.1:8443" {
		t.Fatalf("unexpected dev auth defaults: %+v", Auth())
	}
	if ag := GateConfig().AllowGuest; ag == nil || !*ag {
		t.Fatalf("dev.toml should enable guest login for local sandbox, got %v", ag)
	}
	if GateConfig().Host != "127.0.0.1" || GateConfig().StatsInterval != "30s" {
		t.Fatalf("unexpected dev gate defaults: %+v", GateConfig())
	}

	Init("../../../config/base.toml", "../../../config/release.toml")
	if err := Reload(); err != nil {
		t.Fatal(err)
	}
	if ag := GateConfig().AllowGuest; ag == nil || *ag {
		t.Fatalf("release.toml must disable guest login, got %v", ag)
	}
	if Auth().GateSource != "static" || Auth().Addr != "0.0.0.0:8443" {
		t.Fatalf("release.toml should set auth.gateSource=static and addr=0.0.0.0:8443, got %+v", Auth())
	}
	if GateConfig().Host != "0.0.0.0" {
		t.Fatalf("release.toml should set gate.host=0.0.0.0, got %q", GateConfig().Host)
	}

	Init("../../../config/base.toml", "../../../config/dev.toml", path)
	if err := Reload(); err != nil {
		t.Fatal(err)
	}
	prev := globalConfig.Load()
	write("password = 'broken-secret")
	if err := Reload(); err == nil || strings.Contains(err.Error(), "broken-secret") || prev != globalConfig.Load() {
		t.Fatal("unsafe failed reload")
	}
}

func loadTomlKeys(t *testing.T, path string) (map[string]any, *viper.Viper) {
	t.Helper()
	v := viper.New()
	v.SetConfigType("toml")
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	if err := v.ReadConfig(f); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	keys := make(map[string]any)
	for _, k := range v.AllKeys() {
		keys[k] = v.Get(k)
	}
	return keys, v
}

func TestAllConfigFilesAreSubsetOfBaseTomlAndContainNoSecrets(t *testing.T) {
	baseKeys, baseV := loadTomlKeys(t, "../../../config/base.toml")

	// 1. Every key in dev.toml, release.toml, and secret.example.toml MUST exist in base.toml.
	for _, file := range []string{
		"../../../config/dev.toml",
		"../../../config/release.toml",
		"../../../config/secret.example.toml",
	} {
		keys, _ := loadTomlKeys(t, file)
		for k := range keys {
			if _, ok := baseKeys[k]; !ok {
				t.Errorf("config key %q in %s is missing from config/base.toml (declare all keys in base.toml first)", k, file)
			}
		}
	}

	// 2. Sensitive keys must remain empty placeholders in tracked base/dev/release TOML files.
	sensitive := []string{
		"mongo.uri", "mongo.username", "mongo.password",
		"redis.addr", "redis.password",
		"auth.tlscert", "auth.tlskey", "auth.admintoken", "auth.internaltoken",
		"gate.tlscert", "gate.tlskey", "gate.kcpkey",
		"admin.tlscert", "admin.tlskey", "admin.bootstrapusername", "admin.bootstrappassword", "admin.sessionsecret",
	}
	for _, k := range sensitive {
		if _, ok := baseKeys[k]; !ok {
			t.Errorf("sensitive placeholder key %q missing from config/base.toml", k)
		}
		if got := strings.TrimSpace(baseV.GetString(k)); got != "" {
			t.Errorf("sensitive key %q must be empty in config/base.toml, got %q", k, got)
		}
	}
	for _, file := range []string{"../../../config/dev.toml", "../../../config/release.toml"} {
		_, v := loadTomlKeys(t, file)
		for _, k := range sensitive {
			if got := strings.TrimSpace(v.GetString(k)); got != "" {
				t.Errorf("sensitive key %q must not be populated in tracked %s", k, file)
			}
		}
	}
}
