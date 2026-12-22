package internal

import (
	"context"
	"errors"
	"io"
	"net"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/authclient"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

const defaultHandshakeTimeout = 5 * time.Second

// TicketVerifier consumes one-time admission tickets against Auth.
type TicketVerifier interface {
	ConsumeTicket(ctx context.Context, ticket, serverID string) (*authclient.ConsumedTicket, error)
}

// LocalAccountHandler optionally handles AccountRPC/CharacterRPC in standalone unit tests without Grain.
type LocalAccountHandler interface {
	HandleAccount(ctx context.Context, rpc *pbi.AccountRPC) *pbi.AccountRPCReply
	HandleCharacter(ctx context.Context, rpc *pbi.CharacterRPC) *ret.ReplyPack
}

// LocalAvatarHandler optionally handles direct Gate->Avatar SceneMove in standalone unit tests.
type LocalAvatarHandler interface {
	HandleDirectMove(ctx context.Context, move *pbi.SceneMove) (*ret.Move_Reply, error)
}

// WSOptions configures WSS transport and formal first-frame ticket authentication on Gate.
type WSOptions struct {
	TLSCert          string
	TLSKey           string
	Verifier         TicketVerifier
	ServerID         string
	HandshakeTimeout time.Duration
	AllowGuest       bool
	DirectMove       bool
	LocalHandler     LocalAccountHandler
	LocalAvatar      LocalAvatarHandler
}

// VerifiedSession holds server-verified identity bound to an authenticated Gate connection.
type VerifiedSession struct {
	AccountID   identity.AccountID
	SessionID   identity.SessionID
	ConnGen     int64
	ServerID    string
	CharacterID identity.CharacterID
	ExpiresAt   time.Time
}

func (wss *WebsocketServer) authenticateFirstFrame(parent context.Context, conn net.Conn, sock *socket) (*VerifiedSession, bool) {
	timeout := wss.handshakeTimeout
	if timeout <= 0 {
		timeout = defaultHandshakeTimeout
	}
	deadline := time.Now().Add(timeout)
	if conn.SetReadDeadline(deadline) != nil {
		return nil, false
	}
	data, op, err := wsutil.ReadClientData(struct {
		io.Reader
		io.Writer
	}{io.LimitReader(conn, 65537), sock})
	if err != nil || op != ws.OpBinary || len(data) > 65536 {
		return nil, false
	}
	req := &ret.ReqPack{}
	if proto.Unmarshal(data, req) != nil {
		return nil, false
	}
	if req.RpcId != int32(ret.Rpc_AuthHandshake) {
		_ = sock.send(&ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId, Code: 401, Msg: "authentication required"})
		return nil, false
	}
	var body ret.AuthHandshake_Request
	if proto.Unmarshal(req.Data, &body) != nil || body.Ticket == "" {
		_ = sock.send(&ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId, Code: 400, Msg: "ticket required"})
		return nil, false
	}
	ctx, cancel := context.WithDeadline(parent, deadline)
	defer cancel()
	consumed, err := wss.verifier.ConsumeTicket(ctx, body.Ticket, wss.serverID)
	if err != nil {
		code, msg := mapAuthError(err)
		_ = sock.send(&ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId, Code: code, Msg: msg})
		return nil, false
	}
	replyBody, err := proto.Marshal(&ret.AuthHandshake_Reply{
		AccountId:     int64(consumed.AccountID),
		SessionId:     string(consumed.SessionID),
		ConnGen:       consumed.ConnGen,
		ExpiresAtUnix: consumed.ExpiresAt.Unix(),
	})
	if err != nil {
		_ = sock.send(&ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId, Code: 500, Msg: "encode error"})
		return nil, false
	}
	if sock.send(&ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId, Code: 0, Data: replyBody}) != nil {
		return nil, false
	}
	return &VerifiedSession{
		AccountID: consumed.AccountID,
		SessionID: consumed.SessionID,
		ConnGen:   consumed.ConnGen,
		ServerID:  wss.serverID,
		ExpiresAt: consumed.ExpiresAt,
	}, true
}

func mapAuthError(err error) (int32, string) {
	switch {
	case errors.Is(err, authclient.ErrUnavailable), errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return 503, "auth unavailable"
	case errors.Is(err, authclient.ErrForbidden):
		return 403, "admission forbidden"
	case errors.Is(err, authclient.ErrUnauthorized):
		return 401, "ticket invalid or expired"
	default:
		return 503, "auth unavailable"
	}
}
