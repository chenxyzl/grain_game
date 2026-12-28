package raid

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"grain_game/apps/game/internal/iface"
	model "grain_game/apps/game/internal/player_model"
	"grain_game/apps/shared/gameclock"
	"grain_game/apps/shared/giface"
	"grain_game/apps/shared/table"
)

var _ iface.IRaid = (*Raid)(nil)

type raidCatalogEntry struct {
	ID                string
	Name              string
	RaidSize          int32
	Difficulty        string
	BossName          string
	EnrageSec         int32
	RewardGold        int64
	RewardMaterialID  uint64
	RewardMaterialCnt int32
	PhaseCount        int32
}

var canonicalRaidEntries = []raidCatalogEntry{
	{ID: "raid_crypt_5n", Name: "霜渊地穴(5人普通)", RaidSize: table.RaidSize5, Difficulty: table.RaidDiffNormal, BossName: "霜渊领主·寒骸", EnrageSec: 360, RewardGold: 800, RewardMaterialID: 3010001, RewardMaterialCnt: 3, PhaseCount: 2},
	{ID: "raid_crypt_5h", Name: "霜渊地穴(5人英雄)", RaidSize: table.RaidSize5, Difficulty: table.RaidDiffHeroic, BossName: "霜渊领主·寒骸(英雄)", EnrageSec: 300, RewardGold: 1400, RewardMaterialID: 3010001, RewardMaterialCnt: 6, PhaseCount: 3},
	{ID: "raid_bastion_10n", Name: "镇岳古堡(10人普通)", RaidSize: table.RaidSize10, Difficulty: table.RaidDiffNormal, BossName: "铁壁统帅·镇渊", EnrageSec: 420, RewardGold: 1800, RewardMaterialID: 3010001, RewardMaterialCnt: 8, PhaseCount: 3},
	{ID: "raid_bastion_10h", Name: "镇岳古堡(10人英雄)", RaidSize: table.RaidSize10, Difficulty: table.RaidDiffHeroic, BossName: "铁壁统帅·镇渊(英雄)", EnrageSec: 360, RewardGold: 2800, RewardMaterialID: 3010001, RewardMaterialCnt: 12, PhaseCount: 4},
	{ID: "raid_throne_20n", Name: "赤焰王座(20人普通)", RaidSize: table.RaidSize20, Difficulty: table.RaidDiffNormal, BossName: "焚天魔尊·赤霄", EnrageSec: 480, RewardGold: 3200, RewardMaterialID: 3010001, RewardMaterialCnt: 15, PhaseCount: 3},
	{ID: "raid_throne_20h", Name: "赤焰王座(20人英雄)", RaidSize: table.RaidSize20, Difficulty: table.RaidDiffHeroic, BossName: "焚天魔尊·赤霄(英雄)", EnrageSec: 420, RewardGold: 5000, RewardMaterialID: 3010001, RewardMaterialCnt: 25, PhaseCount: 4},
}

func listRaidCatalog() []raidCatalogEntry {
	if tbl := table.Get(); tbl != nil && tbl.RaidTable != nil {
		phaseCnt := make(map[string]int32)
		if tbl.BossPhaseTable != nil {
			tbl.BossPhaseTable.Range(func(_ string, p *table.BossPhaseElem) bool {
				phaseCnt[strings.TrimSpace(p.GetRaidId())]++
				return true
			})
		}
		var out []raidCatalogEntry
		tbl.RaidTable.Range(func(_ string, r *table.RaidElem) bool {
			rid := strings.TrimSpace(r.GetId())
			out = append(out, raidCatalogEntry{
				ID:                rid,
				Name:              r.GetName(),
				RaidSize:          r.GetRaidSize(),
				Difficulty:        strings.TrimSpace(r.GetDifficulty()),
				BossName:          r.GetBossName(),
				EnrageSec:         r.GetEnrageSec(),
				RewardGold:        r.GetRewardGold(),
				RewardMaterialID:  r.GetRewardMaterialId(),
				RewardMaterialCnt: r.GetRewardMaterialCnt(),
				PhaseCount:        phaseCnt[rid],
			})
			return true
		})
		slices.SortFunc(out, func(a, b raidCatalogEntry) int {
			if a.RaidSize != b.RaidSize {
				return int(a.RaidSize - b.RaidSize)
			}
			if a.Difficulty != b.Difficulty {
				return strings.Compare(a.Difficulty, b.Difficulty)
			}
			return strings.Compare(a.ID, b.ID)
		})
		if len(out) > 0 {
			return out
		}
	}
	cp := make([]raidCatalogEntry, len(canonicalRaidEntries))
	copy(cp, canonicalRaidEntries)
	return cp
}

func lookupRaidEntry(raidID string) (raidCatalogEntry, bool) {
	raidID = strings.TrimSpace(raidID)
	for _, e := range listRaidCatalog() {
		if e.ID == raidID {
			return e, true
		}
	}
	return raidCatalogEntry{}, false
}

// Raid 管理单角色 5/10/20 人团本活动实例绑定与周常通关 CD（IWeeklyResettable），
// 直接读写自动绑定的 *player_model.CharRaidProgress，在 PlayerActor 内全程无锁。
type Raid struct {
	iface.BasePlayerModule[model.CharRaidProgress]
	wallet iface.IWallet
	bag    iface.IBag
}

func (r *Raid) OnStarted() {
	r.wallet, _ = giface.Get[iface.IWallet](r.GetEntity())
	r.bag, _ = giface.Get[iface.IBag](r.GetEntity())
}

func (r *Raid) OnWeeklyReset(_, curWeek int32, _ time.Time) {
	d := r.Data()
	wc := d.GetWeeklyClears()
	var keys []string
	wc.Range(func(k string, _ *model.CharRaidClear) bool {
		keys = append(keys, k)
		return true
	})
	for _, k := range keys {
		wc.Remove(k)
	}
	d.SetWeeklyResetWeek(curWeek)
}

func (r *Raid) ensureWeekKey() int32 {
	d := r.Data()
	wk := d.GetWeeklyResetWeek()
	if wk <= 0 {
		wk = gameclock.Default().LogicWeekKey(gameclock.Now())
		d.SetWeeklyResetWeek(wk)
	}
	return wk
}

// RecordBossClear 记录一次团本 Boss 击杀（异步来自 World RaidActor），允许本周领取一次周常掉落。
func (r *Raid) RecordBossClear(raidID string, nowUnix int64) {
	raidID = strings.TrimSpace(raidID)
	if _, ok := lookupRaidEntry(raidID); !ok {
		return
	}
	r.ensureWeekKey()
	d := r.Data()
	wc := d.GetWeeklyClears()
	rec := wc.Get(raidID)
	if rec == nil {
		rec = &model.CharRaidClear{}
		rec.SetRaidId(raidID)
		wc.Set(raidID, rec)
	}
	rec.SetCleared(true)
	rec.SetClearedAtUnix(nowUnix)
	rec.SetClearCount(rec.GetClearCount() + 1)
	d.SetTotalClears(d.GetTotalClears() + 1)
}

func (r *Raid) setActiveInstance(instanceID, raidID string) {
	d := r.Data()
	d.SetActiveInstanceId(strings.TrimSpace(instanceID))
	d.SetActiveRaidId(strings.TrimSpace(raidID))
}

func (r *Raid) clearActiveInstance() {
	d := r.Data()
	d.SetActiveInstanceId("")
	d.SetActiveRaidId("")
}

func (r *Raid) ActiveInstance() (instanceID, raidID string) {
	d := r.Data()
	return d.GetActiveInstanceId(), d.GetActiveRaidId()
}

func (r *Raid) claimWeeklyReward(raidID string) (gold int64, matID uint64, matCnt int32, err error) {
	entry, ok := lookupRaidEntry(raidID)
	if !ok {
		return 0, 0, 0, iface.ErrRaidNotFound
	}
	wk := r.ensureWeekKey()
	rec := r.Data().GetWeeklyClears().Get(entry.ID)
	if rec == nil || !rec.GetCleared() {
		return 0, 0, 0, iface.ErrRaidNotCleared
	}
	if rec.GetRewardClaimed() {
		return 0, 0, 0, iface.ErrRaidRewardAlreadyClaimed
	}
	// 原子预检：先校验背包空间，防止金币已入账而材料因满包失败导致部分发放
	if r.bag != nil && entry.RewardMaterialID > 0 && entry.RewardMaterialCnt > 0 {
		if err := r.bag.CanAdd(iface.BagItem{
			TemplateID: entry.RewardMaterialID,
			Count:      entry.RewardMaterialCnt,
		}); err != nil {
			return 0, 0, 0, err
		}
	}
	if r.wallet != nil && entry.RewardGold > 0 {
		txID := fmt.Sprintf("%s%d:%s", iface.TxPrefixRaidWeeklyGold, wk, entry.ID)
		if _, err := r.wallet.Credit(txID, iface.CurrencyGold, entry.RewardGold); err != nil {
			return 0, 0, 0, err
		}
	}
	if r.bag != nil && entry.RewardMaterialID > 0 && entry.RewardMaterialCnt > 0 {
		txID := fmt.Sprintf("%s%d:%s", iface.TxPrefixRaidWeeklyItem, wk, entry.ID)
		if _, err := r.bag.AddItemIdempotent(txID, iface.BagItem{
			TemplateID: entry.RewardMaterialID,
			Count:      entry.RewardMaterialCnt,
		}); err != nil {
			return 0, 0, 0, err
		}
	}
	rec.SetRewardClaimed(true)
	return entry.RewardGold, entry.RewardMaterialID, entry.RewardMaterialCnt, nil
}

func (r *Raid) ProgressSnapshot() iface.RaidProgressSnapshot {
	d := r.Data()
	clears := make([]iface.RaidClearSnapshot, 0, d.GetWeeklyClears().Len())
	d.GetWeeklyClears().Range(func(_ string, c *model.CharRaidClear) bool {
		if c == nil {
			return true
		}
		clears = append(clears, iface.RaidClearSnapshot{
			RaidID:        c.GetRaidId(),
			Cleared:       c.GetCleared(),
			RewardClaimed: c.GetRewardClaimed(),
			ClearedAtUnix: c.GetClearedAtUnix(),
			ClearCount:    c.GetClearCount(),
		})
		return true
	})
	slices.SortFunc(clears, func(a, b iface.RaidClearSnapshot) int {
		return strings.Compare(a.RaidID, b.RaidID)
	})
	return iface.RaidProgressSnapshot{
		WeeklyResetWeek:  d.GetWeeklyResetWeek(),
		TotalClears:      d.GetTotalClears(),
		ActiveInstanceID: d.GetActiveInstanceId(),
		ActiveRaidID:     d.GetActiveRaidId(),
		WeeklyClears:     clears,
	}
}
