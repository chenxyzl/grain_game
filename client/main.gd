extends Node3D
const Wire = preload("res://wire.gd")
const Network = preload("res://network.gd")
const WorldView = preload("res://world_view.gd")
const AuthPanel = preload("res://ui/auth_panel.gd")
const BagPanel = preload("res://ui/bag_panel.gd")
const MailPanel = preload("res://ui/mail_panel.gd")
const CityPanel = preload("res://ui/city_panel.gd")
const SectPanel = preload("res://ui/sect_panel.gd")
const RaidPanel = preload("res://ui/raid_panel.gd")
const ForgePanel = preload("res://ui/forge_panel.gd")
const BattlefieldPanel = preload("res://ui/battlefield_panel.gd")
const OverlayPanels = preload("res://ui/overlay_panels.gd")

var net := Network.new()
var wire := Wire.new()
var hero: Node3D
var camera := Camera3D.new()
var yaw := 0.0
var pitch := 0.62
var zoom := 10.0
var goal := Vector3.ZERO
var others := {}
var state := {}
var hud := Label.new()
var timer := 0.0
var smoke := false
var peer_check := false
var player_seen := false
var seen_npc := false
var crossed := false
var gates := {}
var rings := Node3D.new()
var edge := Node3D.new()
var minimap := preload("res://map.gd").new()
var last_bound := 0
var preview := false

var hero_name := "YOU"
var hero_faction := 1
var hero_weapon_model := 1
var hero_mount_id := 0
var hero_speed_cm := 600
var migration_log: Array[String] = []
var prev_epoch := 0
var prev_region := Vector2i(0, 0)
var prev_node := 0
var combat_hp := 1000
var combat_max_hp := 1000
var hero_action_mask := 0
var hero_defense_mask := 0
var hero_stamina := 100
var hero_max_stamina := 100
var hero_poise := 100
var hero_max_poise := 100
var hero_buffs: Array = []
var hitstop_remaining_sec := 0.0
var buffered_action := {} # 200ms 单槽动作预输入缓冲 {"kind": "skill"|"action", "id": int, "expires_ms": int}
var forced_motion_state := {} # 被动强制运动快进插值状态（击飞/击落/击退）
var dash_predict_timer := 0.0
var dash_predict_vel := Vector3.ZERO
var crowd_vfx_this_frame := 0

var stamina_bar_fill: ColorRect
var poise_bar_fill: ColorRect
var resource_label: Label
var target_poise_fill: ColorRect
var combat_target := "None"
var combat_dead := false
var selected_target_key := ""
var target_ring: MeshInstance3D
var target_panel: ColorRect
var target_name_label: Label
var target_hp_bg: ColorRect
var target_hp_fill: ColorRect
var target_hp_label: Label
var skill_panel: ColorRect
var skill_btns := {}
var active_skill_slots: Array = [] # 心法驱动的 4 槽位技能元数据（由 SectPanel 动态切换）
var skill_cd_until := {}
var cast_bar_panel: ColorRect
var cast_bar_fill: ColorRect
var cast_bar_label: Label
var buff_strip_label: Label
var active_cast_skill := 0
var active_cast_cd_ms := 6000
var active_cast_label := ""
var active_cast_target_id := 0
var active_cast_target_npc := false
var active_cast_start_ms := 0
var active_cast_duration_ms := 0
var battlecry_buff_until_ms := 0
var death_panel: ColorRect

var vfx_items: Array = []
var safe_barrier_mats: Array[StandardMaterial3D] = []
var prev_in_safe_zone := -1
var build_mode := false
var ghost_mesh: MeshInstance3D
var placed_structures: Array[Node3D] = []
var blueprint_cache: Array[Dictionary] = []
var red_dot_counts := {}
var last_notice := ""
var mounted := false

# 模块化 UI 控制器实例
var auth_ui: AuthPanel
var bag_ui: BagPanel
var mail_ui: MailPanel
var city_ui: CityPanel
var sect_ui: SectPanel
var raid_ui: RaidPanel
var forge_ui: ForgePanel
var bf_ui: BattlefieldPanel
var overlays: OverlayPanels

const REMOTE_INTERP_DELAY_MS := 140
const REMOTE_DESPAWN_GRACE_MS := 400
const REMOTE_SNAP_DISTANCE := 8.0
const HOTBAR_SLOT_1 := 1
const HOTBAR_SLOT_2 := 2
const HOTBAR_SLOT_3 := 3
const HOTBAR_SLOT_4 := 4
const SKILL_SLOT_RESPAWN := 5
const SKILL_SLOT_MOUNT := 6
const SKILL_SLOT_PARRY := 7
const SKILL_SLOT_DODGE := 8
const SKILL_SLOT_KIPULSE := 9
const SKILL_SLOT_SWITCH_WEAPON := 10
const WEAPON_SLOT_TOGGLE := 2
const BATTLECRY_BUFF_DURATION_MS := 8000
const INPUT_BUFFER_WINDOW_MS := 200
const AOI_HEADING_BUCKETS := 256.0
const CAST_BAR_INNER_WIDTH := 312.0
const RESOURCE_BAR_WIDTH := 280.0
const SMOKE_WEST_TARGET_M := -4.2

# 与服务端 apps/shared/combat/types.go 严格逐位对齐的原子状态掩码与动作枚举
const ACT_NO_MOVE := 1 << 0
const ACT_NO_TURN := 1 << 1
const ACT_NO_JUMP := 1 << 2
const ACT_NO_MOUNT := 1 << 3
const ACT_NO_BASIC_ATTACK := 1 << 4
const ACT_NO_CAST_ACTIVE := 1 << 5
const ACT_NO_CAST_MOVEMENT := 1 << 6
const ACT_NO_CAST_CLEANSE := 1 << 7

const DEF_INVULNERABLE := 1 << 1
const DEF_EVADE := 1 << 2
const DEF_PERFECT_PARRY := 1 << 3
const DEF_UNSTOPPABLE := 1 << 5
const DEF_STEALTH := 1 << 10
const DEF_NO_UNIT_COLLISION := 1 << 13
const DEF_HEAL_BLOCK := 1 << 15

const ACTION_INPUT_PARRY := 0
const ACTION_INPUT_BLOCK_START := 1
const ACTION_INPUT_BLOCK_END := 2
const ACTION_INPUT_DODGE := 3
const ACTION_INPUT_KI_PULSE := 4
const ACTION_INPUT_TECH_ROLL := 5
const ACTION_INPUT_CANCEL_CAST := 6

const COMBAT_EV_SKILL_HIT := 1
const COMBAT_EV_PARRY_CLANG := 2
const COMBAT_EV_POISE_BREAK := 3

const MOTION_KNOCKDOWN := 2
const MOTION_KNOCKBACK := 3
const MOTION_AIRBORNE := 4
const MOTION_DASH := 5
const MOTION_SLAM_DOWN := 6

# 百人同屏 GameplayCue 分级渲染预算
const CUE_TIER_HERO := 0
const CUE_TIER_PARTY := 1
const CUE_TIER_CROWD := 2
const MAX_ACTIVE_VFX := 48
const MAX_CROWD_VFX_PER_FRAME := 12

func _ready():
	preview = "--preview" in OS.get_cmdline_user_args()
	peer_check = "--peers" in OS.get_cmdline_user_args()
	smoke = "--smoke" in OS.get_cmdline_user_args()
	active_skill_slots = SectPanel.skills_for_martial(SectPanel.DEFAULT_MARTIAL_ID)

	WorldView.build_world(self, safe_barrier_mats)
	add_child(edge)
	hero = WorldView.figure(self, Color("2b6cb0"), "[守望] YOU")
	hero.add_child(rings)
	WorldView.ring(rings, 10, Color("8ee8dd"))
	var tr_shape := TorusMesh.new()
	tr_shape.inner_radius = 0.62
	tr_shape.outer_radius = 0.72
	target_ring = WorldView.mesh(self, tr_shape, Vector3.ZERO, Color("ffcf40"))
	var tr_mat := StandardMaterial3D.new()
	tr_mat.albedo_color = Color("ffd54f")
	tr_mat.emission_enabled = true
	tr_mat.emission = Color("ff9800")
	tr_mat.emission_energy_multiplier = 2.0
	target_ring.material_override = tr_mat
	target_ring.visible = false
	add_child(camera)
	camera.current = true

	var layer := CanvasLayer.new()
	add_child(layer)
	var panel := ColorRect.new()
	panel.color = Color(0.035, 0.09, 0.12, 0.88)
	panel.position = Vector2(20, 20)
	panel.size = Vector2(402, 180)
	layer.add_child(panel)
	hud.position = Vector2(36, 30)
	hud.add_theme_font_size_override("font_size", 17)
	hud.modulate = Color("eef8ed")
	layer.add_child(hud)
	var controls := Label.new()
	controls.position = Vector2(18, 692)
	controls.text = "WASD 移动 | Tab/左键 选目标 | 1-4 招式 | E弹反 Shift闪避 C残心 V受身 X易武 | K门派 P团本 N锻造 U战场 T主城 I背包 G坐骑 M邮件 Q任务"
	controls.add_theme_font_size_override("font_size", 13)
	controls.add_theme_constant_override("outline_size", 5)
	layer.add_child(controls)
	minimap.position = Vector2(1060, 20)
	layer.add_child(minimap)

	_build_combat_ui(layer)
	overlays = OverlayPanels.new(layer, net, func():
		_close_all_panels()
		if net.formal_mode and net.joined:
			net.leave_world()
	)
	mail_ui = MailPanel.new(layer, net)
	bag_ui = BagPanel.new(layer, net, func(msg: String): last_notice = msg)
	city_ui = CityPanel.new(layer, net)
	sect_ui = SectPanel.new(layer, net, func():
		if not combat_dead:
			net.switch_weapon(WEAPON_SLOT_TOGGLE, hero.rotation.y)
	)
	raid_ui = RaidPanel.new(layer, net)
	forge_ui = ForgePanel.new(layer, net)
	bf_ui = BattlefieldPanel.new(layer, net)
	auth_ui = AuthPanel.new(layer, net)

	net.moved.connect(on_move)
	net.area.connect(on_area)
	net.reset.connect(clear_others)
	net.auth_state_changed.connect(func(st: String, _msg: String): auth_ui.on_state_changed(st))
	net.servers_loaded.connect(func(srvs: Array): auth_ui.on_servers_loaded(srvs))
	net.characters_loaded.connect(func(chars: Array): auth_ui.on_characters_loaded(chars))
	net.entered_world.connect(_on_entered_world)
	net.auth_error.connect(func(msg: String): auth_ui.on_error(msg))
	net.mails_loaded.connect(func(d: Dictionary): mail_ui.on_mails_loaded(d))
	net.mail_detail_loaded.connect(func(d: Dictionary): mail_ui.on_detail_loaded(d))
	net.mail_badge_updated.connect(func(u: int, c: int): mail_ui.on_badge_updated(u, c))
	net.inventory_loaded.connect(_on_inventory_loaded)
	net.chat_received.connect(func(line: String): overlays.on_chat_received(line))
	net.skill_cast_result.connect(_on_skill_cast_result)
	net.combat_action_result.connect(_on_combat_action_result)
	net.combat_event_pushed.connect(_on_combat_event_pushed)
	net.respawned.connect(_on_respawned)
	net.quests_loaded.connect(func(qs: Array): overlays.on_quests_loaded(qs))
	net.mount_changed.connect(_on_mount_changed)
	net.cities_loaded.connect(func(d: Dictionary): city_ui.on_cities_loaded(d))
	net.city_teleported.connect(_on_city_teleported)
	net.red_dots_updated.connect(_on_red_dots_updated)
	net.sect_profile_loaded.connect(_on_sect_profile_loaded)
	net.weapon_switched.connect(_on_weapon_switched)
	net.raids_loaded.connect(func(rs: Array): raid_ui.on_raids_loaded(rs))
	net.raid_state_updated.connect(func(st: Dictionary): raid_ui.on_state_updated(st))
	net.raid_progress_loaded.connect(func(pg: Dictionary): raid_ui.on_progress_loaded(pg))
	net.forge_recipes_loaded.connect(func(d: Dictionary): forge_ui.on_recipes_loaded(d))
	net.forge_result_received.connect(func(m: String): forge_ui.on_forge_result(m))
	net.inventory_loaded.connect(func(d: Dictionary): forge_ui.on_inventory_updated(d))
	net.battlefields_loaded.connect(func(ms: Array): bf_ui.on_modes_loaded(ms))
	net.battlefield_state_updated.connect(func(st: Dictionary): bf_ui.on_state_updated(st))
	net.gameplay_notice.connect(_on_gameplay_notice)
	add_child(net)

func _on_gameplay_notice(msg: String):
	last_notice = msg
	if hero != null and (msg.contains("无法攻击") or msg.contains("安全区") or msg.contains("距离") or msg.contains("冷却") or msg.contains("阵亡") or msg.contains("骑乘") or msg.contains("code 409") or msg.contains("code 117")):
		_spawn_floating_text(hero.position + Vector3(0, 0.3, 0), msg.split(" (code")[0], Color("fde047"))

func _on_inventory_loaded(data: Dictionary):
	bag_ui.on_loaded(data)
	var max_hp_v: int = int(data.get("max_hp", 1000))
	var spd_v: int = int(data.get("speed_cm", 600))
	var wm_v: int = int(data.get("weapon_model", 1))
	if max_hp_v > 0:
		combat_max_hp = max_hp_v
		combat_hp = mini(combat_hp, combat_max_hp)
	if spd_v > 0:
		hero_speed_cm = spd_v
	hero_weapon_model = wm_v
	WorldView.apply_entity_visuals(hero, hero_faction, false, hero_weapon_model, hero_mount_id, combat_hp, combat_max_hp, hero_name)

func _build_combat_ui(layer: CanvasLayer):
	target_panel = ColorRect.new()
	target_panel.color = Color(0.05, 0.06, 0.09, 0.88)
	target_panel.position = Vector2(460, 18)
	target_panel.size = Vector2(360, 74)
	target_panel.visible = false
	layer.add_child(target_panel)
	target_name_label = Label.new()
	target_name_label.position = Vector2(12, 6)
	target_name_label.add_theme_font_size_override("font_size", 15)
	target_name_label.modulate = Color("fff3d1")
	target_panel.add_child(target_name_label)
	target_hp_bg = ColorRect.new()
	target_hp_bg.color = Color(0.22, 0.08, 0.08, 0.95)
	target_hp_bg.position = Vector2(12, 32)
	target_hp_bg.size = Vector2(336, 20)
	target_panel.add_child(target_hp_bg)
	target_hp_fill = ColorRect.new()
	target_hp_fill.color = Color("d93838")
	target_hp_fill.position = Vector2(12, 32)
	target_hp_fill.size = Vector2(336, 20)
	target_panel.add_child(target_hp_fill)
	target_hp_label = Label.new()
	target_hp_label.position = Vector2(120, 32)
	target_hp_label.add_theme_font_size_override("font_size", 13)
	target_hp_label.modulate = Color("ffffff")
	target_panel.add_child(target_hp_label)
	var t_poise_bg := ColorRect.new()
	t_poise_bg.color = Color(0.16, 0.14, 0.06, 0.95)
	t_poise_bg.position = Vector2(12, 56)
	t_poise_bg.size = Vector2(336, 8)
	target_panel.add_child(t_poise_bg)
	target_poise_fill = ColorRect.new()
	target_poise_fill.color = Color("facc15")
	target_poise_fill.position = Vector2(12, 56)
	target_poise_fill.size = Vector2(336, 8)
	target_panel.add_child(target_poise_fill)

	var res_panel := ColorRect.new()
	res_panel.color = Color(0.03, 0.06, 0.10, 0.84)
	res_panel.position = Vector2(405, 538)
	res_panel.size = Vector2(600, 24)
	layer.add_child(res_panel)
	var stam_bg := ColorRect.new()
	stam_bg.color = Color(0.08, 0.18, 0.12, 0.95)
	stam_bg.position = Vector2(10, 6)
	stam_bg.size = Vector2(RESOURCE_BAR_WIDTH, 12)
	res_panel.add_child(stam_bg)
	stamina_bar_fill = ColorRect.new()
	stamina_bar_fill.color = Color("22c55e")
	stamina_bar_fill.position = Vector2(10, 6)
	stamina_bar_fill.size = Vector2(RESOURCE_BAR_WIDTH, 12)
	res_panel.add_child(stamina_bar_fill)
	var poise_bg := ColorRect.new()
	poise_bg.color = Color(0.20, 0.16, 0.06, 0.95)
	poise_bg.position = Vector2(310, 6)
	poise_bg.size = Vector2(RESOURCE_BAR_WIDTH, 12)
	res_panel.add_child(poise_bg)
	poise_bar_fill = ColorRect.new()
	poise_bar_fill.color = Color("eab308")
	poise_bar_fill.position = Vector2(310, 6)
	poise_bar_fill.size = Vector2(RESOURCE_BAR_WIDTH, 12)
	res_panel.add_child(poise_bar_fill)
	resource_label = Label.new()
	resource_label.position = Vector2(14, 4)
	resource_label.size = Vector2(572, 16)
	resource_label.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	resource_label.add_theme_font_size_override("font_size", 11)
	resource_label.modulate = Color("ffffff")
	res_panel.add_child(resource_label)

	buff_strip_label = Label.new()
	buff_strip_label.position = Vector2(405, 566)
	buff_strip_label.size = Vector2(600, 22)
	buff_strip_label.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	buff_strip_label.add_theme_font_size_override("font_size", 13)
	buff_strip_label.add_theme_constant_override("outline_size", 4)
	buff_strip_label.modulate = Color("fde68a")
	layer.add_child(buff_strip_label)

	cast_bar_panel = ColorRect.new()
	cast_bar_panel.color = Color(0.05, 0.06, 0.10, 0.90)
	cast_bar_panel.position = Vector2(540, 592)
	cast_bar_panel.size = Vector2(328, 26)
	cast_bar_panel.visible = false
	layer.add_child(cast_bar_panel)
	var cast_bg := ColorRect.new()
	cast_bg.color = Color(0.16, 0.12, 0.08, 0.95)
	cast_bg.position = Vector2(8, 4)
	cast_bg.size = Vector2(CAST_BAR_INNER_WIDTH, 18)
	cast_bar_panel.add_child(cast_bg)
	cast_bar_fill = ColorRect.new()
	cast_bar_fill.color = Color("f97316")
	cast_bar_fill.position = Vector2(8, 4)
	cast_bar_fill.size = Vector2(0, 18)
	cast_bar_panel.add_child(cast_bar_fill)
	cast_bar_label = Label.new()
	cast_bar_label.position = Vector2(12, 4)
	cast_bar_label.size = Vector2(CAST_BAR_INNER_WIDTH - 8.0, 18)
	cast_bar_label.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	cast_bar_label.add_theme_font_size_override("font_size", 12)
	cast_bar_label.modulate = Color("ffffff")
	cast_bar_panel.add_child(cast_bar_label)

	skill_panel = ColorRect.new()
	skill_panel.color = Color(0.03, 0.07, 0.11, 0.88)
	skill_panel.position = Vector2(405, 626)
	skill_panel.size = Vector2(600, 56)
	layer.add_child(skill_panel)
	var row := HBoxContainer.new()
	row.position = Vector2(8, 8)
	row.size = Vector2(584, 40)
	skill_panel.add_child(row)
	var specs := [
		[HOTBAR_SLOT_1, "[1] 斩击"],
		[HOTBAR_SLOT_2, "[2] 战吼"],
		[HOTBAR_SLOT_3, "[3] 自愈"],
		[HOTBAR_SLOT_4, "[4] 剑气解控"],
		[SKILL_SLOT_PARRY, "[E] 弹反"],
		[SKILL_SLOT_DODGE, "[Shift] 闪避"],
		[SKILL_SLOT_KIPULSE, "[C] 残心"],
		[SKILL_SLOT_SWITCH_WEAPON, "[X] 易武"],
		[SKILL_SLOT_RESPAWN, "[R] 复活"],
		[SKILL_SLOT_MOUNT, "[G] 坐骑"],
	]
	for sp in specs:
		var sid: int = int(sp[0])
		var btn := Button.new()
		btn.text = str(sp[1])
		btn.size_flags_horizontal = Control.SIZE_EXPAND_FILL
		btn.focus_mode = Control.FOCUS_NONE
		btn.pressed.connect(func(): _trigger_hotbar_action(sid))
		row.add_child(btn)
		skill_btns[sid] = btn

	death_panel = ColorRect.new()
	death_panel.color = Color(0.24, 0.04, 0.05, 0.90)
	death_panel.position = Vector2(470, 260)
	death_panel.size = Vector2(340, 120)
	death_panel.visible = false
	layer.add_child(death_panel)
	var dv := VBoxContainer.new()
	dv.position = Vector2(18, 16)
	dv.size = Vector2(304, 88)
	death_panel.add_child(dv)
	var dlbl := Label.new()
	dlbl.text = "你已阵亡 YOU HAVE FALLEN"
	dlbl.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	dlbl.add_theme_font_size_override("font_size", 18)
	dlbl.modulate = Color("ffd6d6")
	dv.add_child(dlbl)
	var dbtn := Button.new()
	dbtn.text = "回到安全区满血复活 [R]"
	dbtn.focus_mode = Control.FOCUS_NONE
	dbtn.pressed.connect(func(): net.respawn_self())
	dv.add_child(dbtn)

func _apply_martial_hotbar(martial_id: String):
	active_skill_slots = SectPanel.skills_for_martial(martial_id)

func _slot_meta(slot_idx: int) -> Dictionary:
	var i := slot_idx - 1
	if i >= 0 and i < active_skill_slots.size():
		return active_skill_slots[i]
	return {"id": slot_idx, "label": "[%d]" % slot_idx, "cd_ms": 1500, "windup_ms": 0, "self": false, "basic": slot_idx == 1}

func _on_mount_changed(mount_id: int, speed_cm: int):
	hero_mount_id = mount_id
	mounted = (mount_id > 0)
	if speed_cm > 0:
		hero_speed_cm = speed_cm
	WorldView.apply_entity_visuals(hero, hero_faction, false, hero_weapon_model, hero_mount_id, combat_hp, combat_max_hp, hero_name)

func _can_spawn_vfx(tier := CUE_TIER_HERO) -> bool:
	if tier == CUE_TIER_HERO:
		return vfx_items.size() < MAX_ACTIVE_VFX + 8
	if vfx_items.size() >= MAX_ACTIVE_VFX:
		return false
	if tier >= CUE_TIER_CROWD:
		if crowd_vfx_this_frame >= MAX_CROWD_VFX_PER_FRAME:
			return false
		crowd_vfx_this_frame += 1
	return true

func _spawn_floating_text(world_pos: Vector3, text: String, color: Color, tier := CUE_TIER_HERO):
	if not _can_spawn_vfx(tier):
		return
	var lbl := Label3D.new()
	lbl.text = text
	lbl.font_size = 54
	lbl.outline_size = 14
	lbl.modulate = color
	lbl.billboard = BaseMaterial3D.BILLBOARD_ENABLED
	lbl.position = world_pos + Vector3(0, 2.35, 0)
	add_child(lbl)
	vfx_items.append({"node": lbl, "kind": "text", "age": 0.0, "life": 0.95})

func _spawn_slash_vfx(origin: Vector3, yaw_angle: float, tier := CUE_TIER_HERO):
	if not _can_spawn_vfx(tier):
		return
	var arc := TorusMesh.new()
	arc.inner_radius = 0.85
	arc.outer_radius = 1.28
	var inst := WorldView.mesh(self, arc, origin + Vector3(0, 1.05, 0), Color("5eead4"))
	var mat := StandardMaterial3D.new()
	mat.albedo_color = Color("5eead4")
	mat.emission_enabled = true
	mat.emission = Color("ffd54f")
	mat.emission_energy_multiplier = 2.4
	mat.transparency = BaseMaterial3D.TRANSPARENCY_ALPHA
	inst.material_override = mat
	inst.rotation = Vector3(0.25, yaw_angle, 0.2)
	vfx_items.append({"node": inst, "kind": "slash", "age": 0.0, "life": 0.30, "base_yaw": yaw_angle})

func _spawn_ring_vfx(origin: Vector3, color: Color, max_scale: float, tier := CUE_TIER_HERO):
	if not _can_spawn_vfx(tier):
		return
	var sh := TorusMesh.new()
	sh.inner_radius = 0.45
	sh.outer_radius = 0.62
	var inst := WorldView.mesh(self, sh, origin + Vector3(0, 0.25, 0), color)
	var mat := StandardMaterial3D.new()
	mat.albedo_color = color
	mat.emission_enabled = true
	mat.emission = color
	mat.emission_energy_multiplier = 2.2
	mat.transparency = BaseMaterial3D.TRANSPARENCY_ALPHA
	inst.material_override = mat
	vfx_items.append({"node": inst, "kind": "ring", "age": 0.0, "life": 0.55, "max_scale": max_scale})

func _update_vfx(dt: float):
	var kept := []
	for item in vfx_items:
		var node: Node3D = item["node"]
		var age: float = float(item["age"]) + dt
		var life: float = float(item["life"])
		item["age"] = age
		if age >= life or not is_instance_valid(node):
			if is_instance_valid(node):
				node.queue_free()
			continue
		var frac: float = clampf(age / life, 0.0, 1.0)
		var kind: String = str(item["kind"])
		if kind == "text":
			node.position.y += dt * 1.45
			if node is Label3D:
				(node as Label3D).modulate.a = 1.0 - frac
		elif kind == "slash":
			var base_y: float = float(item.get("base_yaw", 0.0))
			node.rotation.y = base_y + (frac - 0.5) * 2.2
			var sc: float = 0.8 + frac * 0.75
			node.scale = Vector3(sc, sc, sc)
			if node is MeshInstance3D and (node as MeshInstance3D).material_override is StandardMaterial3D:
				((node as MeshInstance3D).material_override as StandardMaterial3D).albedo_color.a = 1.0 - frac
		elif kind == "ring":
			var ms: float = float(item.get("max_scale", 3.0))
			var sc: float = lerpf(0.6, ms, frac)
			node.scale = Vector3(sc, 1.0, sc)
			node.position.y += dt * 0.9
			if node is MeshInstance3D and (node as MeshInstance3D).material_override is StandardMaterial3D:
				((node as MeshInstance3D).material_override as StandardMaterial3D).albedo_color.a = 1.0 - frac
		kept.append(item)
	vfx_items = kept

func _select_target_key(key: String):
	selected_target_key = key
	if key.is_empty() or not others.has(key):
		combat_target = "None"
		if target_ring != null:
			target_ring.visible = false
		if target_panel != null:
			target_panel.visible = false
	else:
		combat_target = key

func _cycle_target():
	if others.is_empty():
		_select_target_key("")
		return
	var candidates := []
	for k in others:
		var e: Dictionary = others[k]
		var b: Node3D = e["body"]
		var d: float = hero.position.distance_to(b.position)
		var fac: int = int(e.get("faction", 1))
		var hostile_prio: int = 0 if (bool(e.get("npc", false)) or fac != hero_faction) else 1
		candidates.append({"key": k, "prio": hostile_prio, "dist": d})
	candidates.sort_custom(func(a: Dictionary, b: Dictionary) -> bool:
		if int(a["prio"]) != int(b["prio"]):
			return int(a["prio"]) < int(b["prio"])
		return float(a["dist"]) < float(b["dist"])
	)
	if candidates.is_empty():
		_select_target_key("")
		return
	var cur_idx := -1
	for i in candidates.size():
		if str(candidates[i]["key"]) == selected_target_key:
			cur_idx = i
			break
	_select_target_key(str(candidates[(cur_idx + 1) % candidates.size()]["key"]))

func _pick_target_at_screen(screen_pos: Vector2):
	var best_key := ""
	var best_px := 58.0
	for k in others:
		var b: Node3D = others[k]["body"]
		var world_pt: Vector3 = b.global_position + Vector3(0, 1.0, 0)
		if camera.is_position_behind(world_pt):
			continue
		var d: float = camera.unproject_position(world_pt).distance_to(screen_pos)
		if d < best_px:
			best_px = d
			best_key = k
	if not best_key.is_empty():
		_select_target_key(best_key)

func _cancel_active_cast(reason: String):
	if active_cast_skill == 0:
		return
	active_cast_skill = 0
	active_cast_duration_ms = 0
	if cast_bar_panel != null:
		cast_bar_panel.visible = false
	if not reason.is_empty() and hero != null:
		_spawn_floating_text(hero.position + Vector3(0, 0.35, 0), reason, Color("fca5a5"))

func _trigger_hotbar_action(slot: int):
	if not net.joined or not net.formal_mode:
		return
	var now_ms := Time.get_ticks_msec()
	if slot == SKILL_SLOT_RESPAWN:
		_cancel_active_cast("")
		net.respawn_self()
		return
	if slot == SKILL_SLOT_MOUNT:
		_cancel_active_cast("")
		mounted = not mounted
		net.toggle_mount(1 if mounted else 0)
		return
	if slot == SKILL_SLOT_PARRY:
		_trigger_combat_action(ACTION_INPUT_PARRY)
		return
	if slot == SKILL_SLOT_DODGE:
		_trigger_combat_action(ACTION_INPUT_DODGE)
		return
	if slot == SKILL_SLOT_KIPULSE:
		_trigger_combat_action(ACTION_INPUT_KI_PULSE)
		return
	if combat_dead:
		last_notice = "You are dead! Press [R] to Respawn."
		return
	if slot == SKILL_SLOT_SWITCH_WEAPON:
		net.switch_weapon(WEAPON_SLOT_TOGGLE, hero.rotation.y)
		return

	var meta := _slot_meta(slot)
	var skill_id: int = int(meta.get("id", slot))
	var is_basic: bool = bool(meta.get("basic", false))
	var is_self: bool = bool(meta.get("self", false))
	var cd_ms: int = int(meta.get("cd_ms", 1500))
	var windup_ms: int = int(meta.get("windup_ms", 0))

	if is_basic and (hero_action_mask & ACT_NO_BASIC_ATTACK) != 0:
		_on_gameplay_notice("受控/缴械状态，无法普攻")
		return
	if not is_basic and (hero_action_mask & ACT_NO_CAST_ACTIVE) != 0:
		_on_gameplay_notice("受控/沉默状态，无法释放技能")
		return
	if active_cast_skill != 0:
		buffered_action = {"kind": "skill", "id": slot, "expires_ms": now_ms + INPUT_BUFFER_WINDOW_MS}
		return
	if int(skill_cd_until.get(skill_id, 0)) > now_ms:
		return

	if is_self:
		skill_cd_until[skill_id] = now_ms + cd_ms
		if skill_id == 2:
			battlecry_buff_until_ms = now_ms + BATTLECRY_BUFF_DURATION_MS
			_spawn_ring_vfx(hero.position, Color("f6c343"), 3.6)
			_spawn_floating_text(hero.position, "战吼 ATK+40!", Color("ffd54f"))
		else:
			_spawn_ring_vfx(hero.position, Color("4ade80"), 2.8)
		net.cast_self_skill(skill_id, hero.rotation.y)
		return

	if int(state.get(12, 0)) != 0:
		_on_gameplay_notice("安全区禁止攻击，请走出安全区进入野外")
		return
	if mounted:
		_on_gameplay_notice("骑乘状态下无法攻击，请按 [G] 下马")
		return
	if selected_target_key.is_empty() or not others.has(selected_target_key):
		_cycle_target()
	if selected_target_key.is_empty() or not others.has(selected_target_key):
		last_notice = "No target nearby (walk closer or press Tab)"
		return
	var entry: Dictionary = others[selected_target_key]
	var tid: int = int(entry.get("id", 0))
	var is_npc: bool = bool(entry.get("npc", false))
	var face_dir: Vector3 = (entry["body"] as Node3D).position - hero.position
	if face_dir.length() > 0.05:
		hero.rotation.y = atan2(-face_dir.x, -face_dir.z)
	if windup_ms > 0:
		active_cast_skill = skill_id
		active_cast_cd_ms = cd_ms
		active_cast_label = str(meta.get("label", "吟唱技能"))
		active_cast_target_id = tid
		active_cast_target_npc = is_npc
		active_cast_start_ms = now_ms
		active_cast_duration_ms = windup_ms
		_spawn_ring_vfx(hero.position, Color("fb923c"), 2.2)
	else:
		_cancel_active_cast("")
		skill_cd_until[skill_id] = now_ms + cd_ms
		_spawn_slash_vfx(hero.position, hero.rotation.y)
		net.select_and_cast(tid, is_npc, skill_id, hero.rotation.y)

func _trigger_combat_action(action_type: int):
	if not net.joined or not net.formal_mode or combat_dead:
		return
	var now_ms := Time.get_ticks_msec()
	if active_cast_skill != 0 and action_type != ACTION_INPUT_CANCEL_CAST:
		buffered_action = {"kind": "action", "id": action_type, "expires_ms": now_ms + INPUT_BUFFER_WINDOW_MS}
		return
	if action_type == ACTION_INPUT_DODGE:
		if (hero_action_mask & (ACT_NO_MOVE | ACT_NO_CAST_MOVEMENT)) != 0:
			_on_gameplay_notice("定身/受控状态，无法闪避")
			return
		var fwd := Vector3(-sin(hero.rotation.y), 0.0, -cos(hero.rotation.y)).normalized()
		dash_predict_timer = 0.25
		dash_predict_vel = fwd * 10.0
		_spawn_ring_vfx(hero.position, Color("38bdf8"), 2.4)
	elif action_type == ACTION_INPUT_PARRY:
		_spawn_ring_vfx(hero.position, Color("fde047"), 2.2)
		_spawn_floating_text(hero.position, "卸势!", Color("fef08a"))
	elif action_type == ACTION_INPUT_KI_PULSE:
		_spawn_ring_vfx(hero.position, Color("67e8f9"), 3.2)
	elif action_type == ACTION_INPUT_TECH_ROLL:
		_spawn_ring_vfx(hero.position, Color("a78bfa"), 2.6)
		_spawn_floating_text(hero.position, "受身!", Color("c4b5fd"))
	net.send_combat_action(action_type, hero.rotation.y)

func _apply_hitstop(hitstop_ms: int):
	if hitstop_ms > 0:
		hitstop_remaining_sec = maxf(hitstop_remaining_sec, clampf(float(hitstop_ms) / 1000.0, 0.02, 0.14))

func _on_combat_action_result(res: Dictionary):
	hero_action_mask = int(res.get("action_mask", hero_action_mask))
	hero_defense_mask = int(res.get("defense_mask", hero_defense_mask))
	if int(res.get("max_stamina", 0)) > 0:
		hero_stamina = int(res.get("stamina", hero_stamina))
		hero_max_stamina = int(res.get("max_stamina", hero_max_stamina))
	if int(res.get("max_poise", 0)) > 0:
		hero_poise = int(res.get("poise", hero_poise))
		hero_max_poise = int(res.get("max_poise", hero_max_poise))

func _on_combat_event_pushed(push: Dictionary):
	var my_id: int = int(net.selected_character.get("id", 0))
	for ev in push.get("events", []):
		var kind: int = int(ev.get("kind", 0))
		var src_id: int = int(ev.get("source_id", 0))
		var tgt_id: int = int(ev.get("target_id", 0))
		var tgt_npc: bool = bool(ev.get("target_npc", false))
		var is_hero_tgt: bool = (not tgt_npc and tgt_id == my_id and my_id > 0)
		var is_hero_src: bool = (not bool(ev.get("source_npc", false)) and src_id == my_id and my_id > 0)
		var tier: int = CUE_TIER_HERO if (is_hero_tgt or is_hero_src) else CUE_TIER_CROWD
		if is_hero_tgt:
			hero_action_mask = int(ev.get("action_mask", hero_action_mask))
			hero_defense_mask = int(ev.get("defense_mask", hero_defense_mask))
			if int(ev.get("max_stamina", 0)) > 0:
				hero_stamina = int(ev.get("stamina", hero_stamina))
				hero_max_stamina = int(ev.get("max_stamina", hero_max_stamina))
			if int(ev.get("max_poise", 0)) > 0:
				hero_poise = int(ev.get("poise", hero_poise))
				hero_max_poise = int(ev.get("max_poise", hero_max_poise))
			if int(ev.get("max_hp", 0)) > 0:
				combat_hp = int(ev.get("hp", combat_hp))
				combat_max_hp = int(ev.get("max_hp", combat_max_hp))
			hero_buffs = ev.get("buffs", [])
			var motion: Dictionary = ev.get("motion", {})
			if not motion.is_empty():
				var mtype: int = int(motion.get("motion_type", 0))
				if mtype == MOTION_KNOCKBACK or mtype == MOTION_AIRBORNE or mtype == MOTION_SLAM_DOWN:
					var mx: float = float(motion.get("dest_x", 0)) / 100.0
					var mz: float = float(motion.get("dest_y", 0)) / 100.0
					var dest := Vector3(mx, WorldView.terrain_height(mx, mz), mz)
					forced_motion_state = {
						"type": mtype,
						"dest": dest,
						"vel_z": float(motion.get("vel_z", 0)) / 100.0,
						"elev": float(motion.get("dest_z", 0)) / 100.0,
						"rem_sec": maxf(0.15, float(motion.get("duration_ms", 350)) / 1000.0),
					}
					goal = dest
		else:
			var tkey := ("NPC " if tgt_npc else "P ") + str(tgt_id)
			if others.has(tkey):
				var oe: Dictionary = others[tkey]
				oe["action_mask"] = int(ev.get("action_mask", oe.get("action_mask", 0)))
				oe["defense_mask"] = int(ev.get("defense_mask", oe.get("defense_mask", 0)))
				if int(ev.get("max_poise", 0)) > 0:
					oe["poise"] = int(ev.get("poise", oe.get("poise", 100)))
					oe["max_poise"] = int(ev.get("max_poise", oe.get("max_poise", 100)))
				oe["broken"] = (kind == COMBAT_EV_POISE_BREAK) or (int(oe.get("poise", 1)) <= 0 and int(oe.get("max_poise", 0)) > 0)
				if kind == COMBAT_EV_POISE_BREAK:
					_spawn_floating_text((oe["body"] as Node3D).position + Vector3(0, 0.6, 0), "破防! 可处决", Color("facc15"), tier)
					_spawn_ring_vfx((oe["body"] as Node3D).position, Color("facc15"), 3.8, tier)
		if is_hero_src or is_hero_tgt:
			_apply_hitstop(int(ev.get("hitstop_ms", 0)))
		if kind == COMBAT_EV_PARRY_CLANG and hero != null:
			_spawn_ring_vfx(hero.position, Color("fef08a"), 2.8, tier)
			_spawn_floating_text(hero.position + Vector3(0, 0.4, 0), "叮! 卸势", Color("fde047"), tier)

func _on_skill_cast_result(res: Dictionary):
	var tid: int = int(res.get("target_id", 0))
	var t_npc: bool = bool(res.get("target_npc", false))
	var dmg: int = int(res.get("damage", 0))
	var healed: int = int(res.get("healed", 0))
	var thp: int = int(res.get("target_hp", 0))
	var tmax: int = int(res.get("target_max_hp", 0))
	var chp: int = int(res.get("caster_hp", combat_hp))
	var cmax: int = int(res.get("caster_max_hp", combat_max_hp))
	var counter: int = int(res.get("counter_damage", 0))
	hero_action_mask = int(res.get("action_mask", hero_action_mask))
	hero_defense_mask = int(res.get("defense_mask", hero_defense_mask))
	if int(res.get("max_stamina", 0)) > 0:
		hero_stamina = int(res.get("stamina", hero_stamina))
		hero_max_stamina = int(res.get("max_stamina", hero_max_stamina))
	if int(res.get("max_poise", 0)) > 0:
		hero_poise = int(res.get("poise", hero_poise))
		hero_max_poise = int(res.get("max_poise", hero_max_poise))
	_apply_hitstop(int(res.get("hitstop_ms", 0)))
	if cmax > 0:
		combat_max_hp = cmax
		combat_hp = chp
	combat_dead = bool(res.get("caster_dead", false))
	if death_panel != null:
		death_panel.visible = combat_dead
	WorldView.apply_entity_visuals(hero, hero_faction, false, hero_weapon_model, hero_mount_id, combat_hp, combat_max_hp, hero_name)
	var tkey := ("NPC " if t_npc else "P ") + str(tid)
	if others.has(tkey):
		var e: Dictionary = others[tkey]
		if tmax > 0:
			e["max_hp"] = tmax
			e["hp"] = thp
			e["local_hit_ms"] = Time.get_ticks_msec()
			WorldView.apply_entity_visuals(e["body"], int(e.get("faction", 3 if t_npc else 1)), t_npc, int(e.get("weapon_model", 1)), int(e.get("mount_id", 0)), thp, tmax, str(e.get("title", tkey)))
		if dmg > 0:
			var tpos: Vector3 = (e["body"] as Node3D).position
			_spawn_floating_text(tpos, "-%d" % dmg, Color("ff5c5c"))
			if bool(res.get("target_dead", false)):
				_spawn_floating_text(tpos + Vector3(0, 0.5, 0), "DEFEATED!", Color("ffe066"))
				if t_npc:
					if selected_target_key == tkey:
						_select_target_key("")
					e["leaving_at"] = Time.get_ticks_msec() - REMOTE_DESPAWN_GRACE_MS
	if healed > 0:
		_spawn_floating_text(hero.position, "+%d" % healed, Color("4ade80"))
	if counter > 0:
		_spawn_floating_text(hero.position + Vector3(0.35, 0.2, 0), "-%d" % counter, Color("ff9f43"))

func _on_respawned(res: Dictionary):
	combat_dead = false
	hero_action_mask = 0
	hero_defense_mask = 0
	hero_buffs.clear()
	buffered_action = {}
	forced_motion_state = {}
	hitstop_remaining_sec = 0.0
	dash_predict_timer = 0.0
	hero_stamina = hero_max_stamina
	hero_poise = hero_max_poise
	combat_hp = int(res.get("hp", combat_max_hp))
	combat_max_hp = int(res.get("max_hp", combat_max_hp))
	var rx: float = float(res.get("x", 0)) / 100.0
	var rz: float = float(res.get("y", 0)) / 100.0
	var spawn_vec := Vector3(rx, WorldView.terrain_height(rx, rz), rz)
	net.pending_inputs.clear()
	goal = spawn_vec
	hero.position = spawn_vec
	if death_panel != null:
		death_panel.visible = false
	_spawn_ring_vfx(hero.position, Color("60a5fa"), 3.2)
	_spawn_floating_text(hero.position, "安全区复活!", Color("93c5fd"))
	WorldView.apply_entity_visuals(hero, hero_faction, false, hero_weapon_model, hero_mount_id, combat_hp, combat_max_hp, hero_name)
	net.step(Vector2i.ZERO)

func _on_sect_profile_loaded(profile: Dictionary):
	sect_ui.on_profile_loaded(profile)
	_apply_martial_hotbar(sect_ui.active_martial_id())

func _on_weapon_switched(res: Dictionary):
	var mid := str(res.get("active_martial_id", ""))
	if not mid.is_empty():
		_apply_martial_hotbar(mid)
	var wm: int = int(res.get("weapon_model", 0))
	if wm > 0:
		hero_weapon_model = wm
		WorldView.apply_entity_visuals(hero, hero_faction, false, hero_weapon_model, hero_mount_id, combat_hp, combat_max_hp, hero_name)
	if hero != null:
		_spawn_ring_vfx(hero.position, Color("fbbf24"), 3.4)
		_spawn_floating_text(hero.position + Vector3(0, 0.45, 0), "易武: %s!" % mid, Color("fde047"))

func _on_city_teleported(res: Dictionary):
	var rx: float = float(res.get("x", 0)) / 100.0
	var rz: float = float(res.get("y", 0)) / 100.0
	var dst := Vector3(rx, WorldView.terrain_height(rx, rz), rz)
	net.pending_inputs.clear()
	goal = dst
	if hero != null:
		hero.position = dst
		_spawn_ring_vfx(hero.position, Color("38bdf8"), 3.4)
		_spawn_floating_text(hero.position, "传送: %s" % str(res.get("actual_target_name", "")), Color("7dd3fc"))
	city_ui.close()
	net.step(Vector2i.ZERO)

func _on_red_dots_updated(dots: Dictionary):
	for k in dots.keys():
		red_dot_counts[int(k)] = int(dots[k])
	var total := 0
	for k in red_dot_counts.keys():
		if int(red_dot_counts[k]) > 0:
			total += int(red_dot_counts[k])
	if total > 0:
		_on_gameplay_notice("红点提醒: 邮件=%d 任务可领=%d 成就=%d" % [
			int(red_dot_counts.get(1, 0)),
			int(red_dot_counts.get(2, 0)),
			int(red_dot_counts.get(3, 0)),
		])

func _update_combat_hud():
	var now_ms := Time.get_ticks_msec()
	for slot_idx in [HOTBAR_SLOT_1, HOTBAR_SLOT_2, HOTBAR_SLOT_3, HOTBAR_SLOT_4]:
		if not skill_btns.has(slot_idx):
			continue
		var btn: Button = skill_btns[slot_idx]
		var meta := _slot_meta(slot_idx)
		var sid: int = int(meta.get("id", slot_idx))
		var lbl: String = str(meta.get("label", "[%d]" % slot_idx))
		var is_basic: bool = bool(meta.get("basic", false))
		var is_self: bool = bool(meta.get("self", false))
		var rem: int = int(skill_cd_until.get(sid, 0)) - now_ms
		var cc_blocked: bool = ((is_basic and (hero_action_mask & ACT_NO_BASIC_ATTACK) != 0) or (not is_basic and (hero_action_mask & ACT_NO_CAST_ACTIVE) != 0))
		if cc_blocked:
			btn.text = "[%d] 受控" % slot_idx
			btn.disabled = true
			btn.modulate = Color(0.55, 0.55, 0.62)
		elif (not is_self) and mounted:
			btn.text = "[%d] 下马可攻" % slot_idx
			btn.disabled = true
			btn.modulate = Color(0.7, 0.7, 0.7)
		elif rem > 0:
			btn.text = "%s (%.1fs)" % [lbl, float(rem) / 1000.0]
			btn.disabled = false
			btn.modulate = Color(0.85, 0.85, 0.9)
		else:
			btn.text = lbl
			btn.disabled = false
			var tgt_broken := (not selected_target_key.is_empty() and others.has(selected_target_key) and bool(others[selected_target_key].get("broken", false)))
			btn.modulate = Color("fde047") if (is_basic and tgt_broken) else Color(1, 1, 1)

	if skill_btns.has(SKILL_SLOT_PARRY):
		(skill_btns[SKILL_SLOT_PARRY] as Button).modulate = Color("fde047") if (hero_defense_mask & DEF_PERFECT_PARRY) != 0 else Color(1, 1, 1)
	if skill_btns.has(SKILL_SLOT_DODGE):
		var dbtn: Button = skill_btns[SKILL_SLOT_DODGE]
		var dodge_blocked := (hero_action_mask & (ACT_NO_MOVE | ACT_NO_CAST_MOVEMENT)) != 0
		dbtn.disabled = dodge_blocked
		dbtn.modulate = Color(0.55, 0.55, 0.62) if dodge_blocked else Color(1, 1, 1)
	if stamina_bar_fill != null:
		stamina_bar_fill.size.x = RESOURCE_BAR_WIDTH * clampf(float(hero_stamina) / float(maxi(1, hero_max_stamina)), 0.0, 1.0)
	if poise_bar_fill != null:
		poise_bar_fill.size.x = RESOURCE_BAR_WIDTH * clampf(float(hero_poise) / float(maxi(1, hero_max_poise)), 0.0, 1.0)
	if resource_label != null:
		resource_label.text = "精力 %d/%d   |   定力 %d/%d" % [hero_stamina, hero_max_stamina, hero_poise, hero_max_poise]
	if skill_btns.has(SKILL_SLOT_RESPAWN):
		(skill_btns[SKILL_SLOT_RESPAWN] as Button).disabled = not combat_dead
	if skill_btns.has(SKILL_SLOT_MOUNT):
		(skill_btns[SKILL_SLOT_MOUNT] as Button).text = "[G] 下马" if mounted else "[G] 坐骑"

	if active_cast_skill != 0 and active_cast_duration_ms > 0:
		var elapsed := now_ms - active_cast_start_ms
		if elapsed >= active_cast_duration_ms:
			var sid := active_cast_skill
			var tid := active_cast_target_id
			var tnpc := active_cast_target_npc
			active_cast_skill = 0
			active_cast_duration_ms = 0
			if cast_bar_panel != null:
				cast_bar_panel.visible = false
			skill_cd_until[sid] = now_ms + active_cast_cd_ms
			_spawn_ring_vfx(hero.position, Color("ef4444"), 4.2)
			net.select_and_cast(tid, tnpc, sid, hero.rotation.y)
		elif cast_bar_panel != null:
			cast_bar_panel.visible = true
			cast_bar_fill.size.x = CAST_BAR_INNER_WIDTH * clampf(float(elapsed) / float(active_cast_duration_ms), 0.0, 1.0)
			cast_bar_label.text = "%s 吟唱中... %.2fs" % [active_cast_label, maxf(0.0, float(active_cast_duration_ms - elapsed) / 1000.0)]
	elif cast_bar_panel != null:
		cast_bar_panel.visible = false

	if buff_strip_label != null:
		var tags: Array[String] = []
		var bc_rem := battlecry_buff_until_ms - now_ms
		if bc_rem > 0:
			tags.append("[BUFF] 战吼 ATK+40 (%.1fs)" % (float(bc_rem) / 1000.0))
		if int(state.get(12, 0)) != 0:
			tags.append("[TAG] 安全区庇护")
		if mounted:
			tags.append("[TAG] 骑乘加速")
		if combat_dead:
			tags.append("[TAG] 阵亡")
		if (hero_defense_mask & DEF_UNSTOPPABLE) != 0:
			tags.append("[霸体]")
		if (hero_defense_mask & DEF_PERFECT_PARRY) != 0:
			tags.append("[卸势弹反]")
		if (hero_defense_mask & DEF_EVADE) != 0:
			tags.append("[闪避无敌]")
		if (hero_defense_mask & DEF_STEALTH) != 0:
			tags.append("[潜行]")
		if (hero_defense_mask & DEF_HEAL_BLOCK) != 0:
			tags.append("[禁疗]")
		if (hero_action_mask & ACT_NO_MOVE) != 0:
			tags.append("[受控不可移动]")
		for b in hero_buffs:
			var eid: String = str(b.get("effect_id", ""))
			if not eid.is_empty():
				var st_cnt: int = int(b.get("stacks", 1))
				tags.append("[%s%s]" % [eid, "x%d" % st_cnt if st_cnt > 1 else ""])
		buff_strip_label.text = "   ".join(PackedStringArray(tags))

	if selected_target_key.is_empty() or not others.has(selected_target_key):
		if target_ring != null:
			target_ring.visible = false
		if target_panel != null:
			target_panel.visible = false
		return
	var e: Dictionary = others[selected_target_key]
	var tb: Node3D = e["body"]
	if target_ring != null:
		target_ring.visible = true
		target_ring.position = tb.position + Vector3(0, 0.08, 0)
		target_ring.rotation.y += 0.04
	if target_panel != null:
		target_panel.visible = true
		var fac: int = int(e.get("faction", 1))
		var is_npc: bool = bool(e.get("npc", false))
		var hp_v: int = int(e.get("hp", 240 if is_npc else 1000))
		var max_v: int = maxi(1, int(e.get("max_hp", 240 if is_npc else 1000)))
		target_name_label.text = "[%s] %s   (%.1fm)" % [WorldView.faction_tag(fac, is_npc), str(e.get("title", selected_target_key)), hero.position.distance_to(tb.position)]
		target_hp_fill.size.x = 336.0 * clampf(float(hp_v) / float(max_v), 0.0, 1.0)
		target_hp_fill.color = WorldView.faction_color(fac, is_npc)
		target_hp_label.text = "%d / %d" % [hp_v, max_v]
		if target_poise_fill != null:
			var tp_v: int = int(e.get("poise", 100))
			var tp_max: int = maxi(1, int(e.get("max_poise", 100)))
			target_poise_fill.size.x = 336.0 * clampf(float(tp_v) / float(tp_max), 0.0, 1.0)

func _close_build_mode():
	build_mode = false
	if ghost_mesh != null:
		ghost_mesh.visible = false

func _close_all_panels():
	mail_ui.close()
	bag_ui.close()
	city_ui.close()
	sect_ui.close()
	raid_ui.close()
	forge_ui.close()
	bf_ui.close()
	overlays.close_debug()
	overlays.close_sys_menu()
	_close_build_mode()

func _on_entered_world(character: Dictionary):
	auth_ui.on_entered_world()
	hero_name = str(character.get("name", "YOU"))
	hero_faction = int(character.get("faction", 1))
	if hero_faction <= 0:
		hero_faction = 1
	WorldView.apply_entity_visuals(hero, hero_faction, false, hero_weapon_model, hero_mount_id, combat_hp, combat_max_hp, hero_name)

func on_move(data: Dictionary):
	state = data
	var ax := Wire.signed(data.get(1, 0))
	var ay := Wire.signed(data.get(2, 0))
	for item in net.pending_inputs:
		ax += int(item["dx"])
		ay += int(item["dy"])
	var gx := ax / 100.0
	var gz := ay / 100.0
	goal = Vector3(gx, WorldView.terrain_height(gx, gz), gz)
	var cur_safe: int = 1 if int(data.get(12, 0)) != 0 else 0
	if prev_in_safe_zone != -1 and cur_safe != prev_in_safe_zone:
		overlays.show_zone_banner(cur_safe == 1)
		if hero != null:
			_spawn_floating_text(hero.position + Vector3(0, 0.4, 0), "进入安全区" if cur_safe == 1 else "离开安全区 (PvP)", Color("67e8f9") if cur_safe == 1 else Color("f87171"))
	prev_in_safe_zone = cur_safe
	var bound: int = data.get(15, 51200)
	if bound != last_bound:
		last_bound = bound
		for child in edge.get_children():
			child.queue_free()
		var meters := bound / 100.0
		for side in [-1, 1]:
			WorldView.box(edge, Vector3(0.1, 0.2, meters * 2), Vector3(meters * side, 0.1, 0), Color("ed8148"))
			WorldView.box(edge, Vector3(meters * 2, 0.2, 0.1), Vector3(0, 0.1, meters * side), Color("ed8148"))
	var ep: int = data.get(7, 0)
	var rx := Wire.signed(data.get(5, 0))
	var ry := Wire.signed(data.get(6, 0))
	var nd: int = data.get(11, 0)
	if prev_epoch > 0 and (ep > prev_epoch or rx != prev_region.x or ry != prev_region.y or nd != prev_node):
		migration_log.append("ep %d->%d  (%d,%d)->(%d,%d)  node %d->%d" % [prev_epoch, ep, prev_region.x, prev_region.y, rx, ry, prev_node, nd])
		if migration_log.size() > 6:
			migration_log.pop_front()
	prev_epoch = ep
	prev_region = Vector2i(rx, ry)
	prev_node = nd
	if ep > 1:
		crossed = true
	gates[nd] = true

func clear_others():
	_close_all_panels()
	_select_target_key("")
	prev_in_safe_zone = -1
	for entry in others.values():
		(entry["body"] as Node3D).queue_free()
	others.clear()

func on_area(change: Dictionary):
	var now_ms := Time.get_ticks_msec()
	if bool(change.get("initial", false)):
		clear_others()
	for lrow in change.get("left", []):
		var lkey := ("NPC " if bool(lrow.get("npc", false)) else "P ") + str(int(lrow.get("id", 0)))
		if others.has(lkey):
			var le: Dictionary = others[lkey]
			le["leaving_at"] = (now_ms - REMOTE_DESPAWN_GRACE_MS) if (bool(le.get("npc", false)) and int(le.get("hp", 240)) < int(le.get("max_hp", 240))) else now_ms

	for group_name in ["entered", "updated"]:
		var is_update: bool = (group_name == "updated")
		for row in change.get(group_name, []):
			var eid: int = int(row.get("id", 0))
			var npc: bool = bool(row.get("npc", false))
			var key := ("NPC " if npc else "P ") + str(eid)
			var tx: float = float(int(row.get("x", 0))) / 100.0
			var tz: float = float(int(row.get("y", 0))) / 100.0
			var target := Vector3(tx, WorldView.terrain_height(tx, tz), tz)
			var has_app: bool = bool(row.get("has_appearance", false))
			var has_hp: bool = bool(row.get("has_hp", false))
			var tier2_lite: bool = bool(row.get("tier2_lite", false))
			var base_title := ("巡逻兵#" + str(eid)) if npc else ("玩家#" + str(eid).right(4))
			if not others.has(key):
				var wm: int = int(row.get("weapon_model", 1)) if has_app else 1
				var fac: int = int(row.get("faction", 3 if npc else 1)) if has_app else (3 if npc else 1)
				if fac == 0:
					fac = 3 if npc else 1
				var hp_v: int = int(row.get("hp", 240 if npc else 1000)) if has_hp else (240 if npc else 1000)
				var max_hp_v: int = int(row.get("max_hp", 240 if npc else 1000)) if has_hp else (240 if npc else 1000)
				var mid: int = int(row.get("mount_id", 0)) if has_app else 0
				var body := WorldView.figure(self, WorldView.faction_color(fac, npc), base_title)
				body.position = target
				if bool(row.get("has_heading", false)):
					var rad := (float(int(row.get("heading", 0))) / AOI_HEADING_BUCKETS) * TAU
					body.rotation.y = atan2(-cos(rad), -sin(rad))
				WorldView.apply_entity_visuals(body, fac, npc, wm, mid, hp_v, max_hp_v, base_title)
				others[key] = {
					"id": eid, "npc": npc, "title": base_title, "faction": fac, "weapon_model": wm,
					"mount_id": mid, "hp": hp_v, "max_hp": max_hp_v, "tier2_lite": tier2_lite,
					"body": body, "target": target, "snapshots": [{"t": now_ms, "pos": target}],
					"vel": Vector3.ZERO, "leaving_at": 0,
				}
			else:
				var entry: Dictionary = others[key]
				var prev_hp: int = int(entry.get("hp", 240 if npc else 1000))
				entry["leaving_at"] = 0
				entry["target"] = target
				entry["tier2_lite"] = tier2_lite
				if has_app:
					var fac_u: int = int(row.get("faction", int(entry.get("faction", 3 if npc else 1))))
					entry["faction"] = (3 if npc else 1) if fac_u == 0 else fac_u
					entry["weapon_model"] = int(row.get("weapon_model", int(entry.get("weapon_model", 1))))
					entry["mount_id"] = int(row.get("mount_id", int(entry.get("mount_id", 0))))
				if has_hp:
					var hp_u: int = int(row.get("hp", prev_hp))
					var max_hp_u: int = int(row.get("max_hp", int(entry.get("max_hp", 240 if npc else 1000))))
					if max_hp_u > 0:
						entry["max_hp"] = max_hp_u
						entry["hp"] = hp_u
						if prev_hp > hp_u and now_ms - int(entry.get("local_hit_ms", 0)) > 350:
							_spawn_floating_text((entry["body"] as Node3D).position, "-%d" % (prev_hp - hp_u), Color("ff5c5c"))
				WorldView.apply_entity_visuals(entry["body"], int(entry.get("faction", 3 if npc else 1)), npc, int(entry.get("weapon_model", 1)), int(entry.get("mount_id", 0)), int(entry.get("hp", 240 if npc else 1000)), int(entry.get("max_hp", 240 if npc else 1000)), base_title)
				var snaps: Array = entry["snapshots"]
				if not snaps.is_empty():
					var prev: Dictionary = snaps[snaps.size() - 1]
					var dt_ms: int = now_ms - int(prev["t"])
					if dt_ms <= 0:
						prev["pos"] = target
					else:
						if dt_ms > 250:
							prev["t"] = now_ms - 100
							dt_ms = 100
						entry["vel"] = (entry["vel"] as Vector3).lerp((target - (prev["pos"] as Vector3)) / (float(dt_ms) / 1000.0), 0.5)
						snaps.append({"t": now_ms, "pos": target})
						if snaps.size() > 10:
							snaps.pop_front()
				else:
					snaps.append({"t": now_ms, "pos": target})
			if not npc:
				player_seen = true
			if npc and is_update:
				seen_npc = true

func _input(event):
	if event is InputEventKey and event.pressed and not event.echo and event.keycode == KEY_TAB:
		if net.joined and not (get_viewport().gui_get_focus_owner() is LineEdit) and not auth_ui.is_visible():
			_cycle_target()
			get_viewport().set_input_as_handled()
			return
	if event is InputEventKey and event.pressed and not event.echo and event.keycode == KEY_ESCAPE:
		var focused := get_viewport().gui_get_focus_owner()
		if focused is LineEdit:
			focused.release_focus()
			get_viewport().set_input_as_handled()
			return
		if overlays.sys_menu_visible:
			overlays.close_sys_menu()
			get_viewport().set_input_as_handled()
			return
		if mail_ui.visible or bag_ui.visible or city_ui.visible or sect_ui.visible or raid_ui.visible or forge_ui.visible or bf_ui.visible or overlays.debug_visible or build_mode:
			_close_all_panels()
			get_viewport().set_input_as_handled()
			return
		if net.formal_mode and net.joined:
			overlays.open_sys_menu()
			get_viewport().set_input_as_handled()
			return

func _unhandled_input(event):
	if event is InputEventMouseMotion and Input.is_mouse_button_pressed(MOUSE_BUTTON_RIGHT):
		yaw -= event.relative.x * 0.005
		pitch = clampf(pitch + event.relative.y * 0.005, 0.2, 1.48)
	if event is InputEventMouseButton and event.pressed:
		if event.button_index == MOUSE_BUTTON_WHEEL_UP:
			zoom = maxf(4, zoom - 1)
		elif event.button_index == MOUSE_BUTTON_WHEEL_DOWN:
			zoom = minf(36, zoom + 1)
		elif event.button_index == MOUSE_BUTTON_LEFT and net.joined:
			_pick_target_at_screen(event.position)
	if event is InputEventKey and event.pressed and not event.echo and event.keycode == KEY_ENTER:
		if net.joined and net.formal_mode:
			overlays.focus_chat()
			return
	if get_viewport().gui_get_focus_owner() is LineEdit:
		return
	if not (event is InputEventKey and event.pressed and not event.echo):
		return
	match event.keycode:
		KEY_F:
			rings.visible = not rings.visible
		KEY_F3:
			overlays.toggle_debug()
		KEY_M:
			if net.joined and net.formal_mode:
				mail_ui.toggle()
		KEY_I:
			if net.joined and net.formal_mode:
				bag_ui.toggle()
		KEY_T:
			if net.joined and net.formal_mode:
				city_ui.toggle()
		KEY_K:
			if net.joined and net.formal_mode:
				sect_ui.toggle()
		KEY_P:
			if net.joined and net.formal_mode:
				raid_ui.toggle()
		KEY_N:
			if net.joined and net.formal_mode:
				forge_ui.toggle()
		KEY_U:
			if net.joined and net.formal_mode:
				bf_ui.toggle()
		KEY_X:
			if net.joined and net.formal_mode and not combat_dead:
				net.switch_weapon(WEAPON_SLOT_TOGGLE, hero.rotation.y)
		KEY_SPACE:
			_trigger_hotbar_action(HOTBAR_SLOT_1)
		KEY_Q:
			overlays.on_quest_action_pressed()
		KEY_G:
			_trigger_hotbar_action(SKILL_SLOT_MOUNT)
		KEY_B:
			build_mode = not build_mode
			if build_mode and net.formal_mode and net.joined:
				net.claim_default_plot()
			if build_mode and ghost_mesh == null:
				var shape := BoxMesh.new()
				shape.size = Vector3(2.0, 2.0, 2.0)
				ghost_mesh = WorldView.mesh(self, shape, goal + Vector3(2.5, 1.0, 0), Color(0.3, 0.85, 0.55, 0.5))
			if ghost_mesh != null:
				ghost_mesh.visible = build_mode
		_:
			if build_mode:
				if event.keycode == KEY_1 and ghost_mesh != null:
					placed_structures.append(WorldView.box(self, Vector3(2.0, 2.0, 2.0), ghost_mesh.position, Color("c49a6c")))
				elif event.keycode == KEY_2 and not placed_structures.is_empty():
					(placed_structures.pop_back() as Node3D).queue_free()
				elif event.keycode == KEY_3:
					blueprint_cache.clear()
					for s in placed_structures:
						blueprint_cache.append({"pos": s.position - hero.position})
			else:
				match event.keycode:
					KEY_1: _trigger_hotbar_action(HOTBAR_SLOT_1)
					KEY_2: _trigger_hotbar_action(HOTBAR_SLOT_2)
					KEY_3: _trigger_hotbar_action(HOTBAR_SLOT_3)
					KEY_4: _trigger_hotbar_action(HOTBAR_SLOT_4)
					KEY_E: _trigger_combat_action(ACTION_INPUT_PARRY)
					KEY_SHIFT: _trigger_combat_action(ACTION_INPUT_DODGE)
					KEY_C: _trigger_combat_action(ACTION_INPUT_KI_PULSE)
					KEY_V: _trigger_combat_action(ACTION_INPUT_TECH_ROLL)
					KEY_R: _trigger_hotbar_action(SKILL_SLOT_RESPAWN)

func _update_remote_entities(dt: float):
	var now_ms := Time.get_ticks_msec()
	var render_t := now_ms - REMOTE_INTERP_DELAY_MS
	var expired_keys := []
	for key in others:
		var entry: Dictionary = others[key]
		var leaving_at: int = int(entry.get("leaving_at", 0))
		if leaving_at > 0 and now_ms - leaving_at >= REMOTE_DESPAWN_GRACE_MS:
			expired_keys.append(key)
			continue
		var body: Node3D = entry["body"]
		var snaps: Array = entry["snapshots"]
		while snaps.size() > 2 and int(snaps[1]["t"]) <= render_t:
			snaps.pop_front()
		var desired: Vector3 = entry["target"]
		if snaps.size() >= 2:
			var t0: int = int(snaps[0]["t"])
			var t1: int = int(snaps[1]["t"])
			var p0: Vector3 = snaps[0]["pos"]
			var p1: Vector3 = snaps[1]["pos"]
			desired = p0 if render_t <= t0 else (p0.lerp(p1, clampf(float(render_t - t0) / float(t1 - t0), 0.0, 1.0)) if (render_t <= t1 and t1 > t0) else p1)
		elif snaps.size() == 1:
			desired = snaps[0]["pos"]
		var prev_pos := body.position
		body.position = desired if prev_pos.distance_to(desired) > REMOTE_SNAP_DISTANCE else prev_pos.lerp(desired, 1.0 - exp(-dt * 24.0))
		var move_xz := Vector2(body.position.x - prev_pos.x, body.position.z - prev_pos.z)
		if move_xz.length() > 0.005:
			body.rotation.y = lerp_angle(body.rotation.y, atan2(-move_xz.x, -move_xz.y), 1.0 - exp(-dt * 14.0))
	for k in expired_keys:
		if k == selected_target_key:
			_select_target_key("")
		(others[k]["body"] as Node3D).queue_free()
		others.erase(k)

func _process(dt):
	if preview and Engine.get_process_frames() == 120:
		save_preview()
	minimap.origin = Vector2(goal.x, goal.z)
	minimap.half = maxf(64, last_bound / 100.0)
	minimap.facing = yaw
	minimap.contacts.clear()
	for k in others:
		var at: Vector3 = others[k].target
		minimap.contacts.append([Vector2(at.x, at.z), k.begins_with("NPC")])
	minimap.queue_redraw()
	var typing := get_viewport().gui_get_focus_owner() is LineEdit
	var dir := Vector3.ZERO if typing else Vector3(int(Input.is_key_pressed(KEY_D)) - int(Input.is_key_pressed(KEY_A)), 0, int(Input.is_key_pressed(KEY_S)) - int(Input.is_key_pressed(KEY_W))).normalized().rotated(Vector3.UP, yaw)
	if peer_check:
		if player_seen and Time.get_ticks_msec() > 5000:
			print("PEER OK")
			get_tree().quit()
		elif Time.get_ticks_msec() > 15000:
			get_tree().quit(1)
	if smoke:
		dir = Vector3.LEFT if goal.x > SMOKE_WEST_TARGET_M else Vector3.ZERO
		if crossed and seen_npc and gates.size() >= 2 and last_bound == 6400:
			print("SMOKE OK: cross-node, NPC delta, 128m world, bitpack=%d proto=%d" % [net.aoi_bitpack_frames, net.aoi_proto_frames])
			get_tree().quit()
		if Time.get_ticks_msec() > 20000:
			print("SMOKE FAILED ", net.status, " ", goal, " ", gates, " npc=", seen_npc, " bp=", net.aoi_bitpack_frames)
			get_tree().quit(1)

	crowd_vfx_this_frame = 0
	var now_ms_tick := Time.get_ticks_msec()
	if active_cast_skill == 0 and not buffered_action.is_empty():
		if now_ms_tick <= int(buffered_action.get("expires_ms", 0)):
			var bkind: String = str(buffered_action.get("kind", ""))
			var bid: int = int(buffered_action.get("id", 0))
			buffered_action = {}
			if bkind == "skill":
				_trigger_hotbar_action(bid)
			elif bkind == "action":
				_trigger_combat_action(bid)
		else:
			buffered_action = {}

	if hitstop_remaining_sec > 0.0:
		hitstop_remaining_sec = maxf(0.0, hitstop_remaining_sec - dt)
		var vroot := hero.get_node_or_null("VisualRoot") if hero != null else null
		if vroot != null:
			vroot.position.x = sin(float(now_ms_tick) * 0.25) * 0.06
	else:
		var vroot2 := hero.get_node_or_null("VisualRoot") if hero != null else null
		if vroot2 != null:
			vroot2.position.x = 0.0

	if dash_predict_timer > 0.0:
		dash_predict_timer = maxf(0.0, dash_predict_timer - dt)
		goal += dash_predict_vel * dt
		goal.y = WorldView.terrain_height(goal.x, goal.z)

	if not forced_motion_state.is_empty():
		var rem_m: float = float(forced_motion_state.get("rem_sec", 0.0)) - dt
		forced_motion_state["rem_sec"] = rem_m
		var mdest: Vector3 = forced_motion_state.get("dest", goal)
		var elev: float = maxf(0.0, float(forced_motion_state.get("elev", 0.0)) + float(forced_motion_state.get("vel_z", 0.0)) * dt)
		forced_motion_state["elev"] = elev
		hero.position = hero.position.lerp(mdest + Vector3(0, elev, 0), 1.0 - exp(-dt * 28.0))
		if rem_m <= 0.0:
			forced_motion_state = {}

	timer += dt
	var move_blocked_by_cc := (hero_action_mask & ACT_NO_MOVE) != 0
	if net.joined and not net.inflight and not combat_dead and not move_blocked_by_cc and timer >= 0.05 and dir.length() > 0:
		if active_cast_skill != 0:
			_cancel_active_cast("移动打断施法!")
		timer = 0
		var step_cm: float = maxf(24.0, float(hero_speed_cm) * 0.048)
		var step_delta := Vector2i(roundi(dir.x * step_cm), roundi(dir.z * step_cm))
		goal += Vector3(step_delta.x, 0, step_delta.y) / 100.0
		goal.y = WorldView.terrain_height(goal.x, goal.z)
		net.step(step_delta)
		hero.rotation.y = atan2(-dir.x, -dir.z)

	if forced_motion_state.is_empty():
		hero.position = hero.position.lerp(goal, 1 - exp(-dt * 22))
	_update_remote_entities(dt)
	_update_vfx(dt)
	_update_combat_hud()
	overlays.tick_zone_banner(dt)
	if not safe_barrier_mats.is_empty():
		var pulse: float = 0.16 + 0.05 * sin(float(Time.get_ticks_msec()) * 0.0022)
		for bm in safe_barrier_mats:
			bm.albedo_color.a = pulse

	camera.position = hero.position + Vector3(0, sin(pitch), cos(pitch)).rotated(Vector3.UP, yaw) * zoom
	camera.look_at(hero.position + Vector3.UP)
	var zone := "TOWN" if state.get(12, 0) else "FIELD"
	if state.get(10, 0): zone += " / ISOLATED"
	if state.get(14, 0): zone += " / HOT"
	if state.get(9, 0): zone += " / DENIED"
	elif state.get(3, 0): zone += " / BLOCKED"
	hud.text = "G R A I N  /  FRONTIER  •  %s  •  阵营:%s\n%s    %.0f m world   Mail: %d new / %d gift\nPosition   %.2f, %.2f m   %s\nRegion   %d, %d    Node   %d    Epoch   %d\nVisible   %d    AOI   #%d    Packets   %d\nHP   %d/%d (%s)   RTT   %d ms   FPS   %d" % [
		net.status, WorldView.faction_tag(hero_faction, false), zone, last_bound / 50.0,
		mail_ui.unread, mail_ui.unclaimed, goal.x, goal.z, last_notice,
		Wire.signed(state.get(5, 0)), Wire.signed(state.get(6, 0)), state.get(11, 0), state.get(7, 0),
		others.size(), net.sequence, net.packets, combat_hp, combat_max_hp,
		"DEAD" if combat_dead else "ALIVE", net.rtt, Engine.get_frames_per_second(),
	]

	if overlays.debug_visible:
		var rx := Wire.signed(state.get(5, 0))
		var ry := Wire.signed(state.get(6, 0))
		var cap: int = state.get(13, 0)
		var npc_count := 0
		var tier2_count := 0
		for k in others:
			if k.begins_with("NPC"):
				npc_count += 1
			if bool(others[k].get("tier2_lite", false)):
				tier2_count += 1
		var codec_name := "BitPack v1" if net.last_aoi_codec == Wire.AOI_CODEC_BITPACK else "Protobuf"
		var reason := "OK"
		if state.get(9, 0):
			reason = "ENTRY_DENIED (HOTSPOT)" if state.get(14, 0) else "ENTRY_DENIED (CELL_CAP)"
		elif state.get(10, 0):
			reason = "ISOLATED (HOTSPOT)" if state.get(14, 0) else "ISOLATED (CELL_CAP)"
		elif state.get(3, 0):
			reason = "BLOCKED (COLLISION/BOUND)"
		var lines := [
			"DEBUG LAYER (F3)",
			"Region: (%d,%d) [%s]  Node: %d  Epoch: %d" % [rx, ry, "WEST" if rx < 0 else "EAST", state.get(11, 0), state.get(7, 0)],
			"Entities: %d players, %d NPCs (total %d, Tier2Lite %d)" % [others.size() - npc_count, npc_count, others.size(), tier2_count],
			"AOI Codec: %s | Last: %d B | BP=%d PB=%d" % [codec_name, net.last_aoi_bytes, net.aoi_bitpack_frames, net.aoi_proto_frames],
			"Zone: %s  Cap: %d  Reopen<=%d" % ["TOWN" if state.get(12, 0) else "FIELD", cap, int(floor(cap * 0.8))],
			"Hotspot: %s  Admission: %s" % ["CLOSED" if state.get(14, 0) else "OPEN", reason],
			"Migrations (%d):" % migration_log.size(),
		]
		for ev in migration_log:
			lines.append("  " + ev)
		overlays.set_debug_text("\n".join(lines))

func save_preview():
	await RenderingServer.frame_post_draw
	var shot := get_viewport().get_texture().get_image()
	shot.resize(960, 540)
	print("Preview result ", shot.save_png("res://preview.png"))
	get_tree().quit()
