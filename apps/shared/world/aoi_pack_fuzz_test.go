package world

import (
	"testing"

	"grain_game/proto/gen/ret"
)

// FuzzDecodeAreaDeltaPacked 对 E03 位压缩与 zstd 压缩 AOI 解码器执行模糊测试，
// 验证任意畸形/截断/超大计数报文均不会导致 panic 或越界访问。
func FuzzDecodeAreaDeltaPacked(f *testing.F) {
	sample, codec, err := EncodeAreaDeltaPacked(&ret.AreaDelta{
		Initial:  true,
		Sequence: 7,
		Entered: []*ret.Move_Nearby{
			{Id: 1001, X: 120, Y: -240, Hp: 950, MaxHp: 1000, WeaponModel: 2, Faction: 1},
			{Id: 2, Npc: true, X: 3500, Y: 100, Hp: 240, MaxHp: 240, Faction: 3},
		},
		Left: []*ret.Move_Nearby{{Id: 99, Npc: false}},
	}, 0, 0, nil)
	if err == nil {
		f.Add(sample, codec)
	}
	f.Add([]byte{}, uint32(AOICodecBitPack))
	f.Add([]byte{'G', 'A', 1, 0, 0xff, 0xff}, uint32(AOICodecBitPack))
	f.Add([]byte{'G', 'A', 1, 0, 0xff, 0xff}, uint32(AOICodecBitPackZstd))

	f.Fuzz(func(t *testing.T, payload []byte, codec uint32) {
		if len(payload) > 64*1024 {
			return
		}
		_, _, _ = DecodeAreaDeltaPacked(payload, codec)
	})
}

func TestDecodeAreaDeltaPackedMinimalAbsTier2EntityAndOOMGuard(t *testing.T) {
	// 1. 4-byte minimal legal entity: abs coords (0,0) with originX=40000 + Tier2Lite (no hp/app/heading)
	src := &ret.AreaDelta{
		Sequence: 1,
		Entered: []*ret.Move_Nearby{
			{Id: 1, X: 0, Y: 0},
		},
	}
	meta := map[ID]AOIPackMeta{
		{Number: 1}: {Tier2Lite: true},
	}
	raw, codec, err := EncodeAreaDeltaPackedWithOptions(src, 40000, 0, meta, false)
	if err != nil {
		t.Fatalf("encode minimal abs tier2 failed: %v", err)
	}
	dec, decMeta, err := DecodeAreaDeltaPacked(raw, codec)
	if err != nil {
		t.Fatalf("decode minimal 4-byte abs tier2 entity must NOT be rejected: %v", err)
	}
	if len(dec.Entered) != 1 || dec.Entered[0].Id != 1 || dec.Entered[0].X != 0 || dec.Entered[0].Y != 0 || !decMeta[ID{Number: 1}].Tier2Lite {
		t.Fatalf("unexpected decoded minimal abs entity: %+v meta=%+v", dec.Entered, decMeta)
	}

	// 2. Malicious huge enteredCount must be rejected immediately without OOM
	evil := []byte{'G', 'A', 1, 0, 1, 0, 0, 0xff, 0xff, 0xff, 0xff, 0x0f, 0, 0}
	if _, _, err := DecodeAreaDeltaPacked(evil, AOICodecBitPack); err == nil {
		t.Fatal("expected malicious huge entity count to be rejected")
	}
}
