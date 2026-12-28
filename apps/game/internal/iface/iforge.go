package iface

import "grain_game/apps/shared/errcode"

// P6 M03 装备打造、强化精炼与随机词条命名常量（严禁魔法字面量）。
const (
	TxPrefixForgeCraft   = "forge_craft:"
	TxPrefixForgeEnhance = "forge_enhance:"
	TxPrefixForgeReforge = "forge_reforge:"

	ForgeBizCraft   = "forge_craft"
	ForgeBizEnhance = "forge_enhance"
	ForgeBizReforge = "forge_reforge"
)

var (
	ErrForgeRecipeNotFound        = errcode.ErrForgeRecipeNotFound
	ErrForgeItemNotEquippable     = errcode.ErrForgeItemNotEquippable
	ErrForgeMaxEnhanceReached     = errcode.ErrForgeMaxEnhanceReached
	ErrForgeInsufficientMaterials = errcode.ErrForgeInsufficientMaterials
	ErrForgeInsufficientGold      = errcode.ErrForgeInsufficientGold
	ErrForgePoolNotFound          = errcode.ErrForgePoolNotFound
	ErrForgeItemLocked            = errcode.ErrForgeItemLocked
	ErrForgeLedgerFailed          = errcode.ErrForgeLedgerFailed
	ErrForgeBagFull               = errcode.ErrForgeBagFull
	ErrForgeDuplicateRequest      = errcode.ErrForgeDuplicateRequest
)

// IForge 是 PlayerActor 独占的无锁装备打造/强化/洗练模块（纯行为模块 BasePlayerModule[NoModel]，
// 严禁越权直接修改 CharBag/CharEquip/CharWallet，一律经 IBag/IEquip/IWallet 接口协作并写入复式账本）。
type IForge interface {
	IPlayerModule
}
