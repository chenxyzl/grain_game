package internal

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenxyzl/aconn"
	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/common"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

func generateTestTLSFiles(t *testing.T) (certFile, keyFile string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certFile = filepath.Join(dir, "cert.pem")
	keyFile = filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile
}

func sendPacketRPC(t *testing.T, pkt *aconn.ClientConn, sn uint64, rpcID ret.Rpc_Id, msg proto.Message) *ret.ReplyPack {
	t.Helper()
	var payload []byte
	if msg != nil {
		var err error
		payload, err = proto.Marshal(msg)
		if err != nil {
			t.Fatal(err)
		}
	}
	raw, err := proto.Marshal(&ret.ReqPack{Sn: sn, RpcId: int32(rpcID), Data: payload})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	if err := pkt.WritePacket(raw, deadline); err != nil {
		t.Fatalf("write %s rpc %v: %v", pkt.Transport(), rpcID, err)
	}
	data, err := pkt.ReadPacket(deadline, aconn.DefaultMaxPacketSize)
	if err != nil {
		t.Fatalf("read %s reply %v: %v", pkt.Transport(), rpcID, err)
	}
	var reply ret.ReplyPack
	if err := proto.Unmarshal(data, &reply); err != nil {
		t.Fatal(err)
	}
	return &reply
}

func TestGateMultiTransportTCPTLSAndKCPAndCrossTransportEviction(t *testing.T) {
	verifier := newStubTicketVerifier()
	st := &testClusterState{}
	certFile, keyFile := generateTestTLSFiles(t)
	const kcpSecret = "gate-test-kcp-aes256-secret"

	// Single GateServer actor on real etcd-backed Grain cluster hosts WSS + TCP/TLS + KCP simultaneously!
	tg := startWSSGate(t, GateOptions{
		TLSCert:          certFile,
		TLSKey:           keyFile,
		TCPPort:          "0",
		KCPPort:          "0",
		KCPKey:           kcpSecret,
		Verifier:         verifier,
		ServerID:         "s1",
		HandshakeTimeout: 300 * time.Millisecond,
		AllowGuest:       false,
	},
		grain.WithKind(common.AccountKind, func() grain.Actor { return &testAccountActor{st: st} }),
		grain.WithKind(common.PlayerKind, func() grain.Actor { return &testPlayerActor{st: st} }),
	)
	gate := tg.gate
	srv := tg.srv
	gate.cache.accept(&pbi.RegionBatch{
		X: 0, Y: 0, Started: 1, BaseVersion: 0,
		Delta: &pbi.RegionDelta{
			Cursor:  &pbi.RegionCursor{X: 0, Y: 0, Generation: "g1", Version: 1},
			Full:    true,
			Changed: []*pbi.SpatialBody{{Uid: 9001, X: 0, Y: 0}, {Uid: 8888, X: 120, Y: 0}},
		},
	}, time.Now())

	wssURL := tg.wssURL
	tcpAddr := tg.tcpAddr
	kcpAddr := tg.kcpAddr

	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}

	// --- TCP+TLS rejection tests ---
	t.Run("TCP_UnauthenticatedAndTimeoutRejected", func(t *testing.T) {
		cUnauth, err := aconn.DialTCP(context.Background(), tcpAddr, aconn.WithDialTLS(tlsCfg))
		if err != nil {
			t.Fatal(err)
		}
		defer cUnauth.Close()
		if rep := sendPacketRPC(t, cUnauth, 1, ret.Rpc_Heartbeat, nil); rep.Code != 401 {
			t.Fatalf("expected 401 before handshake, got %d", rep.Code)
		}
		if _, err := cUnauth.ReadPacket(time.Now().Add(time.Second), aconn.DefaultMaxPacketSize); err == nil {
			t.Fatal("expected TCP server to close after unauthenticated frame")
		}

		cSlow, err := aconn.DialTCP(context.Background(), tcpAddr, aconn.WithDialTLS(tlsCfg))
		if err != nil {
			t.Fatal(err)
		}
		defer cSlow.Close()
		if _, err := cSlow.ReadPacket(time.Now().Add(1500*time.Millisecond), aconn.DefaultMaxPacketSize); err == nil {
			t.Fatal("expected TCP server to close after handshake timeout")
		}
	})

	// --- TCP+TLS full formal gameplay + AOI + DirectPush ---
	t.Run("TCP_TLS_FullFormalFlow", func(t *testing.T) {
		verifier.add("t-tcp-1", stubTicket{accountID: 3001, sessionID: "sess_tcp", serverID: "s1", expiresAt: time.Now().Add(time.Minute)})
		c, err := aconn.DialTCP(context.Background(), tcpAddr, aconn.WithDialTLS(tlsCfg))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()

		if rep := sendPacketRPC(t, c, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "t-tcp-1"}); rep.Code != 0 {
			t.Fatalf("tcp handshake failed: %d %s", rep.Code, rep.Msg)
		}
		if rep := sendPacketRPC(t, c, 2, ret.Rpc_SelectCharacter, &ret.SelectCharacter_Request{CharacterId: 9001}); rep.Code != 0 {
			t.Fatalf("tcp select failed: %d", rep.Code)
		}
		if rep := sendPacketRPC(t, c, 3, ret.Rpc_Move, &ret.Move_Request{Dx: 20}); rep.Code != 0 {
			t.Fatalf("tcp move failed: %d", rep.Code)
		}
		if rep := sendPacketRPC(t, c, 4, ret.Rpc_WatchArea, &ret.WatchArea_Request{Enabled: true}); rep.Code != 0 {
			t.Fatalf("tcp watch failed: %d", rep.Code)
		}
		raw, err := c.ReadPacket(time.Now().Add(2*time.Second), aconn.DefaultMaxPacketSize)
		if err != nil {
			t.Fatalf("expected AOI push over TCP+TLS: %v", err)
		}
		var push ret.ReplyPack
		var delta ret.AreaDelta
		if proto.Unmarshal(raw, &push) != nil || push.RpcId != int32(ret.Rpc_AreaDelta) || proto.Unmarshal(push.Data, &delta) != nil || !delta.Initial || len(delta.Entered) != 1 || delta.Entered[0].Id != 8888 {
			t.Fatalf("unexpected TCP AOI push: %+v %+v", &push, &delta)
		}
		// DirectPush (NewMail 10003) works transparently over TCP+TLS!
		mailRaw, _ := proto.Marshal(&ret.NewMailNotify{UnreadCount: 2, UnclaimedCount: 1})
		if !gate.DeliverDirectPush(&pbi.DirectPush{RecipientCharId: 9001, RpcId: int32(ret.Rpc_NewMail), Data: mailRaw}) {
			t.Fatal("DirectPush over TCP+TLS failed")
		}
		raw, err = c.ReadPacket(time.Now().Add(2*time.Second), aconn.DefaultMaxPacketSize)
		if err != nil {
			t.Fatalf("read DirectPush over TCP+TLS: %v", err)
		}
		if proto.Unmarshal(raw, &push) != nil || push.RpcId != int32(ret.Rpc_NewMail) {
			t.Fatalf("unexpected TCP DirectPush: %+v", &push)
		}
	})

	// --- KCP/UDP + AES-256 full formal gameplay + AOI + DirectPush ---
	t.Run("KCP_AES256_FullFormalFlow", func(t *testing.T) {
		verifier.add("t-kcp-1", stubTicket{accountID: 4001, sessionID: "sess_kcp", serverID: "s1", expiresAt: time.Now().Add(time.Minute)})
		c, err := aconn.DialKCP(context.Background(), kcpAddr, aconn.WithDialKCPKey(kcpSecret))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()

		if rep := sendPacketRPC(t, c, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "t-kcp-1"}); rep.Code != 0 {
			t.Fatalf("kcp handshake failed: %d %s", rep.Code, rep.Msg)
		}
		if rep := sendPacketRPC(t, c, 2, ret.Rpc_SelectCharacter, &ret.SelectCharacter_Request{CharacterId: 9001}); rep.Code != 0 {
			t.Fatalf("kcp select failed: %d", rep.Code)
		}
		if rep := sendPacketRPC(t, c, 3, ret.Rpc_Move, &ret.Move_Request{Dx: 20}); rep.Code != 0 {
			t.Fatalf("kcp move failed: %d", rep.Code)
		}
		if rep := sendPacketRPC(t, c, 4, ret.Rpc_WatchArea, &ret.WatchArea_Request{Enabled: true}); rep.Code != 0 {
			t.Fatalf("kcp watch failed: %d", rep.Code)
		}
		raw, err := c.ReadPacket(time.Now().Add(2*time.Second), aconn.DefaultMaxPacketSize)
		if err != nil {
			t.Fatalf("expected AOI push over KCP: %v", err)
		}
		var push ret.ReplyPack
		var delta ret.AreaDelta
		if proto.Unmarshal(raw, &push) != nil || push.RpcId != int32(ret.Rpc_AreaDelta) || proto.Unmarshal(push.Data, &delta) != nil || !delta.Initial {
			t.Fatalf("unexpected KCP AOI push: %+v %+v", &push, &delta)
		}
		// DirectPush over KCP/UDP
		mailRaw, _ := proto.Marshal(&ret.NewMailNotify{UnreadCount: 5})
		if !gate.DeliverDirectPush(&pbi.DirectPush{RecipientCharId: 9001, RpcId: int32(ret.Rpc_NewMail), Data: mailRaw}) {
			t.Fatal("DirectPush over KCP failed")
		}
		raw, err = c.ReadPacket(time.Now().Add(2*time.Second), aconn.DefaultMaxPacketSize)
		if err != nil {
			t.Fatalf("read DirectPush over KCP: %v", err)
		}
		if proto.Unmarshal(raw, &push) != nil || push.RpcId != int32(ret.Rpc_NewMail) {
			t.Fatalf("unexpected KCP DirectPush: %+v", &push)
		}
	})

	// --- Cross-transport single-Gate eviction: PC TCP -> Mobile KCP -> Web WSS ---
	t.Run("CrossTransportEviction_TCP_to_KCP_to_WSS", func(t *testing.T) {
		const accID = 7777
		verifier.add("evict-tcp", stubTicket{accountID: accID, sessionID: "s_tcp", serverID: "s1", expiresAt: time.Now().Add(time.Minute)})
		verifier.add("evict-kcp", stubTicket{accountID: accID, sessionID: "s_kcp", serverID: "s1", expiresAt: time.Now().Add(time.Minute)})
		verifier.add("evict-wss", stubTicket{accountID: accID, sessionID: "s_wss", serverID: "s1", expiresAt: time.Now().Add(time.Minute)})

		// 1. Login on PC via TCP+TLS (ConnGen N)
		pcConn, err := aconn.DialTCP(context.Background(), tcpAddr, aconn.WithDialTLS(tlsCfg))
		if err != nil {
			t.Fatal(err)
		}
		defer pcConn.Close()
		if rep := sendPacketRPC(t, pcConn, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "evict-tcp"}); rep.Code != 0 {
			t.Fatalf("pc tcp handshake failed: %d", rep.Code)
		}

		// 2. Login on Mobile via KCP/UDP (ConnGen N+1) -> PC TCP immediately closed!
		mobConn, err := aconn.DialKCP(context.Background(), kcpAddr, aconn.WithDialKCPKey(kcpSecret))
		if err != nil {
			t.Fatal(err)
		}
		defer mobConn.Close()
		if rep := sendPacketRPC(t, mobConn, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "evict-kcp"}); rep.Code != 0 {
			t.Fatalf("mobile kcp handshake failed: %d", rep.Code)
		}
		if _, err := pcConn.ReadPacket(time.Now().Add(time.Second), aconn.DefaultMaxPacketSize); err == nil {
			t.Fatal("expected PC TCP connection to be evicted when Mobile KCP logged in")
		}

		// 3. Login on Web via WSS (ConnGen N+2) -> Mobile KCP session evicted on Gate!
		webConn := dialWSS(t, wssURL)
		if rep := sendRPC(t, webConn, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "evict-wss"}); rep.Code != 0 {
			t.Fatalf("web wss handshake failed: %d", rep.Code)
		}
		// KCP has no TCP FIN; verify Gate unregistered Mobile KCP and rejects subsequent RPCs (timeout/no reply)
		hbRaw, _ := proto.Marshal(&ret.ReqPack{Sn: 2, RpcId: int32(ret.Rpc_Heartbeat)})
		_ = mobConn.WritePacket(hbRaw, time.Now().Add(200*time.Millisecond))
		if _, err := mobConn.ReadPacket(time.Now().Add(300*time.Millisecond), aconn.DefaultMaxPacketSize); err == nil {
			t.Fatal("expected evicted Mobile KCP connection to stop receiving replies after Web WSS login")
		}
		// And Web WSS remains healthy
		if rep := sendRPC(t, webConn, 2, ret.Rpc_Heartbeat, nil); rep.Code != 0 {
			t.Fatalf("web wss heartbeat failed after eviction: %d", rep.Code)
		}
	})

	// --- Transport-bound ticket rejection + live per-protocol connection stats logging ---
	t.Run("TransportBindingAndConnectionStatsLog", func(t *testing.T) {
		// Ticket bound to "tcp" presented over "kcp" -> 403 rejected!
		verifier.add("t-tcp-only", stubTicket{
			accountID: 9100, sessionID: "s_tcponly", serverID: "s1", transport: "tcp",
			expiresAt: time.Now().Add(time.Minute),
		})
		badKCP, err := aconn.DialKCP(context.Background(), kcpAddr, aconn.WithDialKCPKey(kcpSecret))
		if err != nil {
			t.Fatal(err)
		}
		defer badKCP.Close()
		if rep := sendPacketRPC(t, badKCP, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "t-tcp-only"}); rep.Code != 403 {
			t.Fatalf("expected 403 when tcp ticket presented over kcp, got %d", rep.Code)
		}

		// Open 1 WS + 1 TCP + 1 KCP simultaneously (different accounts) and verify stats & log output.
		verifier.add("stat-ws", stubTicket{accountID: 9201, sessionID: "sws", serverID: "s1", transport: "ws", expiresAt: time.Now().Add(time.Minute)})
		verifier.add("stat-tcp", stubTicket{accountID: 9202, sessionID: "stcp", serverID: "s1", transport: "tcp", expiresAt: time.Now().Add(time.Minute)})
		verifier.add("stat-kcp", stubTicket{accountID: 9203, sessionID: "skcp", serverID: "s1", transport: "kcp", expiresAt: time.Now().Add(time.Minute)})

		cWS := dialWSS(t, wssURL)
		if rep := sendRPC(t, cWS, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "stat-ws"}); rep.Code != 0 {
			t.Fatalf("stat ws handshake: %d", rep.Code)
		}
		cTCP, err := aconn.DialTCP(context.Background(), tcpAddr, aconn.WithDialTLS(tlsCfg))
		if err != nil {
			t.Fatal(err)
		}
		defer cTCP.Close()
		if rep := sendPacketRPC(t, cTCP, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "stat-tcp"}); rep.Code != 0 {
			t.Fatalf("stat tcp handshake: %d", rep.Code)
		}
		cKCP, err := aconn.DialKCP(context.Background(), kcpAddr, aconn.WithDialKCPKey(kcpSecret))
		if err != nil {
			t.Fatal(err)
		}
		defer cKCP.Close()
		if rep := sendPacketRPC(t, cKCP, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "stat-kcp"}); rep.Code != 0 {
			t.Fatalf("stat kcp handshake: %d", rep.Code)
		}

		// Verify GateServer.ConnectionStats delegates directly to aconn.Server.Stats().
		deadline := time.Now().Add(time.Second)
		var st aconn.Stats
		for time.Now().Before(deadline) {
			st = gate.ConnectionStats()
			if st.WS >= 1 && st.TCP >= 1 && st.KCP >= 1 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if st.WS < 1 || st.TCP < 1 || st.KCP < 1 || st.Total != st.WS+st.TCP+st.KCP {
			t.Fatalf("unexpected connection stats: %+v", st)
		}
		if srvStats := srv.Stats(); st != srvStats {
			t.Fatalf("gate.ConnectionStats()=%+v != srv.Stats()=%+v", st, srvStats)
		}

		var buf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&buf, nil))
		gate.LogConnectionStats(logger)
		line := buf.String()
		for _, want := range []string{"gate connection stats", "total=", "ws=", "tcp=", "kcp="} {
			if !strings.Contains(line, want) {
				t.Fatalf("stats log missing %q: %s", want, line)
			}
		}
	})
}
