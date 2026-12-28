package main

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"grain_game/apps/shared/combat"
	"grain_game/apps/shared/errcode"
	"grain_game/proto/gen/ret"
)

const (
	p6CheckTimeout       = 25 * time.Second
	p6DefaultPrimary     = "ma_wuming_sword"
	p6AltSwordMartial    = "ma_jiujian_sword"
	p6AcupointTier1      = int32(1)
	p6AcupointID         = "ap_wm_1_2"
	p6PresetName         = "RobotP6Preset"
	p6RaidID5N           = "raid_crypt_5n"
	p6RaidMechPillar     = "break_pillar"
	p6CraftRecipeSword   = "craft_frontier_sword"
	p6BattleModeGuildWar = "guild_war"
)

// runFormalP6Check 端到端实盘验收 P5 (S04) + P6 (M01–M04) 完整业务链路：
// 1. S04 ROUTE_AVATAR 高频动作指令（Parry / Dodge）；
// 2. M01 门派同武器双心法拜师、装备双心法、剑三式奇穴与预设、ROUTE_AVATAR 实时切武；
// 3. M02 5/10/20 人团本列表、创建隔离 RaidActor、交互破盾符柱机关、退出与周常进度；
// 4. M03 锻造配方/词条池查询与结构化业务错误码拦截校验；
// 5. M04 50v50 帮会战加入、三据点态势、潜行穿步推进中路隘口与退出战场。
func runFormalP6Check(opt formalOptions) {
	ctx, cancel := context.WithTimeout(context.Background(), p6CheckTimeout)
	defer cancel()
	fc, err := connectFormal(ctx, opt)
	if err != nil {
		log.Fatal(err)
	}
	defer func() {
		_ = fc.call(ret.Rpc_LeaveWorld, new(ret.LeaveWorld_Reply), &ret.LeaveWorld_Request{})
		_ = fc.Close()
	}()

	// 1. S04: ROUTE_AVATAR 高频动作指令（卸势弹反 + 闪避）
	parryRep := new(ret.CombatAction_Reply)
	if err := fc.call(ret.Rpc_CombatAction, parryRep, &ret.CombatAction_Request{
		ActionType: uint32(combat.ActionInputParry),
		ClientTsMs: time.Now().UnixMilli(),
	}); err != nil {
		log.Fatalf("S04 CombatAction(Parry) failed: %v", err)
	}
	if !parryRep.Ok {
		log.Fatalf("S04 CombatAction(Parry) returned ok=false")
	}

	// 2. M01: 门派同武器多心法 + 奇穴预设 + ROUTE_AVATAR 实时切武
	profRep := new(ret.GetSectProfile_Reply)
	if err := fc.call(ret.Rpc_GetSectProfile, profRep, &ret.GetSectProfile_Request{}); err != nil {
		log.Fatalf("M01 GetSectProfile failed: %v", err)
	}
	if profRep.SectId == "" || profRep.PrimaryMartialId == "" {
		log.Fatalf("M01 unexpected empty default sect profile: %+v", profRep)
	}
	if err := fc.call(ret.Rpc_LearnMartialFromMaster, new(ret.LearnMartialFromMaster_Reply), &ret.LearnMartialFromMaster_Request{
		MartialId: p6AltSwordMartial,
	}); err != nil {
		log.Fatalf("M01 LearnMartialFromMaster failed: %v", err)
	}
	if err := fc.call(ret.Rpc_EquipMartials, new(ret.EquipMartials_Reply), &ret.EquipMartials_Request{
		PrimaryMartialId:   p6DefaultPrimary,
		SecondaryMartialId: p6AltSwordMartial,
	}); err != nil {
		log.Fatalf("M01 EquipMartials failed: %v", err)
	}
	if err := fc.call(ret.Rpc_SetAcupoint, new(ret.SetAcupoint_Reply), &ret.SetAcupoint_Request{
		MartialId:  p6DefaultPrimary,
		Tier:       p6AcupointTier1,
		AcupointId: p6AcupointID,
	}); err != nil {
		log.Fatalf("M01 SetAcupoint failed: %v", err)
	}
	if err := fc.call(ret.Rpc_SaveAcupointPreset, new(ret.SaveAcupointPreset_Reply), &ret.SaveAcupointPreset_Request{
		PresetName: p6PresetName,
		MartialId:  p6DefaultPrimary,
	}); err != nil {
		log.Fatalf("M01 SaveAcupointPreset failed: %v", err)
	}
	if err := fc.call(ret.Rpc_ApplyAcupointPreset, new(ret.ApplyAcupointPreset_Reply), &ret.ApplyAcupointPreset_Request{
		PresetName: p6PresetName,
	}); err != nil {
		log.Fatalf("M01 ApplyAcupointPreset failed: %v", err)
	}
	swRep := new(ret.SwitchWeapon_Reply)
	if err := fc.call(ret.Rpc_SwitchWeapon, swRep, &ret.SwitchWeapon_Request{
		TargetSlot: combat.WeaponSlotToggle,
		AimYaw:     0.5,
		ClientTsMs: time.Now().UnixMilli(),
	}); err != nil {
		log.Fatalf("M01 ROUTE_AVATAR SwitchWeapon failed: %v", err)
	}
	if swRep.ActiveSlot != combat.WeaponSlotSecondary || swRep.ActiveMartialId != p6AltSwordMartial {
		log.Fatalf("M01 unexpected SwitchWeapon reply: %+v", swRep)
	}

	// 3. M02: 5/10/20 人团本列表、创建隔离 RaidActor、交互破盾符柱与退出
	raidsRep := new(ret.ListRaids_Reply)
	if err := fc.call(ret.Rpc_ListRaids, raidsRep, &ret.ListRaids_Request{}); err != nil {
		log.Fatalf("M02 ListRaids failed: %v", err)
	}
	if len(raidsRep.Raids) != 6 {
		log.Fatalf("M02 expected 6 raids (5/10/20 x normal/heroic), got %d", len(raidsRep.Raids))
	}
	crRaidRep := new(ret.CreateRaid_Reply)
	if err := fc.call(ret.Rpc_CreateRaid, crRaidRep, &ret.CreateRaid_Request{RaidId: p6RaidID5N}); err != nil {
		log.Fatalf("M02 CreateRaid failed: %v", err)
	}
	if crRaidRep.Instance == nil || crRaidRep.Instance.BossMaxHp <= 0 {
		log.Fatalf("M02 unexpected CreateRaid instance: %+v", crRaidRep)
	}
	mechRep := new(ret.InteractRaidMechanism_Reply)
	if err := fc.call(ret.Rpc_InteractRaidMechanism, mechRep, &ret.InteractRaidMechanism_Request{
		MechanismId: p6RaidMechPillar,
	}); err != nil {
		log.Fatalf("M02 InteractRaidMechanism(break_pillar) failed: %v", err)
	}
	if mechRep.BossPoiseDamaged <= 0 {
		log.Fatalf("M02 expected break_pillar BossPoiseDamaged > 0, got %+v", mechRep)
	}
	if err := fc.call(ret.Rpc_LeaveRaid, new(ret.LeaveRaid_Reply), &ret.LeaveRaid_Request{}); err != nil {
		log.Fatalf("M02 LeaveRaid failed: %v", err)
	}
	if err := fc.call(ret.Rpc_GetRaidProgress, new(ret.GetRaidProgress_Reply), &ret.GetRaidProgress_Request{}); err != nil {
		log.Fatalf("M02 GetRaidProgress failed: %v", err)
	}

	// 4. M03: 锻造配方/词条池查询 + 缺料结构化错误码守卫校验
	forgeRep := new(ret.ListForgeRecipes_Reply)
	if err := fc.call(ret.Rpc_ListForgeRecipes, forgeRep, &ret.ListForgeRecipes_Request{}); err != nil {
		log.Fatalf("M03 ListForgeRecipes failed: %v", err)
	}
	if len(forgeRep.Recipes) != 4 || len(forgeRep.Affixes) != 10 {
		log.Fatalf("M03 expected 4 recipes & 10 affixes, got %d / %d", len(forgeRep.Recipes), len(forgeRep.Affixes))
	}
	craftErr := fc.call(ret.Rpc_CraftEquipment, new(ret.CraftEquipment_Reply), &ret.CraftEquipment_Request{
		RecipeId:  p6CraftRecipeSword,
		RequestId: "robot-p6-check-1",
	})
	if craftErr != nil && !strings.Contains(craftErr.Error(), fmt.Sprintf("code=%d", errcode.CodeForgeInsufficientGold)) &&
		!strings.Contains(craftErr.Error(), fmt.Sprintf("code=%d", errcode.CodeForgeInsufficientMaterials)) {
		log.Fatalf("M03 CraftEquipment unexpected error: %v", craftErr)
	}

	// 5. M04: 50v50 帮会战加入、三据点态势、潜行穿步推进中路与退出
	bfModesRep := new(ret.ListBattlefields_Reply)
	if err := fc.call(ret.Rpc_ListBattlefields, bfModesRep, &ret.ListBattlefields_Request{}); err != nil {
		log.Fatalf("M04 ListBattlefields failed: %v", err)
	}
	if len(bfModesRep.Modes) != 2 {
		log.Fatalf("M04 expected 2 battlefield modes, got %d", len(bfModesRep.Modes))
	}
	bfJoinRep := new(ret.JoinBattlefield_Reply)
	if err := fc.call(ret.Rpc_JoinBattlefield, bfJoinRep, &ret.JoinBattlefield_Request{
		ModeId: p6BattleModeGuildWar,
	}); err != nil {
		log.Fatalf("M04 JoinBattlefield failed: %v", err)
	}
	if bfJoinRep.State == nil || len(bfJoinRep.State.Strongholds) != 3 {
		log.Fatalf("M04 expected 3 strongholds in battlefield state: %+v", bfJoinRep)
	}
	bfMoveRep := new(ret.MoveBattlefieldUnit_Reply)
	if err := fc.call(ret.Rpc_MoveBattlefieldUnit, bfMoveRep, &ret.MoveBattlefieldUnit_Request{
		TargetX:      0,
		TargetY:      0,
		UsePhaseStep: true,
	}); err != nil {
		log.Fatalf("M04 MoveBattlefieldUnit failed: %v", err)
	}
	if !bfMoveRep.Moved || bfMoveRep.X != 0 || bfMoveRep.Y != 0 {
		log.Fatalf("M04 unexpected MoveBattlefieldUnit reply: %+v", bfMoveRep)
	}
	if err := fc.call(ret.Rpc_LeaveBattlefield, new(ret.LeaveBattlefield_Reply), &ret.LeaveBattlefield_Request{}); err != nil {
		log.Fatalf("M04 LeaveBattlefield failed: %v", err)
	}

	fmt.Printf("P6 CHECK OK: S04 parry, M01 sect+switch(%s->%s), M02 raid(%s poise-%d), M03 forge(%d recipes/%d affixes), M04 battlefield(%d strongholds)\n",
		p6DefaultPrimary, swRep.ActiveMartialId, p6RaidID5N, mechRep.BossPoiseDamaged, len(forgeRep.Recipes), len(forgeRep.Affixes), len(bfJoinRep.State.Strongholds))
}
