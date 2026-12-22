package config

import (
	"fmt"
	"os"
)

// Keep credentials outside gsgen's String and JSON methods.
type snapshot struct {
	public  *Config
	private databases
}

// AuthSettings holds private Auth service configuration.
type AuthSettings struct {
	Addr          string `json:"addr"`
	TLSCert       string `json:"tlsCert"`
	TLSKey        string `json:"tlsKey"`
	AdminToken    string `json:"adminToken"`
	InternalToken string `json:"internalToken"`
}

// String redacts secrets so accidental logging never leaks credentials.
func (a AuthSettings) String() string {
	return fmt.Sprintf("AuthSettings{Addr:%q, TLSCert:%q, TLSKey:%q, AdminToken:[REDACTED], InternalToken:[REDACTED]}", a.Addr, a.TLSCert, a.TLSKey)
}

type databases struct {
	Mongo struct{ URI, Username, Password string }
	Redis struct{ Addr, Username, Password string }
	Auth  AuthSettings
	Gate  struct {
		AllowGuest *bool `json:"allowGuest"`
	}
}

func (d *databases) applyEnv() {
	for name, dst := range map[string]*string{
		"GRAIN_MONGO_URI":           &d.Mongo.URI,
		"GRAIN_MONGO_USERNAME":      &d.Mongo.Username,
		"GRAIN_MONGO_PASSWORD":      &d.Mongo.Password,
		"GRAIN_REDIS_ADDR":          &d.Redis.Addr,
		"GRAIN_REDIS_USERNAME":      &d.Redis.Username,
		"GRAIN_REDIS_PASSWORD":      &d.Redis.Password,
		"GRAIN_AUTH_ADDR":           &d.Auth.Addr,
		"GRAIN_AUTH_TLS_CERT":       &d.Auth.TLSCert,
		"GRAIN_AUTH_TLS_KEY":        &d.Auth.TLSKey,
		"GRAIN_AUTH_ADMIN_TOKEN":    &d.Auth.AdminToken,
		"GRAIN_AUTH_INTERNAL_TOKEN": &d.Auth.InternalToken,
	} {
		if v, ok := os.LookupEnv(name); ok {
			*dst = v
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

// Auth returns private Auth service parameters after a successful Reload.
func Auth() AuthSettings {
	return globalConfig.Load().private.Auth
}

// GateAllowGuest returns the configured gate.allowGuest setting, or nil if unset.
func GateAllowGuest() *bool {
	s := globalConfig.Load()
	if s == nil || s.private.Gate.AllowGuest == nil {
		return nil
	}
	v := *s.private.Gate.AllowGuest
	return &v
}
