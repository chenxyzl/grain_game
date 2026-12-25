package table

import (
	"fmt"
	"strings"
	"time"
)

type ItemElem struct {
	id               uint64     `json:"id"`             // 模板id (CC_SS_NNNN: 百万位大类 + 万位细分类 + 4位子ID)
	name             string     `json:"name"`           // 道具名字
	des              string     `json:"des"`            // 道具描述
	icon             string     `json:"icon"`           // 图标资源
	category         uint8      `json:"-"`              // 由 id/1_000_000 自动推导的大类
	subType          uint16     `json:"-"`              // 由 id/10_000 自动推导的全局唯一细分类
	rare             uint8      `json:"rare"`           // 品质/稀有度(1白..5橙)
	bagType          int32      `json:"bagType"`        // 分包类型(0按大类推导,1主背包,2材料袋,3任务袋)
	bindType         uint8      `json:"bindType"`       // 绑定类型(0不绑定/1拾取绑定/2装备绑定)
	flags            uint32     `json:"flags"`          // 行为位掩码
	maxNum           int64      `json:"maxNum"`         // 单角色持有上限
	stackNum         int32      `json:"maxStack"`       // 单格最大堆叠数量
	cooldownGroup    string     `json:"cooldownGroup"`  // 冷却分组
	cooldownMs       int64      `json:"cooldownMs"`     // 冷却毫秒
	limitTimeType    uint8      `json:"timeLimitType"`  // 0不限时,1时长过期,2固定时间点过期
	limitTime1       int64      `json:"timeLimitType1"` // 时长过期(秒)
	limitTime2       string     `json:"timeLimitType2"` // 时间点过期 eg:"2026-12-31 23:59:59"
	limitTime2Format *time.Time `json:"-"`              // 解析后的绝对过期时间
	slot             string     `json:"slot"`           // 装备槽位(weapon/armor/boots/accessory)
	bonusMaxHp       int32      `json:"bonusMaxHp"`     // 生命上限加成
	bonusAttack      int32      `json:"bonusAttack"`    // 攻击加成
	bonusDefense     int32      `json:"bonusDefense"`   // 防御加成
	bonusSpeedCm     uint32     `json:"bonusSpeedCm"`   // 移速加成(cm/s)
	weaponModel      uint32     `json:"weaponModel"`    // 武器3D外观模型
	effectId         int32      `json:"effectId"`       // 关联效果表ID
}

type itemTable struct {
	rowLoader[uint64, *ItemElem] `in:"-"`
}

const tableDateTimeShortLayout = "2006-1-2 15:04:05"

func parseTableDateTime(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	for _, layout := range []string{time.DateTime, tableDateTimeShortLayout, time.RFC3339} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid datetime %q", raw)
}

func (x *itemTable) afterLoad() error {
	var firstErr error
	x.Range(func(k uint64, v *ItemElem) bool {
		if err := ValidateItemTemplateID(k); err != nil {
			firstErr = err
			return false
		}
		v.setCategory(ItemCategoryOf(k))
		v.setSubType(ItemSubTypeOf(k))
		switch v.GetLimitTimeType() {
		case ItemExpireNone:
		case ItemExpireDuration:
			if v.GetLimitTime1() <= 0 {
				firstErr = fmt.Errorf("item %d has timeLimitType=%d (duration) but non-positive timeLimitType1=%d", k, ItemExpireDuration, v.GetLimitTime1())
				return false
			}
		case ItemExpireFixedTime:
			if strings.TrimSpace(v.GetLimitTime2()) == "" {
				firstErr = fmt.Errorf("item %d has timeLimitType=%d (fixed time) but empty timeLimitType2", k, ItemExpireFixedTime)
				return false
			}
			tim, err := parseTableDateTime(v.GetLimitTime2())
			if err != nil {
				firstErr = fmt.Errorf("item %d timeLimitType2: %w", k, err)
				return false
			}
			v.setLimitTime2Format(&tim)
		default:
			firstErr = fmt.Errorf("item %d has unknown timeLimitType=%d", k, v.GetLimitTimeType())
			return false
		}
		return true
	})
	return firstErr
}

func (x *itemTable) check(root *Table) error {
	var firstErr error
	x.Range(func(k uint64, v *ItemElem) bool {
		if v.GetStackNum() <= 0 {
			firstErr = fmt.Errorf("item %d has non-positive maxStack=%d", k, v.GetStackNum())
			return false
		}
		if effID := v.GetEffectId(); effID > 0 {
			if root.EffectTable == nil || root.EffectTable.GetById(effID) == nil {
				firstErr = fmt.Errorf("item %d references missing effectId=%d", k, effID)
				return false
			}
		}
		return true
	})
	return firstErr
}
