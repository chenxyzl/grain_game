extends RefCounted
# 国风武侠客户端资产注册表（Plan B：VRoid/VRM + Mixamo 动捕 + 东方武器/战马/异兽）。
# 单一数据源维护模型路径、动画库路径、骨骼名候选集、心法/武器/技能映射及资源缓存。

# 角色/实体原型枚举
const ARCHETYPE_PLAYER := "player"
const ARCHETYPE_NPC_HUMANOID := "npc_humanoid"
const ARCHETYPE_NPC_WOLF := "npc_wolf"
const ARCHETYPE_NPC_BOSS := "npc_boss"

# 阵营常量（对齐服务端与 WorldView）
const FACTION_DAWN := 1
const FACTION_EMBER := 2
const FACTION_HOSTILE := 3

# 怪物 ID 区间（对齐 table/怪物.xlsx）
const MONSTER_WOLF_IDS := [5, 6, 11, 12]
const MONSTER_BOSS_MIN_ID := 100

# 武器形态常量（对齐 table/心法.xlsx 与 table/物品.xlsx）
const WEAPON_KIND_NONE := "none"
const WEAPON_KIND_SWORD := "sword"
const WEAPON_KIND_GREATSWORD := "greatsword"
const WEAPON_KIND_SPEAR := "spear"
const WEAPON_KIND_STAFF := "staff"

const WEAPON_MODEL_IRON_SWORD := 2
const WEAPON_MODEL_GREATSWORD := 5

# 心法 ID -> 武器形态映射
const MARTIAL_WEAPON_KINDS := {
	"ma_wuming_sword": WEAPON_KIND_SWORD,
	"ma_jiujian_sword": WEAPON_KIND_GREATSWORD,
	"ma_zhenyue_spear": WEAPON_KIND_SPEAR,
	"ma_hanshuang_staff": WEAPON_KIND_STAFF,
}

# 规范动画剪辑名（独立于具体导出源，自动匹配 Mixamo / VRM / UAL 别名）
const CLIP_IDLE := "idle"
const CLIP_RUN := "run"
const CLIP_SLASH := "slash"
const CLIP_HEAVY_SLASH := "heavy_slash"
const CLIP_THRUST := "thrust"
const CLIP_CAST_LOOP := "cast_loop"
const CLIP_CAST_RELEASE := "cast_release"
const CLIP_WARCRY := "warcry"
const CLIP_PARRY := "parry"
const CLIP_PARRY_CLANG := "parry_clang"
const CLIP_DODGE := "dodge"
const CLIP_KI_PULSE := "ki_pulse"
const CLIP_HIT_REACT := "hit_react"
const CLIP_KNOCKDOWN := "knockdown"
const CLIP_TECH_ROLL := "tech_roll"
const CLIP_DEATH := "death"
const CLIP_SWITCH_WEAPON := "switch_weapon"
const CLIP_RIDE_IDLE := "ride_idle"
const CLIP_RIDE_GALLOP := "ride_gallop"

# 坐骑动作规范名
const MOUNT_CLIP_IDLE := "idle"
const MOUNT_CLIP_GALLOP := "gallop"

# 需要循环播放的动画集合
const LOOPING_CLIPS := {
	CLIP_IDLE: true,
	CLIP_RUN: true,
	CLIP_CAST_LOOP: true,
	CLIP_PARRY: true,
	CLIP_KNOCKDOWN: true,
	CLIP_RIDE_IDLE: true,
	CLIP_RIDE_GALLOP: true,
}

# 技能 ID（对齐 table/技能.xlsx）-> 规范动画剪辑
const SKILL_ANIM_MAP := {
	1: CLIP_SLASH,
	2: CLIP_WARCRY,
	3: CLIP_KI_PULSE,
	4: CLIP_CAST_RELEASE,
	1010002: CLIP_PARRY,
	1010101: CLIP_HEAVY_SLASH,
	1020102: CLIP_CAST_RELEASE,
	1030101: CLIP_THRUST,
}

# 共享动画库名称与候选路径（用户按 docs/client-wuxia-assets.md 导入后自动生效）
const HUMANOID_ANIM_LIB_NAME := "wuxia"
const HUMANOID_ANIM_LIB_CANDIDATES := [
	"res://assets/animations/wuxia_humanoid.res",
	"res://assets/animations/wuxia_humanoid.tres",
]

# 角色模型候选路径（优先 .tscn，其次 .vrm / .glb）
const CHARACTER_ASSET_PATHS := {
	"player_dawn": [
		"res://assets/characters/hero_dawn.tscn",
		"res://assets/characters/hero_dawn.vrm",
		"res://assets/characters/hero_dawn.glb",
	],
	"player_ember": [
		"res://assets/characters/hero_ember.tscn",
		"res://assets/characters/hero_ember.vrm",
		"res://assets/characters/hero_ember.glb",
	],
	"npc_humanoid": [
		"res://assets/characters/npc_raider.tscn",
		"res://assets/characters/npc_raider.vrm",
		"res://assets/characters/npc_raider.glb",
	],
	"npc_wolf": [
		"res://assets/characters/npc_wolf.tscn",
		"res://assets/characters/npc_wolf.glb",
	],
	"npc_boss": [
		"res://assets/characters/boss_colossus.tscn",
		"res://assets/characters/boss_colossus.vrm",
		"res://assets/characters/boss_colossus.glb",
	],
}

# 外部模型朝向修正（Godot 前向为 -Z；若导入的 VRM/GLB 默认面朝 +Z，可将对应项改为 180.0）
const CHARACTER_MODEL_YAW_DEG := {
	"player_dawn": 0.0,
	"player_ember": 0.0,
	"npc_humanoid": 0.0,
	"npc_wolf": 0.0,
	"npc_boss": 0.0,
}

# 外部坐骑朝向修正
const MOUNT_MODEL_YAW_DEG := {
	1: 0.0,
}

# 武器模型候选路径与挂点微调（右手持握 / 后背入鞘）
const WEAPON_ASSET_PATHS := {
	WEAPON_KIND_SWORD: [
		"res://assets/weapons/jian_iron.tscn",
		"res://assets/weapons/jian_iron.glb",
	],
	WEAPON_KIND_GREATSWORD: [
		"res://assets/weapons/jian_frontier.tscn",
		"res://assets/weapons/jian_frontier.glb",
	],
	WEAPON_KIND_SPEAR: [
		"res://assets/weapons/spear_zhenyue.tscn",
		"res://assets/weapons/spear_zhenyue.glb",
	],
	WEAPON_KIND_STAFF: [
		"res://assets/weapons/staff_hanshuang.tscn",
		"res://assets/weapons/staff_hanshuang.glb",
	],
}

# 坐骑模型候选路径（按 mount_id 索引）
const MOUNT_ASSET_PATHS := {
	1: [
		"res://assets/mounts/horse_frontier.tscn",
		"res://assets/mounts/horse_frontier.glb",
	],
}

# Godot SkeletonProfileHumanoid / VRM / Mixamo 通用骨骼名候选集
const RIGHT_HAND_BONES := [
	"RightHand",
	"J_Bip_R_Hand",
	"mixamorig:RightHand",
	"mixamorig_RightHand",
	"Hand.R",
	"Right_Hand",
	"hand_r",
]

const BACK_SHEATH_BONES := [
	"UpperChest",
	"Chest",
	"Spine",
	"J_Bip_C_UpperChest",
	"J_Bip_C_Chest",
	"mixamorig:Spine2",
	"mixamorig_Spine2",
	"spine_03",
]

const SADDLE_BONES := [
	"Saddle",
	"Spine",
	"Spine1",
	"Spine2",
	"Torso",
	"Back",
]

# 动画剪辑模糊别名表（兼容 Mixamo 原生导出名与规范短名）
const CLIP_ALIASES := {
	CLIP_IDLE: ["idle", "sword_idle", "great_sword_idle", "standing_idle", "breathing_idle"],
	CLIP_RUN: ["run", "sword_run", "fast_run", "sprint", "jog", "walk"],
	CLIP_SLASH: ["slash", "sword_slash", "sword_and_shield_slash", "attack_light", "attack1", "combo1"],
	CLIP_HEAVY_SLASH: ["heavy_slash", "great_sword_slash", "heavy_attack", "overhead_slash", "charge_attack"],
	CLIP_THRUST: ["thrust", "spear_thrust", "stab", "lunge", "pierce"],
	CLIP_CAST_LOOP: ["cast_loop", "magic_channel", "spell_channel", "standing_1h_magic_attack", "channel"],
	CLIP_CAST_RELEASE: ["cast_release", "spell_cast", "fireball", "magic_attack", "cast"],
	CLIP_WARCRY: ["warcry", "battlecry", "roar", "taunt", "buff", "power_up"],
	CLIP_PARRY: ["parry", "block", "sword_block", "guard", "defend"],
	CLIP_PARRY_CLANG: ["parry_clang", "block_impact", "parry_hit", "counter"],
	CLIP_DODGE: ["dodge", "roll", "dodge_roll", "evade", "dash", "step_back"],
	CLIP_KI_PULSE: ["ki_pulse", "sheathe_pulse", "meditate", "focus", "recover"],
	CLIP_HIT_REACT: ["hit_react", "hit", "impact", "damage", "stagger"],
	CLIP_KNOCKDOWN: ["knockdown", "knocked_down", "fall_flat", "falling", "airborne"],
	CLIP_TECH_ROLL: ["tech_roll", "kip_up", "get_up", "stand_up", "roll_up"],
	CLIP_DEATH: ["death", "die", "dying", "dead"],
	CLIP_SWITCH_WEAPON: ["switch_weapon", "draw_sword", "equip", "unsheathe", "withdraw"],
	CLIP_RIDE_IDLE: ["ride_idle", "horse_idle", "sitting_idle", "sit"],
	CLIP_RIDE_GALLOP: ["ride_gallop", "ride_run", "horse_ride", "riding"],
}

const MOUNT_CLIP_ALIASES := {
	MOUNT_CLIP_IDLE: ["idle", "horse_idle", "stand", "breathing"],
	MOUNT_CLIP_GALLOP: ["gallop", "run", "trot", "walk", "canter"],
}

static var _scene_cache := {}
static var _anim_lib_cache: AnimationLibrary = null
static var _anim_lib_probed := false

static func resolve_archetype(is_npc: bool, entity_id: int) -> String:
	if not is_npc:
		return ARCHETYPE_PLAYER
	if entity_id >= MONSTER_BOSS_MIN_ID:
		return ARCHETYPE_NPC_BOSS
	if entity_id in MONSTER_WOLF_IDS:
		return ARCHETYPE_NPC_WOLF
	return ARCHETYPE_NPC_HUMANOID

static func resolve_character_key(archetype: String, faction: int) -> String:
	if archetype == ARCHETYPE_PLAYER:
		return "player_ember" if faction == FACTION_EMBER else "player_dawn"
	return archetype

static func resolve_weapon_kind(weapon_model: int, martial_id := "") -> String:
	if not martial_id.is_empty() and MARTIAL_WEAPON_KINDS.has(martial_id):
		return str(MARTIAL_WEAPON_KINDS[martial_id])
	if weapon_model >= WEAPON_MODEL_GREATSWORD:
		return WEAPON_KIND_GREATSWORD
	if weapon_model == WEAPON_MODEL_IRON_SWORD:
		return WEAPON_KIND_SWORD
	return WEAPON_KIND_NONE

static func clip_for_skill(skill_id: int, weapon_kind := WEAPON_KIND_SWORD) -> String:
	if skill_id == 1 and weapon_kind == WEAPON_KIND_SPEAR:
		return CLIP_THRUST
	if SKILL_ANIM_MAP.has(skill_id):
		return str(SKILL_ANIM_MAP[skill_id])
	return CLIP_SLASH

static func _load_first_scene(cache_key: String, candidates: Array) -> PackedScene:
	if _scene_cache.has(cache_key):
		return _scene_cache[cache_key]
	var loaded: PackedScene = null
	for path_raw in candidates:
		var path := str(path_raw)
		if ResourceLoader.exists(path):
			var res := load(path)
			if res is PackedScene:
				loaded = res as PackedScene
				break
	_scene_cache[cache_key] = loaded
	return loaded

static func load_character_scene(archetype: String, faction: int) -> PackedScene:
	var key := resolve_character_key(archetype, faction)
	if not CHARACTER_ASSET_PATHS.has(key):
		return null
	return _load_first_scene("char:" + key, CHARACTER_ASSET_PATHS[key])

static func load_weapon_scene(weapon_kind: String) -> PackedScene:
	if not WEAPON_ASSET_PATHS.has(weapon_kind):
		return null
	return _load_first_scene("weapon:" + weapon_kind, WEAPON_ASSET_PATHS[weapon_kind])

static func load_mount_scene(mount_id: int) -> PackedScene:
	if not MOUNT_ASSET_PATHS.has(mount_id):
		return null
	return _load_first_scene("mount:" + str(mount_id), MOUNT_ASSET_PATHS[mount_id])

static func load_humanoid_anim_library() -> AnimationLibrary:
	if _anim_lib_probed:
		return _anim_lib_cache
	_anim_lib_probed = true
	for path_raw in HUMANOID_ANIM_LIB_CANDIDATES:
		var path := str(path_raw)
		if ResourceLoader.exists(path):
			var res := load(path)
			if res is AnimationLibrary:
				_anim_lib_cache = res as AnimationLibrary
				return _anim_lib_cache
	return null

static func find_bone_name(skeleton: Skeleton3D, candidates: Array) -> String:
	if skeleton == null:
		return ""
	for cand_raw in candidates:
		var cand := str(cand_raw)
		if skeleton.find_bone(cand) != -1:
			return cand
	# 退化为大小写不敏感子串匹配，兼容自定义骨骼前缀
	var count := skeleton.get_bone_count()
	for cand_raw in candidates:
		var needle := str(cand_raw).to_lower()
		for i in count:
			var bname := skeleton.get_bone_name(i)
			if bname.to_lower().ends_with(needle):
				return bname
	return ""

static func resolve_clip_name(anim_player: AnimationPlayer, canonical_clip: String, alias_table: Dictionary = CLIP_ALIASES) -> String:
	if anim_player == null:
		return ""
	var all_names := anim_player.get_animation_list()
	if all_names.is_empty():
		return ""
	var aliases: Array = alias_table.get(canonical_clip, [canonical_clip])
	# 1. 精确匹配（忽略库名前缀与大小写）
	for alias_raw in aliases:
		var target := str(alias_raw).to_lower()
		for full_name in all_names:
			var short_name := full_name.get_slice("/", full_name.get_slice_count("/") - 1).to_lower()
			if short_name == target:
				return full_name
	# 2. 子串匹配（兼容 Mixamo 导出带前缀/空格的名称）
	for alias_raw in aliases:
		var target := str(alias_raw).to_lower().replace("_", " ")
		var target_u := str(alias_raw).to_lower()
		for full_name in all_names:
			var norm := full_name.to_lower()
			if norm.contains(target_u) or norm.contains(target):
				return full_name
	return ""
