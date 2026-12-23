package internal

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/authclient"
	"grain_game/apps/shared/identity"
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

func startWSSGate(t *testing.T, opts WSOptions) (*httptest.Server, string) {
	t.Helper()
	gate := NewWebsocketServerWithOptions("/ws", "127.0.0.1", "0", opts)
	srv := httptest.NewUnstartedServer(gate.Handler())
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	wssURL := "wss://" + srv.Listener.Addr().String() + "/ws"
	return srv, wssURL
}

func dialWSS(t *testing.T, rawURL string) net.Conn {
	t.Helper()
	dialer := ws.Dialer{
		TLSConfig: &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: true, // httptest self-signed cert
		},
		Timeout: 3 * time.Second,
	}
	conn, _, _, err := dialer.Dial(context.Background(), rawURL)
	if err != nil {
		t.Fatalf("dial %s: %v", rawURL, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func sendRPC(t *testing.T, conn net.Conn, sn uint64, rpcID ret.Rpc_Id, msg proto.Message) *ret.ReplyPack {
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
	if err := wsutil.WriteClientBinary(conn, raw); err != nil {
		t.Fatalf("write rpc %v: %v", rpcID, err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	data, _, err := wsutil.ReadServerData(conn)
	if err != nil {
		t.Fatalf("read reply %v: %v", rpcID, err)
	}
	var reply ret.ReplyPack
	if err := proto.Unmarshal(data, &reply); err != nil {
		t.Fatal(err)
	}
	return &reply
}

func TestGateWSSFirstFrameAuthAndRejectionCases(t *testing.T) {
	verifier := newStubTicketVerifier()
	srv, wssURL := startWSSGate(t, WSOptions{
		Verifier:         verifier,
		ServerID:         "s1",
		HandshakeTimeout: 300 * time.Millisecond,
		AllowGuest:       false,
	})

	// 1. Reject ticket in URL query string with HTTP 400
	resp, err := srv.Client().Get(srv.URL + "/ws?ticket=leak")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 when ticket in URL, got %d", resp.StatusCode)
	}

	// 2. Reject guest login when AllowGuest=false with HTTP 401 (never fall back)
	resp, err = srv.Client().Get(srv.URL + "/ws?token=" + strings.Repeat("aa", 32))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for guest when disabled, got %d", resp.StatusCode)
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
	_ = cSkip.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err := wsutil.ReadServerData(cSkip); err == nil {
		t.Fatal("expected server to close connection after unauthenticated frame")
	}

	// 8. Handshake timeout closes unauthenticated connection
	cSlow := dialWSS(t, wssURL)
	_ = cSlow.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
	if _, _, err := wsutil.ReadServerData(cSlow); err == nil {
		t.Fatal("expected server to close connection after handshake timeout")
	}

	// 9. Auth dependency outage -> 503 and never falls back to guest
	verifier.unavailable.Store(true)
	cDown := dialWSS(t, wssURL)
	if rep := sendRPC(t, cDown, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "any-ticket"}); rep.Code != 503 {
		t.Fatalf("expected 503 when auth down, got %d", rep.Code)
	}
}

type stubLocalAccount struct {
	mu       sync.Mutex
	bound    map[int64]int64
	leaves   int
	lastChar int64
}

func (s *stubLocalAccount) HandleAccount(_ context.Context, rpc *pbi.AccountRPC) *pbi.AccountRPCReply {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bound == nil {
		s.bound = make(map[int64]int64)
	}
	rep := &ret.ReplyPack{Sn: rpc.Req.Sn, RpcId: rpc.Req.RpcId}
	switch ret.Rpc_Id(rpc.Req.RpcId) {
	case ret.Rpc_CreateCharacter:
		var req ret.CreateCharacter_Request
		_ = proto.Unmarshal(rpc.Req.Data, &req)
		b, _ := proto.Marshal(&ret.CreateCharacter_Reply{Character: &ret.CharacterSummary{CharacterId: 9001, Name: req.Name, SchemaVersion: 1}})
		rep.Data = b
		return &pbi.AccountRPCReply{Reply: rep}
	case ret.Rpc_SelectCharacter:
		var req ret.SelectCharacter_Request
		_ = proto.Unmarshal(rpc.Req.Data, &req)
		s.bound[rpc.AccountId] = req.CharacterId
		b, _ := proto.Marshal(&ret.SelectCharacter_Reply{
			Character: &ret.CharacterSummary{CharacterId: req.CharacterId, Name: "Hero", SchemaVersion: 1},
			Spawn:     &ret.Move_Reply{X: 0, Y: 0, Epoch: 1, WorldHalfCm: 6400},
		})
		rep.Data = b
		return &pbi.AccountRPCReply{Reply: rep, BoundCharacterId: req.CharacterId}
	case ret.Rpc_LeaveWorld:
		delete(s.bound, rpc.AccountId)
		s.leaves++
		return &pbi.AccountRPCReply{Reply: rep, LeftWorld: true}
	default:
		rep.Code = 404
		return &pbi.AccountRPCReply{Reply: rep}
	}
}

func (s *stubLocalAccount) HandleCharacter(_ context.Context, rpc *pbi.CharacterRPC) *ret.ReplyPack {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastChar = rpc.CharacterId
	b, _ := proto.Marshal(&ret.Move_Reply{X: 20, Y: 0, Epoch: 1, WorldHalfCm: 6400})
	return &ret.ReplyPack{Sn: rpc.Req.Sn, RpcId: rpc.Req.RpcId, Data: b}
}

func TestGateFormalCharacterBindMoveAndLeaveOnDisconnect(t *testing.T) {
	verifier := newStubTicketVerifier()
	local := &stubLocalAccount{}
	_, wssURL := startWSSGate(t, WSOptions{
		Verifier:     verifier,
		ServerID:     "s1",
		AllowGuest:   false,
		LocalHandler: local,
	})
	verifier.add("t-char", stubTicket{
		accountID: 500,
		sessionID: "sess_500",
		serverID:  "s1",
		expiresAt: time.Now().Add(time.Minute),
	})
	conn := dialWSS(t, wssURL)
	if rep := sendRPC(t, conn, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "t-char"}); rep.Code != 0 {
		t.Fatalf("handshake failed: %d", rep.Code)
	}
	// Pre-select WatchArea rejected
	if rep := sendRPC(t, conn, 2, ret.Rpc_WatchArea, &ret.WatchArea_Request{Enabled: true}); rep.Code != 403 {
		t.Fatalf("expected 403 WatchArea before select, got %d", rep.Code)
	}
	// Create & select character
	if rep := sendRPC(t, conn, 3, ret.Rpc_CreateCharacter, &ret.CreateCharacter_Request{Name: "Hero", RequestId: "r1"}); rep.Code != 0 {
		t.Fatalf("create failed: %d", rep.Code)
	}
	if rep := sendRPC(t, conn, 4, ret.Rpc_SelectCharacter, &ret.SelectCharacter_Request{CharacterId: 9001}); rep.Code != 0 {
		t.Fatalf("select failed: %d", rep.Code)
	}
	// In-world Move uses Gate-bound CharacterID 9001
	if rep := sendRPC(t, conn, 5, ret.Rpc_Move, &ret.Move_Request{Dx: 20}); rep.Code != 0 {
		t.Fatalf("move failed: %d", rep.Code)
	}
	local.mu.Lock()
	gotChar := local.lastChar
	local.mu.Unlock()
	if gotChar != 9001 {
		t.Fatalf("expected bound character 9001, got %d", gotChar)
	}
	// Disconnect triggers LeaveWorld cleanup automatically
	_ = conn.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		local.mu.Lock()
		leaves := local.leaves
		local.mu.Unlock()
		if leaves > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected LeaveWorld cleanup on disconnect")
}

func TestGateEvictionClosesOldConnectionAndReconnectRestoresFullAOI(t *testing.T) {
	verifier := newStubTicketVerifier()
	local := &stubLocalAccount{}
	gate := NewWebsocketServerWithOptions("/ws", "127.0.0.1", "0", WSOptions{
		Verifier:     verifier,
		ServerID:     "s1",
		AllowGuest:   false,
		LocalHandler: local,
	})
	// Populate Gate's AOI cache with an entity so WatchArea yields a full initial snapshot.
	gate.cache.accept(&pbi.RegionBatch{
		X: 0, Y: 0, Started: 1, BaseVersion: 0,
		Delta: &pbi.RegionDelta{
			Cursor:  &pbi.RegionCursor{X: 0, Y: 0, Generation: "g1", Version: 1},
			Full:    true,
			Changed: []*pbi.SpatialBody{{Uid: 9001, X: 0, Y: 0}, {Uid: 8888, X: 100, Y: 0}},
		},
	}, time.Now())

	srv := httptest.NewUnstartedServer(gate.Handler())
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	defer srv.Close()
	wssURL := "wss://" + srv.Listener.Addr().String() + "/ws"

	// Conn 1 authenticates with gen 1
	verifier.add("t-gen1", stubTicket{accountID: 700, sessionID: "sess_1", serverID: "s1", expiresAt: time.Now().Add(time.Minute)})
	c1 := dialWSS(t, wssURL)
	if rep := sendRPC(t, c1, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "t-gen1"}); rep.Code != 0 {
		t.Fatalf("conn1 handshake failed: %d", rep.Code)
	}

	// Conn 2 authenticates with gen 2 for SAME account -> Gate immediately closes Conn 1!
	verifier.add("t-gen2", stubTicket{accountID: 700, sessionID: "sess_2", serverID: "s1", expiresAt: time.Now().Add(time.Minute)})
	c2 := dialWSS(t, wssURL)
	if rep := sendRPC(t, c2, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "t-gen2"}); rep.Code != 0 {
		t.Fatalf("conn2 handshake failed: %d", rep.Code)
	}
	_ = c1.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err := wsutil.ReadServerData(c1); err == nil {
		t.Fatal("expected old conn1 to be evicted/closed when conn2 logged in")
	}

	// Conn 2 selects char 9001 and subscribes WatchArea -> receives full initial AOI snapshot (sequence=1, initial=true, entity 8888)!
	if rep := sendRPC(t, c2, 2, ret.Rpc_SelectCharacter, &ret.SelectCharacter_Request{CharacterId: 9001}); rep.Code != 0 {
		t.Fatalf("conn2 select failed: %d", rep.Code)
	}
	if rep := sendRPC(t, c2, 3, ret.Rpc_WatchArea, &ret.WatchArea_Request{Enabled: true}); rep.Code != 0 {
		t.Fatalf("conn2 watch failed: %d", rep.Code)
	}
	_ = c2.SetReadDeadline(time.Now().Add(2 * time.Second))
	raw, _, err := wsutil.ReadServerData(c2)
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

type stubRevoker struct {
	revoked atomic.Bool
}

func (r *stubRevoker) Revalidate(_ context.Context, _ *VerifiedSession) error {
	if r.revoked.Load() {
		return authclient.ErrUnauthorized
	}
	return nil
}

func TestGatePeriodicSessionRevocationDisconnectsActiveConnection(t *testing.T) {
	verifier := newStubTicketVerifier()
	revoker := &stubRevoker{}
	_, wssURL := startWSSGate(t, WSOptions{
		Verifier:           verifier,
		Revalidator:        revoker,
		LeaseCheckInterval: 40 * time.Millisecond,
		ServerID:           "s1",
		AllowGuest:         false,
	})
	verifier.add("t-rev", stubTicket{
		accountID: 999,
		sessionID: "sess_999",
		serverID:  "s1",
		expiresAt: time.Now().Add(time.Minute),
	})
	conn := dialWSS(t, wssURL)
	if rep := sendRPC(t, conn, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "t-rev"}); rep.Code != 0 {
		t.Fatalf("handshake failed: %d", rep.Code)
	}
	// Session is healthy initially
	if hb := sendRPC(t, conn, 2, ret.Rpc_Heartbeat, nil); hb.Code != 0 {
		t.Fatalf("heartbeat failed: %d", hb.Code)
	}
	// Revoke session -> Gate lease monitor closes connection promptly!
	revoker.revoked.Store(true)
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, _, err := wsutil.ReadServerData(conn); err == nil {
		t.Fatal("expected Gate to close connection after session revocation")
	}
}

func TestGateDirectPushDeliversNewMailAndChatInstantly(t *testing.T) {
	verifier := newStubTicketVerifier()
	local := &stubLocalAccount{}
	gate := NewWebsocketServerWithOptions("/ws", "127.0.0.1", "0", WSOptions{
		Verifier:     verifier,
		ServerID:     "s1",
		AllowGuest:   false,
		LocalHandler: local,
	})
	srv := httptest.NewUnstartedServer(gate.Handler())
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	defer srv.Close()
	wssURL := "wss://" + srv.Listener.Addr().String() + "/ws"

	verifier.add("t-push", stubTicket{accountID: 777, sessionID: "sess_push", serverID: "s1", expiresAt: time.Now().Add(time.Minute)})
	conn := dialWSS(t, wssURL)
	if rep := sendRPC(t, conn, 1, ret.Rpc_AuthHandshake, &ret.AuthHandshake_Request{Ticket: "t-push"}); rep.Code != 0 {
		t.Fatalf("handshake failed: %d", rep.Code)
	}
	if rep := sendRPC(t, conn, 2, ret.Rpc_SelectCharacter, &ret.SelectCharacter_Request{CharacterId: 9001}); rep.Code != 0 {
		t.Fatalf("select failed: %d", rep.Code)
	}

	// Push NewMailNotify (10003) directly to character 9001 over WSS!
	mailPayload, _ := proto.Marshal(&ret.NewMailNotify{
		Header:         &ret.MailHeader{MailId: 42, Title: "Auction Sold", Gold: 500, HasAttachments: true},
		UnreadCount:    1,
		UnclaimedCount: 1,
	})
	if !gate.DeliverDirectPush(&pbi.DirectPush{RecipientCharId: 9001, RpcId: int32(ret.Rpc_NewMail), Data: mailPayload}) {
		t.Fatal("DeliverDirectPush returned false for active character 9001")
	}
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	raw, _, err := wsutil.ReadServerData(conn)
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
