package battlefield

import (
	"strings"

	"grain_game/apps/game/internal/iface"
	"grain_game/apps/shared/giface"
)

var _ iface.IBattlefield = (*Battlefield)(nil)

type modeCatalogEntry struct {
	ModeID         string
	Name           string
	MaxPlayers     int32
	TargetScore    int32
	DurationSec    int32
	WinGold        int64
	LoseGold       int64
	WinSeasonScore int64
}

var canonicalModes = []modeCatalogEntry{
	{
		ModeID:         iface.BattleModeGuildWar,
		Name:           "帮会据点争霸战 (50v50 · 三据点隘口堵门)",
		MaxPlayers:     100,
		TargetScore:    1000,
		DurationSec:    600,
		WinGold:        1200,
		LoseGold:       400,
		WinSeasonScore: 250,
	},
	{
		ModeID:         iface.BattleModeFactionSiege,
		Name:           "阵营关隘攻防战 (50v50 · 守望 vs 灰烬)",
		MaxPlayers:     100,
		TargetScore:    1000,
		DurationSec:    600,
		WinGold:        1000,
		LoseGold:       350,
		WinSeasonScore: 200,
	},
}

func isValidMode(modeID string) bool {
	for _, m := range canonicalModes {
		if m.ModeID == modeID {
			return true
		}
	}
	return false
}

// Battlefield 管理单角色当前所在帮会战/阵营战场实例与战后幂等奖励入账（全程无锁，不直接接触 player_model）。
type Battlefield struct {
	iface.BasePlayerModule[iface.NoModel]
	wallet         iface.IWallet
	activeBattleID string
}

func (b *Battlefield) OnStarted() {
	b.wallet, _ = giface.Get[iface.IWallet](b.GetEntity())
}

func (b *Battlefield) ActiveBattleID() string {
	return b.activeBattleID
}

func (b *Battlefield) setActiveBattleID(id string) {
	b.activeBattleID = strings.TrimSpace(id)
}

// OnBattlefieldSettled 处理来自 World BattlefieldActor 的异步结算事件，按 battleID 严格幂等发放战利品金币并清理战场态。
func (b *Battlefield) OnBattlefieldSettled(battleID string, _ bool, rewardGold, _, _ int64) bool {
	battleID = strings.TrimSpace(battleID)
	if battleID == "" {
		return false
	}
	if b.activeBattleID == battleID {
		b.activeBattleID = ""
	}
	if b.wallet == nil || rewardGold <= 0 {
		return false
	}
	txID := iface.TxPrefixBattlefieldReward + battleID
	if b.wallet.HasTx(txID) {
		return false
	}
	if _, err := b.wallet.Credit(txID, iface.CurrencyGold, rewardGold); err != nil {
		return false
	}
	return true
}
