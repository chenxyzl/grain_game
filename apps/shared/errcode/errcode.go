// Package errcode defines structured, domain-segmented business error codes (100000+)
// paired with stable localization keys and optional positional parameters for ReplyPack.
// Transport/auth errors retain standard codes (400..503); business logic returns *BizError.
package errcode

import (
	"errors"
	"fmt"
	"strings"
)

// Domain business error code blocks (aligned with proto service blocks x10):
//   100000..100099 Common / Condition / Asset Pipeline
//   105000..105099 Mail
//   106000..106099 Inventory / Bag / Equip
//   107000..107099 Combat
//   108000..108099 Quest
//   109000..109099 Wallet / Mount / Achievement
const (
	CodeOK int32 = 0

	// Common / Condition / Asset Pipeline (100000..100099)
	CodeConditionNotMet          int32 = 100001
	CodeConditionUnknown         int32 = 100002
	CodeConditionDepthExceeded   int32 = 100003
	CodeAssetInvalidBundle       int32 = 100010
	CodeAssetInsufficient        int32 = 100011
	CodeAssetBagFullOverflowDeny int32 = 100012
	CodeAssetDropNotFound        int32 = 100013

	// Character / Account (101000..101099)
	CodeCharNameInvalid      int32 = 101001
	CodeCharNameSensitive    int32 = 101002
	CodeCharNameTaken        int32 = 101003
	CodeCharTransferring     int32 = 101020
	CodeTransferSameServer   int32 = 101021
	CodeTransferCooldown     int32 = 101022
	CodeTransferSettleWindow int32 = 101023
	CodeTransferOpenEscrow   int32 = 101024

	// Social / Guild (112000..112099)
	CodeGuildNameInvalid   int32 = 112001
	CodeGuildNameSensitive int32 = 112002
	CodeGuildNameTaken     int32 = 112003

	// Inventory / Bag / Equip (106000..106099)
	CodeItemNotFound      int32 = 106001
	CodeItemLocked        int32 = 106002
	CodeItemExpired       int32 = 106003
	CodeItemOnCooldown    int32 = 106004
	CodeBagFull           int32 = 106005
	CodeItemNotUsable     int32 = 106006
	CodeItemNotEquippable int32 = 106007
	CodeAlreadyEquipped   int32 = 106008
	CodeSlotEmpty         int32 = 106009

	// Quest (108000..108099)
	CodeQuestNotFound       int32 = 108001
	CodeQuestNotAccepted    int32 = 108002
	CodeQuestNotCompleted   int32 = 108003
	CodeQuestAlreadyClaimed int32 = 108004

	// Combat / Skill (107000..107099)
	CodeSkillNotDefined       int32 = 107001
	CodeSkillAlreadyMaxLevel  int32 = 107002
	CodeTalentNotDefined      int32 = 107003
	CodeTalentNotInfinite     int32 = 107004
	CodeTalentNotAllowed      int32 = 107005
	CodeTooManyTalents        int32 = 107006
	CodeInvalidSkillChainSlot int32 = 107007
	CodeSkillChainTooLong     int32 = 107008
	CodeSkillChainUnlearned   int32 = 107009

	// Wallet / Mount / Achievement (109000..109099)
	CodeInsufficientFunds   int32 = 109001
	CodeInvalidAmount       int32 = 109002
	CodeMountNotOwned       int32 = 109003
	CodeAchievementNotFound int32 = 109004
	CodeAchievementUnlocked int32 = 109005

	// City / Layerless Traffic Relief (116000..116099)
	CodeCityNotFound           int32 = 116001
	CodeCityFull               int32 = 116002
	CodeSatelliteInactive      int32 = 116003
	CodeCityServiceUnavailable int32 = 116004

	// Sect / Dual-Weapon Martial / Acupoint (117000..117099)
	CodeSectNotFound                 int32 = 117001
	CodeMartialNotFound              int32 = 117002
	CodeMartialNotUnlocked           int32 = 117003
	CodePrimaryMustMatchSect         int32 = 117004
	CodeDuplicateDualMartial         int32 = 117005
	CodeAcupointNotFound             int32 = 117006
	CodeAcupointTierMismatch         int32 = 117007
	CodeAcupointMartialMismatch      int32 = 117008
	CodeAcupointPresetNotFound       int32 = 117009
	CodeAcupointPresetLimit          int32 = 117010
	CodeInvalidPresetName            int32 = 117011
	CodeSectDailyNotCompleted        int32 = 117012
	CodeSectDailyAlreadyClaimed      int32 = 117013
	CodeCannotChangeAcupointInCombat int32 = 117014

	// Raid (5/10/20-player x Normal/Heroic Mechanic Raid, 118000..118099)
	CodeRaidNotFound             int32 = 118001
	CodeRaidInstanceNotFound     int32 = 118002
	CodeRaidFull                 int32 = 118003
	CodeRaidNotInInstance        int32 = 118004
	CodeRaidMechanismNotFound    int32 = 118005
	CodeRaidMechanismOnCooldown  int32 = 118006
	CodeRaidNotCleared           int32 = 118007
	CodeRaidRewardAlreadyClaimed int32 = 118008
	CodeRaidServiceUnavailable   int32 = 118009

	// Forge (Equipment Crafting, Enhancement Pity & Random Affixes, 119000..119099)
	CodeForgeRecipeNotFound        int32 = 119001
	CodeForgeItemNotEquippable     int32 = 119002
	CodeForgeMaxEnhanceReached     int32 = 119003
	CodeForgeInsufficientMaterials int32 = 119004
	CodeForgeInsufficientGold      int32 = 119005
	CodeForgePoolNotFound          int32 = 119006
	CodeForgeItemLocked            int32 = 119007
	CodeForgeLedgerFailed          int32 = 119008
	CodeForgeBagFull               int32 = 119009
	CodeForgeDuplicateRequest      int32 = 119010

	// Battlefield (Guild War & Faction Stronghold Siege, 120000..120099)
	CodeBattlefieldNotFound        int32 = 120001
	CodeBattlefieldFull            int32 = 120002
	CodeBattlefieldAlreadyFinished int32 = 120003
	CodeBattlefieldNotInMatch      int32 = 120004
	CodeBattlefieldInvalidFaction  int32 = 120005
	CodeBattlefieldBlockedByGate   int32 = 120006
	CodeBattlefieldUnavailable     int32 = 120007
	CodeBattlefieldModeNotFound    int32 = 120008
)

// BizError represents a structured business error mapped onto ReplyPack (Code + Msg + ErrParams).
// Two BizErrors match via errors.Is when they share the same non-zero Code.
type BizError struct {
	Code   int32
	Key    string
	Msg    string
	Params []string
}

// New constructs a canonical BizError definition.
func New(code int32, key, msg string) *BizError {
	return &BizError{Code: code, Key: key, Msg: msg}
}

func (e *BizError) Error() string {
	if e == nil {
		return ""
	}
	if len(e.Params) == 0 {
		return e.Msg
	}
	return fmt.Sprintf("%s (%s)", e.Msg, strings.Join(e.Params, ", "))
}

// Is allows errors.Is(err, errcode.ErrConditionNotMet) to match clones created by WithParams/WithMsg.
func (e *BizError) Is(target error) bool {
	if e == nil || target == nil {
		return false
	}
	other, ok := target.(*BizError)
	return ok && other != nil && e.Code != CodeOK && e.Code == other.Code
}

// WithParams returns a shallow clone carrying positional localization parameters.
func (e *BizError) WithParams(params ...string) *BizError {
	if e == nil {
		return nil
	}
	cp := *e
	cp.Params = append([]string(nil), params...)
	return &cp
}

// WithMsg returns a shallow clone with an explicit fallback message and optional parameters.
func (e *BizError) WithMsg(msg string, params ...string) *BizError {
	if e == nil {
		return nil
	}
	cp := *e
	if msg != "" {
		cp.Msg = msg
	}
	if len(params) > 0 {
		cp.Params = append([]string(nil), params...)
	}
	return &cp
}

// As extracts *BizError from err if present.
func As(err error) (*BizError, bool) {
	var be *BizError
	if errors.As(err, &be) && be != nil {
		return be, true
	}
	return nil, false
}

// CodeOf returns the business error code if err wraps a *BizError.
func CodeOf(err error) (int32, bool) {
	if be, ok := As(err); ok {
		return be.Code, true
	}
	return CodeOK, false
}

// Predefined canonical business errors.
var (
	ErrConditionNotMet          = New(CodeConditionNotMet, "err.condition.not_met", "condition not met")
	ErrConditionUnknown         = New(CodeConditionUnknown, "err.condition.unknown", "unknown condition")
	ErrConditionDepthExceeded   = New(CodeConditionDepthExceeded, "err.condition.depth_exceeded", "condition depth exceeded")
	ErrAssetInvalidBundle       = New(CodeAssetInvalidBundle, "err.asset.invalid_bundle", "invalid asset bundle")
	ErrAssetInsufficient        = New(CodeAssetInsufficient, "err.asset.insufficient", "insufficient assets")
	ErrAssetBagFullOverflowDeny = New(CodeAssetBagFullOverflowDeny, "err.asset.bag_full", "inventory capacity exceeded")
	ErrAssetDropNotFound        = New(CodeAssetDropNotFound, "err.asset.drop_not_found", "drop bundle not found")

	ErrCharNameInvalid      = New(CodeCharNameInvalid, "err.character.name_invalid", "character name must be 2-24 visible characters")
	ErrCharNameSensitive    = New(CodeCharNameSensitive, "err.character.name_sensitive", "character name contains prohibited words")
	ErrCharNameTaken        = New(CodeCharNameTaken, "err.character.name_taken", "character name is already taken")
	ErrCharTransferring     = New(CodeCharTransferring, "err.character.transferring", "character transfer is in progress")
	ErrTransferSameServer   = New(CodeTransferSameServer, "err.transfer.same_server", "target server must differ from source server")
	ErrTransferCooldown     = New(CodeTransferCooldown, "err.transfer.cooldown", "character transfer is on cooldown")
	ErrTransferSettleWindow = New(CodeTransferSettleWindow, "err.transfer.settle_window", "character transfer is temporarily disabled before rank settlement")
	ErrTransferOpenEscrow   = New(CodeTransferOpenEscrow, "err.transfer.open_escrow", "cancel all active auction listings before transferring")
	ErrGuildNameInvalid   = New(CodeGuildNameInvalid, "err.guild.name_invalid", "guild name must be 2-24 visible characters")
	ErrGuildNameSensitive = New(CodeGuildNameSensitive, "err.guild.name_sensitive", "guild name contains prohibited words")
	ErrGuildNameTaken     = New(CodeGuildNameTaken, "err.guild.name_taken", "guild name is already taken")

	ErrItemNotFound      = New(CodeItemNotFound, "err.inventory.item_not_found", "item not found")
	ErrItemLocked        = New(CodeItemLocked, "err.inventory.item_locked", "item is locked")
	ErrItemExpired       = New(CodeItemExpired, "err.inventory.item_expired", "item has expired")
	ErrItemOnCooldown    = New(CodeItemOnCooldown, "err.inventory.item_on_cooldown", "item is on cooldown")
	ErrBagFull           = New(CodeBagFull, "err.inventory.bag_full", "inventory full")
	ErrItemNotUsable     = New(CodeItemNotUsable, "err.inventory.item_not_usable", "item cannot be used")
	ErrItemNotEquippable = New(CodeItemNotEquippable, "err.inventory.item_not_equippable", "item is not equippable")
	ErrAlreadyEquipped   = New(CodeAlreadyEquipped, "err.inventory.already_equipped", "item already equipped")
	ErrSlotEmpty         = New(CodeSlotEmpty, "err.inventory.slot_empty", "equipment slot is empty")

	ErrQuestNotFound       = New(CodeQuestNotFound, "err.quest.not_found", "quest not found")
	ErrQuestNotAccepted    = New(CodeQuestNotAccepted, "err.quest.not_accepted", "quest not accepted")
	ErrQuestNotCompleted   = New(CodeQuestNotCompleted, "err.quest.not_completed", "quest not completed")
	ErrQuestAlreadyClaimed = New(CodeQuestAlreadyClaimed, "err.quest.already_claimed", "quest reward already claimed")

	ErrInsufficientFunds   = New(CodeInsufficientFunds, "err.wallet.insufficient_funds", "insufficient funds")
	ErrInvalidAmount       = New(CodeInvalidAmount, "err.wallet.invalid_amount", "invalid amount")
	ErrMountNotOwned       = New(CodeMountNotOwned, "err.mount.not_owned", "mount not owned")
	ErrAchievementNotFound = New(CodeAchievementNotFound, "err.achievement.not_found", "achievement not found")
	ErrAchievementUnlocked = New(CodeAchievementUnlocked, "err.achievement.already_unlocked", "achievement already unlocked")

	ErrCityNotFound           = New(CodeCityNotFound, "err.city.not_found", "city or satellite town not found")
	ErrCityFull               = New(CodeCityFull, "err.city.full", "target city is currently full")
	ErrSatelliteInactive      = New(CodeSatelliteInactive, "err.city.satellite_inactive", "satellite town overflow service is not active")
	ErrCityServiceUnavailable = New(CodeCityServiceUnavailable, "err.city.service_unavailable", "city service is unavailable at current location")

	ErrSkillNotDefined       = New(CodeSkillNotDefined, "err.skill.not_defined", "skill not defined in combat catalog")
	ErrSkillAlreadyMaxLevel  = New(CodeSkillAlreadyMaxLevel, "err.skill.max_level", "skill already at max level")
	ErrTalentNotDefined      = New(CodeTalentNotDefined, "err.skill.talent_not_defined", "talent effect not defined in combat catalog")
	ErrTalentNotInfinite     = New(CodeTalentNotInfinite, "err.skill.talent_not_infinite", "talent effect must have infinite duration")
	ErrTalentNotAllowed      = New(CodeTalentNotAllowed, "err.skill.talent_not_allowed", "effect is not an equippable player talent")
	ErrTooManyTalents        = New(CodeTooManyTalents, "err.skill.too_many_talents", "active talents exceed max limit")
	ErrInvalidSkillChainSlot = New(CodeInvalidSkillChainSlot, "err.skill.invalid_chain_slot", "invalid skill chain slot")
	ErrSkillChainTooLong     = New(CodeSkillChainTooLong, "err.skill.chain_too_long", "skill chain exceeds max length")
	ErrSkillChainUnlearned   = New(CodeSkillChainUnlearned, "err.skill.chain_unlearned", "skill chain contains unlearned skill")

	ErrSectNotFound                 = New(CodeSectNotFound, "err.sect.not_found", "sect not found")
	ErrMartialNotFound              = New(CodeMartialNotFound, "err.sect.martial_not_found", "martial art not found")
	ErrMartialNotUnlocked           = New(CodeMartialNotUnlocked, "err.sect.martial_not_unlocked", "martial art not unlocked")
	ErrPrimaryMustMatchSect         = New(CodePrimaryMustMatchSect, "err.sect.primary_mismatch", "primary martial art must belong to current primary sect")
	ErrDuplicateDualMartial         = New(CodeDuplicateDualMartial, "err.sect.duplicate_dual", "primary and secondary martial arts cannot be identical")
	ErrAcupointNotFound             = New(CodeAcupointNotFound, "err.sect.acupoint_not_found", "acupoint not found")
	ErrAcupointTierMismatch         = New(CodeAcupointTierMismatch, "err.sect.acupoint_tier_mismatch", "acupoint tier mismatch")
	ErrAcupointMartialMismatch      = New(CodeAcupointMartialMismatch, "err.sect.acupoint_martial_mismatch", "acupoint does not belong to specified martial art")
	ErrAcupointPresetNotFound       = New(CodeAcupointPresetNotFound, "err.sect.preset_not_found", "acupoint preset not found")
	ErrAcupointPresetLimit          = New(CodeAcupointPresetLimit, "err.sect.preset_limit", "acupoint preset count exceeds max limit")
	ErrInvalidPresetName            = New(CodeInvalidPresetName, "err.sect.invalid_preset_name", "invalid acupoint preset name")
	ErrSectDailyNotCompleted        = New(CodeSectDailyNotCompleted, "err.sect.daily_not_completed", "sect daily quest not completed yet")
	ErrSectDailyAlreadyClaimed      = New(CodeSectDailyAlreadyClaimed, "err.sect.daily_already_claimed", "sect daily quest already claimed today")
	ErrCannotChangeAcupointInCombat = New(CodeCannotChangeAcupointInCombat, "err.sect.in_combat", "cannot change sect, martials, or acupoints while in combat")

	ErrRaidNotFound             = New(CodeRaidNotFound, "err.raid.not_found", "raid template not found")
	ErrRaidInstanceNotFound     = New(CodeRaidInstanceNotFound, "err.raid.instance_not_found", "raid instance not found")
	ErrRaidFull                 = New(CodeRaidFull, "err.raid.full", "raid instance is full")
	ErrRaidNotInInstance        = New(CodeRaidNotInInstance, "err.raid.not_in_instance", "character is not inside a raid instance")
	ErrRaidMechanismNotFound    = New(CodeRaidMechanismNotFound, "err.raid.mechanism_not_found", "raid scene mechanism not found")
	ErrRaidMechanismOnCooldown  = New(CodeRaidMechanismOnCooldown, "err.raid.mechanism_cooldown", "raid scene mechanism is on cooldown")
	ErrRaidNotCleared           = New(CodeRaidNotCleared, "err.raid.not_cleared", "raid boss has not been defeated this week")
	ErrRaidRewardAlreadyClaimed = New(CodeRaidRewardAlreadyClaimed, "err.raid.reward_claimed", "raid weekly reward already claimed")
	ErrRaidServiceUnavailable   = New(CodeRaidServiceUnavailable, "err.raid.unavailable", "raid instance service unavailable")

	ErrForgeRecipeNotFound        = New(CodeForgeRecipeNotFound, "err.forge.recipe_not_found", "forge recipe not found")
	ErrForgeItemNotEquippable     = New(CodeForgeItemNotEquippable, "err.forge.not_equippable", "item cannot be enhanced or reforged")
	ErrForgeMaxEnhanceReached     = New(CodeForgeMaxEnhanceReached, "err.forge.max_enhance", "equipment already at max enhancement level")
	ErrForgeInsufficientMaterials = New(CodeForgeInsufficientMaterials, "err.forge.insufficient_materials", "insufficient forge materials")
	ErrForgeInsufficientGold      = New(CodeForgeInsufficientGold, "err.forge.insufficient_gold", "insufficient gold for forge operation")
	ErrForgePoolNotFound          = New(CodeForgePoolNotFound, "err.forge.pool_not_found", "affix pool not found for equipment slot")
	ErrForgeItemLocked            = New(CodeForgeItemLocked, "err.forge.item_locked", "cannot reforge locked equipment")
	ErrForgeLedgerFailed          = New(CodeForgeLedgerFailed, "err.forge.ledger_failed", "double-entry economy ledger commit failed")
	ErrForgeBagFull               = New(CodeForgeBagFull, "err.forge.bag_full", "inventory is full for crafted equipment")
	ErrForgeDuplicateRequest      = New(CodeForgeDuplicateRequest, "err.forge.duplicate_request", "duplicate forge request_id already processed")

	ErrBattlefieldNotFound        = New(CodeBattlefieldNotFound, "err.battlefield.not_found", "battlefield instance not found")
	ErrBattlefieldFull            = New(CodeBattlefieldFull, "err.battlefield.full", "battlefield capacity reached")
	ErrBattlefieldAlreadyFinished = New(CodeBattlefieldAlreadyFinished, "err.battlefield.finished", "battlefield match has already finished")
	ErrBattlefieldNotInMatch      = New(CodeBattlefieldNotInMatch, "err.battlefield.not_in_match", "character is not inside a battlefield")
	ErrBattlefieldInvalidFaction  = New(CodeBattlefieldInvalidFaction, "err.battlefield.invalid_faction", "invalid battlefield faction")
	ErrBattlefieldBlockedByGate   = New(CodeBattlefieldBlockedByGate, "err.battlefield.blocked", "movement blocked by chokepoint gate wall or enemy collision body")
	ErrBattlefieldUnavailable     = New(CodeBattlefieldUnavailable, "err.battlefield.unavailable", "battlefield service unavailable")
	ErrBattlefieldModeNotFound    = New(CodeBattlefieldModeNotFound, "err.battlefield.mode_not_found", "battlefield mode not found")
)
