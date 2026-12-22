package world_test

import (
	"encoding/hex"
	"google.golang.org/protobuf/proto"
	"grain_game/apps/shared/world"
	pbi "grain_game/proto/gen/inner"
	"grain_game/proto/gen/ret"
	"testing"
)

func TestRegionName(t *testing.T) {
	for _, k := range []world.Point{{}, {X: -1, Y: -2}, {X: 3, Y: -4}} {
		if got, err := world.ParseRegionName(world.RegionName(k)); err != nil || got != k {
			t.Fatalf("%v: %v %v", k, got, err)
		}
	}
	if _, err := world.ParseRegionName("world-1-0-0extra"); err == nil {
		t.Fatal("accepted trailing data")
	}
}

func TestSceneMoveContract(t *testing.T) {
	// Fixed wire data from the pre-split Player -> Avatar boundary.
	const wire = "082a1204080110041803209003"
	b, err := hex.DecodeString(wire)
	if err != nil {
		t.Fatal(err)
	}
	var got pbi.SceneMove
	want := &pbi.SceneMove{Uid: 42, Input: &ret.Move_Request{Dx: -1, Dy: 2}, Revision: 3, SpeedCm: 400}
	if err := proto.Unmarshal(b, &got); err != nil || !proto.Equal(&got, want) {
		t.Fatalf("decode: %v %v", err, &got)
	}
	encoded, err := proto.Marshal(want)
	if err != nil || hex.EncodeToString(encoded) != wire {
		t.Fatalf("encode: %v %x", err, encoded)
	}
}
