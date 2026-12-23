package scene

import pbi "grain_game/proto/gen/inner"

// AvatarStats stores the World-side versioned attribute snapshot and authoritative combat HP.
// Current HP is preserved across stat updates (clamped only when MaxHP decreases) and never
// accidentally healed back to MaxHP on equipment changes.
type AvatarStats struct {
	revision      uint64
	maxHP         int32
	currentHP     int32
	hpInitialized bool
	attack        int32
	defense       int32
	speedCm       uint32
	attackSpeedMs uint32
	radiusCm      uint32
	weaponModel   uint32
	faction       uint32
	mountID       uint32
}

// ApplySnapshot applies a full attribute snapshot if its revision is strictly newer.
// Duplicate or out-of-order (older) snapshots are ignored without mutating state.
func (a *AvatarStats) ApplySnapshot(snap *pbi.AttrSnapshot) *pbi.AttrSyncReply {
	if snap == nil || snap.Revision == 0 || snap.MaxHp <= 0 || snap.SpeedCm == 0 || snap.SpeedCm > 2000 {
		return &pbi.AttrSyncReply{Applied: false, Revision: a.revision, CurrentHp: a.currentHP, NeedResync: a.revision == 0}
	}
	if snap.Revision <= a.revision {
		return &pbi.AttrSyncReply{Applied: false, Revision: a.revision, CurrentHp: a.currentHP}
	}
	a.revision = snap.Revision
	a.maxHP = snap.MaxHp
	a.attack = snap.Attack
	a.defense = snap.Defense
	a.speedCm = snap.SpeedCm
	a.attackSpeedMs = snap.AttackSpeedMs
	if snap.RadiusCm > 0 {
		a.radiusCm = snap.RadiusCm
	} else {
		a.radiusCm = Radius
	}
	a.weaponModel = snap.WeaponModel
	if snap.Faction > 0 {
		a.faction = snap.Faction
	}
	a.mountID = snap.MountId

	if snap.HasCurrentHp {
		hp := snap.CurrentHp
		if hp < 0 {
			hp = 0
		}
		if hp > a.maxHP {
			hp = a.maxHP
		}
		a.currentHP = hp
		a.hpInitialized = true
	} else if !a.hpInitialized {
		a.currentHP = snap.MaxHp
		a.hpInitialized = true
	} else if a.currentHP > a.maxHP {
		a.currentHP = a.maxHP
	}
	return &pbi.AttrSyncReply{
		Applied:   true,
		Revision:  a.revision,
		CurrentHp: a.currentHP,
	}
}

// TakeDamage reduces current HP down to 0.
func (a *AvatarStats) TakeDamage(dmg int32) int32 {
	if dmg <= 0 || !a.hpInitialized {
		return a.currentHP
	}
	a.currentHP -= dmg
	if a.currentHP < 0 {
		a.currentHP = 0
	}
	return a.currentHP
}

// Heal restores current HP up to MaxHP.
func (a *AvatarStats) Heal(amount int32) int32 {
	if amount <= 0 || !a.hpInitialized {
		return a.currentHP
	}
	a.currentHP += amount
	if a.currentHP > a.maxHP {
		a.currentHP = a.maxHP
	}
	return a.currentHP
}

// NeedsResync reports true when the Avatar was freshly spawned/rebuilt and has no snapshot yet.
func (a *AvatarStats) NeedsResync() bool {
	return a.revision == 0
}

func (a *AvatarStats) Revision() uint64     { return a.revision }
func (a *AvatarStats) CurrentHP() int32     { return a.currentHP }
func (a *AvatarStats) MaxHP() int32         { return a.maxHP }
func (a *AvatarStats) SpeedCm() uint32      { return a.speedCm }
func (a *AvatarStats) WeaponModel() uint32  { return a.weaponModel }
func (a *AvatarStats) Attack() int32        { return a.attack }
func (a *AvatarStats) Defense() int32       { return a.defense }
func (a *AvatarStats) AttackSpeedMs() uint32 { return a.attackSpeedMs }
func (a *AvatarStats) RadiusCm() uint32      { return a.radiusCm }
func (a *AvatarStats) Faction() uint32       { return a.faction }
func (a *AvatarStats) MountID() uint32       { return a.mountID }
