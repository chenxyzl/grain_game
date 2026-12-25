package achievement

import (
	"sort"
	"time"

	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/giface"
)

var _ iface.IAchievement = (*Achievement)(nil)

// Achievement manages once-only achievement unlocks directly on its auto-bound *player_model.CharAchievements
// and credits reward gold via IWallet. Lock-free inside PlayerActor.
type Achievement struct {
	iface.BasePlayerModule[model.CharAchievements]
	AchievementDefs map[string]iface.AchievementDef
	wallet          iface.IWallet
}

func (m *Achievement) OnInit() {
	if m.AchievementDefs == nil {
		m.AchievementDefs = iface.DefaultAchievementDefs()
	}
}

func (m *Achievement) OnStarted() {
	m.wallet, _ = giface.Get[iface.IWallet](m.GetEntity())
	m.Subscribe(func(ev iface.EventEquipChanged) {
		if ev.Equipped {
			at := ev.At
			if at.IsZero() {
				at = time.Now().UTC()
			}
			_, _ = m.Unlock(iface.AchievementFirstEquip, at)
		}
	})
	m.Subscribe(func(ev iface.EventMonsterKilled) {
		at := ev.At
		if at.IsZero() {
			at = time.Now().UTC()
		}
		_, _ = m.Unlock(iface.AchievementFirstKill, at)
	})
}

func (m *Achievement) Unlock(id string, now time.Time) (bool, error) {
	def, ok := m.AchievementDefs[id]
	if !ok {
		return false, iface.ErrAchievementNotFound
	}
	key := iface.EncodeBsonKey(id)
	am := m.Data().GetUnlocked()
	if am.Get(key) != 0 {
		return false, iface.ErrAchievementUnlocked
	}
	ts := now.UTC().Unix()
	if ts == 0 {
		ts = 1
	}
	am.Set(key, ts)
	if def.RewardGold > 0 && m.wallet != nil {
		_, _ = m.wallet.Credit("ach:"+id, iface.CurrencyGold, def.RewardGold)
	}
	m.Emit(iface.EventAchievementUnlocked{
		AchievementID: id,
		RewardGold:    def.RewardGold,
		At:            now.UTC(),
	})
	return true, nil
}

func (m *Achievement) UnlockedIDs() []string {
	am := m.Data().GetUnlocked()
	if am.Len() == 0 {
		return nil
	}
	out := make([]string, 0, am.Len())
	am.Range(func(k string, ts int64) bool {
		if ts != 0 {
			out = append(out, iface.DecodeBsonKey(k))
		}
		return true
	})
	sort.Strings(out)
	return out
}
