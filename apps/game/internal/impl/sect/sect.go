package sect

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/chenxyzl/gsgen/gsmodel"
	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/gameclock"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/table"
)

var _ iface.ISect = (*Sect)(nil)

type sectDef struct {
	ID               string
	Name             string
	MasterNpcName    string
	DefaultMartialID string
	DailyQuestID     string
	DailyTitle       string
	DailyTargetCount int32
	DailyRewardGold  int64
	DailyRewardRep   int64
}

type martialDef struct {
	ID               string
	Name             string
	SectID           string
	WeaponType       string
	WeaponModel      uint32
	Role             string
	SkillIDs         []uint32
	PassiveEffectIDs []string
	SwitchSkillID    uint32
	SwitchCooldown   time.Duration
}

type acupointDef struct {
	ID        string
	MartialID string
	Tier      int32
	SlotIndex int32
	Name      string
	EffectID  string
}

var canonicalSects = map[string]sectDef{
	"sect_wuming": {
		ID: "sect_wuming", Name: "无名剑庐", MasterNpcName: "无名剑主", DefaultMartialID: "ma_wuming_sword",
		DailyQuestID: "daily_wuming_spar", DailyTitle: "剑庐试剑：击败 3 名野外巡逻敌怪", DailyTargetCount: 3, DailyRewardGold: 250, DailyRewardRep: 120,
	},
	"sect_jiujian": {
		ID: "sect_jiujian", Name: "玄剑阁", MasterNpcName: "独孤掌门", DefaultMartialID: "ma_jiujian_sword",
		DailyQuestID: "daily_jiujian_hunt", DailyTitle: "玄剑磨锋：击败 3 名野外敌怪淬炼剑气", DailyTargetCount: 3, DailyRewardGold: 250, DailyRewardRep: 120,
	},
	"sect_zhenyue": {
		ID: "sect_zhenyue", Name: "镇岳枪府", MasterNpcName: "镇岳大将军", DefaultMartialID: "ma_zhenyue_spear",
		DailyQuestID: "daily_zhenyue_guard", DailyTitle: "镇岳巡防：清除 3 名边界扰乱者", DailyTargetCount: 3, DailyRewardGold: 280, DailyRewardRep: 130,
	},
	"sect_hanshuang": {
		ID: "sect_hanshuang", Name: "寒霜书院", MasterNpcName: "霜华院主", DefaultMartialID: "ma_hanshuang_staff",
		DailyQuestID: "daily_hanshuang_trial", DailyTitle: "寒霜试炼：击败 3 名野外敌怪凝霜", DailyTargetCount: 3, DailyRewardGold: 260, DailyRewardRep: 120,
	},
}

var canonicalMartials = map[string]martialDef{
	"ma_wuming_sword": {
		ID: "ma_wuming_sword", Name: "无名剑法", SectID: "sect_wuming", WeaponType: "sword", WeaponModel: 2, Role: table.MartialRoleDPS,
		SkillIDs: []uint32{1, 2, 3, 1010002}, SwitchSkillID: 1, SwitchCooldown: combat.DefaultWeaponSwitchCooldown,
	},
	"ma_jiujian_sword": {
		ID: "ma_jiujian_sword", Name: "九剑心经", SectID: "sect_jiujian", WeaponType: "sword", WeaponModel: 5, Role: table.MartialRoleDPS,
		SkillIDs: []uint32{1, 4, 1010101, 1010002}, SwitchSkillID: 1010101, SwitchCooldown: combat.DefaultWeaponSwitchCooldown,
	},
	"ma_zhenyue_spear": {
		ID: "ma_zhenyue_spear", Name: "镇岳枪诀", SectID: "sect_zhenyue", WeaponType: "spear", WeaponModel: 5, Role: table.MartialRoleTank,
		SkillIDs: []uint32{1, 2, 3, 1030101, 2010001}, PassiveEffectIDs: []string{"eff_holy_aura_host"}, SwitchSkillID: 1030101, SwitchCooldown: combat.DefaultWeaponSwitchCooldown,
	},
	"ma_hanshuang_staff": {
		ID: "ma_hanshuang_staff", Name: "极寒玄诀", SectID: "sect_hanshuang", WeaponType: "staff", WeaponModel: 2, Role: table.MartialRoleDPS,
		SkillIDs: []uint32{1, 3, 4, 1020102}, SwitchSkillID: 1020102, SwitchCooldown: combat.DefaultWeaponSwitchCooldown,
	},
}

var canonicalAcupoints = map[string]acupointDef{
	"ap_wm_1_1": {ID: "ap_wm_1_1", MartialID: "ma_wuming_sword", Tier: 1, SlotIndex: 1, Name: "清风剑意", EffectID: "eff_acupoint_wm_t1_a"},
	"ap_wm_1_2": {ID: "ap_wm_1_2", MartialID: "ma_wuming_sword", Tier: 1, SlotIndex: 2, Name: "疾影步", EffectID: "eff_acupoint_wm_t1_b"},
	"ap_wm_2_1": {ID: "ap_wm_2_1", MartialID: "ma_wuming_sword", Tier: 2, SlotIndex: 1, Name: "卸势破军", EffectID: "eff_acupoint_wm_t2_a"},
	"ap_wm_2_2": {ID: "ap_wm_2_2", MartialID: "ma_wuming_sword", Tier: 2, SlotIndex: 2, Name: "剑气纵横", EffectID: "eff_acupoint_wm_t2_b"},
	"ap_jj_1_1": {ID: "ap_jj_1_1", MartialID: "ma_jiujian_sword", Tier: 1, SlotIndex: 1, Name: "炽焰九剑", EffectID: "eff_acupoint_jj_t1_a"},
	"ap_jj_1_2": {ID: "ap_jj_1_2", MartialID: "ma_jiujian_sword", Tier: 1, SlotIndex: 2, Name: "燎原剑芒", EffectID: "eff_acupoint_jj_t1_b"},
	"ap_jj_2_1": {ID: "ap_jj_2_1", MartialID: "ma_jiujian_sword", Tier: 2, SlotIndex: 1, Name: "焚心炎爆", EffectID: "eff_acupoint_jj_t2_a"},
	"ap_jj_2_2": {ID: "ap_jj_2_2", MartialID: "ma_jiujian_sword", Tier: 2, SlotIndex: 2, Name: "剑魂护体", EffectID: "eff_acupoint_jj_t2_b"},
	"ap_zy_1_1": {ID: "ap_zy_1_1", MartialID: "ma_zhenyue_spear", Tier: 1, SlotIndex: 1, Name: "不动如山", EffectID: "eff_acupoint_zy_t1_a"},
	"ap_zy_1_2": {ID: "ap_zy_1_2", MartialID: "ma_zhenyue_spear", Tier: 1, SlotIndex: 2, Name: "铁壁反震", EffectID: "eff_acupoint_zy_t1_b"},
	"ap_zy_2_1": {ID: "ap_zy_2_1", MartialID: "ma_zhenyue_spear", Tier: 2, SlotIndex: 1, Name: "惊鸿贯日", EffectID: "eff_acupoint_zy_t2_a"},
	"ap_hs_1_1": {ID: "ap_hs_1_1", MartialID: "ma_hanshuang_staff", Tier: 1, SlotIndex: 1, Name: "凛冬骤降", EffectID: "eff_acupoint_hs_t1_a"},
	"ap_hs_1_2": {ID: "ap_hs_1_2", MartialID: "ma_hanshuang_staff", Tier: 1, SlotIndex: 2, Name: "霜语连环", EffectID: "eff_acupoint_hs_t1_b"},
}

func lookupSect(id string) (sectDef, bool) {
	id = strings.TrimSpace(id)
	if tbl := table.Get(); tbl != nil && tbl.SectTable != nil {
		if el := tbl.SectTable.GetById(id); el != nil {
			return sectDef{
				ID:               el.GetId(),
				Name:             el.GetName(),
				MasterNpcName:    el.GetMasterNpcName(),
				DefaultMartialID: el.GetDefaultMartialId(),
				DailyQuestID:     el.GetDailyQuestId(),
				DailyTitle:       el.GetDailyTitle(),
				DailyTargetCount: el.GetDailyTargetCount(),
				DailyRewardGold:  el.GetDailyRewardGold(),
				DailyRewardRep:   el.GetDailyRewardRep(),
			}, true
		}
		return sectDef{}, false
	}
	s, ok := canonicalSects[id]
	return s, ok
}

func lookupMartial(id string) (martialDef, bool) {
	id = strings.TrimSpace(id)
	if tbl := table.Get(); tbl != nil && tbl.MartialTable != nil {
		if el := tbl.MartialTable.GetById(id); el != nil {
			sids, _ := table.ParseUint32CSV(el.GetSkillIds())
			var passives []string
			for _, p := range strings.Split(el.GetPassiveEffectIds(), ",") {
				if p = strings.TrimSpace(p); p != "" {
					passives = append(passives, p)
				}
			}
			cd := time.Duration(el.GetSwitchCooldownMs()) * time.Millisecond
			if cd <= 0 {
				cd = combat.DefaultWeaponSwitchCooldown
			}
			return martialDef{
				ID:               el.GetId(),
				Name:             el.GetName(),
				SectID:           el.GetSectId(),
				WeaponType:       el.GetWeaponType(),
				WeaponModel:      el.GetWeaponModel(),
				Role:             el.GetRole(),
				SkillIDs:         sids,
				PassiveEffectIDs: passives,
				SwitchSkillID:    el.GetSwitchSkillId(),
				SwitchCooldown:   cd,
			}, true
		}
		return martialDef{}, false
	}
	m, ok := canonicalMartials[id]
	return m, ok
}

func lookupAcupoint(id string) (acupointDef, bool) {
	id = strings.TrimSpace(id)
	if tbl := table.Get(); tbl != nil && tbl.AcupointTable != nil {
		if el := tbl.AcupointTable.GetById(id); el != nil {
			return acupointDef{
				ID:        el.GetId(),
				MartialID: el.GetMartialId(),
				Tier:      el.GetTier(),
				SlotIndex: el.GetSlotIndex(),
				Name:      el.GetName(),
				EffectID:  el.GetEffectId(),
			}, true
		}
		return acupointDef{}, false
	}
	ap, ok := canonicalAcupoints[id]
	return ap, ok
}

// Sect 管理角色主门派归属、双武器/同武器多心法、剑三式多重互斥奇穴与每日门派日常，
// 直接读写自动绑定的 *player_model.CharSect，在 PlayerActor 内全程无锁。
type Sect struct {
	iface.BasePlayerModule[model.CharSect]
	wallet iface.IWallet
	skill  iface.ISkill
}

func (s *Sect) OnStarted() {
	s.wallet, _ = giface.Get[iface.IWallet](s.GetEntity())
	s.skill, _ = giface.Get[iface.ISkill](s.GetEntity())
	giface.Subscribe(s.GetEntity(), func(_ iface.EventMonsterKilled) {
		s.onMonsterKilled()
	})
}

func (s *Sect) OnLoad(isNew bool) {
	if !isNew {
		return
	}
	s.EnsureDefaultSect()
}

// EnsureDefaultSect 为新角色或 M01 前存量角色在正式上线时初始化默认门派与主心法（不污染只读加载）。
func (s *Sect) EnsureDefaultSect() {
	d := s.Data()
	if strings.TrimSpace(d.GetSectId()) != "" {
		return
	}
	sd, ok := lookupSect(iface.DefaultSectID)
	if !ok {
		return
	}
	d.SetSectId(sd.ID)
	d.SetPrimaryMartialId(sd.DefaultMartialID)
	d.SetActiveSlot(combat.WeaponSlotPrimary)
	d.GetUnlockedMartials().Set(sd.DefaultMartialID, true)
	d.SetDailyQuestId(sd.DailyQuestID)
	d.SetDailyProgress(0)
	d.SetDailyClaimed(false)
	if d.GetDailyResetDay() <= 0 {
		d.SetDailyResetDay(gameclock.Default().LogicDayKey(gameclock.Now()))
	}
	s.unlockMartialSkills(sd.DefaultMartialID)
}

func (s *Sect) unlockMartialSkills(martialID string) {
	if s.skill == nil {
		return
	}
	md, ok := lookupMartial(martialID)
	if !ok {
		return
	}
	for _, sid := range md.SkillIDs {
		_, _ = s.skill.LearnSkill(sid)
	}
	if md.SwitchSkillID > 0 {
		_, _ = s.skill.LearnSkill(md.SwitchSkillID)
	}
}

func (s *Sect) OnDailyReset(_, curDay int32, _ time.Time) {
	d := s.Data()
	if strings.TrimSpace(d.GetSectId()) == "" {
		return
	}
	if sd, ok := lookupSect(d.GetSectId()); ok {
		d.SetDailyQuestId(sd.DailyQuestID)
	}
	d.SetDailyProgress(0)
	d.SetDailyClaimed(false)
	d.SetDailyResetDay(curDay)
}

func (s *Sect) onMonsterKilled() {
	d := s.Data()
	sectID := strings.TrimSpace(d.GetSectId())
	if sectID == "" || d.GetDailyClaimed() {
		return
	}
	sd, ok := lookupSect(sectID)
	if !ok {
		return
	}
	if cur := d.GetDailyProgress(); cur < sd.DailyTargetCount {
		d.SetDailyProgress(cur + 1)
	}
}

func (s *Sect) joinSect(sectID string) (iface.SectProfileSnapshot, error) {
	sd, ok := lookupSect(sectID)
	if !ok {
		return iface.SectProfileSnapshot{}, iface.ErrSectNotFound
	}
	d := s.Data()
	d.SetSectId(sd.ID)
	d.GetUnlockedMartials().Set(sd.DefaultMartialID, true)
	// 主武器心法强制归属新加入的主门派；若副心法与之冲突则自动卸下副心法避免双槽重复
	d.SetPrimaryMartialId(sd.DefaultMartialID)
	if d.GetSecondaryMartialId() == sd.DefaultMartialID {
		d.SetSecondaryMartialId("")
		d.SetActiveSlot(combat.WeaponSlotPrimary)
	}
	// 切换主门派更新日常任务归属；严禁重置当日已领奖标记（防止同日反复换门派无限刷金/声望）
	if d.GetDailyQuestId() != sd.DailyQuestID {
		d.SetDailyQuestId(sd.DailyQuestID)
		if !d.GetDailyClaimed() {
			d.SetDailyProgress(0)
		}
	}
	s.unlockMartialSkills(sd.DefaultMartialID)
	return s.ProfileSnapshot(), nil
}

// LearnMartialFromMaster 拜访任意门派掌门修习/偷师其专属心法（允许跨门派学习副武器心法，含同武器不同门派心法）。
func (s *Sect) learnMartialFromMaster(martialID string) (sectID, weaponType string, err error) {
	md, ok := lookupMartial(martialID)
	if !ok {
		return "", "", iface.ErrMartialNotFound
	}
	um := s.Data().GetUnlockedMartials()
	if !um.Get(md.ID) {
		um.Set(md.ID, true)
	}
	s.unlockMartialSkills(md.ID)
	return md.SectID, md.WeaponType, nil
}

// EquipMartials 装配双武器心法：主武器心法必须归属当前主门派，副武器心法可为任意已解锁心法（允许同武器不同门派心法双修）。
func (s *Sect) equipMartials(primaryID, secondaryID string) (iface.SectProfileSnapshot, error) {
	d := s.Data()
	primaryID = strings.TrimSpace(primaryID)
	secondaryID = strings.TrimSpace(secondaryID)
	if primaryID == "" {
		primaryID = d.GetPrimaryMartialId()
	}
	pm, ok := lookupMartial(primaryID)
	if !ok {
		return iface.SectProfileSnapshot{}, iface.ErrMartialNotFound
	}
	if !d.GetUnlockedMartials().Get(pm.ID) {
		return iface.SectProfileSnapshot{}, iface.ErrMartialNotUnlocked
	}
	if curSect := strings.TrimSpace(d.GetSectId()); curSect != "" && pm.SectID != curSect {
		return iface.SectProfileSnapshot{}, iface.ErrPrimaryMustMatchSect
	}

	if secondaryID != "" {
		if secondaryID == pm.ID {
			return iface.SectProfileSnapshot{}, iface.ErrDuplicateDualMartial
		}
		sm, ok := lookupMartial(secondaryID)
		if !ok {
			return iface.SectProfileSnapshot{}, iface.ErrMartialNotFound
		}
		if !d.GetUnlockedMartials().Get(sm.ID) {
			return iface.SectProfileSnapshot{}, iface.ErrMartialNotUnlocked
		}
		d.SetSecondaryMartialId(sm.ID)
	} else {
		d.SetSecondaryMartialId("")
		d.SetActiveSlot(combat.WeaponSlotPrimary)
	}
	d.SetPrimaryMartialId(pm.ID)
	return s.ProfileSnapshot(), nil
}

// SetAcupoint 切换指定心法某一重（1..6）的奇穴（每重互斥单选，传空字符串可卸下该重奇穴）。
func (s *Sect) setAcupoint(martialID string, tier int32, acupointID string) error {
	martialID = strings.TrimSpace(martialID)
	acupointID = strings.TrimSpace(acupointID)
	if _, ok := lookupMartial(martialID); !ok {
		return iface.ErrMartialNotFound
	}
	if !s.Data().GetUnlockedMartials().Get(martialID) {
		return iface.ErrMartialNotUnlocked
	}
	if tier < table.AcupointMinTier || tier > table.AcupointMaxTier {
		return iface.ErrAcupointTierMismatch
	}

	am := s.Data().GetAcupoints()
	ma := am.Get(martialID)
	if acupointID == "" {
		if ma != nil && ma.GetTiers() != nil {
			ma.GetTiers().Remove(tier)
		}
		return nil
	}
	ap, ok := lookupAcupoint(acupointID)
	if !ok {
		return iface.ErrAcupointNotFound
	}
	if ap.MartialID != martialID {
		return iface.ErrAcupointMartialMismatch
	}
	if ap.Tier != tier {
		return iface.ErrAcupointTierMismatch
	}
	if ma == nil {
		ma = &model.CharMartialAcupoints{}
		ma.EnsureContainers()
		am.Set(martialID, ma)
	} else {
		ma.EnsureContainers()
	}
	ma.GetTiers().Set(tier, ap.ID)
	return nil
}

func (s *Sect) saveAcupointPreset(presetName, martialID string) (iface.AcupointPresetSnapshot, error) {
	presetName = strings.TrimSpace(presetName)
	martialID = strings.TrimSpace(martialID)
	if presetName == "" || len([]rune(presetName)) > iface.MaxPresetNameLen {
		return iface.AcupointPresetSnapshot{}, iface.ErrInvalidPresetName
	}
	if _, ok := lookupMartial(martialID); !ok {
		return iface.AcupointPresetSnapshot{}, iface.ErrMartialNotFound
	}
	if !s.Data().GetUnlockedMartials().Get(martialID) {
		return iface.AcupointPresetSnapshot{}, iface.ErrMartialNotUnlocked
	}
	pm := s.Data().GetPresets()
	if pm.Get(presetName) == nil && pm.Len() >= iface.MaxAcupointPresets {
		return iface.AcupointPresetSnapshot{}, iface.ErrAcupointPresetLimit
	}

	preset := &model.CharAcupointPreset{}
	preset.SetName(presetName)
	preset.SetMartialId(martialID)
	tierMap := gsmodel.NewDMap[int32, string]()
	tiersOut := make(map[int32]string)
	if cur := s.Data().GetAcupoints().Get(martialID); cur != nil && cur.GetTiers() != nil {
		cur.GetTiers().Range(func(t int32, apID string) bool {
			if apID != "" {
				tierMap.Set(t, apID)
				tiersOut[t] = apID
			}
			return true
		})
	}
	preset.SetTiers(tierMap)
	pm.Set(presetName, preset)
	return iface.AcupointPresetSnapshot{
		PresetName: presetName,
		MartialID:  martialID,
		Tiers:      tiersOut,
	}, nil
}

func (s *Sect) applyAcupointPreset(presetName string) (string, map[int32]string, error) {
	presetName = strings.TrimSpace(presetName)
	p := s.Data().GetPresets().Get(presetName)
	if p == nil {
		return "", nil, iface.ErrAcupointPresetNotFound
	}
	martialID := p.GetMartialId()
	if !s.Data().GetUnlockedMartials().Get(martialID) {
		return "", nil, iface.ErrMartialNotUnlocked
	}

	newTiers := gsmodel.NewDMap[int32, string]()
	out := make(map[int32]string)
	if p.GetTiers() != nil {
		p.GetTiers().Range(func(t int32, apID string) bool {
			if ap, ok := lookupAcupoint(apID); ok && ap.MartialID == martialID && ap.Tier == t {
				newTiers.Set(t, apID)
				out[t] = apID
			}
			return true
		})
	}
	ma := &model.CharMartialAcupoints{}
	ma.SetTiers(newTiers)
	s.Data().GetAcupoints().Set(martialID, ma)
	return martialID, out, nil
}

func (s *Sect) claimSectDaily() (goldGained, repGained, totalRep int64, err error) {
	d := s.Data()
	sd, ok := lookupSect(d.GetSectId())
	if !ok {
		return 0, 0, 0, iface.ErrSectNotFound
	}
	if d.GetDailyClaimed() {
		return 0, 0, d.GetReputation(), iface.ErrSectDailyAlreadyClaimed
	}
	if d.GetDailyProgress() < sd.DailyTargetCount {
		return 0, 0, d.GetReputation(), iface.ErrSectDailyNotCompleted
	}
	day := d.GetDailyResetDay()
	if day <= 0 {
		day = gameclock.Default().LogicDayKey(gameclock.Now())
		d.SetDailyResetDay(day)
	}
	if s.wallet != nil && sd.DailyRewardGold > 0 {
		// 单日全局唯一幂等键：配合不重置 dailyClaimed 双重封堵同日换门派刷金
		txID := fmt.Sprintf("%s%d", iface.TxPrefixSectDailyGold, day)
		if _, err := s.wallet.Credit(txID, iface.CurrencyGold, sd.DailyRewardGold); err != nil {
			return 0, 0, d.GetReputation(), err
		}
	}
	nextRep := d.GetReputation() + sd.DailyRewardRep
	d.SetReputation(nextRep)
	d.SetDailyClaimed(true)
	return sd.DailyRewardGold, sd.DailyRewardRep, nextRep, nil
}

func (s *Sect) SyncActiveSlot(slot uint32) {
	if slot != combat.WeaponSlotPrimary && slot != combat.WeaponSlotSecondary {
		return
	}
	d := s.Data()
	if slot == combat.WeaponSlotSecondary && strings.TrimSpace(d.GetSecondaryMartialId()) == "" {
		return
	}
	if d.GetActiveSlot() != slot {
		d.SetActiveSlot(slot)
	}
}

func (s *Sect) buildSlot(martialID string) combat.LoadoutSlot {
	md, ok := lookupMartial(martialID)
	if !ok {
		return combat.LoadoutSlot{}
	}
	effs := make([]string, 0, len(md.PassiveEffectIDs)+int(table.AcupointMaxTier))
	effs = append(effs, md.PassiveEffectIDs...)
	if ma := s.Data().GetAcupoints().Get(md.ID); ma != nil && ma.GetTiers() != nil {
		// 按重数有序拼接，保证确定性顺序
		for t := table.AcupointMinTier; t <= table.AcupointMaxTier; t++ {
			if apID := ma.GetTiers().Get(t); apID != "" {
				if ap, exists := lookupAcupoint(apID); exists && ap.EffectID != "" {
					effs = append(effs, ap.EffectID)
				}
			}
		}
	}
	return combat.LoadoutSlot{
		MartialID:      md.ID,
		WeaponModel:    md.WeaponModel,
		SkillIDs:       append([]uint32(nil), md.SkillIDs...),
		EffectIDs:      effs,
		SwitchSkillID:  md.SwitchSkillID,
		SwitchCooldown: md.SwitchCooldown,
	}
}

func (s *Sect) BuildCombatLoadout() combat.WeaponLoadout {
	d := s.Data()
	return combat.WeaponLoadout{
		ActiveSlot: d.GetActiveSlot(),
		Primary:    s.buildSlot(d.GetPrimaryMartialId()),
		Secondary:  s.buildSlot(d.GetSecondaryMartialId()),
	}
}

func (s *Sect) ProfileSnapshot() iface.SectProfileSnapshot {
	d := s.Data()
	sectID := d.GetSectId()
	sectName := ""
	daily := iface.SectDailySnapshot{
		QuestID:  d.GetDailyQuestId(),
		Progress: d.GetDailyProgress(),
		Claimed:  d.GetDailyClaimed(),
	}
	if sd, ok := lookupSect(sectID); ok {
		sectName = sd.Name
		if daily.QuestID == "" {
			daily.QuestID = sd.DailyQuestID
		}
		daily.Title = sd.DailyTitle
		daily.TargetCount = sd.DailyTargetCount
		daily.Completed = daily.Progress >= sd.DailyTargetCount
		daily.RewardGold = sd.DailyRewardGold
		daily.RewardRep = sd.DailyRewardRep
	}

	unlocked := make([]string, 0, d.GetUnlockedMartials().Len())
	d.GetUnlockedMartials().Range(func(mid string, ok bool) bool {
		if ok && mid != "" {
			unlocked = append(unlocked, mid)
		}
		return true
	})
	slices.Sort(unlocked)

	acupoints := make(map[string]map[int32]string, d.GetAcupoints().Len())
	d.GetAcupoints().Range(func(mid string, ma *model.CharMartialAcupoints) bool {
		if ma == nil || ma.GetTiers() == nil {
			return true
		}
		tm := make(map[int32]string, ma.GetTiers().Len())
		ma.GetTiers().Range(func(t int32, apID string) bool {
			if apID != "" {
				tm[t] = apID
			}
			return true
		})
		acupoints[mid] = tm
		return true
	})

	presets := make([]iface.AcupointPresetSnapshot, 0, d.GetPresets().Len())
	d.GetPresets().Range(func(name string, p *model.CharAcupointPreset) bool {
		if p == nil {
			return true
		}
		tm := make(map[int32]string)
		if p.GetTiers() != nil {
			p.GetTiers().Range(func(t int32, apID string) bool {
				if apID != "" {
					tm[t] = apID
				}
				return true
			})
		}
		presets = append(presets, iface.AcupointPresetSnapshot{
			PresetName: name,
			MartialID:  p.GetMartialId(),
			Tiers:      tm,
		})
		return true
	})
	slices.SortFunc(presets, func(a, b iface.AcupointPresetSnapshot) int {
		return strings.Compare(a.PresetName, b.PresetName)
	})

	return iface.SectProfileSnapshot{
		SectID:             sectID,
		SectName:           sectName,
		Reputation:         d.GetReputation(),
		PrimaryMartialID:   d.GetPrimaryMartialId(),
		SecondaryMartialID: d.GetSecondaryMartialId(),
		ActiveSlot:         d.GetActiveSlot(),
		UnlockedMartials:   unlocked,
		Acupoints:          acupoints,
		Presets:            presets,
		Daily:              daily,
	}
}
