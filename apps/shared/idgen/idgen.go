// Package idgen provides a 63-bit signed-compatible Snowflake generator for persistent
// business entity identifiers (such as ItemUID), reusing Grain v1.4.1's cluster-unique
// 8-bit NodeID without truncation and persisting restart-safe timestamp watermarks in etcd.
//
// Bit layout (64 bits total, bit 63 fixed to 0 -> strictly positive int64):
//
//	+--------+---------------------+--------------+----------------+-----------------+
//	| 1b (0) | 41 Bit Timestamp ms | 5 Bit ZoneID | 8 Bit NodeID   | 9 Bit Sequence  |
//	+--------+---------------------+--------------+----------------+-----------------+
//
// Design properties (aligned with grain v1.4.1's 63-bit UUID design):
//   - Always fits in [1, math.MaxInt64]: native compatibility with MongoDB BSON Int64,
//     Godot 4 GDScript signed int64, Protobuf int64, and SQL BIGINT.
//   - 41-bit millisecond timestamp from 2025-01-01T00:00:00Z (~69.7 years, through 2094).
//   - 5-bit ZoneID (0..31) guarantees cross-realm merge safety without ID collisions.
//   - 8-bit NodeID (0..255) directly maps grain.System.NodeID() (1..255) 1:1 with zero truncation,
//     avoiding a duplicate etcd worker lease and keeping ItemUID node bits identical to Grain logs.
//   - 9-bit Sequence (512/ms = 512,000 IDs/sec/node).
//   - Monotonic clock progression (baseWall + time.Since(baseMono)) prevents runtime NTP
//     clock rollbacks, while etcd persistent timestamp watermarks prevent rollback collisions
//     across process restarts and NodeID reuse.
package idgen

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"grain_game/apps/shared/identity"
)

const (
	TimeBits uint8 = 41
	ZoneBits uint8 = 5
	NodeBits uint8 = 8
	SeqBits  uint8 = 9

	TimeMax uint64 = (1 << TimeBits) - 1
	ZoneMax uint64 = (1 << ZoneBits) - 1 // 31 (0..31)
	NodeMax uint64 = (1 << NodeBits) - 1 // 255 (matches grain v1.4.1 8-bit NodeID 1..255)
	SeqMax  uint64 = (1 << SeqBits) - 1  // 511 (512/ms = 512k/s/node)

	NodeShift = SeqBits
	ZoneShift = NodeShift + NodeBits
	TimeShift = ZoneShift + ZoneBits

	// Epoch is 2025-01-01T00:00:00Z in Unix milliseconds (same origin as grain v1.4.1).
	Epoch int64 = 1735689600000
)

// Generator emits strictly positive, monotonically ordered 63-bit IDs.
type Generator struct {
	mu       sync.Mutex
	lastMs   int64
	zone     uint64
	node     uint64
	seq      uint64
	baseWall int64
	baseMono time.Time
}

// New constructs a 63-bit Snowflake generator for (zoneID, nodeID).
// If minTimestampMs > 0 (restored from etcd watermark), emitted timestamps strictly
// advance past minTimestampMs even after a host wall-clock rollback.
func New(zoneID, nodeID uint64, minTimestampMs int64) (*Generator, error) {
	if zoneID > ZoneMax {
		return nil, fmt.Errorf("idgen: zoneID %d exceeds max %d", zoneID, ZoneMax)
	}
	if nodeID > NodeMax {
		return nil, fmt.Errorf("idgen: nodeID %d exceeds max %d", nodeID, NodeMax)
	}
	now := time.Now()
	baseWall := max(now.UnixMilli(), Epoch)
	if minTimestampMs >= baseWall {
		baseWall = minTimestampMs + 1
	}
	return &Generator{
		zone:     zoneID,
		node:     nodeID,
		baseWall: baseWall,
		baseMono: now,
	}, nil
}

func (g *Generator) nowMs() int64 {
	return g.baseWall + time.Since(g.baseMono).Milliseconds()
}

// ZoneID returns the configured 5-bit zone identifier.
func (g *Generator) ZoneID() uint64 { return g.zone }

// NodeID returns the configured 8-bit Grain node identifier.
func (g *Generator) NodeID() uint64 { return g.node }

// CurrentWatermarkMs returns the highest millisecond timestamp reached by this generator
// (at least nowMs), used for persisting restart-safe watermarks to etcd.
func (g *Generator) CurrentWatermarkMs() int64 {
	g.mu.Lock()
	ms := max(g.lastMs, g.nowMs())
	g.mu.Unlock()
	return ms
}

// Next returns the next strictly positive 63-bit ID (1..math.MaxInt64).
func (g *Generator) Next() int64 {
	g.mu.Lock()
	now := g.nowMs()
	if now < g.lastMs {
		now = g.lastMs
	}
	if now == g.lastMs {
		g.seq = (g.seq + 1) & SeqMax
		if g.seq == 0 {
			for now <= g.lastMs {
				runtime.Gosched()
				now = g.nowMs()
			}
		}
	} else {
		g.seq = 0
	}
	g.lastMs = now
	elapsed := uint64(now-Epoch) & TimeMax
	id := (elapsed << TimeShift) | (g.zone << ZoneShift) | (g.node << NodeShift) | g.seq
	g.mu.Unlock()
	return int64(id)
}

// NextItemUID returns the next unique 63-bit ItemUID.
func (g *Generator) NextItemUID() identity.ItemUID {
	return identity.ItemUID(g.Next())
}

// ParseTimeMs extracts the Unix millisecond timestamp encoded in id.
func ParseTimeMs(id int64) int64 {
	if id <= 0 {
		return 0
	}
	return Epoch + int64((uint64(id)>>TimeShift)&TimeMax)
}

// ParseZoneID extracts the 5-bit ZoneID encoded in id.
func ParseZoneID(id int64) uint64 {
	if id <= 0 {
		return 0
	}
	return (uint64(id) >> ZoneShift) & ZoneMax
}

// ParseNodeID extracts the 8-bit Grain NodeID encoded in id.
func ParseNodeID(id int64) uint64 {
	if id <= 0 {
		return 0
	}
	return (uint64(id) >> NodeShift) & NodeMax
}

// ParseSequence extracts the 9-bit per-millisecond sequence encoded in id.
func ParseSequence(id int64) uint64 {
	if id <= 0 {
		return 0
	}
	return uint64(id) & SeqMax
}

var defaultGen atomic.Pointer[Generator]

func init() {
	g, err := New(0, 0, 0)
	if err != nil {
		panic(err)
	}
	defaultGen.Store(g)
}

// SetDefault installs an already-initialized Generator as the process-wide default.
func SetDefault(g *Generator) {
	if g == nil {
		panic("idgen: nil generator")
	}
	defaultGen.Store(g)
}

// InitDefault replaces the process-wide default generator with explicit (zoneID, nodeID, minTimestampMs).
func InitDefault(zoneID, nodeID uint64, minTimestampMs int64) error {
	g, err := New(zoneID, nodeID, minTimestampMs)
	if err != nil {
		return err
	}
	defaultGen.Store(g)
	return nil
}

// Next generates a 63-bit positive ID using the process-wide default generator.
func Next() int64 {
	return defaultGen.Load().Next()
}

// NextItemUID generates a 63-bit positive ItemUID using the process-wide default generator.
func NextItemUID() identity.ItemUID {
	return defaultGen.Load().NextItemUID()
}
