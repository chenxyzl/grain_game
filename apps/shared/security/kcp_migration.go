package security

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	kcpMigMagic0       byte = 'G'
	kcpMigMagic1       byte = 'M'
	kcpMigVersion      byte = 1
	kcpMigHeaderPrefix      = 20 // Magic(2) + Ver(1) + Flags(1) + SessionID(8) + Seq(8)
	kcpMigHMACLen           = 16 // Truncated HMAC-SHA256 (128-bit)
	KCPMigHeaderLen         = kcpMigHeaderPrefix + kcpMigHMACLen
	kcpMigReplayWin    = uint64(64)
	kcpMigMaxPacket    = 65536
	kcpMigNetworkName  = "kcp-session"
	kcpMigUDPNetwork   = "udp"
)

var (
	ErrInvalidMigrationFrame = errors.New("kcp migration: invalid frame")
	ErrUnknownSession        = errors.New("kcp migration: unknown session id")
	ErrInvalidHMAC           = errors.New("kcp migration: hmac verification failed")
	ErrReplayPacket          = errors.New("kcp migration: replayed or expired sequence")
)

// VirtualSessionAddr exposes a stable logical peer address to upper KCP sessions so underlying
// Wi-Fi <-> 5G IP/port changes stay completely invisible to KCP ARQ state.
type VirtualSessionAddr struct {
	SessionID uint64
}

func (a VirtualSessionAddr) Network() string { return kcpMigNetworkName }
func (a VirtualSessionAddr) String() string  { return fmt.Sprintf("sid:%d", a.SessionID) }

// slidingReplayWindow implements a 64-packet anti-replay window (RFC 6479 style).
type slidingReplayWindow struct {
	highest uint64
	bitmap  uint64
}

func (w *slidingReplayWindow) accept(seq uint64) bool {
	if seq == 0 {
		return false
	}
	if w.highest == 0 {
		w.highest = seq
		w.bitmap = 1
		return true
	}
	if seq > w.highest {
		shift := seq - w.highest
		if shift >= kcpMigReplayWin {
			w.bitmap = 1
		} else {
			w.bitmap = (w.bitmap << shift) | 1
		}
		w.highest = seq
		return true
	}
	diff := w.highest - seq
	if diff >= kcpMigReplayWin {
		return false
	}
	mask := uint64(1) << diff
	if w.bitmap&mask != 0 {
		return false
	}
	w.bitmap |= mask
	return true
}

// SealMigrationPacket wraps an inner KCP datagram with SessionID, sequence number, and 128-bit HMAC-SHA256.
func SealMigrationPacket(sessionID, seq uint64, sessionKey, payload []byte) []byte {
	out := make([]byte, KCPMigHeaderLen+len(payload))
	out[0] = kcpMigMagic0
	out[1] = kcpMigMagic1
	out[2] = kcpMigVersion
	out[3] = 0
	binary.BigEndian.PutUint64(out[4:12], sessionID)
	binary.BigEndian.PutUint64(out[12:20], seq)
	copy(out[KCPMigHeaderLen:], payload)

	mac := computeMigrationHMAC(sessionKey, out[:kcpMigHeaderPrefix], payload)
	copy(out[kcpMigHeaderPrefix:KCPMigHeaderLen], mac[:kcpMigHMACLen])
	return out
}

// ParseMigrationHeader extracts (sessionID, seq, mac, payload) without verifying MAC yet.
func ParseMigrationHeader(frame []byte) (sessionID, seq uint64, tag, payload []byte, err error) {
	if len(frame) < KCPMigHeaderLen || frame[0] != kcpMigMagic0 || frame[1] != kcpMigMagic1 || frame[2] != kcpMigVersion {
		return 0, 0, nil, nil, ErrInvalidMigrationFrame
	}
	sessionID = binary.BigEndian.Uint64(frame[4:12])
	seq = binary.BigEndian.Uint64(frame[12:20])
	tag = frame[kcpMigHeaderPrefix:KCPMigHeaderLen]
	payload = frame[KCPMigHeaderLen:]
	return sessionID, seq, tag, payload, nil
}

func computeMigrationHMAC(key, headerPrefix, payload []byte) [sha256.Size]byte {
	h := hmac.New(sha256.New, key)
	_, _ = h.Write(headerPrefix)
	_, _ = h.Write(payload)
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return sum
}

type migSessionEntry struct {
	key        []byte
	peerAddr   net.Addr
	replay     slidingReplayWindow
	outSeq     uint64
	migrations uint64
}

// MigrationEvent is emitted whenever an authenticated session seamlessly switches its UDP endpoint (Wi-Fi <-> 5G).
type MigrationEvent struct {
	SessionID uint64
	OldAddr   string
	NewAddr   string
	At        time.Time
}

// MigratingPacketConn wraps a net.PacketConn with QUIC-style SessionID + HMAC authentication
// and seamless peer IP/port migration (Wi-Fi <-> 5G) without interrupting upper KCP connections.
// Shared network transport infrastructure (concurrent ReadFrom/WriteTo goroutines).
type MigratingPacketConn struct {
	raw        net.PacketConn
	onMigrate  func(MigrationEvent)
	mu         sync.RWMutex
	sessions   map[uint64]*migSessionEntry
	readBuf    []byte
	closed     atomic.Bool
}

var _ net.PacketConn = (*MigratingPacketConn)(nil)

// NewMigratingPacketConn wraps an underlying UDP PacketConn with seamless SessionID migration.
func NewMigratingPacketConn(raw net.PacketConn, onMigrate func(MigrationEvent)) *MigratingPacketConn {
	return &MigratingPacketConn{
		raw:       raw,
		onMigrate: onMigrate,
		sessions:  make(map[uint64]*migSessionEntry),
		readBuf:   make([]byte, kcpMigMaxPacket),
	}
}

// RegisterSession authorizes sessionID with sessionKey so packets from any IP/port carrying valid HMAC
// are accepted and automatically update the peer's live return route.
func (m *MigratingPacketConn) RegisterSession(sessionID uint64, sessionKey []byte) {
	cp := append([]byte(nil), sessionKey...)
	m.mu.Lock()
	m.sessions[sessionID] = &migSessionEntry{key: cp}
	m.mu.Unlock()
}

// UnregisterSession revokes sessionID on logout/kick.
func (m *MigratingPacketConn) UnregisterSession(sessionID uint64) {
	m.mu.Lock()
	delete(m.sessions, sessionID)
	m.mu.Unlock()
}

// PeerAddr returns the currently active real UDP address bound to sessionID.
func (m *MigratingPacketConn) PeerAddr(sessionID uint64) (net.Addr, uint64, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ent := m.sessions[sessionID]
	if ent == nil {
		return nil, 0, false
	}
	return ent.peerAddr, ent.migrations, true
}

// ReadFrom reads authenticated datagrams, seamlessly migrating peer addresses on IP/port change,
// and returns VirtualSessionAddr{SessionID} so upper KCP layers stay uninterrupted.
func (m *MigratingPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		n, remoteAddr, err := m.raw.ReadFrom(m.readBuf)
		if err != nil {
			return 0, nil, err
		}
		frame := m.readBuf[:n]
		sid, seq, tag, payload, pErr := ParseMigrationHeader(frame)
		if pErr != nil {
			continue // silently drop malformed UDP noise
		}

		m.mu.Lock()
		ent := m.sessions[sid]
		if ent == nil {
			m.mu.Unlock()
			continue
		}
		expected := computeMigrationHMAC(ent.key, frame[:kcpMigHeaderPrefix], payload)
		if !hmac.Equal(tag, expected[:kcpMigHMACLen]) {
			m.mu.Unlock()
			continue
		}
		if !ent.replay.accept(seq) {
			m.mu.Unlock()
			continue
		}
		var ev *MigrationEvent
		if ent.peerAddr == nil {
			ent.peerAddr = remoteAddr
		} else if ent.peerAddr.String() != remoteAddr.String() {
			old := ent.peerAddr.String()
			ent.peerAddr = remoteAddr
			ent.migrations++
			ev = &MigrationEvent{
				SessionID: sid,
				OldAddr:   old,
				NewAddr:   remoteAddr.String(),
				At:        time.Now().UTC(),
			}
		}
		m.mu.Unlock()

		if ev != nil && m.onMigrate != nil {
			m.onMigrate(*ev)
		}
		copied := copy(p, payload)
		return copied, VirtualSessionAddr{SessionID: sid}, nil
	}
}

// WriteTo seals and sends payload to the session's most recently migrated real UDP address.
func (m *MigratingPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	va, ok := addr.(VirtualSessionAddr)
	if !ok {
		return 0, ErrUnknownSession
	}
	m.mu.Lock()
	ent := m.sessions[va.SessionID]
	if ent == nil || ent.peerAddr == nil {
		m.mu.Unlock()
		return 0, ErrUnknownSession
	}
	ent.outSeq++
	seq := ent.outSeq
	target := ent.peerAddr
	key := ent.key
	m.mu.Unlock()

	sealed := SealMigrationPacket(va.SessionID, seq, key, p)
	_, err := m.raw.WriteTo(sealed, target)
	if err != nil {
		return 0, err
	}
	return len(p), nil
}

func (m *MigratingPacketConn) Close() error {
	m.closed.Store(true)
	return m.raw.Close()
}
func (m *MigratingPacketConn) LocalAddr() net.Addr                { return m.raw.LocalAddr() }
func (m *MigratingPacketConn) SetDeadline(t time.Time) error      { return m.raw.SetDeadline(t) }
func (m *MigratingPacketConn) SetReadDeadline(t time.Time) error  { return m.raw.SetReadDeadline(t) }
func (m *MigratingPacketConn) SetWriteDeadline(t time.Time) error { return m.raw.SetWriteDeadline(t) }

// MigratingClientConn is the matching client-side UDP helper capable of hot-swapping its local
// UDP socket (simulating Wi-Fi <-> 5G handover) while preserving SessionID + HMAC authentication.
type MigratingClientConn struct {
	mu         sync.Mutex
	conn       *net.UDPConn
	serverAddr *net.UDPAddr
	sessionID  uint64
	sessionKey []byte
	seq        uint64
	replay     slidingReplayWindow
}

func NewMigratingClientConn(serverAddr string, sessionID uint64, sessionKey []byte) (*MigratingClientConn, error) {
	raddr, err := net.ResolveUDPAddr(kcpMigUDPNetwork, serverAddr)
	if err != nil {
		return nil, err
	}
	c, err := net.ListenUDP(kcpMigUDPNetwork, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		return nil, err
	}
	return &MigratingClientConn{
		conn:       c,
		serverAddr: raddr,
		sessionID:  sessionID,
		sessionKey: append([]byte(nil), sessionKey...),
	}, nil
}

// MigrateSocket binds a brand new local UDP socket/port (simulating Wi-Fi -> 5G network handoff)
// and closes the old socket while retaining SessionID, HMAC key, and monotonic sequence numbers.
func (c *MigratingClientConn) MigrateSocket() (oldLocal, newLocal string, err error) {
	nextConn, err := net.ListenUDP(kcpMigUDPNetwork, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		return "", "", err
	}
	c.mu.Lock()
	old := c.conn
	oldLocal = old.LocalAddr().String()
	c.conn = nextConn
	newLocal = nextConn.LocalAddr().String()
	c.mu.Unlock()
	_ = old.Close()
	return oldLocal, newLocal, nil
}

func (c *MigratingClientConn) Send(payload []byte) error {
	c.mu.Lock()
	c.seq++
	seq := c.seq
	conn := c.conn
	sealed := SealMigrationPacket(c.sessionID, seq, c.sessionKey, payload)
	c.mu.Unlock()
	_, err := conn.WriteToUDP(sealed, c.serverAddr)
	return err
}

func (c *MigratingClientConn) Recv(timeout time.Duration) ([]byte, error) {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if timeout > 0 {
		_ = conn.SetReadDeadline(time.Now().Add(timeout))
	}
	buf := make([]byte, kcpMigMaxPacket)
	n, _, err := conn.ReadFromUDP(buf)
	if err != nil {
		return nil, err
	}
	frame := buf[:n]
	sid, seq, tag, payload, err := ParseMigrationHeader(frame)
	if err != nil {
		return nil, err
	}
	if sid != c.sessionID {
		return nil, ErrUnknownSession
	}
	expected := computeMigrationHMAC(c.sessionKey, frame[:kcpMigHeaderPrefix], payload)
	if !hmac.Equal(tag, expected[:kcpMigHMACLen]) {
		return nil, ErrInvalidHMAC
	}
	c.mu.Lock()
	ok := c.replay.accept(seq)
	c.mu.Unlock()
	if !ok {
		return nil, ErrReplayPacket
	}
	return append([]byte(nil), payload...), nil
}

func (c *MigratingClientConn) Close() error {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn != nil {
		return conn.Close()
	}
	return nil
}
