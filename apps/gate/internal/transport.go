package internal

import (
	"crypto/tls"
	"io"
	"net"
	"sync"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	kcp "github.com/xtaci/kcp-go/v5"
	"grain_game/apps/shared/netframe"
)

// wsPacketConn adapts a gobwas/ws upgraded net.Conn to netframe.PacketConn.
type wsPacketConn struct {
	conn    net.Conn
	writeMu sync.Mutex
}

func newWSPacketConn(conn net.Conn) *wsPacketConn {
	return &wsPacketConn{conn: conn}
}

func (w *wsPacketConn) ReadPacket(deadline time.Time, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = netframe.DefaultMaxPacketBytes
	}
	if !deadline.IsZero() {
		if err := w.conn.SetReadDeadline(deadline); err != nil {
			return nil, err
		}
	}
	data, op, err := wsutil.ReadClientData(struct {
		io.Reader
		io.Writer
	}{io.LimitReader(w.conn, int64(maxBytes)+64), w})
	if err != nil {
		return nil, err
	}
	if op != ws.OpBinary {
		return nil, netframe.ErrEmptyPacket
	}
	if len(data) > maxBytes {
		return nil, netframe.ErrPacketTooLarge
	}
	return data, nil
}

func (w *wsPacketConn) WritePacket(payload []byte, deadline time.Time) error {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	if !deadline.IsZero() {
		if err := w.conn.SetWriteDeadline(deadline); err != nil {
			return err
		}
	}
	return wsutil.WriteServerBinary(w.conn, payload)
}

// Write serializes WebSocket control frames (Pong/Close) emitted by wsutil.ReadClientData.
func (w *wsPacketConn) Write(p []byte) (int, error) {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	if err := w.conn.SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return 0, err
	}
	return w.conn.Write(p)
}

func (w *wsPacketConn) RemoteAddr() net.Addr { return w.conn.RemoteAddr() }
func (w *wsPacketConn) Transport() string    { return "ws" }
func (w *wsPacketConn) Close() error         { return w.conn.Close() }

// listenTCP creates a TCP listener (optionally wrapped with TLS 1.2+ when cert & key are provided).
func listenTCP(addr, tlsCert, tlsKey string) (net.Listener, bool, error) {
	raw, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, false, err
	}
	if tlsCert != "" && tlsKey != "" {
		cert, err := tls.LoadX509KeyPair(tlsCert, tlsKey)
		if err != nil {
			_ = raw.Close()
			return nil, false, err
		}
		return tls.NewListener(raw, &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{cert},
		}), true, nil
	}
	return raw, false, nil
}

// listenKCP creates a KCP/UDP listener with optional AES-256 block cipher and FEC shards.
func listenKCP(addr, secret string, dataShards, parityShards int) (*kcp.Listener, error) {
	block, err := netframe.NewKCPBlockCrypt(secret)
	if err != nil {
		return nil, err
	}
	return kcp.ListenWithOptions(addr, block, dataShards, parityShards)
}
