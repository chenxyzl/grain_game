package scene

import (
	"testing"

	pbi "grain_game/proto/gen/inner"
)

func TestAvatarStatsVersioningOrderingAndHPPreservation(t *testing.T) {
	var st AvatarStats
	if !st.NeedsResync() {
		t.Fatal("fresh avatar must require initial resync")
	}

	// 1. Apply initial revision 1 -> initializes CurrentHP = MaxHP (1000)
	r1 := st.ApplySnapshot(&pbi.AttrSnapshot{
		Uid: 42, Revision: 1, MaxHp: 1000, Attack: 50, Defense: 20, SpeedCm: 600, AttackSpeedMs: 1000, RadiusCm: 40, WeaponModel: 1,
	})
	if !r1.Applied || r1.Revision != 1 || st.CurrentHP() != 1000 || st.NeedsResync() {
		t.Fatalf("rev 1 failed: %+v hp=%d", r1, st.CurrentHP())
	}

	// 2. Take 400 combat damage -> CurrentHP = 600
	if hp := st.TakeDamage(400); hp != 600 {
		t.Fatalf("expected 600 hp after damage, got %d", hp)
	}

	// 3. Equipping stronger armor increases MaxHP to 1400 (rev 3) -> MUST NOT reset CurrentHP to 1400!
	r3 := st.ApplySnapshot(&pbi.AttrSnapshot{
		Uid: 42, Revision: 3, MaxHp: 1400, Attack: 80, Defense: 35, SpeedCm: 650, AttackSpeedMs: 900, RadiusCm: 40, WeaponModel: 7,
	})
	if !r3.Applied || r3.Revision != 3 || st.CurrentHP() != 600 || st.MaxHP() != 1400 || st.WeaponModel() != 7 || st.SpeedCm() != 650 {
		t.Fatalf("rev 3 must preserve currentHP=600: %+v hp=%d max=%d", r3, st.CurrentHP(), st.MaxHP())
	}

	// 4. Out-of-order older snapshot (rev 2) is ignored!
	r2 := st.ApplySnapshot(&pbi.AttrSnapshot{
		Uid: 42, Revision: 2, MaxHp: 1100, Attack: 60, Defense: 25, SpeedCm: 610, AttackSpeedMs: 950, RadiusCm: 40, WeaponModel: 2,
	})
	if r2.Applied || st.Revision() != 3 || st.WeaponModel() != 7 || st.CurrentHP() != 600 {
		t.Fatalf("out-of-order rev 2 must be ignored: %+v", r2)
	}

	// 5. Duplicate snapshot (rev 3) is ignored!
	r3Dup := st.ApplySnapshot(&pbi.AttrSnapshot{
		Uid: 42, Revision: 3, MaxHp: 9999, Attack: 999, Defense: 999, SpeedCm: 700, WeaponModel: 99,
	})
	if r3Dup.Applied || st.MaxHP() != 1400 || st.CurrentHP() != 600 {
		t.Fatalf("duplicate rev 3 must be ignored: %+v", r3Dup)
	}

	// 6. Unequipping armor drops MaxHP to 500 (rev 4) -> CurrentHP clamps down from 600 to 500
	r4 := st.ApplySnapshot(&pbi.AttrSnapshot{
		Uid: 42, Revision: 4, MaxHp: 500, Attack: 40, Defense: 10, SpeedCm: 600, AttackSpeedMs: 1000, RadiusCm: 40, WeaponModel: 0,
	})
	if !r4.Applied || st.CurrentHP() != 500 || st.MaxHP() != 500 {
		t.Fatalf("rev 4 clamp failed: %+v hp=%d max=%d", r4, st.CurrentHP(), st.MaxHP())
	}

	// 7. Rebuilt Avatar starts fresh (NeedsResync=true) and accepts full snapshot pull at rev 4
	var rebuilt AvatarStats
	if !rebuilt.NeedsResync() {
		t.Fatal("rebuilt avatar must need resync")
	}
	rp := rebuilt.ApplySnapshot(&pbi.AttrSnapshot{
		Uid: 42, Revision: 4, MaxHp: 500, Attack: 40, Defense: 10, SpeedCm: 600, AttackSpeedMs: 1000, RadiusCm: 40, WeaponModel: 0,
	})
	if !rp.Applied || rebuilt.Revision() != 4 || rebuilt.CurrentHP() != 500 {
		t.Fatalf("rebuilt avatar pull failed: %+v", rp)
	}
}
