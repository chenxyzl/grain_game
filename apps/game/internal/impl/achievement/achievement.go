package achievement

import (
	"sort"
	"time"

	"github.com/chenxyzl/gsgen/gsmodel"
	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/giface"
)

var _ iface.IAchievement = (*Achievement)(nil)

// Achievement manages once-only achievement unlocks directly on *player_model.Character
// and credits reward gold via IWallet. Lock-free inside PlayerActor.
type Achievement struct {
	iface.BasePlayerModule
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
}

func (m *Achievement) achMap(create bool) *gsmodel.DMap[string, int64] {
	ch := m.GetEntity().Character()
	if ch == nil {
		return nil
	}
	am := ch.GetAchievements()
	if am == nil && create {
		am = gsmodel.NewDMap[string, int64]()
		ch.SetAchievements(am)
	}
	return am
}

func (m *Achievement) Unlock(id string, now time.Time) (bool, error) {
	def, ok := m.AchievementDefs[id]
	if !ok {
		return false, iface.ErrAchievementNotFound
	}
	key := iface.EncodeBsonKey(id)
	if am := m.achMap(false); am != nil && am.Get(key) != 0 {
		return false, iface.ErrAchievementUnlocked
	}
	ts := now.UTC().Unix()
	if ts == 0 {
		ts = 1
	}
	m.achMap(true).Set(key, ts)
	if def.RewardGold > 0 && m.wallet != nil {
		_, _ = m.wallet.Credit("ach:"+id, iface.CurrencyGold, def.RewardGold)
	}
	return true, nil
}

func (m *Achievement) UnlockedIDs() []string {
	am := m.achMap(false)
	if am == nil {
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
