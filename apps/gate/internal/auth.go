package internal

import (
	"context"
	"crypto/tls"
	"errors"
	"time"

	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/authclient"
	"grain_game/apps/shared/identity"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
)

const defaultHandshakeTimeout = 5 * time.Second

// TicketVerifier consumes one-time admission tickets against Auth, binding serverID and transport.
type TicketVerifier interface {
	ConsumeTicket(ctx context.Context, ticket, serverID, transport string) (*authclient.ConsumedTicket, error)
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

// SessionRevalidator periodically checks whether a verified login session is still active
// (not revoked, banned, or lease-expired).
type SessionRevalidator interface {
	Revalidate(ctx context.Context, s *VerifiedSession) error
}

// GateOptions configures multi-transport listeners (WSS, TCP+TLS, KCP/UDP) and formal first-frame ticket auth on Gate.
type GateOptions struct {
	TLSCert            string
	TLSKey             string
	TLSConfig          *tls.Config
	PublicHost         string
	TCPPort            string
	KCPPort            string
	KCPKey             string
	KCPDataShards      int
	KCPParityShards    int
	Verifier           TicketVerifier
	Revalidator        SessionRevalidator
	LeaseCheckInterval time.Duration
	StatsLogInterval   time.Duration
	ServerID           string
	HandshakeTimeout   time.Duration
	AllowGuest         bool
	DirectMove         bool
	LocalHandler       LocalAccountHandler
	LocalAvatar        LocalAvatarHandler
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

func (g *GateServer) authenticateFirstFrame(parent context.Context, transport string, data []byte, sock *socket) (*VerifiedSession, bool) {
	req := &ret.ReqPack{}
	if proto.Unmarshal(data, req) != nil {
		return nil, false
	}
	reject := func(code int32, msg string) {
		_ = sock.send(&ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId, Code: code, Msg: msg})
	}
	if req.RpcId != int32(ret.Rpc_AuthHandshake) {
		reject(401, "authentication required")
		return nil, false
	}
	var body ret.AuthHandshake_Request
	if proto.Unmarshal(req.Data, &body) != nil || body.Ticket == "" {
		reject(400, "ticket required")
		return nil, false
	}
	timeout := g.handshakeTimeout
	if timeout <= 0 {
		timeout = defaultHandshakeTimeout
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	consumed, err := g.verifier.ConsumeTicket(ctx, body.Ticket, g.serverID, transport)
	if err != nil {
		code, msg := mapAuthError(err)
		reject(code, msg)
		return nil, false
	}
	replyBody, err := proto.Marshal(&ret.AuthHandshake_Reply{
		AccountId:     int64(consumed.AccountID),
		SessionId:     string(consumed.SessionID),
		ConnGen:       consumed.ConnGen,
		ExpiresAtUnix: consumed.ExpiresAt.Unix(),
	})
	if err != nil {
		reject(500, "encode error")
		return nil, false
	}
	if sock.send(&ret.ReplyPack{Sn: req.Sn, RpcId: req.RpcId, Code: 0, Data: replyBody}) != nil {
		return nil, false
	}
	return &VerifiedSession{
		AccountID: consumed.AccountID,
		SessionID: consumed.SessionID,
		ConnGen:   consumed.ConnGen,
		ServerID:  g.serverID,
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
