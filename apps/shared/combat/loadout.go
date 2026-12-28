package combat

import (
	"errors"
	"time"

	"grain_game/apps/shared/world"
)

// 双武器心法切武常量（严禁魔法数字）。
const (
	WeaponSlotPrimary   uint32 = 0
	WeaponSlotSecondary uint32 = 1
	WeaponSlotToggle    uint32 = 2

	DefaultWeaponSwitchCooldown = 1500 * time.Millisecond
)

var (
	ErrLoadoutNotConfigured = errors.New("dual-weapon loadout not configured")
	ErrSecondaryWeaponEmpty = errors.New("secondary martial art not equipped")
	ErrWeaponSwitchCooldown = errors.New("weapon switch is on cooldown")
	ErrAlreadyInWeaponSlot  = errors.New("already in requested weapon slot")
)

// LoadoutSlot 表示主/副武器槽位的心法技能、常驻被动与奇穴效果集合。
type LoadoutSlot struct {
	MartialID      string
	WeaponModel    uint32
	SkillIDs       []uint32
	EffectIDs      []string // 心法常驻被动 + 当前激活奇穴 eff_acupoint_* 效果 ID
	SwitchSkillID  uint32
	SwitchCooldown time.Duration
}

// WeaponLoadout 保存单个角色的双武器实时切武配置与当前穿戴装备词条效果（归属单一 CombatActor 无锁持有）。
type WeaponLoadout struct {
	ActiveSlot     uint32
	Primary        LoadoutSlot
	Secondary      LoadoutSlot
	AffixEffectIDs []string // P6 M03: 穿戴装备的 eff_affix_* 无限效果（SkillModifier / AttrModifiers）
}

// Active 返回当前激活槽位配置。
func (l *WeaponLoadout) Active() LoadoutSlot {
	if l == nil {
		return LoadoutSlot{}
	}
	if l.ActiveSlot == WeaponSlotSecondary && l.Secondary.MartialID != "" {
		return l.Secondary
	}
	return l.Primary
}

// SwitchWeaponOutcome 汇报一次战中双武器实时切武（含易武连招技）的权威结果。
type SwitchWeaponOutcome struct {
	ActiveSlot           uint32
	ActiveMartialID      string
	WeaponModel          uint32
	SwitchSkillID        uint32
	SwitchSkillTriggered bool
	CastResult           *CastResult
	CooldownMs           int32
}

// SyncUnitLoadout 从 PlayerActor (ISect) 同步双武器心法与奇穴构筑，并立即激活当前槽位的技能与奇穴效果。
func (c *Engine) SyncUnitLoadout(id world.ID, loadout WeaponLoadout, now time.Time) error {
	u, ok := c.units[id]
	if !ok {
		return ErrUnitNotFound
	}
	if loadout.ActiveSlot != WeaponSlotPrimary && loadout.ActiveSlot != WeaponSlotSecondary {
		loadout.ActiveSlot = WeaponSlotPrimary
	}
	if loadout.ActiveSlot == WeaponSlotSecondary && loadout.Secondary.MartialID == "" {
		loadout.ActiveSlot = WeaponSlotPrimary
	}
	cp := cloneWeaponLoadout(loadout)
	u.Loadout = &cp
	c.applyActiveLoadoutSlot(u, now)
	return nil
}

// SwitchWeapon 在战斗中实时切换主/副武器心法，原子热换心法技能、常驻被动与奇穴效果，
// 并尝试触发新心法配置的易武连招技（SwitchSkillID）。
func (c *Engine) SwitchWeapon(id world.ID, targetSlot uint32, aimYaw float64, now time.Time) (*SwitchWeaponOutcome, error) {
	u, ok := c.units[id]
	if !ok {
		return nil, ErrUnitNotFound
	}
	if u.Dead {
		return nil, ErrCasterDead
	}
	c.pruneExpiredEffects(u, now)
	if u.State.HasAction(ActionNoCastActive) {
		return nil, ErrBlockedByState
	}
	if u.Loadout == nil || u.Loadout.Primary.MartialID == "" {
		return nil, ErrLoadoutNotConfigured
	}
	if !u.SwitchCooldownUntil.IsZero() && now.Before(u.SwitchCooldownUntil) {
		return nil, ErrWeaponSwitchCooldown
	}

	nextSlot := targetSlot
	if targetSlot == WeaponSlotToggle {
		if u.Loadout.ActiveSlot == WeaponSlotPrimary {
			nextSlot = WeaponSlotSecondary
		} else {
			nextSlot = WeaponSlotPrimary
		}
	}
	if nextSlot != WeaponSlotPrimary && nextSlot != WeaponSlotSecondary {
		return nil, ErrLoadoutNotConfigured
	}
	if nextSlot == WeaponSlotSecondary && u.Loadout.Secondary.MartialID == "" {
		return nil, ErrSecondaryWeaponEmpty
	}
	if nextSlot == u.Loadout.ActiveSlot {
		return nil, ErrAlreadyInWeaponSlot
	}

	if aimYaw != 0 {
		u.Yaw = aimYaw
	}
	// 切武可取消正在进行的前摇/后摇，契合无 GCD 动作连招手感
	if u.ActiveCast != nil {
		c.interruptActiveCast(u)
	}

	u.Loadout.ActiveSlot = nextSlot
	c.applyActiveLoadoutSlot(u, now)

	slot := u.Loadout.Active()
	cd := slot.SwitchCooldown
	if cd <= 0 {
		cd = DefaultWeaponSwitchCooldown
	}
	u.SwitchCooldownUntil = now.Add(cd)

	out := &SwitchWeaponOutcome{
		ActiveSlot:      nextSlot,
		ActiveMartialID: slot.MartialID,
		WeaponModel:     slot.WeaponModel,
		SwitchSkillID:   slot.SwitchSkillID,
		CooldownMs:      int32(cd.Milliseconds()),
	}
	// 易武技触发：若新心法配置了 switchSkillId 且施法条件满足（目标在射程内或为自身技/AOE）则立即释放；
	// 即使目标不在场也不阻塞切武本身成功。
	if slot.SwitchSkillID > 0 {
		if res, err := c.CastSkill(id, slot.SwitchSkillID, "", now); err == nil && res != nil {
			out.SwitchSkillTriggered = true
			out.CastResult = res
		}
	}
	return out, nil
}

func (c *Engine) applyActiveLoadoutSlot(u *Unit, now time.Time) {
	if u == nil || u.Loadout == nil {
		return
	}
	slot := u.Loadout.Active()
	// 1. 确保激活心法全部技能与易武技可用
	for _, sid := range slot.SkillIDs {
		if _, exists := c.skills[sid]; exists {
			u.Learned[sid] = true
		}
	}
	if slot.SwitchSkillID > 0 {
		if _, exists := c.skills[slot.SwitchSkillID]; exists {
			u.Learned[slot.SwitchSkillID] = true
		}
	}

	// 2. 构建新槽位需要常驻的心法被动、奇穴与当前穿戴装备词条无限效果集合（保持确定性顺序）
	wanted := make(map[string]bool, len(slot.EffectIDs)+len(u.Loadout.AffixEffectIDs))
	ordered := make([]string, 0, len(slot.EffectIDs)+len(u.Loadout.AffixEffectIDs))
	addEff := func(eid string) {
		if eid == "" || wanted[eid] {
			return
		}
		wanted[eid] = true
		ordered = append(ordered, eid)
	}
	for _, eid := range slot.EffectIDs {
		addEff(eid)
	}
	for _, eid := range u.Loadout.AffixEffectIDs {
		addEff(eid)
	}
	for _, sid := range slot.SkillIDs {
		if sk, exists := c.skills[sid]; exists && sk.CastMode == CastModePassive {
			for _, eid := range sk.SelfEffectIDs {
				addEff(eid)
			}
		}
	}

	// 3. 仅卸载旧心法/奇穴挂载的 FromLoadout 效果（绝不误伤独立天赋或战斗 Buff）
	mounted := make(map[string]bool, len(wanted))
	for i := len(u.Effects) - 1; i >= 0; i-- {
		ef := &u.Effects[i]
		if !ef.FromLoadout {
			continue
		}
		if !wanted[ef.Def.EffectID] {
			c.removeEffectAt(u, i, false, now)
		} else {
			mounted[ef.Def.EffectID] = true
		}
	}

	// 4. 原子挂载新心法/奇穴无限效果并标记 FromLoadout=true
	for _, eid := range ordered {
		if mounted[eid] {
			continue
		}
		if _, exists := c.effects[eid]; !exists {
			continue
		}
		out, err := c.ApplyEffectByID(u.ID, u.ID, eid, now)
		if err == nil && out.Applied && out.InstanceID != 0 {
			for i := range u.Effects {
				if u.Effects[i].InstanceID == out.InstanceID {
					u.Effects[i].FromLoadout = true
					break
				}
			}
		}
	}
}

func cloneLoadoutSlot(s LoadoutSlot) LoadoutSlot {
	return LoadoutSlot{
		MartialID:      s.MartialID,
		WeaponModel:    s.WeaponModel,
		SkillIDs:       append([]uint32(nil), s.SkillIDs...),
		EffectIDs:      append([]string(nil), s.EffectIDs...),
		SwitchSkillID:  s.SwitchSkillID,
		SwitchCooldown: s.SwitchCooldown,
	}
}

func cloneWeaponLoadout(l WeaponLoadout) WeaponLoadout {
	return WeaponLoadout{
		ActiveSlot:     l.ActiveSlot,
		Primary:        cloneLoadoutSlot(l.Primary),
		Secondary:      cloneLoadoutSlot(l.Secondary),
		AffixEffectIDs: append([]string(nil), l.AffixEffectIDs...),
	}
}
