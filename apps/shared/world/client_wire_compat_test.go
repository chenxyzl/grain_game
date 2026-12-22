package world

import (
	"encoding/binary"
	"math"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"grain_game/proto/gen/ret"
)

// clientWireDecode mirrors client/wire.gd's protobuf wire decoder so every Go test
// run verifies exact wire-level compatibility with the Godot client.
func clientWireDecode(buf []byte, repeated bool) (map[int]any, bool) {
	offset := 0
	fields := map[int]any{}
	readVarint := func() (uint64, bool) {
		var result uint64
		for i := range 10 {
			if offset >= len(buf) {
				return 0, false
			}
			b := buf[offset]
			offset++
			result |= uint64(b&127) << (7 * i)
			if b < 128 {
				return result, true
			}
		}
		return 0, false
	}
	for offset < len(buf) {
		key, ok := readVarint()
		if !ok {
			return nil, false
		}
		tag := int(key >> 3)
		if tag < 1 {
			return nil, false
		}
		switch key & 7 {
		case 0:
			n, ok := readVarint()
			if !ok {
				return nil, false
			}
			fields[tag] = n
		case 2:
			ln, ok := readVarint()
			if !ok || int(ln) > len(buf)-offset {
				return nil, false
			}
			raw := append([]byte(nil), buf[offset:offset+int(ln)]...)
			offset += int(ln)
			if repeated {
				list, _ := fields[tag].([][]byte)
				fields[tag] = append(list, raw)
			} else {
				fields[tag] = raw
			}
		case 1:
			if offset+8 > len(buf) {
				return nil, false
			}
			offset += 8
		case 5:
			if offset+4 > len(buf) {
				return nil, false
			}
			offset += 4
		default:
			return nil, false
		}
	}
	return fields, true
}

func clientZigZagDecode(n uint64) int32 {
	return int32((n >> 1) ^ -(n & 1))
}

func TestClientWireBigIntNegativeCoordsUnknownFieldsAndGapRecovery(t *testing.T) {
	// 1. 63-bit big integer IDs & negative ZigZag sint32 coordinates
	const bigCharID int64 = (1 << 62) + 987654321
	const bigNPCID uint64 = (1 << 62) + 123456789
	mv := &ret.Move_Reply{
		X: -6400, Y: -51200,
		RegionX: -1, RegionY: -2,
		Epoch: 42, Radius: 40, WorldHalfCm: 6400,
		Nearby: []*ret.Move_Nearby{
			{Id: uint64(bigCharID), Npc: false, X: -12345, Y: -1, SpeedCm: 600, Revision: 7, WeaponModel: 3},
			{Id: bigNPCID, Npc: true, X: math.MinInt32 / 2, Y: 500, SpeedCm: 300, Revision: 1},
		},
	}
	raw, err := proto.Marshal(mv)
	if err != nil {
		t.Fatal(err)
	}
	// 2. Append unknown fields of all 4 standard wire types (varint=0, fixed64=1, bytes=2, fixed32=5)
	withUnknown := append([]byte(nil), raw...)
	withUnknown = protowire.AppendTag(withUnknown, 99, protowire.VarintType)
	withUnknown = protowire.AppendVarint(withUnknown, 123456789)
	withUnknown = protowire.AppendTag(withUnknown, 100, protowire.Fixed64Type)
	withUnknown = binary.LittleEndian.AppendUint64(withUnknown, 0xdeadbeefcafebabe)
	withUnknown = protowire.AppendTag(withUnknown, 101, protowire.BytesType)
	withUnknown = protowire.AppendString(withUnknown, "future-extension-payload")
	withUnknown = protowire.AppendTag(withUnknown, 102, protowire.Fixed32Type)
	withUnknown = binary.LittleEndian.AppendUint32(withUnknown, 0x12345678)

	decoded, ok := clientWireDecode(withUnknown, true)
	if !ok {
		t.Fatal("client wire decoder failed on message with unknown fields")
	}
	if x := clientZigZagDecode(decoded[1].(uint64)); x != -6400 {
		t.Fatalf("negative X mismatch: %d", x)
	}
	if y := clientZigZagDecode(decoded[2].(uint64)); y != -51200 {
		t.Fatalf("negative Y mismatch: %d", y)
	}
	if rx := clientZigZagDecode(decoded[5].(uint64)); rx != -1 {
		t.Fatalf("negative RegionX mismatch: %d", rx)
	}
	if ry := clientZigZagDecode(decoded[6].(uint64)); ry != -2 {
		t.Fatalf("negative RegionY mismatch: %d", ry)
	}
	nearRows := decoded[8].([][]byte)
	if len(nearRows) != 2 {
		t.Fatalf("expected 2 nearby entities, got %d", len(nearRows))
	}
	r0, ok := clientWireDecode(nearRows[0], false)
	if !ok || int64(r0[1].(uint64)) != bigCharID || clientZigZagDecode(r0[3].(uint64)) != -12345 || clientZigZagDecode(r0[4].(uint64)) != -1 {
		t.Fatalf("big int / negative nearby[0] mismatch: %+v", r0)
	}
	r1, ok := clientWireDecode(nearRows[1], false)
	if !ok || r1[1].(uint64) != bigNPCID || clientZigZagDecode(r1[3].(uint64)) != math.MinInt32/2 {
		t.Fatalf("big int / min negative nearby[1] mismatch: %+v", r1)
	}

	// 3. Incremental AOI delta gap detection and full snapshot recovery
	type clientAOIState struct {
		seq      uint64
		entities map[uint64]Point
	}
	applyDelta := func(st *clientAOIState, rawDelta []byte) (needResync bool) {
		f, ok := clientWireDecode(rawDelta, true)
		if !ok {
			return true
		}
		seq, _ := f[1].(uint64)
		initial, _ := f[2].(uint64)
		if initial == 1 {
			st.entities = make(map[uint64]Point)
			st.seq = seq
		} else if seq != st.seq+1 {
			return true
		} else {
			st.seq = seq
		}
		for _, op := range []int{5, 3, 4} {
			rows, _ := f[op].([][]byte)
			for _, row := range rows {
				ef, ok := clientWireDecode(row, false)
				if !ok {
					continue
				}
				id, _ := ef[1].(uint64)
				if op == 5 {
					delete(st.entities, id)
					continue
				}
				x := clientZigZagDecode(ef[3].(uint64))
				y := clientZigZagDecode(ef[4].(uint64))
				st.entities[id] = Point{X: x, Y: y}
			}
		}
		return false
	}

	st := &clientAOIState{entities: map[uint64]Point{}}
	d1, _ := proto.Marshal(&ret.AreaDelta{Sequence: 1, Initial: true, Entered: []*ret.Move_Nearby{{Id: uint64(bigCharID), X: -100, Y: 50}}})
	if applyDelta(st, d1) || st.entities[uint64(bigCharID)] != (Point{X: -100, Y: 50}) {
		t.Fatalf("initial snapshot apply failed: %+v", st)
	}
	d2, _ := proto.Marshal(&ret.AreaDelta{Sequence: 2, Updated: []*ret.Move_Nearby{{Id: uint64(bigCharID), X: -200, Y: 50}}})
	if applyDelta(st, d2) || st.entities[uint64(bigCharID)] != (Point{X: -200, Y: 50}) {
		t.Fatalf("incremental update failed: %+v", st)
	}
	// Gap: seq 4 arrives while expecting seq 3 -> detects gap & triggers resync!
	dGap, _ := proto.Marshal(&ret.AreaDelta{Sequence: 4, Updated: []*ret.Move_Nearby{{Id: uint64(bigCharID), X: -999, Y: 0}}})
	if !applyDelta(st, dGap) {
		t.Fatal("expected sequence gap (2 -> 4) to trigger resync")
	}
	// Full recovery snapshot (initial=true, seq=1) clears stale state and restores ground truth!
	dRecover, _ := proto.Marshal(&ret.AreaDelta{Sequence: 1, Initial: true, Entered: []*ret.Move_Nearby{{Id: bigNPCID, X: 300, Y: -400}}})
	if applyDelta(st, dRecover) || len(st.entities) != 1 || st.entities[bigNPCID] != (Point{X: 300, Y: -400}) {
		t.Fatalf("full recovery snapshot failed: %+v", st)
	}
}
