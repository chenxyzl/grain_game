// Package testkit provides real etcd-backed Grain cluster helpers for tests only.
// Production packages must never import this package.
package testkit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chenxyzl/grain"
)

const defaultEtcdEndpoint = "127.0.0.1:2379"

// EtcdEndpoints returns the configured etcd test endpoints from GRAIN_TEST_ETCD_ENDPOINTS
// (defaulting to 127.0.0.1:2379) and skips the test if etcd is unreachable.
func EtcdEndpoints(t testing.TB) []string {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv("GRAIN_TEST_ETCD_ENDPOINTS"))
	if raw == "" {
		raw = defaultEtcdEndpoint
	}
	var eps []string
	for _, part := range strings.Split(raw, ",") {
		if s := strings.TrimSpace(part); s != "" {
			eps = append(eps, s)
		}
	}
	if len(eps) == 0 {
		eps = []string{defaultEtcdEndpoint}
	}
	probeAddr := strings.TrimPrefix(strings.TrimPrefix(eps[0], "http://"), "https://")
	conn, err := net.DialTimeout("tcp", probeAddr, 500*time.Millisecond)
	if err != nil {
		t.Skipf("etcd unavailable at %v (start etcd or set GRAIN_TEST_ETCD_ENDPOINTS): %v", eps, err)
	}
	_ = conn.Close()
	return eps
}

// NewTestAppName returns a unique cluster app name so parallel tests are isolated in etcd.
func NewTestAppName(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	if prefix == "" {
		prefix = "test"
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}

// StartGrainSystem starts an isolated real etcd-backed grain.System and registers cleanup.
func StartGrainSystem(t testing.TB, app string, opts ...grain.Option) *grain.System {
	t.Helper()
	eps := EtcdEndpoints(t)
	if app == "" {
		app = NewTestAppName("grain")
	}
	baseOpts := []grain.Option{
		grain.WithLogger(slog.New(slog.DiscardHandler)),
		grain.WithVersion("test"),
		grain.WithEtcdEndpoints(eps...),
		grain.WithEtcdLeaseTTL(4 * time.Second),
		grain.WithEtcdDialTimeout(3 * time.Second),
		grain.WithShutdownTimeout(5 * time.Second),
	}
	baseOpts = append(baseOpts, opts...)
	sys, err := grain.NewSystem(app, baseOpts...)
	if err != nil {
		t.Fatalf("grain.NewSystem(%q) failed: %v", app, err)
	}
	if err := sys.Start(context.Background()); err != nil {
		t.Fatalf("grain.System.Start(%q) failed: %v", app, err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = sys.Shutdown(ctx)
	})
	return sys
}

// WaitKind waits until sys's cluster membership view contains at least one member hosting kind.
func WaitKind(t testing.TB, sys *grain.System, kind string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, m := range sys.Members() {
			if slices.Contains(m.Kinds, kind) {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for cluster kind %q to become visible", kind)
}
