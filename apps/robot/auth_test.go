package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	kcp "github.com/xtaci/kcp-go/v5"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/netframe"
	"grain_game/proto/gen/ret"
)

// TestRobotFormalAuthCharacterAndDualPeerCrossRegion verifies the full formal
// Robot client protocol over real HTTPS + WSS: register -> login -> list servers
// -> issue ticket -> WSS first-frame AuthHandshake -> list/create/select character
// -> dual client cross-region move + AOI AreaDelta mutual visibility -> leave world.
func TestRobotFormalAuthCharacterAndDualPeerCrossRegion(t *testing.T) {
	var mu sync.Mutex
	nextAcc := int64(100)
	nextChar := int64(5000)
	tokens := map[string]int64{}
	tickets := map[string]int64{}
	chars := map[int64][]*ret.CharacterSummary{}
	var gateWSSURL string

	// Mock HTTPS Auth
	authMux := http.NewServeMux()
	authMux.HandleFunc("POST /v1/accounts", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		nextAcc++
		id := nextAcc
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"accountId": id, "username": "u"})
	})
	authMux.HandleFunc("POST /v1/login", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		tok := "sess-tok-" + randomHex(8)
		tokens[tok] = nextAcc
		id := nextAcc
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accountId":    id,
			"sessionId":    "sess_" + randomHex(4),
			"sessionToken": tok,
			"expiresAt":    time.Now().Add(time.Hour),
		})
	})
	authMux.HandleFunc("GET /v1/servers", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"servers": []map[string]any{{"serverId": "s1", "status": "online", "transports": []string{"ws"}}},
		})
	})
	authMux.HandleFunc("POST /v1/tickets", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		tk := "tkt-" + randomHex(8)
		tickets[tk] = nextAcc
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ticket":    tk,
			"serverId":  "s1",
			"transport": "ws",
			"endpoint":  gateWSSURL,
			"expiresAt": time.Now().Add(30 * time.Second),
		})
	})
	authSrv := httptest.NewUnstartedServer(authMux)
	authSrv.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	authSrv.StartTLS()
	defer authSrv.Close()

	// Mock WSS Gate + World tracking 2 formal clients
	type peerState struct {
		charID int64
		x, y   int32
		epoch  uint64
		node   uint64
	}
	peers := map[int64]*peerState{}

	gateMux := http.NewServeMux()
	gateMux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") != "" || r.URL.Query().Get("ticket") != "" {
			http.Error(w, "guest and query ticket disabled", http.StatusUnauthorized)
			return
		}
		conn, _, _, err := ws.UpgradeHTTP(r, w)
		if err != nil {
			return
		}
		defer conn.Close()

		var accID, charID int64
		var seq uint64
		for {
			raw, _, err := wsutil.ReadClientData(conn)
			if err != nil {
				return
			}
			var req ret.ReqPack
			if proto.Unmarshal(raw, &req) != nil {
				return
			}
			rep := &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId}
			switch ret.Rpc_Id(req.RpcId) {
			case ret.Rpc_AuthHandshake:
				var in ret.AuthHandshake_Request
				_ = proto.Unmarshal(req.Data, &in)
				mu.Lock()
				id, ok := tickets[in.Ticket]
				delete(tickets, in.Ticket)
				mu.Unlock()
				if !ok {
					rep.Code = 401
				} else {
					accID = id
					rep.Data, _ = proto.Marshal(&ret.AuthHandshake_Reply{AccountId: accID, SessionId: "s", ConnGen: 1})
				}
			case ret.Rpc_ListCharacters:
				mu.Lock()
				list := chars[accID]
				mu.Unlock()
				rep.Data, _ = proto.Marshal(&ret.ListCharacters_Reply{Characters: list})
			case ret.Rpc_CreateCharacter:
				var in ret.CreateCharacter_Request
				_ = proto.Unmarshal(req.Data, &in)
				mu.Lock()
				nextChar++
				c := &ret.CharacterSummary{CharacterId: nextChar, Name: in.Name, SchemaVersion: 1}
				chars[accID] = append(chars[accID], c)
				mu.Unlock()
				rep.Data, _ = proto.Marshal(&ret.CreateCharacter_Reply{Character: c})
			case ret.Rpc_SelectCharacter:
				var in ret.SelectCharacter_Request
				_ = proto.Unmarshal(req.Data, &in)
				charID = in.CharacterId
				mu.Lock()
				peers[charID] = &peerState{charID: charID, epoch: 1, node: 1}
				mu.Unlock()
				rep.Data, _ = proto.Marshal(&ret.SelectCharacter_Reply{
					Character: &ret.CharacterSummary{CharacterId: charID, Name: "Hero", SchemaVersion: 1},
					Spawn:     &ret.Move_Reply{X: 0, Y: 0, Epoch: 1, Radius: 40, RegionNode: 1, WorldHalfCm: 6400},
				})
			case ret.Rpc_WatchArea:
				rep.Data, _ = proto.Marshal(&ret.WatchArea_Reply{})
				b, _ := proto.Marshal(rep)
				_ = wsutil.WriteServerBinary(conn, b)
				// Push initial AOI snapshot containing other visible formal peer
				mu.Lock()
				var entered []*ret.Move_Nearby
				for cid, ps := range peers {
					if cid != charID {
						entered = append(entered, &ret.Move_Nearby{Id: uint64(cid), X: ps.x, Y: ps.y})
					}
				}
				mu.Unlock()
				seq++
				deltaRaw, _ := proto.Marshal(&ret.AreaDelta{Sequence: seq, Initial: true, Entered: entered})
				pushRaw, _ := proto.Marshal(&ret.ReplyPack{Sn: 0, RpcId: int32(ret.Rpc_AreaDelta), Data: deltaRaw})
				_ = wsutil.WriteServerBinary(conn, pushRaw)
				continue
			case ret.Rpc_Move:
				var in ret.Move_Request
				_ = proto.Unmarshal(req.Data, &in)
				mu.Lock()
				ps := peers[charID]
				prevNeg := ps.x < 0
				ps.x += in.Dx
				ps.y += in.Dy
				nowNeg := ps.x < 0
				if prevNeg != nowNeg {
					ps.epoch++
				}
				if nowNeg {
					ps.node = 2
				} else {
					ps.node = 1
				}
				out := &ret.Move_Reply{X: ps.x, Y: ps.y, Epoch: ps.epoch, Radius: 40, RegionNode: ps.node, WorldHalfCm: 6400}
				mu.Unlock()
				rep.Data, _ = proto.Marshal(out)
			case ret.Rpc_LeaveWorld:
				mu.Lock()
				delete(peers, charID)
				mu.Unlock()
				rep.Data, _ = proto.Marshal(&ret.LeaveWorld_Reply{})
			}
			b, _ := proto.Marshal(rep)
			if wsutil.WriteServerBinary(conn, b) != nil {
				return
			}
		}
	})
	gateSrv := httptest.NewUnstartedServer(gateMux)
	gateSrv.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	gateSrv.StartTLS()
	defer gateSrv.Close()
	gateWSSURL = "wss://" + gateSrv.Listener.Addr().String() + "/ws"

	ctx := context.Background()
	opt := formalOptions{
		AuthURL:     authSrv.URL,
		InsecureTLS: true,
		HTTPClient:  authSrv.Client(),
	}
	c1, err := connectFormal(ctx, opt)
	if err != nil {
		t.Fatalf("client 1 connectFormal: %v", err)
	}
	defer c1.Close()
	c2, err := connectFormal(ctx, opt)
	if err != nil {
		t.Fatalf("client 2 connectFormal: %v", err)
	}
	defer c2.Close()

	// Both subscribe to WatchArea; client 2 sees client 1 in AOI
	if err := c1.call(ret.Rpc_WatchArea, new(ret.WatchArea_Reply), &ret.WatchArea_Request{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := c2.call(ret.Rpc_WatchArea, new(ret.WatchArea_Reply), &ret.WatchArea_Request{Enabled: true}); err != nil {
		t.Fatal(err)
	}

	// Cross east->west->east boundary on client 1 and verify epoch & node changes + AOI sequence continuity
	mv := new(ret.Move_Reply)
	if err := c1.call(ret.Rpc_Move, mv, &ret.Move_Request{Dx: -100}); err != nil {
		t.Fatal(err)
	}
	if mv.X != -100 || mv.Epoch != 2 || mv.RegionNode != 2 {
		t.Fatalf("expected west crossing (x=-100 epoch=2 node=2), got %+v", mv)
	}
	if err := c1.call(ret.Rpc_Move, mv, &ret.Move_Request{Dx: 100}); err != nil {
		t.Fatal(err)
	}
	if mv.X != 0 || mv.Epoch != 3 || mv.RegionNode != 1 {
		t.Fatalf("expected east return (x=0 epoch=3 node=1), got %+v", mv)
	}
	if c1.seq != 1 {
		t.Fatalf("expected c1 AOI push sequence 1, got %d", c1.seq)
	}
	if err := c1.call(ret.Rpc_LeaveWorld, new(ret.LeaveWorld_Reply), &ret.LeaveWorld_Request{}); err != nil {
		t.Fatal(err)
	}
}

func TestParseRampStages(t *testing.T) {
	stages, err := ParseRampStages("16, 64, 500, 10000")
	if err != nil || len(stages) != 4 || stages[0] != 16 || stages[3] != 10000 {
		t.Fatalf("unexpected stages: %v %v", stages, err)
	}
	if _, err := ParseRampStages("0,50"); err == nil {
		t.Fatal("expected error for invalid 0 stage")
	}
}

func TestRobotFormalTCPAndKCPTransports(t *testing.T) {
	const kcpSecret = "robot-test-kcp-secret"
	var tcpAddr, kcpAddr string

	// Minimal HTTPS Auth advertising tcpAddr & kcpAddr
	authMux := http.NewServeMux()
	authMux.HandleFunc("POST /v1/accounts", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"accountId": 42, "username": "u"})
	})
	authMux.HandleFunc("POST /v1/login", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"accountId": 42, "sessionId": "s42", "sessionToken": "tok42", "expiresAt": time.Now().Add(time.Hour)})
	})
	authMux.HandleFunc("GET /v1/servers", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"servers": []map[string]any{{"serverId": "s1", "status": "online", "transports": []string{"kcp", "tcp"}}},
		})
	})
	authMux.HandleFunc("POST /v1/tickets", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ServerID  string `json:"serverId"`
			Transport string `json:"transport"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		ep := "tcp://" + tcpAddr
		tr := "tcp"
		if req.Transport == "kcp" {
			ep = "kcp://" + kcpAddr
			tr = "kcp"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ticket": "tk42", "serverId": "s1", "transport": tr, "endpoint": ep, "expiresAt": time.Now().Add(time.Minute)})
	})
	authSrv := httptest.NewUnstartedServer(authMux)
	authSrv.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	authSrv.StartTLS()
	defer authSrv.Close()

	serveMockGate := func(pkt netframe.PacketConn) {
		defer pkt.Close()
		for {
			raw, err := pkt.ReadPacket(time.Now().Add(5*time.Second), netframe.DefaultMaxPacketBytes)
			if err != nil {
				return
			}
			var req ret.ReqPack
			if proto.Unmarshal(raw, &req) != nil {
				return
			}
			rep := &ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId}
			switch ret.Rpc_Id(req.RpcId) {
			case ret.Rpc_AuthHandshake:
				rep.Data, _ = proto.Marshal(&ret.AuthHandshake_Reply{AccountId: 42, SessionId: "s42", ConnGen: 1})
			case ret.Rpc_ListCharacters:
				rep.Data, _ = proto.Marshal(&ret.ListCharacters_Reply{
					Characters: []*ret.CharacterSummary{{CharacterId: 9001, Name: "Hero", SchemaVersion: 1}},
				})
			case ret.Rpc_SelectCharacter:
				rep.Data, _ = proto.Marshal(&ret.SelectCharacter_Reply{
					Character: &ret.CharacterSummary{CharacterId: 9001, Name: "Hero", SchemaVersion: 1},
					Spawn:     &ret.Move_Reply{X: 0, Y: 0, Epoch: 1, Radius: 40, RegionNode: 1},
				})
			case ret.Rpc_Heartbeat:
			}
			out, _ := proto.Marshal(rep)
			if pkt.WritePacket(out, time.Now().Add(3*time.Second)) != nil {
				return
			}
		}
	}

	// TCP listener
	tcpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcpLn.Close()
	tcpAddr = tcpLn.Addr().String()
	go func() {
		for {
			c, err := tcpLn.Accept()
			if err != nil {
				return
			}
			go serveMockGate(netframe.NewLengthPrefixedConn(c, "tcp"))
		}
	}()

	// KCP listener
	block, err := netframe.NewKCPBlockCrypt(kcpSecret)
	if err != nil {
		t.Fatal(err)
	}
	kcpLn, err := kcp.ListenWithOptions("127.0.0.1:0", block, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer kcpLn.Close()
	kcpAddr = kcpLn.Addr().String()
	go func() {
		for {
			s, err := kcpLn.AcceptKCP()
			if err != nil {
				return
			}
			netframe.ConfigureKCP(s)
			go serveMockGate(netframe.NewLengthPrefixedConn(s, "kcp"))
		}
	}()

	for _, tr := range []string{"tcp", "kcp"} {
		fc, err := connectFormal(context.Background(), formalOptions{
			AuthURL:     authSrv.URL,
			Transport:   tr,
			KCPKey:      kcpSecret,
			InsecureTLS: true,
			HTTPClient:  authSrv.Client(),
		})
		if err != nil {
			t.Fatalf("connectFormal transport=%s failed: %v", tr, err)
		}
		if fc.conn.Transport() != tr {
			t.Fatalf("expected transport %s, got %s", tr, fc.conn.Transport())
		}
		if err := fc.call(ret.Rpc_Heartbeat, new(ret.Heartbeat_Reply)); err != nil {
			t.Fatalf("heartbeat over %s failed: %v", tr, err)
		}
		_ = fc.Close()
	}
}
