package scene

import (
	"testing"

	"grain_game/apps/shared/common"
	"grain_game/apps/shared/world"
)

func TestMultiWorldScopedKindsAndRegionAddresses(t *testing.T) {
	if optsS1 := OptionsForWorld("s1", "", 64); len(optsS1) != 2 {
		t.Fatalf("expected 2 region kind options for s1, got %d", len(optsS1))
	}
	if optsS2 := OptionsForWorld("s2", "east", 64); len(optsS2) != 1 {
		t.Fatalf("expected 1 east region kind option for s2, got %d", len(optsS2))
	}
	if common.WorldScopedKind("s1", common.AvatarKind) == common.WorldScopedKind("s2", common.AvatarKind) {
		t.Fatal("s1 and s2 AvatarKind must be distinct")
	}
	if common.WorldScopedKind("s1", common.CombatKind) == common.WorldScopedKind("s2", common.CombatKind) {
		t.Fatal("s1 and s2 CombatKind must be distinct")
	}

	addr1 := world.RegionAddress{WorldID: "s1", SceneID: defaultRegionSceneID, Coord: point{X: 0, Y: 0}}.String()
	addr2 := world.RegionAddress{WorldID: "s2", SceneID: defaultRegionSceneID, Coord: point{X: 0, Y: 0}}.String()
	if addr1 == addr2 {
		t.Fatalf("region addresses for s1 and s2 must differ: %q", addr1)
	}
	p1, err := world.ParseRegionAddress(addr1)
	if err != nil || p1.WorldID != "s1" || p1.SceneID != defaultRegionSceneID {
		t.Fatalf("ParseRegionAddress(%q) failed: %+v %v", addr1, p1, err)
	}
}
