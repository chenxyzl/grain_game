package security

import (
	"bytes"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func TestKCPSeamlessWiFiTo5GMigrationAntiReplayAndHMACAuth(t *testing.T) {
	srvUDP, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	defer srvUDP.Close()

	var migCount atomic.Int32
	migConn := NewMigratingPacketConn(srvUDP, func(ev MigrationEvent) {
		migCount.Add(1)
		t.Logf("KCP connection migrated: sid=%d %s -> %s", ev.SessionID, ev.OldAddr, ev.NewAddr)
	})

	const sid uint64 = 0x1122334455667788
	key := []byte("super-secret-kcp-migration-key-32b")
	migConn.RegisterSession(sid, key)

	// Echo server loop using VirtualSessionAddr (representing upper KCP ARQ layer).
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			n, vaddr, rErr := migConn.ReadFrom(buf)
			if rErr != nil {
				return
			}
			// Upper layer MUST always see stable VirtualSessionAddr regardless of IP/port migration!
			if va, ok := vaddr.(VirtualSessionAddr); !ok || va.SessionID != sid {
				return
			}
			_, _ = migConn.WriteTo(append([]byte("echo:"), buf[:n]...), vaddr)
		}
	}()

	cli, err := NewMigratingClientConn(srvUDP.LocalAddr().String(), sid, key)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer cli.Close()

	// 1. Initial Wi-Fi packet round-trip.
	if err := cli.Send([]byte("wifi-hello")); err != nil {
		t.Fatalf("send wifi: %v", err)
	}
	reply, err := cli.Recv(time.Second)
	if err != nil || !bytes.Equal(reply, []byte("echo:wifi-hello")) {
		t.Fatalf("wifi echo failed: reply=%q err=%v", string(reply), err)
	}

	// 2. Spoofed packet with bad HMAC from an attacker must be dropped and must NOT hijack peer address.
	attacker, _ := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	defer attacker.Close()
	forged := SealMigrationPacket(sid, 99, []byte("wrong-key"), []byte("hijack"))
	_, _ = attacker.WriteToUDP(forged, srvUDP.LocalAddr().(*net.UDPAddr))

	// Replay packet with seq=1 must also be rejected.
	replayed := SealMigrationPacket(sid, 1, key, []byte("replay"))
	_, _ = attacker.WriteToUDP(replayed, srvUDP.LocalAddr().(*net.UDPAddr))
	time.Sleep(30 * time.Millisecond)
	if migCount.Load() != 0 {
		t.Fatalf("spoofed/replayed packets must never trigger migration, got count=%d", migCount.Load())
	}

	// 3. Seamless Wi-Fi -> 5G migration (brand new local UDP port, zero reconnect!).
	oldAddr, newAddr, err := cli.MigrateSocket()
	if err != nil || oldAddr == newAddr {
		t.Fatalf("migrate socket failed: old=%s new=%s err=%v", oldAddr, newAddr, err)
	}
	if err := cli.Send([]byte("5g-seamless")); err != nil {
		t.Fatalf("send 5g: %v", err)
	}
	reply2, err := cli.Recv(time.Second)
	if err != nil || !bytes.Equal(reply2, []byte("echo:5g-seamless")) {
		t.Fatalf("5g echo failed after migration: reply=%q err=%v", string(reply2), err)
	}
	if migCount.Load() != 1 {
		t.Fatalf("expected exactly 1 migration event, got %d", migCount.Load())
	}
	peer, count, ok := migConn.PeerAddr(sid)
	if !ok || count != 1 || peer.String() != newAddr {
		t.Fatalf("expected active peer=%s count=1, got peer=%v count=%d ok=%v", newAddr, peer, count, ok)
	}

	_ = migConn.Close()
	<-done
}
