package skill

import (
	"slices"
	"strings"

	"github.com/chenxyzl/gsgen/gsmodel"
	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/combat"
)

var _ iface.ISkill = (*Skill)(nil)

// starterSkillIDs 为新角色创角默认学会的基础技能（与 table/技能.xlsx 1..4 保持单一数据源）。
var starterSkillIDs = []uint32{
	combat.SkillIDSlash,
	combat.SkillIDBattleCry,
	combat.SkillIDMend,
	combat.SkillIDPyroblast,
}

// Skill 管理角色技能解锁/升级、天赋激活、自定义技能链与长冷却持久化，
// 直接读写自动绑定的 *player_model.CharSkills，在 PlayerActor 内全程无锁。
type Skill struct {
	iface.BasePlayerModule[model.CharSkills]
}

func (s *Skill) OnLoad(isNew bool) {
	if !isNew {
		return
	}
	s.EnsureStarterSkills()
}

// EnsureStarterSkills 为新角色或 S03 之前创建的存量角色在正式上线时补齐基础技能 1..4（不污染只读加载）。
func (s *Skill) EnsureStarterSkills() {
	lm := s.Data().GetLearned()
	if lm.Len() > 0 {
		return
	}
	for _, sid := range starterSkillIDs {
		if lm.Get(sid) == 0 {
			lm.Set(sid, iface.DefaultSkillLevel)
		}
	}
}

func (s *Skill) LearnSkill(skillID uint32) (uint32, error) {
	cat := combat.ActiveCatalog()
	if cat == nil {
		return 0, iface.ErrSkillNotDefined
	}
	if _, ok := cat.Skills[skillID]; !ok {
		return 0, iface.ErrSkillNotDefined
	}
	lm := s.Data().GetLearned()
	if cur := lm.Get(skillID); cur > 0 {
		return cur, nil
	}
	lm.Set(skillID, iface.DefaultSkillLevel)
	return iface.DefaultSkillLevel, nil
}

func (s *Skill) UpgradeSkill(skillID uint32) (uint32, error) {
	cat := combat.ActiveCatalog()
	if cat == nil {
		return 0, iface.ErrSkillNotDefined
	}
	if _, ok := cat.Skills[skillID]; !ok {
		return 0, iface.ErrSkillNotDefined
	}
	lm := s.Data().GetLearned()
	cur := lm.Get(skillID)
	if cur == 0 {
		lm.Set(skillID, iface.DefaultSkillLevel)
		return iface.DefaultSkillLevel, nil
	}
	if cur >= iface.MaxSkillLevel {
		return cur, iface.ErrSkillAlreadyMaxLevel
	}
	next := cur + 1
	lm.Set(skillID, next)
	return next, nil
}

func (s *Skill) HasSkill(skillID uint32) bool {
	return s.Data().GetLearned().Get(skillID) > 0
}

func (s *Skill) SkillLevel(skillID uint32) uint32 {
	return s.Data().GetLearned().Get(skillID)
}

func (s *Skill) SetTalents(talentEffectIDs []string) ([]string, error) {
	cat := combat.ActiveCatalog()
	if cat == nil {
		return nil, iface.ErrTalentNotDefined
	}
	seen := make(map[string]bool, len(talentEffectIDs))
	cleaned := make([]string, 0, len(talentEffectIDs))
	for _, raw := range talentEffectIDs {
		eid := strings.TrimSpace(raw)
		if eid == "" || seen[eid] {
			continue
		}
		if !strings.HasPrefix(eid, combat.EffectPrefixTalent) {
			return nil, iface.ErrTalentNotAllowed
		}
		def, ok := cat.Effects[eid]
		if !ok {
			return nil, iface.ErrTalentNotDefined
		}
		if def.DurationType != combat.DurationInfinite {
			return nil, iface.ErrTalentNotInfinite
		}
		seen[eid] = true
		cleaned = append(cleaned, eid)
		if len(cleaned) > iface.MaxActiveTalents {
			return nil, iface.ErrTooManyTalents
		}
	}
	slices.Sort(cleaned)

	tm := s.Data().GetTalents()
	var toDelete []string
	tm.Range(func(k string, _ bool) bool {
		if !seen[k] {
			toDelete = append(toDelete, k)
		}
		return true
	})
	for _, k := range toDelete {
		tm.Remove(k)
	}
	for _, eid := range cleaned {
		if !tm.Get(eid) {
			tm.Set(eid, true)
		}
	}
	return cleaned, nil
}

func (s *Skill) SaveSkillChain(slot uint32, skillIDs []uint32) (iface.SkillChainSnapshot, error) {
	if slot == 0 || slot > iface.MaxSkillChainSlots {
		return iface.SkillChainSnapshot{}, iface.ErrInvalidSkillChainSlot
	}
	if len(skillIDs) > iface.MaxSkillChainLength {
		return iface.SkillChainSnapshot{}, iface.ErrSkillChainTooLong
	}
	lm := s.Data().GetLearned()
	copied := make([]uint32, 0, len(skillIDs))
	for _, sid := range skillIDs {
		if lm.Get(sid) == 0 {
			return iface.SkillChainSnapshot{}, iface.ErrSkillChainUnlearned
		}
		copied = append(copied, sid)
	}

	cm := s.Data().GetChains()
	if len(copied) == 0 {
		cm.Remove(slot)
		return iface.SkillChainSnapshot{Slot: slot}, nil
	}
	chain := &model.CharSkillChain{}
	chain.SetSlot(slot)
	list := gsmodel.NewDList[uint32]()
	for _, sid := range copied {
		list.Append(sid)
	}
	chain.SetSkillIds(list)
	cm.Set(slot, chain)
	return iface.SkillChainSnapshot{
		Slot:     slot,
		SkillIDs: copied,
	}, nil
}

func (s *Skill) RecordLongCooldown(skillID uint32, readyAtUnixMs int64) {
	if skillID == 0 || readyAtUnixMs <= 0 {
		return
	}
	cdm := s.Data().GetLongCooldowns()
	if cur := cdm.Get(skillID); readyAtUnixMs > cur {
		cdm.Set(skillID, readyAtUnixMs)
	}
}

func (s *Skill) PruneExpiredCooldowns(nowUnixMs int64) {
	cdm := s.Data().GetLongCooldowns()
	var expired []uint32
	cdm.Range(func(sid uint32, readyAt int64) bool {
		if readyAt <= nowUnixMs {
			expired = append(expired, sid)
		}
		return true
	})
	for _, sid := range expired {
		cdm.Remove(sid)
	}
}

func (s *Skill) ProfileSnapshot(nowUnixMs int64) iface.SkillProfileSnapshot {
	d := s.Data()

	learned := make(map[uint32]uint32, d.GetLearned().Len())
	learnedIDs := make([]uint32, 0, d.GetLearned().Len())
	d.GetLearned().Range(func(sid uint32, lv uint32) bool {
		if lv > 0 {
			learned[sid] = lv
			learnedIDs = append(learnedIDs, sid)
		}
		return true
	})
	slices.Sort(learnedIDs)

	talents := make([]string, 0, d.GetTalents().Len())
	d.GetTalents().Range(func(eid string, active bool) bool {
		if active && eid != "" {
			talents = append(talents, eid)
		}
		return true
	})
	slices.Sort(talents)

	chains := make([]iface.SkillChainSnapshot, 0, d.GetChains().Len())
	d.GetChains().Range(func(slot uint32, c *model.CharSkillChain) bool {
		if c == nil {
			return true
		}
		var ids []uint32
		if list := c.GetSkillIds(); list != nil {
			ids = make([]uint32, 0, list.Len())
			list.Range(func(_ int, sid uint32) bool {
				ids = append(ids, sid)
				return true
			})
		}
		chains = append(chains, iface.SkillChainSnapshot{
			Slot:     slot,
			SkillIDs: ids,
		})
		return true
	})
	slices.SortFunc(chains, func(a, b iface.SkillChainSnapshot) int {
		if a.Slot < b.Slot {
			return -1
		}
		if a.Slot > b.Slot {
			return 1
		}
		return 0
	})

	longCDs := make(map[uint32]int64)
	d.GetLongCooldowns().Range(func(sid uint32, readyAt int64) bool {
		if readyAt > nowUnixMs {
			longCDs[sid] = readyAt
		}
		return true
	})

	return iface.SkillProfileSnapshot{
		Learned:       learned,
		LearnedIDs:    learnedIDs,
		Talents:       talents,
		Chains:        chains,
		LongCooldowns: longCDs,
	}
}
