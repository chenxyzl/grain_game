package player_model

import "github.com/chenxyzl/gsgen/gsmodel"

// ContainerInitializer is implemented by Character sub-models that own gsmodel
// containers (DMap / DList). The PlayerActor data binder invokes EnsureContainers
// automatically during BindCharacter so modules never need nil checks or lazy maps.
type ContainerInitializer interface {
	EnsureContainers()
}

func (m *CharBag) EnsureContainers() {
	if m.GetItems() == nil {
		m.SetItems(gsmodel.NewDMap[int64, *CharItem]())
	}
	if m.GetCapacities() == nil {
		m.SetCapacities(gsmodel.NewDMap[int32, int32]())
	}
	if m.GetCooldowns() == nil {
		m.SetCooldowns(gsmodel.NewDMap[string, int64]())
	}
	if m.GetSeenGrantTx() == nil {
		m.SetSeenGrantTx(gsmodel.NewDMap[string, bool]())
	}
}

func (m *CharEquip) EnsureContainers() {
	if m.GetSlots() == nil {
		m.SetSlots(gsmodel.NewDMap[string, *CharItem]())
	}
}

func (m *CharWallet) EnsureContainers() {
	if m.GetSeenTx() == nil {
		m.SetSeenTx(gsmodel.NewDMap[string, bool]())
	}
}

func (m *CharQuests) EnsureContainers() {
	if m.GetQuests() == nil {
		m.SetQuests(gsmodel.NewDMap[string, *CharQuest]())
	}
	if m.GetSeenKills() == nil {
		m.SetSeenKills(gsmodel.NewDMap[string, bool]())
	}
}

func (m *CharMounts) EnsureContainers() {
	if m.GetOwned() == nil {
		m.SetOwned(gsmodel.NewDMap[uint32, bool]())
	}
}

func (m *CharAchievements) EnsureContainers() {
	if m.GetUnlocked() == nil {
		m.SetUnlocked(gsmodel.NewDMap[string, int64]())
	}
}

func (m *CharSkillChain) EnsureContainers() {
	if m.GetSkillIds() == nil {
		m.SetSkillIds(gsmodel.NewDList[uint32]())
	}
}

func (m *CharSkills) EnsureContainers() {
	if m.GetLearned() == nil {
		m.SetLearned(gsmodel.NewDMap[uint32, uint32]())
	}
	if m.GetTalents() == nil {
		m.SetTalents(gsmodel.NewDMap[string, bool]())
	}
	if m.GetChains() == nil {
		m.SetChains(gsmodel.NewDMap[uint32, *CharSkillChain]())
	}
	if m.GetLongCooldowns() == nil {
		m.SetLongCooldowns(gsmodel.NewDMap[uint32, int64]())
	}
}

func (m *CharMartialAcupoints) EnsureContainers() {
	if m.GetTiers() == nil {
		m.SetTiers(gsmodel.NewDMap[int32, string]())
	}
}

func (m *CharAcupointPreset) EnsureContainers() {
	if m.GetTiers() == nil {
		m.SetTiers(gsmodel.NewDMap[int32, string]())
	}
}

func (m *CharSect) EnsureContainers() {
	if m.GetUnlockedMartials() == nil {
		m.SetUnlockedMartials(gsmodel.NewDMap[string, bool]())
	}
	if m.GetAcupoints() == nil {
		m.SetAcupoints(gsmodel.NewDMap[string, *CharMartialAcupoints]())
	}
	if m.GetPresets() == nil {
		m.SetPresets(gsmodel.NewDMap[string, *CharAcupointPreset]())
	}
}

func (m *CharRaidProgress) EnsureContainers() {
	if m.GetWeeklyClears() == nil {
		m.SetWeeklyClears(gsmodel.NewDMap[string, *CharRaidClear]())
	}
}

// EnsureBase returns the character's CharBase sub-model, creating and attaching it if absent.
func (s *Character) EnsureBase() *CharBase {
	if s == nil {
		return nil
	}
	b := s.GetBase()
	if b == nil {
		b = new(CharBase)
		s.SetBase(b)
	}
	return b
}

// AffixEffectsSlice returns a freshly copied slice of affix effect IDs attached to this item.
func (ci *CharItem) AffixEffectsSlice() []string {
	if ci == nil {
		return nil
	}
	dl := ci.GetAffixEffects()
	if dl == nil || dl.Len() == 0 {
		return nil
	}
	out := make([]string, 0, dl.Len())
	dl.Range(func(_ int, eid string) bool {
		if eid != "" {
			out = append(out, eid)
		}
		return true
	})
	return out
}

// ReplaceAffixEffects replaces the item's affix effect DList cleanly (marks dirty via gsgen).
func (ci *CharItem) ReplaceAffixEffects(affixes []string) {
	if ci == nil {
		return
	}
	if len(affixes) == 0 {
		if ci.GetAffixEffects() != nil {
			ci.SetAffixEffects(gsmodel.NewDList[string]())
		}
		return
	}
	dl := gsmodel.NewDList[string]()
	for _, eid := range affixes {
		if eid != "" {
			dl.Append(eid)
		}
	}
	ci.SetAffixEffects(dl)
}
