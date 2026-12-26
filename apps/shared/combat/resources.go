package combat

import "time"

// KiPulseState 仁王风格残心精力延迟回收窗口。
type KiPulseState struct {
	PendingRecover int32
	StartedAt      time.Time
	ExpiresAt      time.Time
}

// CombatResources 管理单单位的通用精力（Stamina）、定力/破防条（Poise）与杀意/战意（Empower）。
type CombatResources struct {
	// 通用精力（翻滚/格挡/受身/轻功共用闸门）
	Stamina            int32
	MaxStamina         int32
	StaminaRegenPerSec int32
	LastStaminaSpendAt time.Time
	KiPulse            KiPulseState
	staminaCarryMs     int64

	// 定力 / 架势 / Boss 破防条
	Poise            int32
	MaxPoise         int32
	PoiseRegenPerSec int32
	LastPoiseHitAt   time.Time
	poiseCarryMs     int64

	// 杀意 / 战意 / 棍势豆子（多档强化资源）
	Empower    int32
	MaxEmpower int32
}

func NewCombatResources(maxStamina, maxPoise, maxEmpower int32) CombatResources {
	if maxStamina <= 0 {
		maxStamina = DefaultMaxStamina
	}
	if maxPoise <= 0 {
		maxPoise = DefaultMaxPoise
	}
	if maxEmpower <= 0 {
		maxEmpower = DefaultMaxEmpower
	}
	return CombatResources{
		Stamina:            maxStamina,
		MaxStamina:         maxStamina,
		StaminaRegenPerSec: DefaultStaminaRegenPerSec,
		Poise:              maxPoise,
		MaxPoise:           maxPoise,
		PoiseRegenPerSec:   DefaultPoiseRegenPerSec,
		Empower:            0,
		MaxEmpower:         maxEmpower,
	}
}

// SpendStamina 扣除精力并按需开启残心回收窗口（800ms）。
func (r *CombatResources) SpendStamina(cost int32, openKiPulse bool, now time.Time) bool {
	if cost <= 0 {
		return true
	}
	if r.Stamina < cost {
		return false
	}
	r.Stamina -= cost
	r.LastStaminaSpendAt = now
	if openKiPulse {
		r.KiPulse = KiPulseState{
			PendingRecover: cost,
			StartedAt:      now,
			ExpiresAt:      now.Add(DefaultKiPulseWindow),
		}
	}
	return true
}

// TriggerKiPulse 在 800ms 回收窗内踩准节奏返还 50%~80% 消耗精力。
func (r *CombatResources) TriggerKiPulse(now time.Time) (restored int32, ok bool) {
	kp := r.KiPulse
	if kp.PendingRecover <= 0 || now.After(kp.ExpiresAt) || now.Before(kp.StartedAt) {
		r.KiPulse = KiPulseState{}
		return 0, false
	}
	elapsed := now.Sub(kp.StartedAt)
	ratio := float64(elapsed) / float64(DefaultKiPulseWindow)
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	// 随窗口推进从 50% 线性升至 80% 返还（踩中末段完美残心回 80%）
	pct := 0.50 + 0.30*ratio
	gain := int32(float64(kp.PendingRecover) * pct)
	if gain < 1 {
		gain = 1
	}
	before := r.Stamina
	r.Stamina = min(r.MaxStamina, r.Stamina+gain)
	r.KiPulse = KiPulseState{}
	return r.Stamina - before, true
}

// RestoreStamina 直接恢复精力。
func (r *CombatResources) RestoreStamina(amount int32) int32 {
	if amount <= 0 {
		return 0
	}
	before := r.Stamina
	r.Stamina = min(r.MaxStamina, r.Stamina+amount)
	return r.Stamina - before
}

// DamagePoise 削减定力/架势条；返回本次是否刚好打空触发破防（broken=true）。
func (r *CombatResources) DamagePoise(amount int32, now time.Time) (broken bool) {
	if amount <= 0 || r.MaxPoise <= 0 {
		return false
	}
	r.LastPoiseHitAt = now
	if r.Poise <= 0 {
		return false
	}
	r.Poise -= amount
	if r.Poise <= 0 {
		r.Poise = 0
		return true
	}
	return false
}

// GrantEmpower 增加杀意/战意档位。
func (r *CombatResources) GrantEmpower(delta int32) int32 {
	if delta <= 0 {
		return 0
	}
	before := r.Empower
	r.Empower = min(r.MaxEmpower, r.Empower+delta)
	return r.Empower - before
}

// SpendEmpower 消耗指定档位杀意/战意。
func (r *CombatResources) SpendEmpower(cost int32) bool {
	if cost <= 0 {
		return true
	}
	if r.Empower < cost {
		return false
	}
	r.Empower -= cost
	return true
}

// TickRegen 推进精力与定力自动回复（受 AttrStaminaRegenBps / AttrPoiseRegenBps 修饰，如混沌期间归零）。
func (r *CombatResources) TickRegen(dt time.Duration, now time.Time, staminaRegenBps, poiseRegenBps int64) {
	if dt <= 0 {
		return
	}
	if r.KiPulse.PendingRecover > 0 && now.After(r.KiPulse.ExpiresAt) {
		r.KiPulse = KiPulseState{}
	}
	dtMs := dt.Milliseconds()
	if dtMs <= 0 {
		return
	}

	if r.Stamina < r.MaxStamina && staminaRegenBps > 0 &&
		(r.LastStaminaSpendAt.IsZero() || !now.Before(r.LastStaminaSpendAt.Add(DefaultStaminaRegenDelay))) {
		r.staminaCarryMs += dtMs * int64(r.StaminaRegenPerSec) * staminaRegenBps / int64(BpsBase)
		if gain := int32(r.staminaCarryMs / 1000); gain > 0 {
			r.staminaCarryMs %= 1000
			r.Stamina = min(r.MaxStamina, r.Stamina+gain)
		}
	}

	if r.Poise < r.MaxPoise && poiseRegenBps > 0 &&
		(r.LastPoiseHitAt.IsZero() || !now.Before(r.LastPoiseHitAt.Add(DefaultPoiseRegenDelay))) {
		r.poiseCarryMs += dtMs * int64(r.PoiseRegenPerSec) * poiseRegenBps / int64(BpsBase)
		if gain := int32(r.poiseCarryMs / 1000); gain > 0 {
			r.poiseCarryMs %= 1000
			r.Poise = min(r.MaxPoise, r.Poise+gain)
		}
	}
}
