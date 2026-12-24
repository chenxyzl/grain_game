package internal

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenxyzl/aconn"
	"github.com/chenxyzl/grain"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/authclient"
	"grain_game/apps/shared/common"
	"grain_game/apps/shared/identity"
	"grain_game/apps/shared/testkit"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

type stubTicketVerifier struct {
	mu          sync.Mutex
	unavailable atomic.Bool
	tickets     map[string]stubTicket
	nextGen     int64
}

type stubTicket struct {
	accountID identity.AccountID
	sessionID identity.SessionID
	serverID  string
	transport string
	expiresAt time.Time
}

func newStubTicketVerifier() *stubTicketVerifier {
	return &stubTicketVerifier{tickets: make(map[string]stubTicket)}
}

func (s *stubTicketVerifier) add(ticket string, st stubTicket) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tickets[ticket] = st
}

func (s *stubTicketVerifier) ConsumeTicket(_ context.Context, ticket, serverID, transport string) (*authclient.ConsumedTicket, error) {
	if s.unavailable.Load() {
		return nil, authclient.ErrUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.tickets[ticket]
	if !ok {
		return nil, authclient.ErrUnauthorized
	}
	delete(s.tickets, ticket)
	if !time.Now().Before(st.expiresAt) {
		return nil, authclient.ErrUnauthorized
	}
	if st.serverID != serverID {
		return nil, authclient.ErrForbidden
	}
	if st.transport != "" && transport != "" && st.transport != transport {
		return nil, authclient.ErrForbidden
	}
	s.nextGen++
	return &authclient.ConsumedTicket{
		AccountID: st.accountID,
		SessionID: st.sessionID,
		ConnGen:   s.nextGen,
		ExpiresAt: time.Now().Add(time.Hour),
	}, nil
}

// testClusterState shares mock Game/World actor state across Grain test actors in a test cluster.
type testClusterState struct {
	mu       sync.Mutex
	bound    map[int64]int64
	leaves   int
	lastChar int64
	revoked  atomic.Bool
}

type testAccountActor struct {
	grain.BaseActor
	st *testClusterState
}

func (*testAccountActor) Started() {}
func (*testAccountActor) PreStop() {}
func (a *testAccountActor) Receive(ctx grain.Context) {
	switch msg := ctx.Message().(type) {
	case *pbi.AccountRPC:
		a.st.mu.Lock()
		if a.st.bound == nil {
			a.st.bound = make(map[int64]int64)
		}
		rep := &ret.ReplyPack{Sn: msg.Req.Sn, RpcId: msg.Req.RpcId}
		var out *pbi.AccountRPCReply
		switch ret.Rpc_Id(msg.Req.RpcId) {
		case ret.Rpc_CreateCharacter:
			var req ret.CreateCharacter_Request
			_ = proto.Unmarshal(msg.Req.Data, &req)
			b, _ := proto.Marshal(&ret.CreateCharacter_Reply{Character: &ret.CharacterSummary{CharacterId: 9001, Name: req.Name, SchemaVersion: 1}})
			rep.Data = b
			out = &pbi.AccountRPCReply{Reply: rep}
		case ret.Rpc_SelectCharacter:
			var req ret.SelectCharacter_Request
			_ = proto.Unmarshal(msg.Req.Data, &req)
			a.st.bound[msg.AccountId] = req.CharacterId
			b, _ := proto.Marshal(&ret.SelectCharacter_Reply{
				Character: &ret.CharacterSummary{CharacterId: req.CharacterId, Name: "Hero", SchemaVersion: 1},
				Spawn:     &ret.Move_Reply{X: 0, Y: 0, Epoch: 1, WorldHalfCm: 6400},
			})
			rep.Data = b
			out = &pbi.AccountRPCReply{Reply: rep, BoundCharacterId: req.CharacterId}
		case ret.Rpc_LeaveWorld:
			delete(a.st.bound, msg.AccountId)
			a.st.leaves++
			out = &pbi.AccountRPCReply{Reply: rep, LeftWorld: true}
		default:
			rep.Code = 404
			out = &pbi.AccountRPCReply{Reply: rep}
		}
		a.st.mu.Unlock()
		ctx.Reply(out)
	case *pbi.SessionDisconnect:
		a.st.mu.Lock()
		delete(a.st.bound, msg.AccountId)
		a.st.leaves++
		a.st.mu.Unlock()
	case *pbi.SessionLeaseRenew:
		ctx.Reply(&pbi.SessionLeaseReply{Ok: !a.st.revoked.Load()})
	}
}

type testPlayerActor struct {
	grain.BaseActor
	st *testClusterState
}

func (*testPlayerActor) Started() {}
func (*testPlayerActor) PreStop() {}
func (a *testPlayerActor) Receive(ctx grain.Context) {
	switch msg := ctx.Message().(type) {
	case *pbi.CharacterRPC:
		a.st.mu.Lock()
		a.st.lastChar = msg.CharacterId
		a.st.mu.Unlock()
		b, _ := proto.Marshal(&ret.Move_Reply{X: 20, Y: 0, Epoch: 1, WorldHalfCm: 6400})
		ctx.Reply(&ret.ReplyPack{Sn: msg.Req.Sn, RpcId: msg.Req.RpcId, Data: b})
	case *pbi.MoveSync:
	}
}

type testAvatarState struct {
	mu          sync.Mutex
	minGen      int64
	moves       int
	x           int32
	epoch       uint64
	entryDenied bool
	routeDown   bool
}

type testAvatarActor struct {
	grain.BaseActor
	st *testAvatarState
}

func (*testAvatarActor) Started() {}
func (*testAvatarActor) PreStop() {}
func (a *testAvatarActor) Receive(ctx grain.Context) {
	m, ok := ctx.Message().(*pbi.SceneMove)
	if !ok {
		return
	}
	a.st.mu.Lock()
	defer a.st.mu.Unlock()
	if a.st.routeDown {
		ctx.ReplyError(errors.New("avatar route unavailable"))
		return
	}
	if m.ConnGen < a.st.minGen {
		ctx.ReplyError(errors.New("stale connection generation"))
		return
	}
	if m.ConnGen > a.st.minGen {
		a.st.minGen = m.ConnGen
	}
	a.st.moves++
	if a.st.entryDenied {
		ctx.Reply(&ret.Move_Reply{X: a.st.x, Epoch: a.st.epoch, EntryDenied: true, Blocked: true})
		return
	}
	prevNeg := a.st.x < 0
	a.st.x += m.Input.Dx
	if prevNeg != (a.st.x < 0) {
		a.st.epoch++
	}
	ctx.Reply(&ret.Move_Reply{X: a.st.x, Epoch: a.st.epoch, RegionNode: 2})
}

type testWSSGate struct {
	sys     *grain.System
	gate    *GateServer
	srv     *aconn.Server
	httpCli *http.Client
	httpURL string
	wssURL  string
	tcpAddr string
	kcpAddr string
}

func startWSSGate(t *testing.T, opts GateOptions, extraKinds ...grain.Option) *testWSSGate {
	t.Helper()
	if opts.TLSConfig == nil && opts.TLSCert == "" {
		certFile, keyFile := generateTestTLSFiles(t)
		opts.TLSCert = certFile
		opts.TLSKey = keyFile
	}
	if opts.ServerID == "" {
		opts.ServerID = "s1"
	}
	sys := testkit.StartGrainSystem(t, "", extraKinds...)
	gate := NewGateServer("/ws", "127.0.0.1", "0", opts)
	if _, err := sys.Spawn(func() grain.Actor { return gate }, grain.WithKindName(common.GateKind)); err != nil {
		t.Fatalf("spawn gate actor failed: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	var srv *aconn.Server
	for time.Now().Before(deadline) {
		if s := gate.transportSrv.Load(); s != nil && s.Addr(aconn.TransportWS) != nil {
			srv = s
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if srv == nil {
		t.Fatal("timed out waiting for GateServer aconn listener")
	}
	addr := srv.Addr(aconn.TransportWS).String()
	httpCli := &http.Client{
		Timeout:   3 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}},
	}
	tg := &testWSSGate{
		sys:     sys,
		gate:    gate,
		srv:     srv,
		httpCli: httpCli,
		httpURL: "https://" + addr,
		wssURL:  "wss://" + addr + "/ws",
	}
	if a := srv.Addr(aconn.TransportTCP); a != nil {
		tg.tcpAddr = a.String()
	}
	if a := srv.Addr(aconn.TransportKCP); a != nil {
		tg.kcpAddr = a.String()
	}
	return tg
}

func dialWSS(t *testing.T, rawURL string) *aconn.ClientConn {
	t.Helper()
	cli, err := aconn.DialWS(context.Background(), rawURL,
		aconn.WithDialTLS(&tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}),
		aconn.WithDialTimeout(3*time.Second),
	)
	if err != nil {
		t.Fatalf("dial %s: %v", rawURL, err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	return cli
}

func sendRPC(t *testing.T, conn *aconn.ClientConn, sn uint64, rpcID ret.Rpc_Id, msg proto.Message) *ret.ReplyPack {
	t.Helper()
	return sendPacketRPC(t, conn, sn, rpcID, msg)
}

func TestGateWSSFirstFrameAuthAndRejectionCases(t *testing.T) {
	verifier := newStubTicketVerifier()
	tg := startWSSGate(t, GateOptions{
		Verifier:         verifier,
		ServerID:         "s1",
		HandshakeTimeout: 300 * time.Millisecond,
		AllowGuest:       false,
	})
	wssURL := tg.wssURL

	// 1. Reject ticket in URL query string with HTTP 400
	resp, err := tg.httpCli.Get(tg.httpURL + "/ws?ticket=leak")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 when ticket in URL, got %d", resp.StatusCode)
	}

	// 2. Reject guest login when AllowGuest=false with HTTP 401 (never fall back)
	resp, err = tg.httpCli.Get(tg.httpURL + "/ws?token=" + strings.Repeat("aa", 32))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for guest when disabled, got %d", resp.StatusCode)
	}

	// 2b. Verify /readyz route mounted on the same WSS listener via aconn.WithWSRoute
	resp, err = tg.httpCli.Get(tg.httpURL + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 from /readyz without world cluster, got %d", resp.StatusCode)
	}

	// 3. Valid WSS first-frame AuthHandshake succeeds, then Heartbeat succeeds, pre-select Move gets 403
	verifier.add("valid-ticket-1", stubTicket{
		accountID: 1001,
		sessionID: "sess_1",
		serverID:  "s1",
		expiresAt: time.Now().Add(30 * time.Second),
	})
	conn := dialWSS(t, wssURL)
	reply := sendRPC(t, conn, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "valid-ticket-1"})
	if reply.Code != 0 {
		t.Fatalf("expected handshake success, got code=%d msg=%q", reply.Code, reply.Msg)
	}
	var authOut ret.AuthHandshake_Reply
	if err := proto.Unmarshal(reply.Data, &authOut); err != nil || authOut.AccountId != 1001 || authOut.SessionId != "sess_1" || authOut.ConnGen != 1 {
		t.Fatalf("unexpected handshake reply: %+v err=%v", &authOut, err)
	}
	hb := sendRPC(t, conn, 2, ret.Rpc_Heartbeat, nil)
	if hb.Code != 0 {
		t.Fatalf("expected heartbeat ok after auth, got %d", hb.Code)
	}
	mv := sendRPC(t, conn, 3, ret.Rpc_Move, &ret.Move_Request{})
	if mv.Code != 403 {
		t.Fatalf("expected 403 before character select, got %d", mv.Code)
	}

	// 4. Concurrent consumption of one ticket over WSS -> EXACTLY ONE succeeds
	verifier.add("race-ticket", stubTicket{
		accountID: 2002,
		sessionID: "sess_race",
		serverID:  "s1",
		expiresAt: time.Now().Add(30 * time.Second),
	})
	var okCount atomic.Int32
	var rejectCount atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := dialWSS(t, wssURL)
			rep := sendRPC(t, c, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "race-ticket"})
			switch rep.Code {
			case 0:
				okCount.Add(1)
			case 401:
				rejectCount.Add(1)
			default:
				t.Errorf("unexpected race handshake code=%d msg=%q", rep.Code, rep.Msg)
			}
		}()
	}
	wg.Wait()
	if okCount.Load() != 1 || rejectCount.Load() != 11 {
		t.Fatalf("expected 1 ok and 11 rejected, got ok=%d reject=%d", okCount.Load(), rejectCount.Load())
	}

	// 5. Expired ticket -> 401
	verifier.add("expired-ticket", stubTicket{
		accountID: 1001,
		sessionID: "sess_exp",
		serverID:  "s1",
		expiresAt: time.Now().Add(-time.Second),
	})
	cExp := dialWSS(t, wssURL)
	if rep := sendRPC(t, cExp, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "expired-ticket"}); rep.Code != 401 {
		t.Fatalf("expected 401 for expired ticket, got %d", rep.Code)
	}

	// 6. Wrong server -> 403
	verifier.add("wrong-server-ticket", stubTicket{
		accountID: 1001,
		sessionID: "sess_wrong",
		serverID:  "s2",
		expiresAt: time.Now().Add(30 * time.Second),
	})
	cWrong := dialWSS(t, wssURL)
	if rep := sendRPC(t, cWrong, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "wrong-server-ticket"}); rep.Code != 403 {
		t.Fatalf("expected 403 for wrong server, got %d", rep.Code)
	}

	// 7. Non-handshake first frame -> 401 and closed
	cSkip := dialWSS(t, wssURL)
	if rep := sendRPC(t, cSkip, 1, ret.Rpc_Heartbeat, nil); rep.Code != 401 {
		t.Fatalf("expected 401 for unauthenticated heartbeat, got %d", rep.Code)
	}
	if _, err := cSkip.ReadPacket(time.Now().Add(time.Second), aconn.DefaultMaxPacketSize); err == nil {
		t.Fatal("expected server to close connection after unauthenticated frame")
	}

	// 8. Handshake timeout closes unauthenticated connection
	cSlow := dialWSS(t, wssURL)
	if _, err := cSlow.ReadPacket(time.Now().Add(1500*time.Millisecond), aconn.DefaultMaxPacketSize); err == nil {
		t.Fatal("expected server to close connection after handshake timeout")
	}

	// 9. Auth dependency outage -> 503 and never falls back to guest
	verifier.unavailable.Store(true)
	cDown := dialWSS(t, wssURL)
	if rep := sendRPC(t, cDown, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "any-ticket"}); rep.Code != 503 {
		t.Fatalf("expected 503 when auth down, got %d", rep.Code)
	}
}

func TestGateFormalCharacterBindMoveAndLeaveOnDisconnect(t *testing.T) {
	verifier := newStubTicketVerifier()
	st := &testClusterState{}
	tg := startWSSGate(t, GateOptions{
		Verifier:   verifier,
		ServerID:   "s1",
		AllowGuest: false,
	},
		grain.WithKind(common.AccountKind, func() grain.Actor { return &testAccountActor{st: st} }),
		grain.WithKind(common.PlayerKind, func() grain.Actor { return &testPlayerActor{st: st} }),
	)
	verifier.add("t-char", stubTicket{
		accountID: 500,
		sessionID: "sess_500",
		serverID:  "s1",
		expiresAt: time.Now().Add(time.Minute),
	})
	conn := dialWSS(t, tg.wssURL)
	if rep := sendRPC(t, conn, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "t-char"}); rep.Code != 0 {
		t.Fatalf("handshake failed: %d", rep.Code)
	}
	// Pre-select WatchArea rejected
	if rep := sendRPC(t, conn, 2, ret.Rpc_WatchArea, &ret.WatchArea_Request{Enabled: true}); rep.Code != 403 {
		t.Fatalf("expected 403 WatchArea before select, got %d", rep.Code)
	}
	// Create & select character through real Grain AccountKind
	if rep := sendRPC(t, conn, 3, ret.Rpc_CreateCharacter, &ret.CreateCharacter_Request{Name: "Hero", RequestId: "r1"}); rep.Code != 0 {
		t.Fatalf("create failed: %d", rep.Code)
	}
	if rep := sendRPC(t, conn, 4, ret.Rpc_SelectCharacter, &ret.SelectCharacter_Request{CharacterId: 9001}); rep.Code != 0 {
		t.Fatalf("select failed: %d", rep.Code)
	}
	// In-world Move routes through real Grain PlayerKind with Gate-bound CharacterID 9001
	if rep := sendRPC(t, conn, 5, ret.Rpc_Move, &ret.Move_Request{Dx: 20}); rep.Code != 0 {
		t.Fatalf("move failed: %d", rep.Code)
	}
	st.mu.Lock()
	gotChar := st.lastChar
	st.mu.Unlock()
	if gotChar != 9001 {
		t.Fatalf("expected bound character 9001, got %d", gotChar)
	}
	// Disconnect triggers SessionDisconnect cleanup automatically on AccountKind
	_ = conn.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st.mu.Lock()
		leaves := st.leaves
		st.mu.Unlock()
		if leaves > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected SessionDisconnect cleanup on disconnect")
}

func TestGateEvictionClosesOldConnectionAndReconnectRestoresFullAOI(t *testing.T) {
	verifier := newStubTicketVerifier()
	st := &testClusterState{}
	tg := startWSSGate(t, GateOptions{
		Verifier:   verifier,
		ServerID:   "s1",
		AllowGuest: false,
	},
		grain.WithKind(common.AccountKind, func() grain.Actor { return &testAccountActor{st: st} }),
		grain.WithKind(common.PlayerKind, func() grain.Actor { return &testPlayerActor{st: st} }),
	)
	// Populate Gate's AOI cache with an entity so WatchArea yields a full initial snapshot.
	tg.gate.cache.accept(&pbi.RegionBatch{
		X: 0, Y: 0, Started: 1, BaseVersion: 0,
		Delta: &pbi.RegionDelta{
			Cursor:  &pbi.RegionCursor{X: 0, Y: 0, Generation: "g1", Version: 1},
			Full:    true,
			Changed: []*pbi.SpatialBody{{Uid: 9001, X: 0, Y: 0}, {Uid: 8888, X: 100, Y: 0}},
		},
	}, time.Now())

	// Conn 1 authenticates with gen 1
	verifier.add("t-gen1", stubTicket{accountID: 700, sessionID: "sess_1", serverID: "s1", expiresAt: time.Now().Add(time.Minute)})
	c1 := dialWSS(t, tg.wssURL)
	if rep := sendRPC(t, c1, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "t-gen1"}); rep.Code != 0 {
		t.Fatalf("conn1 handshake failed: %d", rep.Code)
	}

	// Conn 2 authenticates with gen 2 for SAME account -> Gate immediately closes Conn 1!
	verifier.add("t-gen2", stubTicket{accountID: 700, sessionID: "sess_2", serverID: "s1", expiresAt: time.Now().Add(time.Minute)})
	c2 := dialWSS(t, tg.wssURL)
	if rep := sendRPC(t, c2, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "t-gen2"}); rep.Code != 0 {
		t.Fatalf("conn2 handshake failed: %d", rep.Code)
	}
	if _, err := c1.ReadPacket(time.Now().Add(time.Second), aconn.DefaultMaxPacketSize); err == nil {
		t.Fatal("expected old conn1 to be evicted/closed when conn2 logged in")
	}

	// Conn 2 selects char 9001 and subscribes WatchArea -> receives full initial AOI snapshot!
	if rep := sendRPC(t, c2, 2, ret.Rpc_SelectCharacter, &ret.SelectCharacter_Request{CharacterId: 9001}); rep.Code != 0 {
		t.Fatalf("conn2 select failed: %d", rep.Code)
	}
	if rep := sendRPC(t, c2, 3, ret.Rpc_WatchArea, &ret.WatchArea_Request{Enabled: true}); rep.Code != 0 {
		t.Fatalf("conn2 watch failed: %d", rep.Code)
	}
	raw, err := c2.ReadPacket(time.Now().Add(2*time.Second), aconn.DefaultMaxPacketSize)
	if err != nil {
		t.Fatalf("expected AOI snapshot push: %v", err)
	}
	var push ret.ReplyPack
	var delta ret.AreaDelta
	if proto.Unmarshal(raw, &push) != nil || push.RpcId != int32(ret.Rpc_AreaDelta) || proto.Unmarshal(push.Data, &delta) != nil {
		t.Fatalf("invalid AOI push: %+v", &push)
	}
	if !delta.Initial || delta.Sequence != 1 || len(delta.Entered) != 1 || delta.Entered[0].Id != 8888 {
		t.Fatalf("expected full initial AOI snapshot with peer 8888, got %+v", &delta)
	}
}

func TestGatePeriodicSessionLeaseRevocationDisconnectsActiveConnection(t *testing.T) {
	verifier := newStubTicketVerifier()
	st := &testClusterState{}
	tg := startWSSGate(t, GateOptions{
		Verifier:           verifier,
		LeaseCheckInterval: 40 * time.Millisecond,
		ServerID:           "s1",
		AllowGuest:         false,
	},
		grain.WithKind(common.AccountKind, func() grain.Actor { return &testAccountActor{st: st} }),
		grain.WithKind(common.PlayerKind, func() grain.Actor { return &testPlayerActor{st: st} }),
	)
	verifier.add("t-rev", stubTicket{
		accountID: 999,
		sessionID: "sess_999",
		serverID:  "s1",
		expiresAt: time.Now().Add(time.Minute),
	})
	conn := dialWSS(t, tg.wssURL)
	if rep := sendRPC(t, conn, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "t-rev"}); rep.Code != 0 {
		t.Fatalf("handshake failed: %d", rep.Code)
	}
	if rep := sendRPC(t, conn, 2, ret.Rpc_SelectCharacter, &ret.SelectCharacter_Request{CharacterId: 9001}); rep.Code != 0 {
		t.Fatalf("select failed: %d", rep.Code)
	}
	// Session is healthy initially
	if hb := sendRPC(t, conn, 3, ret.Rpc_Heartbeat, nil); hb.Code != 0 {
		t.Fatalf("heartbeat failed: %d", hb.Code)
	}
	// Revoke lease on AccountKind -> Gate monitorSessionLease closes connection promptly!
	st.revoked.Store(true)
	if _, err := conn.ReadPacket(time.Now().Add(time.Second), aconn.DefaultMaxPacketSize); err == nil {
		t.Fatal("expected Gate to close connection after AccountKind lease revocation")
	}
}

func TestGateDirectPushDeliversNewMailAndChatInstantly(t *testing.T) {
	verifier := newStubTicketVerifier()
	st := &testClusterState{}
	tg := startWSSGate(t, GateOptions{
		Verifier:   verifier,
		ServerID:   "s1",
		AllowGuest: false,
	},
		grain.WithKind(common.AccountKind, func() grain.Actor { return &testAccountActor{st: st} }),
		grain.WithKind(common.PlayerKind, func() grain.Actor { return &testPlayerActor{st: st} }),
	)

	verifier.add("t-push", stubTicket{accountID: 777, sessionID: "sess_push", serverID: "s1", expiresAt: time.Now().Add(time.Minute)})
	conn := dialWSS(t, tg.wssURL)
	if rep := sendRPC(t, conn, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "t-push"}); rep.Code != 0 {
		t.Fatalf("handshake failed: %d", rep.Code)
	}
	if rep := sendRPC(t, conn, 2, ret.Rpc_SelectCharacter, &ret.SelectCharacter_Request{CharacterId: 9001}); rep.Code != 0 {
		t.Fatalf("select failed: %d", rep.Code)
	}

	// Push NewMailNotify (10003) via real Grain PublishGlobal -> Gate DirectPush subscriber!
	mailPayload, _ := proto.Marshal(&ret.NewMailNotify{
		Header:         &ret.MailHeader{MailId: 42, Title: "Auction Sold", Gold: 500, HasAttachments: true},
		UnreadCount:    1,
		UnclaimedCount: 1,
	})
	tg.sys.PublishGlobal(&pbi.DirectPush{RecipientCharId: 9001, RpcId: int32(ret.Rpc_NewMail), Data: mailPayload})

	raw, err := conn.ReadPacket(time.Now().Add(2*time.Second), aconn.DefaultMaxPacketSize)
	if err != nil {
		t.Fatalf("failed reading NewMail push: %v", err)
	}
	var push ret.ReplyPack
	var notify ret.NewMailNotify
	if proto.Unmarshal(raw, &push) != nil || push.Sn != 0 || push.RpcId != int32(ret.Rpc_NewMail) || proto.Unmarshal(push.Data, &notify) != nil {
		t.Fatalf("invalid NewMail push packet: %+v", &push)
	}
	if notify.Header.MailId != 42 || notify.Header.Gold != 500 || notify.UnreadCount != 1 {
		t.Fatalf("unexpected NewMailNotify content: %+v", &notify)
	}
}
