extends Node3D
# 实体 3D 表现、VRM/GLB 骨骼模型加载、AnimationTree 动作状态机、骨骼武器/坐骑挂点与程序化武侠兜底控制器。
# 支持：
# 1. 自动识别 res://assets/ 下的 .vrm / .glb / .tscn 模型与共享 Mixamo AnimationLibrary（wuxia_humanoid.res）；
# 2. 通过 BoneAttachment3D 将剑/大剑/枪/法杖绑定到右手骨骼或后背入鞘；
# 3. 无外部模型或无头测试环境下无缝回退为按职业/野狼/Boss 分型的国风程序化模型与程序化动作；
# 4. 完整响应 S04 顿帧（Hitstop 骨骼定格）、受控/霸体/潜行/弹反/击飞/死亡与百人同屏 Tier2Lite 动画降频。

const AssetCatalog = preload("res://asset_catalog.gd")
const WorldView = preload("res://world_view.gd")

const STATE_LOCO := "loco"
const STATE_RIDE := "ride"
const STATE_CAST := "cast"
const STATE_KNOCKDOWN := "knockdown"
const STATE_DEATH := "death"

const OVERLAY_NONE := ""
const OVERLAY_HIT := "hit"
const OVERLAY_UNSTOPPABLE := "unstoppable"
const OVERLAY_PARRY := "parry"

const RUN_SPEED_REF_MPS := 6.0
const MOUNT_SADDLE_HEIGHT_M := 0.78
const TIER2_ANIM_INTERVAL_SEC := 0.10
const HIT_FLASH_DURATION_SEC := 0.14
const PROC_ACTION_DEFAULT_SEC := 0.34

# 原子状态位掩码（与 main.gd / 服务端 combat/types.go 严格一致）
const DEF_PERFECT_PARRY := 1 << 3
const DEF_UNSTOPPABLE := 1 << 5
const DEF_STEALTH := 1 << 10

var archetype := AssetCatalog.ARCHETYPE_PLAYER
var entity_id := 0
var is_npc := false
var faction := AssetCatalog.FACTION_DAWN
var base_title := "YOU"
var weapon_model := 1
var martial_id := ""
var mount_id := 0
var hp := 1000
var max_hp := 1000

var visual_root: Node3D
var model_holder: Node3D
var weapon_slot: Node3D
var sheath_slot: Node3D
var mount_slot: Node3D
var name_label: Label3D
var ring_mesh: MeshInstance3D

# 真实骨骼/动画系统引用（存在外部模型时启用）
var uses_external_model := false
var skeleton: Skeleton3D = null
var anim_player: AnimationPlayer = null
var anim_tree: AnimationTree = null
var hand_attach: BoneAttachment3D = null
var back_attach: BoneAttachment3D = null
var mount_anim_player: AnimationPlayer = null
var mount_clip_idle := ""
var mount_clip_gallop := ""
var resolved_clips := {} # canonical -> full animation name

# 运行时状态（驱动 AnimationTree 或程序化兜底动作）
var _mesh_instances: Array[MeshInstance3D] = []
var _applied_overlay_kind := ""
var _applied_stealth := false
var _current_speed_mps := 0.0
var _is_casting := false
var _is_dead := false
var _is_knockdown := false
var _defense_mask := 0
var _hitstop_active := false
var _tier2_lite := false
var _tier2_accum := 0.0
var _hit_flash_timer := 0.0
var _proc_walk_phase := 0.0
var _proc_action_clip := ""
var _proc_action_timer := 0.0
var _proc_action_duration := PROC_ACTION_DEFAULT_SEC
var _current_tree_state := STATE_LOCO
var _last_world_pos := Vector3.ZERO
var _pos_inited := false

static func create(parent: Node3D, p_is_npc: bool, p_entity_id: int, p_faction: int, p_title: String):
	var rig = new()
	rig.is_npc = p_is_npc
	rig.entity_id = p_entity_id
	rig.faction = p_faction
	rig.base_title = p_title
	rig.archetype = AssetCatalog.resolve_archetype(p_is_npc, p_entity_id)
	parent.add_child(rig)
	rig._build_scaffold()
	rig._rebuild_character_model()
	return rig

func _build_scaffold():
	visual_root = Node3D.new()
	visual_root.name = "VisualRoot"
	add_child(visual_root)

	model_holder = Node3D.new()
	model_holder.name = "ModelHolder"
	visual_root.add_child(model_holder)

	weapon_slot = Node3D.new()
	weapon_slot.name = "WeaponSlot"
	weapon_slot.position = Vector3(0.42, 0.92, -0.18)
	visual_root.add_child(weapon_slot)

	sheath_slot = Node3D.new()
	sheath_slot.name = "SheathSlot"
	sheath_slot.position = Vector3(0.0, 1.02, 0.30)
	visual_root.add_child(sheath_slot)

	mount_slot = Node3D.new()
	mount_slot.name = "MountSlot"
	add_child(mount_slot)

	name_label = Label3D.new()
	name_label.name = "NameLabel"
	name_label.text = base_title
	name_label.position.y = 2.25
	name_label.font_size = 44
	name_label.outline_size = 12
	name_label.billboard = BaseMaterial3D.BILLBOARD_ENABLED
	add_child(name_label)

	var col := WorldView.faction_color(faction, is_npc)
	ring_mesh = WorldView.ring(self, 0.95 if archetype == AssetCatalog.ARCHETYPE_NPC_BOSS else 0.44, col)
	ring_mesh.name = "RingMesh"

func _rebuild_character_model():
	for ch in model_holder.get_children():
		ch.queue_free()
	if anim_tree != null and is_instance_valid(anim_tree):
		anim_tree.queue_free()
	anim_tree = null
	anim_player = null
	skeleton = null
	hand_attach = null
	back_attach = null
	resolved_clips.clear()
	_mesh_instances.clear()
	_applied_overlay_kind = ""
	_applied_stealth = false
	uses_external_model = false

	# 重置武器槽到默认父节点
	if weapon_slot.get_parent() != visual_root:
		weapon_slot.get_parent().remove_child(weapon_slot)
		visual_root.add_child(weapon_slot)
	weapon_slot.position = Vector3(0.42, 0.92, -0.18)
	weapon_slot.rotation = Vector3.ZERO

	if sheath_slot.get_parent() != visual_root:
		sheath_slot.get_parent().remove_child(sheath_slot)
		visual_root.add_child(sheath_slot)
	sheath_slot.position = Vector3(0.0, 1.02, 0.30)
	sheath_slot.rotation = Vector3.ZERO

	var scene := AssetCatalog.load_character_scene(archetype, faction)
	if scene != null:
		var inst := scene.instantiate()
		if inst is Node3D:
			var model_node := inst as Node3D
			var char_key := AssetCatalog.resolve_character_key(archetype, faction)
			model_node.rotation_degrees.y = float(AssetCatalog.CHARACTER_MODEL_YAW_DEG.get(char_key, 0.0))
			model_holder.add_child(model_node)
			uses_external_model = true
			_collect_mesh_instances(model_node, _mesh_instances)
			_wire_external_skeleton_and_animations(model_node)
			_rebuild_weapon_visual()
			return

	# 未放入外部 VRM/GLB 时，按原型构建国风武侠程序化模型（玩家/巡逻兵/野狼/巨型Boss 分型）
	var col := WorldView.faction_color(faction, is_npc)
	if archetype == AssetCatalog.ARCHETYPE_NPC_WOLF:
		WorldView.build_procedural_wolf(model_holder, col)
	elif archetype == AssetCatalog.ARCHETYPE_NPC_BOSS:
		WorldView.build_procedural_boss(model_holder, col)
	else:
		WorldView.build_procedural_wuxia_humanoid(model_holder, col)
	_collect_mesh_instances(model_holder, _mesh_instances)
	_rebuild_weapon_visual()

func _wire_external_skeleton_and_animations(model_root: Node3D):
	skeleton = _find_first_skeleton(model_root)
	anim_player = _find_first_anim_player(model_root)
	if anim_player == null:
		anim_player = AnimationPlayer.new()
		anim_player.name = "WuxiaAnimPlayer"
		model_root.add_child(anim_player)

	# 若存在共享 Mixamo/UAL 人形动画库，自动注入
	if archetype != AssetCatalog.ARCHETYPE_NPC_WOLF:
		var shared_lib := AssetCatalog.load_humanoid_anim_library()
		if shared_lib != null and not anim_player.has_animation_library(AssetCatalog.HUMANOID_ANIM_LIB_NAME):
			anim_player.add_animation_library(AssetCatalog.HUMANOID_ANIM_LIB_NAME, shared_lib)

	# 绑定右手持武与后背入鞘 BoneAttachment3D
	if skeleton != null and archetype != AssetCatalog.ARCHETYPE_NPC_WOLF:
		var rhand := AssetCatalog.find_bone_name(skeleton, AssetCatalog.RIGHT_HAND_BONES)
		if not rhand.is_empty():
			hand_attach = BoneAttachment3D.new()
			hand_attach.name = "RightHandWeaponAttach"
			hand_attach.bone_name = rhand
			skeleton.add_child(hand_attach)
			weapon_slot.get_parent().remove_child(weapon_slot)
			hand_attach.add_child(weapon_slot)
			weapon_slot.position = Vector3.ZERO
			weapon_slot.rotation = Vector3.ZERO
		var back_bone := AssetCatalog.find_bone_name(skeleton, AssetCatalog.BACK_SHEATH_BONES)
		if not back_bone.is_empty():
			back_attach = BoneAttachment3D.new()
			back_attach.name = "BackSheathAttach"
			back_attach.bone_name = back_bone
			skeleton.add_child(back_attach)
			sheath_slot.get_parent().remove_child(sheath_slot)
			back_attach.add_child(sheath_slot)
			sheath_slot.position = Vector3(0.0, 0.12, -0.18)
			sheath_slot.rotation_degrees = Vector3(0.0, 0.0, 28.0)

	# 解析可用动作剪辑并规范循环标记
	for canonical in AssetCatalog.CLIP_ALIASES.keys():
		var full_name := AssetCatalog.resolve_clip_name(anim_player, str(canonical))
		if not full_name.is_empty():
			resolved_clips[canonical] = full_name
			var anim_res := anim_player.get_animation(full_name)
			if anim_res != null and AssetCatalog.LOOPING_CLIPS.has(canonical):
				anim_res.loop_mode = Animation.LOOP_LINEAR

	_build_animation_tree()

func _build_animation_tree():
	if anim_player == null or not resolved_clips.has(AssetCatalog.CLIP_IDLE):
		return
	var idle_clip: String = str(resolved_clips[AssetCatalog.CLIP_IDLE])
	var run_clip: String = str(resolved_clips.get(AssetCatalog.CLIP_RUN, idle_clip))
	var ride_idle_clip: String = str(resolved_clips.get(AssetCatalog.CLIP_RIDE_IDLE, idle_clip))
	var ride_run_clip: String = str(resolved_clips.get(AssetCatalog.CLIP_RIDE_GALLOP, ride_idle_clip))
	var cast_clip: String = str(resolved_clips.get(AssetCatalog.CLIP_CAST_LOOP, idle_clip))
	var kd_clip: String = str(resolved_clips.get(AssetCatalog.CLIP_KNOCKDOWN, idle_clip))
	var death_clip: String = str(resolved_clips.get(AssetCatalog.CLIP_DEATH, kd_clip))

	var tree := AnimationTree.new()
	tree.name = "WuxiaAnimTree"
	var root := AnimationNodeBlendTree.new()

	# 1. 地面移动混合空间 (Idle 0.0 <-> Run 1.0)
	var loco := AnimationNodeBlendSpace1D.new()
	loco.min_space = 0.0
	loco.max_space = 1.0
	loco.blend_mode = AnimationNodeBlendSpace1D.BLEND_MODE_INTERPOLATED
	var n_idle := AnimationNodeAnimation.new()
	n_idle.animation = idle_clip
	var n_run := AnimationNodeAnimation.new()
	n_run.animation = run_clip
	loco.add_blend_point(n_idle, 0.0)
	loco.add_blend_point(n_run, 1.0)
	root.add_node("loco", loco)

	# 2. 骑乘混合空间 (RideIdle 0.0 <-> RideGallop 1.0)
	var ride := AnimationNodeBlendSpace1D.new()
	ride.min_space = 0.0
	ride.max_space = 1.0
	var n_ridle := AnimationNodeAnimation.new()
	n_ridle.animation = ride_idle_clip
	var n_rrun := AnimationNodeAnimation.new()
	n_rrun.animation = ride_run_clip
	ride.add_blend_point(n_ridle, 0.0)
	ride.add_blend_point(n_rrun, 1.0)
	root.add_node("ride", ride)

	# 3. 持续状态单剪辑节点
	var n_cast := AnimationNodeAnimation.new()
	n_cast.animation = cast_clip
	root.add_node("cast_anim", n_cast)

	var n_kd := AnimationNodeAnimation.new()
	n_kd.animation = kd_clip
	root.add_node("kd_anim", n_kd)

	var n_death := AnimationNodeAnimation.new()
	n_death.animation = death_clip
	root.add_node("death_anim", n_death)

	# 4. 持续姿态状态切换器
	var state_tr := AnimationNodeTransition.new()
	state_tr.xfade_time = 0.14
	state_tr.input_count = 5
	state_tr.set_input_name(0, STATE_LOCO)
	state_tr.set_input_name(1, STATE_RIDE)
	state_tr.set_input_name(2, STATE_CAST)
	state_tr.set_input_name(3, STATE_KNOCKDOWN)
	state_tr.set_input_name(4, STATE_DEATH)
	root.add_node("state", state_tr)

	# 5. 一次性动作叠加（斩击/弹反/闪避/残心/受击/受身/易武）
	var n_action := AnimationNodeAnimation.new()
	n_action.animation = str(resolved_clips.get(AssetCatalog.CLIP_SLASH, idle_clip))
	root.add_node("action_anim", n_action)

	var oneshot := AnimationNodeOneShot.new()
	oneshot.fadein_time = 0.07
	oneshot.fadeout_time = 0.14
	root.add_node("oneshot", oneshot)

	# 6. 全局速率控制（用于 HitstopMs 骨骼定格顿帧）
	var tscale := AnimationNodeTimeScale.new()
	root.add_node("timescale", tscale)

	root.connect_node("state", 0, "loco")
	root.connect_node("state", 1, "ride")
	root.connect_node("state", 2, "cast_anim")
	root.connect_node("state", 3, "kd_anim")
	root.connect_node("state", 4, "death_anim")
	root.connect_node("oneshot", 0, "state")
	root.connect_node("oneshot", 1, "action_anim")
	root.connect_node("timescale", 0, "oneshot")
	root.connect_node("output", 0, "timescale")

	tree.tree_root = root
	var tree_parent := anim_player.get_parent()
	if tree_parent != null:
		tree_parent.add_child(tree)
	else:
		model_holder.add_child(tree)
	tree.root_node = anim_player.root_node
	tree.anim_player = tree.get_path_to(anim_player)
	tree.active = true
	tree.set("parameters/state/transition_request", STATE_LOCO)
	tree.set("parameters/timescale/scale", 1.0)
	anim_tree = tree

func apply_state(p_faction: int, p_weapon_model: int, p_mount_id: int, p_hp: int, p_max_hp: int, p_title: String, p_martial_id := ""):
	var faction_changed := (faction != p_faction)
	var weapon_changed := (weapon_model != p_weapon_model) or (not p_martial_id.is_empty() and martial_id != p_martial_id)
	var mount_changed := (mount_id != p_mount_id)

	faction = p_faction
	weapon_model = p_weapon_model
	if not p_martial_id.is_empty():
		martial_id = p_martial_id
	mount_id = p_mount_id
	hp = p_hp
	max_hp = p_max_hp
	base_title = p_title

	var col := WorldView.faction_color(faction, is_npc)
	var rebuilt_model := false
	if faction_changed:
		if uses_external_model and archetype == AssetCatalog.ARCHETYPE_PLAYER:
			_rebuild_character_model()
			rebuilt_model = true
		else:
			var cloak_node := model_holder.get_node_or_null("CloakMesh") as MeshInstance3D
			if cloak_node != null and cloak_node.material_override is StandardMaterial3D:
				(cloak_node.material_override as StandardMaterial3D).albedo_color = col
		if ring_mesh != null and ring_mesh.material_override is StandardMaterial3D:
			(ring_mesh.material_override as StandardMaterial3D).albedo_color = col

	if weapon_changed and not rebuilt_model:
		_rebuild_weapon_visual()

	if mount_changed:
		_rebuild_mount_visual()

	if name_label != null:
		var base_y := 3.45 if archetype == AssetCatalog.ARCHETYPE_NPC_BOSS else (1.55 if archetype == AssetCatalog.ARCHETYPE_NPC_WOLF else 2.25)
		name_label.position.y = (base_y + MOUNT_SADDLE_HEIGHT_M) if mount_id > 0 else base_y
		name_label.modulate = col.lightened(0.45)
		var tag := WorldView.faction_tag(faction, is_npc)
		if max_hp > 0:
			name_label.text = "[%s] %s\n%d/%d" % [tag, base_title, hp, max_hp]
		else:
			name_label.text = "[%s] %s" % [tag, base_title]

func _rebuild_weapon_visual():
	if archetype == AssetCatalog.ARCHETYPE_NPC_WOLF:
		return
	for ch in weapon_slot.get_children():
		ch.queue_free()
	var kind := AssetCatalog.resolve_weapon_kind(weapon_model, martial_id)
	if kind == AssetCatalog.WEAPON_KIND_NONE:
		return
	var scene := AssetCatalog.load_weapon_scene(kind)
	if scene != null:
		var inst := scene.instantiate()
		if inst is Node3D:
			weapon_slot.add_child(inst)
			return
	WorldView.rebuild_weapon_mesh(weapon_slot, weapon_model, kind)

func _rebuild_mount_visual():
	for ch in mount_slot.get_children():
		ch.queue_free()
	mount_anim_player = null
	mount_clip_idle = ""
	mount_clip_gallop = ""
	if mount_id <= 0:
		visual_root.position.y = 0.0
		return
	visual_root.position.y = MOUNT_SADDLE_HEIGHT_M
	var scene := AssetCatalog.load_mount_scene(mount_id)
	if scene != null:
		var inst := scene.instantiate()
		if inst is Node3D:
			var mount_node := inst as Node3D
			mount_node.rotation_degrees.y = float(AssetCatalog.MOUNT_MODEL_YAW_DEG.get(mount_id, 0.0))
			mount_slot.add_child(mount_node)
			mount_anim_player = _find_first_anim_player(mount_node)
			if mount_anim_player != null:
				mount_clip_idle = AssetCatalog.resolve_clip_name(mount_anim_player, AssetCatalog.MOUNT_CLIP_IDLE, AssetCatalog.MOUNT_CLIP_ALIASES)
				mount_clip_gallop = AssetCatalog.resolve_clip_name(mount_anim_player, AssetCatalog.MOUNT_CLIP_GALLOP, AssetCatalog.MOUNT_CLIP_ALIASES)
				for mc in [mount_clip_idle, mount_clip_gallop]:
					if not mc.is_empty():
						var ma := mount_anim_player.get_animation(mc)
						if ma != null:
							ma.loop_mode = Animation.LOOP_LINEAR
				if not mount_clip_idle.is_empty():
					mount_anim_player.play(mount_clip_idle)
			return
	WorldView.rebuild_mount_mesh(mount_slot, mount_id)

func play_skill(skill_id: int):
	var kind := AssetCatalog.resolve_weapon_kind(weapon_model, martial_id)
	play_action(AssetCatalog.clip_for_skill(skill_id, kind))

func play_action(canonical_clip: String, duration_sec := PROC_ACTION_DEFAULT_SEC):
	_proc_action_clip = canonical_clip
	_proc_action_duration = maxf(0.15, duration_sec)
	_proc_action_timer = _proc_action_duration

	if anim_tree != null and resolved_clips.has(canonical_clip):
		var root := anim_tree.tree_root as AnimationNodeBlendTree
		if root != null:
			var act_node := root.get_node("action_anim") as AnimationNodeAnimation
			if act_node != null:
				act_node.animation = str(resolved_clips[canonical_clip])
				anim_tree.set("parameters/oneshot/request", AnimationNodeOneShot.ONE_SHOT_REQUEST_FIRE)
				return
	if anim_player != null and anim_tree == null and resolved_clips.has(canonical_clip):
		anim_player.play(str(resolved_clips[canonical_clip]), 0.08)

func trigger_hit_flash():
	_hit_flash_timer = HIT_FLASH_DURATION_SEC
	play_action(AssetCatalog.CLIP_HIT_REACT, 0.22)

func set_hitstop(active: bool):
	_hitstop_active = active
	if anim_tree != null:
		anim_tree.set("parameters/timescale/scale", 0.0 if active else 1.0)
	elif anim_player != null:
		anim_player.speed_scale = 0.0 if active else 1.0

func set_tier2_lite(enabled: bool):
	_tier2_lite = enabled

func set_combat_status(defense_mask: int, is_casting: bool, is_dead: bool, is_knockdown: bool):
	_defense_mask = defense_mask
	_is_casting = is_casting
	_is_dead = is_dead
	_is_knockdown = is_knockdown

func tick(dt: float):
	if not _pos_inited:
		_last_world_pos = position
		_pos_inited = true
	var delta_xz := Vector2(position.x - _last_world_pos.x, position.z - _last_world_pos.z)
	_last_world_pos = position
	var inst_speed := delta_xz.length() / maxf(dt, 0.001)
	_current_speed_mps = lerpf(_current_speed_mps, inst_speed, 1.0 - exp(-dt * 12.0))

	if _tier2_lite and anim_tree != null:
		_tier2_accum += dt
		if _tier2_accum < TIER2_ANIM_INTERVAL_SEC:
			return
		_tier2_accum = 0.0

	_update_hit_and_status_tint(dt)
	_update_mount_animation()

	if anim_tree != null:
		_tick_animation_tree()
	else:
		_tick_procedural_animation(dt)

func _tick_animation_tree():
	var desired_state := STATE_LOCO
	if _is_dead:
		desired_state = STATE_DEATH
	elif _is_knockdown:
		desired_state = STATE_KNOCKDOWN
	elif mount_id > 0:
		desired_state = STATE_RIDE
	elif _is_casting:
		desired_state = STATE_CAST

	if desired_state != _current_tree_state:
		_current_tree_state = desired_state
		anim_tree.set("parameters/state/transition_request", desired_state)

	var speed_ratio := clampf(_current_speed_mps / RUN_SPEED_REF_MPS, 0.0, 1.0)
	anim_tree.set("parameters/loco/blend_position", speed_ratio)
	anim_tree.set("parameters/ride/blend_position", speed_ratio)

	if _hitstop_active:
		visual_root.position.x = sin(float(Time.get_ticks_msec()) * 0.28) * 0.045
	else:
		visual_root.position.x = 0.0

func _tick_procedural_animation(dt: float):
	var base_y := MOUNT_SADDLE_HEIGHT_M if mount_id > 0 else 0.0
	if _hitstop_active:
		visual_root.position.x = sin(float(Time.get_ticks_msec()) * 0.28) * 0.06
		return
	visual_root.position.x = 0.0

	if _is_dead:
		visual_root.rotation.x = lerpf(visual_root.rotation.x, -PI * 0.48, 1.0 - exp(-dt * 12.0))
		visual_root.position.y = lerpf(visual_root.position.y, 0.25, 1.0 - exp(-dt * 12.0))
		return

	if _is_knockdown:
		visual_root.rotation.x = lerpf(visual_root.rotation.x, -0.85, 1.0 - exp(-dt * 14.0))
		visual_root.position.y = base_y
		return

	# 步频呼吸与奔跑起伏
	var speed_ratio := clampf(_current_speed_mps / RUN_SPEED_REF_MPS, 0.0, 1.0)
	_proc_walk_phase += dt * (4.0 + speed_ratio * 9.5)
	var bob := sin(_proc_walk_phase) * (0.015 + speed_ratio * 0.065)
	visual_root.position.y = base_y + bob
	var target_pitch := speed_ratio * 0.09
	var target_yaw := 0.0

	# 动作挥砍/闪避/弹反/受击程序化姿态
	if _proc_action_timer > 0.0:
		_proc_action_timer = maxf(0.0, _proc_action_timer - dt)
		var p := 1.0 - (_proc_action_timer / maxf(0.01, _proc_action_duration))
		var wave := sin(p * PI)
		if _proc_action_clip == AssetCatalog.CLIP_SLASH or _proc_action_clip == AssetCatalog.CLIP_HEAVY_SLASH:
			target_yaw = lerpf(-0.45, 0.55, p)
			target_pitch += wave * 0.18
			weapon_slot.rotation_degrees = Vector3(-24.0 - wave * 62.0, wave * 42.0, -12.0 - wave * 35.0)
		elif _proc_action_clip == AssetCatalog.CLIP_THRUST:
			target_pitch += wave * 0.22
			weapon_slot.position.z = -0.18 - wave * 0.55
		elif _proc_action_clip == AssetCatalog.CLIP_DODGE or _proc_action_clip == AssetCatalog.CLIP_TECH_ROLL:
			target_pitch = wave * 0.55
		elif _proc_action_clip == AssetCatalog.CLIP_PARRY or _proc_action_clip == AssetCatalog.CLIP_PARRY_CLANG:
			weapon_slot.rotation_degrees = Vector3(12.0, -48.0, 46.0)
		elif _proc_action_clip == AssetCatalog.CLIP_HIT_REACT:
			target_pitch = -wave * 0.28
		elif _proc_action_clip == AssetCatalog.CLIP_SWITCH_WEAPON:
			target_yaw = wave * 0.65
			weapon_slot.rotation_degrees = Vector3(-40.0 + wave * 80.0, 0.0, -15.0)
	else:
		weapon_slot.position.z = lerpf(weapon_slot.position.z, -0.18, 1.0 - exp(-dt * 16.0))
		if (_defense_mask & DEF_PERFECT_PARRY) != 0:
			weapon_slot.rotation_degrees = weapon_slot.rotation_degrees.lerp(Vector3(12.0, -48.0, 46.0), 1.0 - exp(-dt * 18.0))
		else:
			weapon_slot.rotation_degrees = weapon_slot.rotation_degrees.lerp(Vector3(-24.0, 0.0, -12.0), 1.0 - exp(-dt * 14.0))

	visual_root.rotation.x = lerpf(visual_root.rotation.x, target_pitch, 1.0 - exp(-dt * 16.0))
	visual_root.rotation.y = lerpf(visual_root.rotation.y, target_yaw, 1.0 - exp(-dt * 16.0))

func _update_mount_animation():
	if mount_id <= 0 or mount_anim_player == null:
		return
	var moving := _current_speed_mps > 0.6
	var want := mount_clip_gallop if (moving and not mount_clip_gallop.is_empty()) else mount_clip_idle
	if not want.is_empty() and mount_anim_player.current_animation != want:
		mount_anim_player.play(want, 0.14)

static var _overlay_mats := {}

static func _get_overlay_material(kind: String) -> StandardMaterial3D:
	if _overlay_mats.has(kind):
		return _overlay_mats[kind]
	var mat := StandardMaterial3D.new()
	mat.shading_mode = BaseMaterial3D.SHADING_MODE_UNSHADED
	mat.transparency = BaseMaterial3D.TRANSPARENCY_ALPHA
	if kind == OVERLAY_HIT:
		mat.albedo_color = Color(1.0, 1.0, 1.0, 0.55)
	elif kind == OVERLAY_UNSTOPPABLE:
		mat.albedo_color = Color(0.96, 0.62, 0.04, 0.28)
	elif kind == OVERLAY_PARRY:
		mat.albedo_color = Color(0.99, 0.94, 0.54, 0.26)
	_overlay_mats[kind] = mat
	return mat

func _update_hit_and_status_tint(dt: float):
	if _hit_flash_timer > 0.0:
		_hit_flash_timer = maxf(0.0, _hit_flash_timer - dt)
	var desired_overlay := OVERLAY_NONE
	if _hit_flash_timer > 0.0:
		desired_overlay = OVERLAY_HIT
	elif (_defense_mask & DEF_UNSTOPPABLE) != 0:
		desired_overlay = OVERLAY_UNSTOPPABLE
	elif (_defense_mask & DEF_PERFECT_PARRY) != 0:
		desired_overlay = OVERLAY_PARRY
	var desired_stealth := (_defense_mask & DEF_STEALTH) != 0

	if desired_overlay != _applied_overlay_kind:
		_applied_overlay_kind = desired_overlay
		var mat: StandardMaterial3D = _get_overlay_material(desired_overlay) if not desired_overlay.is_empty() else null
		for mi in _mesh_instances:
			if is_instance_valid(mi):
				mi.material_overlay = mat

	if desired_stealth != _applied_stealth:
		_applied_stealth = desired_stealth
		var tr_val := 0.62 if desired_stealth else 0.0
		for mi in _mesh_instances:
			if is_instance_valid(mi):
				mi.transparency = tr_val

func _collect_mesh_instances(node: Node, out: Array[MeshInstance3D]):
	if node is MeshInstance3D:
		out.append(node as MeshInstance3D)
	for ch in node.get_children():
		_collect_mesh_instances(ch, out)

func _find_first_skeleton(node: Node) -> Skeleton3D:
	if node is Skeleton3D:
		return node as Skeleton3D
	for ch in node.get_children():
		var found := _find_first_skeleton(ch)
		if found != null:
			return found
	return null

func _find_first_anim_player(node: Node) -> AnimationPlayer:
	if node is AnimationPlayer:
		return node as AnimationPlayer
	for ch in node.get_children():
		var found := _find_first_anim_player(ch)
		if found != null:
			return found
	return null
