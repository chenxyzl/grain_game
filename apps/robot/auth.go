package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/authclient"
	"grain_game/apps/shared/netframe"
	"grain_game/proto/gen/ret"
)

type formalOptions struct {
	AuthURL     string
	CACert      string
	InsecureTLS bool
	ServerID    string
	Transport   string // "ws" (default) | "tcp" | "kcp"
	GateURL     string
	TCPAddr     string
	KCPAddr     string
	KCPKey      string
	Username    string
	Password    string
	CharName    string
	HTTPClient  *http.Client // optional override for tests
}

type formalClient struct {
	conn      netframe.PacketConn
	sn        uint64
	seq       uint64
	auth      *ret.AuthHandshake_Reply
	character *ret.CharacterSummary
	spawn     *ret.Move_Reply
}

type wsClientPacketConn struct {
	conn net.Conn
}

func (w *wsClientPacketConn) ReadPacket(deadline time.Time, _ int) ([]byte, error) {
	if !deadline.IsZero() {
		if err := w.conn.SetReadDeadline(deadline); err != nil {
			return nil, err
		}
	}
	data, _, err := wsutil.ReadServerData(w.conn)
	return data, err
}

func (w *wsClientPacketConn) WritePacket(payload []byte, deadline time.Time) error {
	if !deadline.IsZero() {
		if err := w.conn.SetWriteDeadline(deadline); err != nil {
			return err
		}
	}
	return wsutil.WriteClientBinary(w.conn, payload)
}

func (w *wsClientPacketConn) RemoteAddr() net.Addr { return w.conn.RemoteAddr() }
func (w *wsClientPacketConn) Transport() string    { return "ws" }
func (w *wsClientPacketConn) Close() error         { return w.conn.Close() }

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func buildTLSConfig(caCert string, insecure bool) (*tls.Config, error) {
	cfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: insecure,
	}
	if caCert != "" {
		pemBytes, err := os.ReadFile(caCert)
		if err != nil {
			return nil, err
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, errors.New("invalid CA certificate PEM")
		}
		cfg.RootCAs = pool
	}
	return cfg, nil
}

func connectFormal(ctx context.Context, opt formalOptions) (*formalClient, error) {
	tlsCfg, err := buildTLSConfig(opt.CACert, opt.InsecureTLS)
	if err != nil {
		return nil, err
	}
	var clientOpts []authclient.Option
	if opt.HTTPClient != nil {
		clientOpts = append(clientOpts, authclient.WithHTTPClient(opt.HTTPClient))
	} else {
		clientOpts = append(clientOpts, authclient.WithHTTPClient(&http.Client{
			Timeout:   8 * time.Second,
			Transport: &http.Transport{TLSClientConfig: tlsCfg},
		}))
	}
	ac, err := authclient.New(opt.AuthURL, clientOpts...)
	if err != nil {
		return nil, err
	}
	username := opt.Username
	password := opt.Password
	autoUser := false
	if username == "" {
		username = "rb_" + randomHex(6)
		autoUser = true
	}
	if password == "" {
		password = "Rb_" + randomHex(8) + "!"
	}
	if autoUser {
		if _, err := ac.Register(ctx, username, password); err != nil {
			return nil, fmt.Errorf("register: %w", err)
		}
	} else {
		if _, err := ac.Register(ctx, username, password); err != nil {
			var apiErr *authclient.APIError
			if !errors.As(err, &apiErr) || apiErr.Status != http.StatusConflict {
				return nil, fmt.Errorf("register: %w", err)
			}
		}
	}
	login, err := ac.Login(ctx, username, password)
	if err != nil {
		return nil, fmt.Errorf("login: %w", err)
	}
	serverID := opt.ServerID
	if serverID == "" {
		servers, err := ac.ListServers(ctx)
		if err == nil && len(servers) > 0 {
			serverID = servers[0].ServerID
		} else {
			serverID = "grain_game_dev"
		}
	}
	requestedTransport := strings.ToLower(strings.TrimSpace(opt.Transport))
	if requestedTransport == "" {
		requestedTransport = "ws"
	}
	tk, err := ac.IssueTicket(ctx, login.SessionToken, serverID, requestedTransport)
	if err != nil {
		return nil, fmt.Errorf("issue ticket: %w", err)
	}
	transport := strings.ToLower(strings.TrimSpace(tk.Transport))
	if transport == "" {
		transport = requestedTransport
	}

	var pktConn netframe.PacketConn
	switch transport {
	case "ws", "wss":
		gateURL := opt.GateURL
		if gateURL == "" {
			gateURL = tk.Endpoint
		}
		if gateURL == "" {
			return nil, errors.New("gate URL required (either from Auth ticket or -url)")
		}
		// Never attach credentials or tickets to URL query parameters.
		gateURL = strings.SplitN(gateURL, "?", 2)[0]
		dialer := ws.Dialer{TLSConfig: tlsCfg, Timeout: 10 * time.Second}
		rawConn, _, _, err := dialer.Dial(ctx, gateURL)
		if err != nil {
			return nil, fmt.Errorf("dial gate ws %s: %w", gateURL, err)
		}
		pktConn = &wsClientPacketConn{conn: rawConn}
	case "tcp", "tls":
		tcpAddr := opt.TCPAddr
		if tcpAddr == "" {
			tcpAddr = tk.Endpoint
		}
		if tcpAddr == "" {
			return nil, errors.New("gate TCP address required (either from Auth ticket or -tcp-addr)")
		}
		dialTLS := tlsCfg
		addr := tcpAddr
		if strings.HasPrefix(addr, "tcp://") {
			addr = strings.TrimPrefix(addr, "tcp://")
			dialTLS = nil
		} else {
			addr = strings.TrimPrefix(addr, "tls://")
		}
		pktConn, err = netframe.DialTCP(ctx, addr, dialTLS)
		if err != nil {
			return nil, fmt.Errorf("dial gate tcp %s: %w", tcpAddr, err)
		}
	case "kcp":
		kcpAddr := opt.KCPAddr
		if kcpAddr == "" {
			kcpAddr = tk.Endpoint
		}
		if kcpAddr == "" {
			return nil, errors.New("gate KCP address required (either from Auth ticket or -kcp-addr)")
		}
		addr := strings.TrimPrefix(kcpAddr, "kcp://")
		kcpKey := opt.KCPKey
		if kcpKey == "" {
			kcpKey = os.Getenv("GRAIN_GATE_KCP_KEY")
		}
		pktConn, err = netframe.DialKCP(addr, kcpKey, 0, 0)
		if err != nil {
			return nil, fmt.Errorf("dial gate kcp %s: %w", kcpAddr, err)
		}
	default:
		return nil, fmt.Errorf("unsupported transport %q (want ws, tcp, or kcp)", transport)
	}
	fc := &formalClient{conn: pktConn}
	cleanup := true
	defer func() {
		if cleanup {
			_ = pktConn.Close()
		}
	}()

	// 1. First frame AuthHandshake
	authRep := new(ret.AuthHandshake_Reply)
	if err := fc.call(ret.Rpc_AuthHandshake, authRep, &ret.AuthHandshake_Request{Ticket: tk.Ticket}); err != nil {
		return nil, fmt.Errorf("auth handshake: %w", err)
	}
	fc.auth = authRep

	// 2. List characters
	listRep := new(ret.ListCharacters_Reply)
	if err := fc.call(ret.Rpc_ListCharacters, listRep, &ret.ListCharacters_Request{}); err != nil {
		return nil, fmt.Errorf("list characters: %w", err)
	}

	// 3. Pick matching character or create one idempotently
	var chosen *ret.CharacterSummary
	for _, c := range listRep.Characters {
		if opt.CharName == "" || c.Name == opt.CharName {
			chosen = c
			break
		}
	}
	if chosen == nil {
		name := opt.CharName
		if name == "" {
			name = "Hero_" + randomHex(3)
		}
		createRep := new(ret.CreateCharacter_Reply)
		if err := fc.call(ret.Rpc_CreateCharacter, createRep, &ret.CreateCharacter_Request{
			Name:      name,
			RequestId: "robot-" + randomHex(8),
		}); err != nil {
			return nil, fmt.Errorf("create character: %w", err)
		}
		chosen = createRep.Character
	}

	// 4. Select character & enter world
	selRep := new(ret.SelectCharacter_Reply)
	if err := fc.call(ret.Rpc_SelectCharacter, selRep, &ret.SelectCharacter_Request{CharacterId: chosen.CharacterId}); err != nil {
		return nil, fmt.Errorf("select character: %w", err)
	}
	fc.character = selRep.Character
	fc.spawn = selRep.Spawn
	cleanup = false
	return fc, nil
}

func (f *formalClient) Close() error {
	if f.conn != nil {
		return f.conn.Close()
	}
	return nil
}

func (f *formalClient) call(id ret.Rpc_Id, out proto.Message, in ...proto.Message) error {
	var dataIn []byte
	if len(in) > 0 && in[0] != nil {
		var err error
		dataIn, err = proto.Marshal(in[0])
		if err != nil {
			return err
		}
	}
	f.sn++
	req, err := proto.Marshal(&ret.ReqPack{Sn: f.sn, RpcId: int32(id), Data: dataIn})
	if err != nil {
		return err
	}
	deadline := time.Now().Add(12 * time.Second)
	if err := f.conn.WritePacket(req, deadline); err != nil {
		return err
	}
	for {
		raw, err := f.conn.ReadPacket(deadline, netframe.DefaultMaxPacketBytes)
		if err != nil {
			return err
		}
		reply := new(ret.ReplyPack)
		if err := proto.Unmarshal(raw, reply); err != nil {
			return err
		}
		if reply.Sn == 0 && reply.RpcId == int32(ret.Rpc_AreaDelta) {
			var d ret.AreaDelta
			if err := proto.Unmarshal(reply.Data, &d); err != nil || d.Sequence != f.seq+1 {
				return fmt.Errorf("AOI sequence gap: got %d want %d", d.Sequence, f.seq+1)
			}
			f.seq = d.Sequence
			continue
		}
		if reply.Sn != f.sn || reply.RpcId != int32(id) {
			return fmt.Errorf("mismatched reply sn=%d rpc=%d", reply.Sn, reply.RpcId)
		}
		if reply.Code != 0 {
			return fmt.Errorf("rpc %v failed code=%d msg=%s", id, reply.Code, reply.Msg)
		}
		if out != nil && len(reply.Data) > 0 {
			if err := proto.Unmarshal(reply.Data, out); err != nil {
				return err
			}
		}
		return nil
	}
}
