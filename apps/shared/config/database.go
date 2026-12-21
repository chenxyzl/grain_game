package config

import "os"

// Keep credentials outside gsgen's String and JSON methods.
type snapshot struct {
	public  *Config
	private databases
}

type databases struct {
	Mongo struct{ URI, Username, Password string }
	Redis struct{ Addr, Username, Password string }
}

func (d *databases) applyEnv() {
	for name, dst := range map[string]*string{
		"GRAIN_MONGO_URI":      &d.Mongo.URI,
		"GRAIN_MONGO_USERNAME": &d.Mongo.Username,
		"GRAIN_MONGO_PASSWORD": &d.Mongo.Password,
		"GRAIN_REDIS_ADDR":     &d.Redis.Addr,
		"GRAIN_REDIS_USERNAME": &d.Redis.Username,
		"GRAIN_REDIS_PASSWORD": &d.Redis.Password,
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
