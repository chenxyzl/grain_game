// Package netframe provides unified binary packet framing across WebSocket, TCP(TLS), and KCP(UDP).
package netframe

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	kcp "github.com/xtaci/kcp-go/v5"
)

const DefaultMaxPacketBytes = 65536

var (
	ErrPacketTooLarge = errors.New("packet exceeds maximum allowed size")
	ErrEmptyPacket    = errors.New("empty packet frame")
)

// PacketConn abstracts message-framed binary transports (WebSocket, TCP/TLS, KCP/UDP).
type PacketConn interface {
	ReadPacket(deadline time.Time, maxBytes int) ([]byte, error)
	WritePacket(payload []byte, deadline time.Time) error
	RemoteAddr() net.Addr
	Transport() string
	Close() error
}

// LengthPrefixedConn frames binary packets over a stream net.Conn (TCP, TLS, or KCP)
// using a 4-byte big-endian uint32 length prefix followed by payload bytes.
type LengthPrefixedConn struct {
	conn      net.Conn
	transport string
	writeMu   sync.Mutex
}

func NewLengthPrefixedConn(conn net.Conn, transport string) *LengthPrefixedConn {
	return &LengthPrefixedConn{conn: conn, transport: transport}
}

func (c *LengthPrefixedConn) ReadPacket(deadline time.Time, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxPacketBytes
	}
	if !deadline.IsZero() {
		if err := c.conn.SetReadDeadline(deadline); err != nil {
			return nil, err
		}
	}
	var hdr [4]byte
	if _, err := io.ReadFull(c.conn, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 {
		return nil, ErrEmptyPacket
	}
	if int(n) > maxBytes {
		return nil, ErrPacketTooLarge
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(c.conn, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func (c *LengthPrefixedConn) WritePacket(payload []byte, deadline time.Time) error {
	if len(payload) == 0 {
		return ErrEmptyPacket
	}
	if len(payload) > DefaultMaxPacketBytes {
		return ErrPacketTooLarge
	}
	frame := make([]byte, 4+len(payload))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(payload)))
	copy(frame[4:], payload)

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if !deadline.IsZero() {
		if err := c.conn.SetWriteDeadline(deadline); err != nil {
			return err
		}
	}
	_, err := c.conn.Write(frame)
	return err
}

func (c *LengthPrefixedConn) RemoteAddr() net.Addr { return c.conn.RemoteAddr() }
func (c *LengthPrefixedConn) Transport() string    { return c.transport }
func (c *LengthPrefixedConn) Close() error         { return c.conn.Close() }

// ConfigureKCP applies low-latency MMO settings to a KCP UDP session.
func ConfigureKCP(sess *kcp.UDPSession) {
	sess.SetStreamMode(true)
	sess.SetWriteDelay(false)
	// Turbo mode: nodelay=1, interval=10ms, fast-resend=2, no congestion control=1
	sess.SetNoDelay(1, 10, 2, 1)
	sess.SetWindowSize(128, 128)
	sess.SetMtu(1200)
	sess.SetACKNoDelay(true)
}

// NewKCPBlockCrypt derives a 32-byte AES-256 block cipher when secret is non-empty.
// Returns nil when secret is empty (plain KCP for local dev).
func NewKCPBlockCrypt(secret string) (kcp.BlockCrypt, error) {
	if secret == "" {
		return nil, nil
	}
	sum := sha256.Sum256([]byte(secret))
	return kcp.NewAESBlockCrypt(sum[:])
}

// DialTCP opens a length-prefixed TCP connection (wrapping TLS 1.2+ when tlsCfg != nil).
func DialTCP(ctx context.Context, addr string, tlsCfg *tls.Config) (*LengthPrefixedConn, error) {
	d := &net.Dialer{Timeout: 8 * time.Second}
	raw, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	if tc, ok := raw.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	var conn net.Conn = raw
	if tlsCfg != nil {
		cfg := tlsCfg.Clone()
		if cfg.MinVersion == 0 {
			cfg.MinVersion = tls.VersionTLS12
		}
		if cfg.ServerName == "" && !cfg.InsecureSkipVerify {
			if host, _, splitErr := net.SplitHostPort(addr); splitErr == nil {
				cfg.ServerName = host
			}
		}
		tconn := tls.Client(raw, cfg)
		if err := tconn.HandshakeContext(ctx); err != nil {
			_ = raw.Close()
			return nil, err
		}
		conn = tconn
	}
	return NewLengthPrefixedConn(conn, "tcp"), nil
}

// DialKCP opens a length-prefixed KCP/UDP session with matching cipher & FEC shards.
func DialKCP(addr, secret string, dataShards, parityShards int) (*LengthPrefixedConn, error) {
	block, err := NewKCPBlockCrypt(secret)
	if err != nil {
		return nil, err
	}
	sess, err := kcp.DialWithOptions(addr, block, dataShards, parityShards)
	if err != nil {
		return nil, err
	}
	ConfigureKCP(sess)
	return NewLengthPrefixedConn(sess, "kcp"), nil
}
