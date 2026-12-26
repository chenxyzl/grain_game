package world

import (
	"testing"

	"google.golang.org/protobuf/proto"
	"grain_game/proto/gen/ret"
)

func TestAOIPackRoundTripRelativeAbsoluteTier2AndZstd(t *testing.T) {
	originX, originY := int32(1200), int32(-800)
	delta := &ret.AreaDelta{
		Sequence: 42,
		Initial:  true,
		Entered: []*ret.Move_Nearby{
			// Relative int16 coordinate with full appearance/HP/speed.
			{Id: 1000000000123, Npc: false, X: 1450, Y: -620, SpeedCm: 600, Revision: 7, WeaponModel: 2, Faction: 1, Hp: 180, MaxHp: 200, MountId: 1},
			// Far entity exceeding int16 delta -> absolute coordinate fallback.
			{Id: 2000000000456, Npc: true, X: 95000, Y: -85000, SpeedCm: 350, Revision: 3, Faction: 3, Hp: 120, MaxHp: 120},
		},
		Updated: []*ret.Move_Nearby{
			// Tier2 lite distant crowd entity: only position + heading encoded.
			{Id: 3001, Npc: false, X: 6200, Y: -400, SpeedCm: 600, Revision: 11, WeaponModel: 1, Faction: 2, Hp: 200, MaxHp: 200},
		},
		Left: []*ret.Move_Nearby{
			{Id: 9001, Npc: false},
			{Id: 9002, Npc: true},
		},
	}
	meta := map[ID]AOIPackMeta{
		{Number: 1000000000123}: {Heading: QuantizeHeading(100, 100)},
		{Number: 3001}:          {Heading: QuantizeHeading(-100, 0), Tier2Lite: true},
	}

	payload, codec, err := EncodeAreaDeltaPacked(delta, originX, originY, meta)
	if err != nil {
		t.Fatalf("encode packed AOI: %v", err)
	}
	if codec != AOICodecBitPack && codec != AOICodecBitPackZstd {
		t.Fatalf("unexpected codec %d", codec)
	}

	decoded, decMeta, err := DecodeAreaDeltaPacked(payload, codec)
	if err != nil {
		t.Fatalf("decode packed AOI: %v", err)
	}
	if decoded.Sequence != delta.Sequence || decoded.Initial != delta.Initial {
		t.Fatalf("header mismatch: got seq=%d init=%v", decoded.Sequence, decoded.Initial)
	}
	if len(decoded.Entered) != 2 || !proto.Equal(decoded.Entered[0], delta.Entered[0]) || !proto.Equal(decoded.Entered[1], delta.Entered[1]) {
		t.Fatalf("entered mismatch:\ngot:  %v\nwant: %v", decoded.Entered, delta.Entered)
	}
	if len(decoded.Updated) != 1 || decoded.Updated[0].X != 6200 || decoded.Updated[0].Y != -400 || decoded.Updated[0].Hp != 0 {
		t.Fatalf("expected Tier2Lite entity to preserve coords and strip non-essential fields, got %+v", decoded.Updated[0])
	}
	if !decMeta[ID{Number: 3001}].Tier2Lite || decMeta[ID{Number: 3001}].Heading != QuantizeHeading(-100, 0) {
		t.Fatalf("expected Tier2Lite heading preserved, got %+v", decMeta[ID{Number: 3001}])
	}
	if len(decoded.Left) != 2 || decoded.Left[0].Id != 9001 || !decoded.Left[1].Npc {
		t.Fatalf("left mismatch: %+v", decoded.Left)
	}
}

func TestAOIPackBandwidthSavingsAtScale(t *testing.T) {
	delta := &ret.AreaDelta{Sequence: 99}
	meta := make(map[ID]AOIPackMeta, 120)
	for i := 0; i < 120; i++ {
		id := uint64(10000 + i)
		nb := &ret.Move_Nearby{
			Id:          id,
			X:           int32(i*45 - 2400),
			Y:           int32((i%12)*320 - 1600),
			SpeedCm:     600,
			Revision:    5,
			WeaponModel: 1,
			Faction:     1,
			Hp:          200,
			MaxHp:       200,
			MountId:     0,
		}
		delta.Updated = append(delta.Updated, nb)
		// Half are Tier-2 distant crowd entities.
		meta[ID{Number: id}] = AOIPackMeta{
			Heading:   QuantizeHeading(int32(i%5-2), int32(i%3-1)),
			Tier2Lite: i >= 60,
		}
	}
	rawPB, err := proto.Marshal(delta)
	if err != nil {
		t.Fatalf("marshal legacy protobuf: %v", err)
	}
	packed, codec, err := EncodeAreaDeltaPacked(delta, 0, 0, meta)
	if err != nil {
		t.Fatalf("encode packed: %v", err)
	}
	if codec != AOICodecBitPackZstd {
		t.Fatalf("expected zstd compression for 120-entity batch, got codec=%d", codec)
	}
	savingPct := float64(len(rawPB)-len(packed)) / float64(len(rawPB)) * 100
	t.Logf("120-entity AOI batch: protobuf=%dB packed+zstd=%dB saving=%.1f%%", len(rawPB), len(packed), savingPct)
	if savingPct < 60.0 {
		t.Fatalf("expected >= 60%% AOI bandwidth reduction, got %.1f%% (%dB -> %dB)", savingPct, len(rawPB), len(packed))
	}
	// Verify lossless decode of the 120-entity zstd batch.
	dec, _, err := DecodeAreaDeltaPacked(packed, codec)
	if err != nil {
		t.Fatalf("decode zstd batch: %v", err)
	}
	if len(dec.Updated) != 120 || dec.Updated[0].X != delta.Updated[0].X || dec.Updated[119].Y != delta.Updated[119].Y {
		t.Fatalf("decoded batch mismatch")
	}
}
