package world

import (
	"encoding/binary"
	"errors"
	"math"
	"sync"

	"github.com/klauspost/compress/zstd"
	"grain_game/proto/gen/ret"
)

// AOI packed codec constants matching AreaDelta.packed_codec.
const (
	AOICodecProtobuf    uint32 = 0
	AOICodecBitPack     uint32 = 1
	AOICodecBitPackZstd uint32 = 2
)

const (
	aoiPackMagic0   byte = 'G'
	aoiPackMagic1   byte = 'A'
	aoiPackVersion  byte = 1
	aoiHeaderFlagInit byte = 1 << 0

	// Per-entity bitmask flags inside packed snapshots.
	aoiFlagNPC           byte = 1 << 0
	aoiFlagAbsCoords     byte = 1 << 1
	aoiFlagHasAppearance byte = 1 << 2
	aoiFlagHasHP         byte = 1 << 3
	aoiFlagHasSpeed      byte = 1 << 4
	aoiFlagHasRevision   byte = 1 << 5
	aoiFlagTier2Lite     byte = 1 << 6
	aoiFlagHasHeading    byte = 1 << 7

	// Relative int16 fixed-point centimeter range: [-32767, +32767] (~327.67m).
	aoiRelCoordMax int32 = math.MaxInt16
	aoiRelCoordMin int32 = -math.MaxInt16

	// Minimum raw bit-packed size before applying zstd compression.
	aoiZstdMinBytes = 96

	// Quantized heading resolution: 256 buckets across 360 degrees.
	aoiHeadingBuckets    = 256.0
	aoiHeadingMask       = 0xFF
	aoiPackFixedHdrBytes       = 4
	aoiRelCoordPairBytes       = 4
	aoiEstHeaderBytes          = 24
	aoiEstEntityBytes          = 18
	aoiEstLeftBytes            = 6
	aoiPackMaxDecodedBytes     = 4 * 1024 * 1024
	aoiPackMaxEntitiesPerBatch = 65535
	aoiPackMinNearbyBytes      = 4 // flags(1) + id(>=1) + absX(>=1) + absY(>=1)
	aoiPackMinLeftBytes        = 2 // flags(1) + id(>=1)
)

var (
	errInvalidPackedAOI = errors.New("invalid packed AOI snapshot")

	zstdEncPool = sync.Pool{
		New: func() any {
			enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest))
			if err != nil {
				panic(err)
			}
			return enc
		},
	}
	zstdDecPool = sync.Pool{
		New: func() any {
			dec, err := zstd.NewReader(nil, zstd.WithDecoderMaxMemory(aoiPackMaxDecodedBytes))
			if err != nil {
				panic(err)
			}
			return dec
		},
	}
)

// AOIPackMeta carries optional per-entity quantization hints (heading & LOD tier)
// when encoding a quantized bit-packed AreaDelta snapshot.
type AOIPackMeta struct {
	Heading   uint8
	Tier2Lite bool
}

// QuantizeHeading converts a 2D displacement (dx, dy) into a 1-byte heading bucket (0..255).
func QuantizeHeading(dx, dy int32) uint8 {
	if dx == 0 && dy == 0 {
		return 0
	}
	rad := math.Atan2(float64(dy), float64(dx))
	if rad < 0 {
		rad += 2 * math.Pi
	}
	bucket := int(math.Round(rad / (2 * math.Pi) * aoiHeadingBuckets))
	return uint8(bucket & aoiHeadingMask)
}

// EncodeAreaDeltaPacked encodes an AreaDelta relative to (originX, originY) using
// int16 relative centimeter coordinates, uint8 heading, status bitmasks, and optional zstd compression.
// Returns (payload, codec, error).
func EncodeAreaDeltaPacked(delta *ret.AreaDelta, originX, originY int32, meta map[ID]AOIPackMeta) ([]byte, uint32, error) {
	return EncodeAreaDeltaPackedWithOptions(delta, originX, originY, meta, true)
}

// EncodeAreaDeltaPackedWithOptions encodes an AreaDelta into quantized bit-packed binary format,
// applying zstd compression only when allowZstd is true and payload size >= aoiZstdMinBytes.
func EncodeAreaDeltaPackedWithOptions(delta *ret.AreaDelta, originX, originY int32, meta map[ID]AOIPackMeta, allowZstd bool) ([]byte, uint32, error) {
	if delta == nil {
		return nil, AOICodecProtobuf, errInvalidPackedAOI
	}
	estSize := aoiEstHeaderBytes + (len(delta.Entered)+len(delta.Updated))*aoiEstEntityBytes + len(delta.Left)*aoiEstLeftBytes
	buf := make([]byte, 0, estSize)

	var hFlags byte
	if delta.Initial {
		hFlags |= aoiHeaderFlagInit
	}
	buf = append(buf, aoiPackMagic0, aoiPackMagic1, aoiPackVersion, hFlags)
	buf = binary.AppendUvarint(buf, delta.Sequence)
	buf = binary.AppendVarint(buf, int64(originX))
	buf = binary.AppendVarint(buf, int64(originY))
	buf = binary.AppendUvarint(buf, uint64(len(delta.Entered)))
	buf = binary.AppendUvarint(buf, uint64(len(delta.Updated)))
	buf = binary.AppendUvarint(buf, uint64(len(delta.Left)))

	for _, e := range delta.Entered {
		buf = appendPackedNearby(buf, e, originX, originY, meta)
	}
	for _, u := range delta.Updated {
		buf = appendPackedNearby(buf, u, originX, originY, meta)
	}
	for _, l := range delta.Left {
		var lf byte
		if l.Npc {
			lf |= aoiFlagNPC
		}
		buf = append(buf, lf)
		buf = binary.AppendUvarint(buf, l.Id)
	}

	if allowZstd && len(buf) >= aoiZstdMinBytes {
		enc := zstdEncPool.Get().(*zstd.Encoder)
		compressed := enc.EncodeAll(buf, make([]byte, 0, len(buf)))
		zstdEncPool.Put(enc)
		if len(compressed) < len(buf) {
			return compressed, AOICodecBitPackZstd, nil
		}
	}
	return buf, AOICodecBitPack, nil
}

func appendPackedNearby(buf []byte, n *ret.Move_Nearby, originX, originY int32, meta map[ID]AOIPackMeta) []byte {
	if n == nil {
		return buf
	}
	id := ID{Number: n.Id, NPC: n.Npc}
	m := meta[id]
	dx := n.X - originX
	dy := n.Y - originY
	useAbs := dx < aoiRelCoordMin || dx > aoiRelCoordMax || dy < aoiRelCoordMin || dy > aoiRelCoordMax

	var flags byte
	if n.Npc {
		flags |= aoiFlagNPC
	}
	if useAbs {
		flags |= aoiFlagAbsCoords
	}
	if m.Heading != 0 {
		flags |= aoiFlagHasHeading
	}
	if m.Tier2Lite {
		flags |= aoiFlagTier2Lite
	} else {
		if n.WeaponModel != 0 || n.Faction != 0 || n.MountId != 0 {
			flags |= aoiFlagHasAppearance
		}
		if n.Hp != 0 || n.MaxHp != 0 {
			flags |= aoiFlagHasHP
		}
		if n.SpeedCm != 0 {
			flags |= aoiFlagHasSpeed
		}
		if n.Revision != 0 {
			flags |= aoiFlagHasRevision
		}
	}

	buf = append(buf, flags)
	buf = binary.AppendUvarint(buf, n.Id)
	if useAbs {
		buf = binary.AppendVarint(buf, int64(n.X))
		buf = binary.AppendVarint(buf, int64(n.Y))
	} else {
		buf = binary.LittleEndian.AppendUint16(buf, uint16(int16(dx)))
		buf = binary.LittleEndian.AppendUint16(buf, uint16(int16(dy)))
	}
	if flags&aoiFlagHasHeading != 0 {
		buf = append(buf, m.Heading)
	}
	if flags&aoiFlagTier2Lite != 0 {
		return buf
	}
	if flags&aoiFlagHasSpeed != 0 {
		buf = binary.AppendUvarint(buf, uint64(n.SpeedCm))
	}
	if flags&aoiFlagHasRevision != 0 {
		buf = binary.AppendUvarint(buf, n.Revision)
	}
	if flags&aoiFlagHasAppearance != 0 {
		buf = binary.AppendUvarint(buf, uint64(n.WeaponModel))
		buf = binary.AppendUvarint(buf, uint64(n.Faction))
		buf = binary.AppendUvarint(buf, uint64(n.MountId))
	}
	if flags&aoiFlagHasHP != 0 {
		buf = binary.AppendVarint(buf, int64(n.Hp))
		buf = binary.AppendVarint(buf, int64(n.MaxHp))
	}
	return buf
}

// DecodeAreaDeltaPacked decodes a packed AOI snapshot (bitpack or bitpack+zstd)
// back into an AreaDelta and optional per-entity heading/LOD metadata.
func DecodeAreaDeltaPacked(payload []byte, codec uint32) (*ret.AreaDelta, map[ID]AOIPackMeta, error) {
	raw := payload
	switch codec {
	case AOICodecBitPack:
		// Already raw bit-packed payload.
	case AOICodecBitPackZstd:
		dec := zstdDecPool.Get().(*zstd.Decoder)
		var err error
		raw, err = dec.DecodeAll(payload, nil)
		zstdDecPool.Put(dec)
		if err != nil {
			return nil, nil, err
		}
	default:
		return nil, nil, errInvalidPackedAOI
	}

	if len(raw) < aoiPackFixedHdrBytes || raw[0] != aoiPackMagic0 || raw[1] != aoiPackMagic1 || raw[2] != aoiPackVersion {
		return nil, nil, errInvalidPackedAOI
	}
	hFlags := raw[3]
	pos := aoiPackFixedHdrBytes

	readUvarint := func() (uint64, error) {
		v, n := binary.Uvarint(raw[pos:])
		if n <= 0 {
			return 0, errInvalidPackedAOI
		}
		pos += n
		return v, nil
	}
	readVarint := func() (int64, error) {
		v, n := binary.Varint(raw[pos:])
		if n <= 0 {
			return 0, errInvalidPackedAOI
		}
		pos += n
		return v, nil
	}

	seq, err := readUvarint()
	if err != nil {
		return nil, nil, err
	}
	ox, err := readVarint()
	if err != nil {
		return nil, nil, err
	}
	oy, err := readVarint()
	if err != nil {
		return nil, nil, err
	}
	enteredCount, err := readUvarint()
	if err != nil {
		return nil, nil, err
	}
	updatedCount, err := readUvarint()
	if err != nil {
		return nil, nil, err
	}
	leftCount, err := readUvarint()
	if err != nil {
		return nil, nil, err
	}
	if enteredCount > aoiPackMaxEntitiesPerBatch || updatedCount > aoiPackMaxEntitiesPerBatch || leftCount > aoiPackMaxEntitiesPerBatch {
		return nil, nil, errInvalidPackedAOI
	}
	rem := uint64(len(raw) - pos)
	if (enteredCount+updatedCount)*aoiPackMinNearbyBytes+leftCount*aoiPackMinLeftBytes > rem {
		return nil, nil, errInvalidPackedAOI
	}

	originX, originY := int32(ox), int32(oy)
	meta := make(map[ID]AOIPackMeta, enteredCount+updatedCount)
	decodeNearby := func() (*ret.Move_Nearby, error) {
		if pos >= len(raw) {
			return nil, errInvalidPackedAOI
		}
		flags := raw[pos]
		pos++
		uid, err := readUvarint()
		if err != nil {
			return nil, err
		}
		nb := &ret.Move_Nearby{Id: uid, Npc: flags&aoiFlagNPC != 0}
		if flags&aoiFlagAbsCoords != 0 {
			x, err := readVarint()
			if err != nil {
				return nil, err
			}
			y, err := readVarint()
			if err != nil {
				return nil, err
			}
			nb.X, nb.Y = int32(x), int32(y)
		} else {
			if pos+aoiRelCoordPairBytes > len(raw) {
				return nil, errInvalidPackedAOI
			}
			dx := int16(binary.LittleEndian.Uint16(raw[pos : pos+2]))
			dy := int16(binary.LittleEndian.Uint16(raw[pos+2 : pos+aoiRelCoordPairBytes]))
			pos += aoiRelCoordPairBytes
			nb.X = originX + int32(dx)
			nb.Y = originY + int32(dy)
		}
		var em AOIPackMeta
		if flags&aoiFlagHasHeading != 0 {
			if pos >= len(raw) {
				return nil, errInvalidPackedAOI
			}
			em.Heading = raw[pos]
			pos++
		}
		if flags&aoiFlagTier2Lite != 0 {
			em.Tier2Lite = true
			meta[ID{Number: nb.Id, NPC: nb.Npc}] = em
			return nb, nil
		}
		if flags&aoiFlagHasSpeed != 0 {
			v, err := readUvarint()
			if err != nil {
				return nil, err
			}
			nb.SpeedCm = uint32(v)
		}
		if flags&aoiFlagHasRevision != 0 {
			v, err := readUvarint()
			if err != nil {
				return nil, err
			}
			nb.Revision = v
		}
		if flags&aoiFlagHasAppearance != 0 {
			w, err := readUvarint()
			if err != nil {
				return nil, err
			}
			f, err := readUvarint()
			if err != nil {
				return nil, err
			}
			m, err := readUvarint()
			if err != nil {
				return nil, err
			}
			nb.WeaponModel = uint32(w)
			nb.Faction = uint32(f)
			nb.MountId = uint32(m)
		}
		if flags&aoiFlagHasHP != 0 {
			hp, err := readVarint()
			if err != nil {
				return nil, err
			}
			mhp, err := readVarint()
			if err != nil {
				return nil, err
			}
			nb.Hp = int32(hp)
			nb.MaxHp = int32(mhp)
		}
		if em.Heading != 0 {
			meta[ID{Number: nb.Id, NPC: nb.Npc}] = em
		}
		return nb, nil
	}

	out := &ret.AreaDelta{
		Sequence: seq,
		Initial:  hFlags&aoiHeaderFlagInit != 0,
	}
	if enteredCount > 0 {
		out.Entered = make([]*ret.Move_Nearby, 0, enteredCount)
		for i := uint64(0); i < enteredCount; i++ {
			nb, err := decodeNearby()
			if err != nil {
				return nil, nil, err
			}
			out.Entered = append(out.Entered, nb)
		}
	}
	if updatedCount > 0 {
		out.Updated = make([]*ret.Move_Nearby, 0, updatedCount)
		for i := uint64(0); i < updatedCount; i++ {
			nb, err := decodeNearby()
			if err != nil {
				return nil, nil, err
			}
			out.Updated = append(out.Updated, nb)
		}
	}
	if leftCount > 0 {
		out.Left = make([]*ret.Move_Nearby, 0, leftCount)
		for i := uint64(0); i < leftCount; i++ {
			if pos >= len(raw) {
				return nil, nil, errInvalidPackedAOI
			}
			lf := raw[pos]
			pos++
			uid, err := readUvarint()
			if err != nil {
				return nil, nil, err
			}
			out.Left = append(out.Left, &ret.Move_Nearby{Id: uid, Npc: lf&aoiFlagNPC != 0})
		}
	}
	return out, meta, nil
}
