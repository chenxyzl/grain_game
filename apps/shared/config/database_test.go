package config

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestDatabaseConfig(t *testing.T) {
	old, files := globalConfig.Load(), globalConfigFiles
	defer func() { globalConfig.Store(old); Init(files...) }()
	for _, key := range []string{
		"GRAIN_MONGO_URI", "GRAIN_MONGO_USERNAME", "GRAIN_REDIS_ADDR", "GRAIN_REDIS_USERNAME", "GRAIN_REDIS_PASSWORD",
		"GRAIN_AUTH_ADDR", "GRAIN_AUTH_TLS_CERT", "GRAIN_AUTH_TLS_KEY", "GRAIN_AUTH_ADMIN_TOKEN", "GRAIN_AUTH_INTERNAL_TOKEN",
	} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GRAIN_MONGO_PASSWORD", "env-secret")
	t.Setenv("GRAIN_AUTH_ADMIN_TOKEN", "env-admin-secret")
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
	if u != "test-uri" || n != "user" || p != "env-secret" || a != "localhost:6379" || r != "default" || q != "redis-secret" || Get().GetApp() != "grain_game_dev" {
		t.Fatal("unexpected merged settings")
	}
	if authCfg.Addr != "127.0.0.1:9443" || authCfg.TLSCert != "/tmp/cert.pem" || authCfg.TLSKey != "/tmp/key.pem" || authCfg.AdminToken != "env-admin-secret" || authCfg.InternalToken != "file-internal-secret" {
		t.Fatalf("unexpected auth settings: %+v", authCfg)
	}
	if strings.Contains(fmt.Sprintf("%v", Get()), "secret") {
		t.Fatal("credentials in public config")
	}
	if strings.Contains(authCfg.String(), "secret") {
		t.Fatal("auth secrets leaked in String()")
	}
	// Verify release.toml explicitly disables guest entry.
	Init("../../../config/base.toml", "../../../config/release.toml")
	if err := Reload(); err != nil {
		t.Fatal(err)
	}
	if ag := GateAllowGuest(); ag == nil || *ag {
		t.Fatalf("release.toml must disable guest login, got %v", ag)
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
