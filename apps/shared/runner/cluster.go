package runner

import (
	"github.com/chenxyzl/grain"
	"os"
	"time"
)

// Keep Grain's default unless the deployment explicitly selects a shorter lease.
func MemberLease() grain.Option {
	ttl := 10 * time.Second
	if v := os.Getenv("GRAIN_MEMBER_TTL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 3*time.Second || d%time.Second != 0 {
			panic("GRAIN_MEMBER_TTL must be whole seconds >= 3s")
		}
		ttl = d
	}
	return grain.WithEtcdLeaseTTL(ttl)
}
