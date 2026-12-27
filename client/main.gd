extends Node3D
const Wire = preload("res://wire.gd")
const Network = preload("res://network.gd")
const Config = preload("res://config.gd")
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
var auth_overlay: ColorRect
var login_box: VBoxContainer
var server_box: VBoxContainer
var char_box: VBoxContainer
var auth_preset_select: OptionButton
var auth_url_input: LineEdit
var transport_select: OptionButton
var insecure_tls_check: CheckBox
var user_input: LineEdit
var pass_input: LineEdit
var server_list: ItemList
var char_list: ItemList
var char_name_input: LineEdit
var char_faction_select: OptionButton
var auth_err_label: Label
var known_servers: Array = []
var known_chars: Array = []
var hero_label: Label3D
var hero_name := "YOU"
var hero_faction := 1
var hero_weapon_model := 1
var hero_mount_id := 0
var hero_speed_cm := 600
var debug_panel: ColorRect
var debug_label: Label
var debug_visible := false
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
var skill_cd_until := {1: 0, 2: 0, 3: 0, 4: 0}
var cast_bar_panel: ColorRect
var cast_bar_fill: ColorRect
var cast_bar_label: Label
var buff_strip_label: Label
var active_cast_skill := 0
var active_cast_label := ""
var active_cast_target_id := 0
var active_cast_target_npc := false
var active_cast_start_ms := 0
var active_cast_duration_ms := 0
var battlecry_buff_until_ms := 0
var death_panel: ColorRect
var quest_panel: ColorRect
var quest_title_label: Label
var quest_prog_label: Label
var quest_action_btn: Button
var known_quests: Array = []
var vfx_items: Array = []
var safe_barrier_mats: Array[StandardMaterial3D] = []
var prev_in_safe_zone := -1
var zone_banner_panel: ColorRect
var zone_banner_label: Label
var zone_banner_timer := 0.0
var quest_status := "Frontier Hunt: 0/2"
var build_mode := false
var ghost_mesh: MeshInstance3D
var placed_structures: Array[Node3D] = []
var blueprint_cache: Array[Dictionary] = []
var mail_panel: ColorRect
var mail_list: ItemList
var mail_body_label: Label
var mail_to_input: LineEdit
var mail_title_input: LineEdit
var mail_gold_input: LineEdit
var mail_content_input: LineEdit
var mail_visible := false
var known_mails: Array = []
var mail_unread := 0
var mail_unclaimed := 0

var bag_panel: ColorRect
var bag_stats_label: Label
var equip_slot_btns := {}
var bag_list: ItemList
var bag_visible := false
var known_bag: Array = []
var known_equipped: Array = []

var chat_panel: ColorRect
var chat_log_label: Label
var chat_input: LineEdit
var chat_lines: Array = []
var sys_menu_panel: ColorRect
var sys_menu_visible := false
var city_panel: ColorRect
var city_list: ItemList
var city_info_label: Label
var city_auto_fallback_cb: CheckBox
var city_visible := false
var known_city_targets: Array = []
var red_dot_counts := {}
var last_notice := ""
var mounted := false

const REMOTE_INTERP_DELAY_MS := 140
const REMOTE_DESPAWN_GRACE_MS := 400
const REMOTE_SNAP_DISTANCE := 8.0
const SKILL_ID_SLASH := 1
const SKILL_ID_BATTLECRY := 2
const SKILL_ID_MEND := 3
const SKILL_ID_PYROBLAST := 4
const SKILL_SLOT_RESPAWN := 5
const SKILL_SLOT_MOUNT := 6
const SKILL_SLOT_PARRY := 7
const SKILL_SLOT_DODGE := 8
const SKILL_SLOT_KIPULSE := 9
const PYROBLAST_WINDUP_MS := 400
const PYROBLAST_COOLDOWN_MS := 6000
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

const ITEM_CATALOG := {
	1010001: "铁剑 Iron Sword (ATK+30)",
	1010002: "边境大剑 Frontier Greatsword (ATK+75)",
	1020001: "侦察护甲 Scout Armor (HP+300 DEF+20)",
	1030001: "游侠战靴 Ranger Boots (SPD+80)",
	1040001: "守护之戒 Guardian Ring (HP+150 ATK+20 DEF+15)",
	2010001: "生命药水 Health Potion (HP+250)",
	2020001: "狂怒药剂 Fury Elixir (ATK+35 / 30s)",
	2030001: "金币袋 Gold Pouch (+100G)",
	2040001: "边境补给箱 Supply Chest (药水x2+150G)",
	2050001: "战马契约 Warhorse Whistle (解锁重甲战马)",
	2060001: "背包扩容卷轴 Bag Expansion (+8格)",
	3010001: "狼皮 Wolf Pelt",
	4010001: "边境巡逻密令 Patrol Orders",
}

func item_display_name(tpl_id: int) -> String:
	if ITEM_CATALOG.has(tpl_id):
		return str(ITEM_CATALOG[tpl_id])
	return "Item #%d" % tpl_id

func faction_color(faction: int, is_npc: bool) -> Color:
	if is_npc or faction == 3:
		return Color("dd6b20")
	if faction == 2:
		return Color("c53030")
	return Color("2b6cb0")

func faction_tag(faction: int, is_npc: bool) -> String:
	if is_npc or faction == 3:
		return "敌对"
	if faction == 2:
		return "灰烬"
	return "守望"

func mesh(parent: Node3D, shape: PrimitiveMesh, pos: Vector3, color: Color) -> MeshInstance3D:
	var inst := MeshInstance3D.new()
	var mat := StandardMaterial3D.new()
	mat.albedo_color = color
	mat.metallic_specular = 0.1
	mat.roughness = 0.85
	inst.material_override = mat
	inst.mesh = shape
	parent.add_child(inst)
	inst.position = pos
	return inst

func box(parent: Node3D, size: Vector3, pos: Vector3, color: Color) -> MeshInstance3D:
	var shape := BoxMesh.new()
	shape.size = size
	return mesh(parent, shape, pos, color)

func ring(parent: Node3D, radius: float, color: Color) -> MeshInstance3D:
	var shape := TorusMesh.new()
	shape.inner_radius = radius - 0.024
	shape.outer_radius = radius + 0.024
	return mesh(parent, shape, Vector3.UP * 0.04, color)

func figure(color: Color, title: String) -> Node3D:
	var body := Node3D.new()
	add_child(body)
	var visual := Node3D.new()
	visual.name = "VisualRoot"
	body.add_child(visual)
	var cloak := CylinderMesh.new()
	cloak.top_radius = 0.24
	cloak.bottom_radius = 0.39
	cloak.height = 1.05
	var cloak_inst := mesh(visual, cloak, Vector3.UP * 0.69, color)
	cloak_inst.name = "CloakMesh"
	var head := SphereMesh.new()
	head.radius = 0.25
	head.height = 0.52
	mesh(visual, head, Vector3.UP * 1.44, Color("f4c9a0"))
	var hat := CylinderMesh.new()
	hat.top_radius = 0.035
	hat.bottom_radius = 0.48
	hat.height = 0.29
	mesh(visual, hat, Vector3.UP * 1.73, Color("473b38"))
	box(visual, Vector3(0.53, 0.1, 0.53), Vector3.UP * 0.89, Color("efb963"))
	box(visual, Vector3(0.16, 0.72, 0.09), Vector3(0, 0.82, 0.31), Color("9b4038"))
	for side in [-1, 1]:
		box(visual, Vector3(0.17, 0.26, 0.24), Vector3(side * 0.14, 0.14, 0), Color("263434"))
	var weapon_slot := Node3D.new()
	weapon_slot.name = "WeaponSlot"
	weapon_slot.position = Vector3(0.42, 0.92, -0.18)
	visual.add_child(weapon_slot)
	var mount_slot := Node3D.new()
	mount_slot.name = "MountSlot"
	body.add_child(mount_slot)
	var label := Label3D.new()
	label.name = "NameLabel"
	label.text = title
	label.position.y = 2.25
	label.font_size = 44
	label.outline_size = 12
	label.billboard = BaseMaterial3D.BILLBOARD_ENABLED
	body.add_child(label)
	var r_inst := ring(body, 0.44, color)
	r_inst.name = "RingMesh"
	body.set_meta("weapon_model", -1)
	body.set_meta("mount_id", -1)
	body.set_meta("faction", -1)
	return body

func _rebuild_weapon_mesh(weapon_slot: Node3D, weapon_model: int):
	for ch in weapon_slot.get_children():
		ch.queue_free()
	if weapon_model == 2:
		# Iron Sword: silver blade + bronze crossguard
		box(weapon_slot, Vector3(0.06, 0.26, 0.06), Vector3(0, -0.12, 0), Color("5a3d2b"))
		box(weapon_slot, Vector3(0.28, 0.06, 0.08), Vector3(0, 0.02, 0), Color("c49a6c"))
		var blade := box(weapon_slot, Vector3(0.09, 0.95, 0.03), Vector3(0, 0.52, 0), Color("d9e4ec"))
		var bmat := StandardMaterial3D.new()
		bmat.albedo_color = Color("d9e4ec")
		bmat.metallic = 0.75
		bmat.roughness = 0.25
		blade.material_override = bmat
		weapon_slot.rotation_degrees = Vector3(-24, 0, -12)
	elif weapon_model >= 5:
		# Frontier Greatsword: glowing golden hero blade
		box(weapon_slot, Vector3(0.08, 0.34, 0.08), Vector3(0, -0.16, 0), Color("3c2415"))
		box(weapon_slot, Vector3(0.42, 0.09, 0.11), Vector3(0, 0.04, 0), Color("f5b73b"))
		var gblade := box(weapon_slot, Vector3(0.16, 1.38, 0.05), Vector3(0, 0.76, 0), Color("ffe082"))
		var gmat := StandardMaterial3D.new()
		gmat.albedo_color = Color("ffd54f")
		gmat.metallic = 0.85
		gmat.roughness = 0.18
		gmat.emission_enabled = true
		gmat.emission = Color("ffae00")
		gmat.emission_energy_multiplier = 1.6
		gblade.material_override = gmat
		weapon_slot.rotation_degrees = Vector3(-28, 0, -15)

func _rebuild_mount_mesh(mount_slot: Node3D, mount_id: int):
	for ch in mount_slot.get_children():
		ch.queue_free()
	if mount_id <= 0:
		return
	# Stylized 3D Frontier Steed
	box(mount_slot, Vector3(0.68, 0.56, 1.55), Vector3(0, 0.82, 0), Color("7c4a2d"))
	box(mount_slot, Vector3(0.72, 0.12, 0.62), Vector3(0, 1.12, 0.04), Color("d49b35"))
	box(mount_slot, Vector3(0.34, 0.62, 0.36), Vector3(0, 1.24, -0.68), Color("6b3e24"))
	box(mount_slot, Vector3(0.32, 0.30, 0.56), Vector3(0, 1.48, -0.92), Color("5d331d"))
	box(mount_slot, Vector3(0.14, 0.45, 0.18), Vector3(0, 0.78, 0.86), Color("2b1910"))
	for lx in [-0.22, 0.22]:
		for lz in [-0.55, 0.55]:
			box(mount_slot, Vector3(0.14, 0.64, 0.14), Vector3(lx, 0.32, lz), Color("4f2d19"))

func apply_entity_visuals(body: Node3D, faction: int, is_npc: bool, weapon_model: int, mount_id: int, hp: int, max_hp: int, base_title: String):
	if body == null:
		return
	var col := faction_color(faction, is_npc)
	if int(body.get_meta("faction", -1)) != faction:
		body.set_meta("faction", faction)
		var cloak_node := body.get_node_or_null("VisualRoot/CloakMesh") as MeshInstance3D
		if cloak_node != null and cloak_node.material_override is StandardMaterial3D:
			(cloak_node.material_override as StandardMaterial3D).albedo_color = col
		var ring_node := body.get_node_or_null("RingMesh") as MeshInstance3D
		if ring_node != null and ring_node.material_override is StandardMaterial3D:
			(ring_node.material_override as StandardMaterial3D).albedo_color = col
	if int(body.get_meta("weapon_model", -1)) != weapon_model:
		body.set_meta("weapon_model", weapon_model)
		var wslot := body.get_node_or_null("VisualRoot/WeaponSlot") as Node3D
		if wslot != null:
			_rebuild_weapon_mesh(wslot, weapon_model)
	if int(body.get_meta("mount_id", -1)) != mount_id:
		body.set_meta("mount_id", mount_id)
		var mslot := body.get_node_or_null("MountSlot") as Node3D
		if mslot != null:
			_rebuild_mount_mesh(mslot, mount_id)
		var vroot := body.get_node_or_null("VisualRoot") as Node3D
		if vroot != null:
			vroot.position.y = 0.74 if mount_id > 0 else 0.0
	var lbl := body.get_node_or_null("NameLabel") as Label3D
	if lbl != null:
		lbl.position.y = 3.0 if mount_id > 0 else 2.25
		lbl.modulate = col.lightened(0.45)
		var tag := faction_tag(faction, is_npc)
		if max_hp > 0:
			lbl.text = "[%s] %s\n%d/%d" % [tag, base_title, hp, max_hp]
		else:
			lbl.text = "[%s] %s" % [tag, base_title]

func _terrain_vertex_color(x: float, z: float, h: float) -> Color:
	var dist := Vector2(x, z).length()
	if dist <= 12.2:
		if dist >= 11.2:
			return Color("9e9a87")
		var checker := (int(floor(x * 0.5)) + int(floor(z * 0.5))) & 1
		return Color("b8b39c") if checker == 0 else Color("a9a48d")
	if absf(x) <= 0.85:
		return Color("d6a44b")
	if absf(z) <= 1.35:
		return Color("9e9578")
	if h > 0.75:
		return Color("527d5f")
	if h < -0.45:
		return Color("3e6c5a")
	return Color("5e8f66").lerp(Color("78a16b"), clampf((h + 0.5) * 0.5, 0.0, 1.0))

func _build_terrain_mesh():
	var st := SurfaceTool.new()
	st.begin(Mesh.PRIMITIVE_TRIANGLES)
	var half_m := 64.0
	var step := 2.0
	var steps := int((half_m * 2.0) / step)
	for ix in steps:
		var x0 := -half_m + float(ix) * step
		var x1 := x0 + step
		for iz in steps:
			var z0 := -half_m + float(iz) * step
			var z1 := z0 + step
			var h00 := terrain_height(x0, z0)
			var h10 := terrain_height(x1, z0)
			var h01 := terrain_height(x0, z1)
			var h11 := terrain_height(x1, z1)
			var v00 := Vector3(x0, h00, z0)
			var v10 := Vector3(x1, h10, z0)
			var v01 := Vector3(x0, h01, z1)
			var v11 := Vector3(x1, h11, z1)
			var c00 := _terrain_vertex_color(x0, z0, h00)
			var c10 := _terrain_vertex_color(x1, z0, h10)
			var c01 := _terrain_vertex_color(x0, z1, h01)
			var c11 := _terrain_vertex_color(x1, z1, h11)
			st.set_color(c00); st.add_vertex(v00)
			st.set_color(c10); st.add_vertex(v10)
			st.set_color(c11); st.add_vertex(v11)
			st.set_color(c00); st.add_vertex(v00)
			st.set_color(c11); st.add_vertex(v11)
			st.set_color(c01); st.add_vertex(v01)
	st.generate_normals()
	var t_mesh := st.commit()
	var inst := MeshInstance3D.new()
	inst.mesh = t_mesh
	var mat := StandardMaterial3D.new()
	mat.vertex_color_use_as_albedo = true
	mat.roughness = 0.92
	mat.metallic_specular = 0.08
	inst.material_override = mat
	add_child(inst)

func _build_safe_zone_barrier():
	# Translucent glowing Sanctuary Energy Curtain at x = ±32m, z = ±32m matching server NonCombat safe rect.
	var wall_mat := StandardMaterial3D.new()
	wall_mat.albedo_color = Color(0.28, 0.85, 0.95, 0.16)
	wall_mat.emission_enabled = true
	wall_mat.emission = Color(0.22, 0.78, 0.92)
	wall_mat.emission_energy_multiplier = 1.15
	wall_mat.transparency = BaseMaterial3D.TRANSPARENCY_ALPHA
	wall_mat.cull_mode = BaseMaterial3D.CULL_DISABLED
	wall_mat.shading_mode = BaseMaterial3D.SHADING_MODE_UNSHADED
	safe_barrier_mats.append(wall_mat)

	var rim_mat := StandardMaterial3D.new()
	rim_mat.albedo_color = Color(0.98, 0.86, 0.42, 0.78)
	rim_mat.emission_enabled = true
	rim_mat.emission = Color(0.95, 0.78, 0.30)
	rim_mat.emission_energy_multiplier = 1.8
	rim_mat.transparency = BaseMaterial3D.TRANSPARENCY_ALPHA
	rim_mat.cull_mode = BaseMaterial3D.CULL_DISABLED
	rim_mat.shading_mode = BaseMaterial3D.SHADING_MODE_UNSHADED

	var half_s := 32.0
	var step := 2.0
	var segs := int((half_s * 2.0) / step)
	var wall_h := 5.2
	var st_wall := SurfaceTool.new()
	st_wall.begin(Mesh.PRIMITIVE_TRIANGLES)
	var st_rim := SurfaceTool.new()
	st_rim.begin(Mesh.PRIMITIVE_TRIANGLES)

	# Four perimeter sides: north/south (z = ±32) and west/east (x = ±32)
	var sides := [
		[Vector2(-half_s, -half_s), Vector2(1.0, 0.0)],
		[Vector2(-half_s, half_s), Vector2(1.0, 0.0)],
		[Vector2(-half_s, -half_s), Vector2(0.0, 1.0)],
		[Vector2(half_s, -half_s), Vector2(0.0, 1.0)],
	]
	for sd in sides:
		var start_p: Vector2 = sd[0]
		var dir_p: Vector2 = sd[1]
		for i in segs:
			var p0 := start_p + dir_p * (float(i) * step)
			var p1 := start_p + dir_p * (float(i + 1) * step)
			var h0 := terrain_height(p0.x, p0.y)
			var h1 := terrain_height(p1.x, p1.y)
			var b0 := Vector3(p0.x, h0 - 0.4, p0.y)
			var b1 := Vector3(p1.x, h1 - 0.4, p1.y)
			var t0 := Vector3(p0.x, h0 + wall_h, p0.y)
			var t1 := Vector3(p1.x, h1 + wall_h, p1.y)
			st_wall.add_vertex(b0); st_wall.add_vertex(b1); st_wall.add_vertex(t1)
			st_wall.add_vertex(b0); st_wall.add_vertex(t1); st_wall.add_vertex(t0)
			# Glowing upper rim band (0.28m tall)
			var r0 := Vector3(p0.x, h0 + wall_h - 0.28, p0.y)
			var r1 := Vector3(p1.x, h1 + wall_h - 0.28, p1.y)
			st_rim.add_vertex(r0); st_rim.add_vertex(r1); st_rim.add_vertex(t1)
			st_rim.add_vertex(r0); st_rim.add_vertex(t1); st_rim.add_vertex(t0)
			# Glowing base energy band (0.22m tall above ground)
			var g0 := Vector3(p0.x, h0 + 0.05, p0.y)
			var g1 := Vector3(p1.x, h1 + 0.05, p1.y)
			var g2 := Vector3(p0.x, h0 + 0.27, p0.y)
			var g3 := Vector3(p1.x, h1 + 0.27, p1.y)
			st_rim.add_vertex(g0); st_rim.add_vertex(g1); st_rim.add_vertex(g3)
			st_rim.add_vertex(g0); st_rim.add_vertex(g3); st_rim.add_vertex(g2)

	var wall_inst := MeshInstance3D.new()
	wall_inst.mesh = st_wall.commit()
	wall_inst.material_override = wall_mat
	add_child(wall_inst)

	var rim_inst := MeshInstance3D.new()
	rim_inst.mesh = st_rim.commit()
	rim_inst.material_override = rim_mat
	add_child(rim_inst)

	# Four corner sanctuary energy obelisks at (±32m, ±32m)
	for cx in [-half_s, half_s]:
		for cz in [-half_s, half_s]:
			var cy := terrain_height(cx, cz)
			box(self, Vector3(0.7, 5.8, 0.7), Vector3(cx, cy + 2.9, cz), Color("36505c"))
			var crystal := SphereMesh.new()
			crystal.radius = 0.42
			crystal.height = 0.9
			var c_inst := mesh(self, crystal, Vector3(cx, cy + 6.2, cz), Color("67e8f9"))
			var cmat := StandardMaterial3D.new()
			cmat.albedo_color = Color("a5f3fc")
			cmat.emission_enabled = true
			cmat.emission = Color("38bdf8")
			cmat.emission_energy_multiplier = 2.4
			c_inst.material_override = cmat

func terrain():
	var env := Environment.new()
	env.background_mode = Environment.BG_COLOR
	env.background_color = Color("b9d6db")
	env.ambient_light_source = Environment.AMBIENT_SOURCE_COLOR
	env.ambient_light_color = Color("e6f2ff")
	env.ambient_light_energy = 0.42
	env.fog_enabled = true
	env.fog_light_color = Color("b9d6db")
	env.fog_density = 0.0045
	var world := WorldEnvironment.new()
	world.environment = env
	add_child(world)
	var sun := DirectionalLight3D.new()
	sun.rotation_degrees = Vector3(-46, -32, 0)
	sun.shadow_enabled = true
	sun.light_color = Color("ffebce")
	sun.light_energy = 0.85
	add_child(sun)
	# Outer horizon skirt beneath the rolling 3D terrain mesh
	box(self, Vector3(1024, 0.2, 1024), Vector3(0, -2.4, 0), Color("4f7865"))
	# Real 3D undulating height-mapped terrain matching server world.TerrainHeightCm
	_build_terrain_mesh()
	# 3D Sanctuary Light Curtain at ±32m matching server NonCombat safe zone
	_build_safe_zone_barrier()
	# Decorative sanctuary rim ring (12m safe-zone plaza boundary)
	ring(self, 12.0, Color("f0d18a"))
	# Four ornamental Frontier Gates at (±7m, ±7m) aligned with server DefaultStaticMap()
	for x in [-1, 1]:
		for z in [-1, 1]:
			var gx := float(x) * 7.0
			var gz := float(z) * 7.0
			var gh := terrain_height(gx, gz)
			var at := Vector3(gx, gh, gz)
			for side in [-1, 1]:
				box(self, Vector3(0.24, 3.0, 0.24), at + Vector3(side * 1.6, 1.5, 0), Color("954130"))
				box(self, Vector3(0.44, 0.42, 0.44), at + Vector3(side * 1.6, 0.21, 0), Color("535e5b"))
			box(self, Vector3(4.0, 0.32, 0.28), at + Vector3.UP * 2.85, Color("ad4832"))
			box(self, Vector3(4.6, 0.18, 0.85), at + Vector3.UP * 3.1, Color("29424a"))
			box(self, Vector3(1.2, 0.56, 0.35), at + Vector3.UP * 2.65, Color("cf9947"))
	# Four sanctuary plaza lanterns around the safe-zone rim
	for a_idx in 4:
		var ang := float(a_idx) * (PI * 0.5) + PI * 0.25
		var lx := cos(ang) * 11.4
		var lz := sin(ang) * 11.4
		var lpos := Vector3(lx, terrain_height(lx, lz), lz)
		box(self, Vector3(0.18, 2.5, 0.18), lpos + Vector3.UP * 1.25, Color("3c3d3f"))
		var orb := SphereMesh.new()
		orb.radius = 0.22
		orb.height = 0.44
		var lantern := mesh(self, orb, lpos + Vector3.UP * 2.62, Color("ffdd88"))
		var lmat := StandardMaterial3D.new()
		lmat.albedo_color = Color("ffe699")
		lmat.emission_enabled = true
		lmat.emission = Color("ffbb44")
		lmat.emission_energy_multiplier = 2.0
		lantern.material_override = lmat
	# Pine trees seated accurately on 3D terrain hills outside sanctuary & roads
	var rng := RandomNumberGenerator.new()
	rng.seed = 186
	for i in 96:
		var a := rng.randf_range(0, TAU)
		var r := rng.randf_range(15.0, 60.0)
		var px := cos(a) * r
		var pz := sin(a) * r
		if absf(px) < 2.2 or absf(pz) < 2.2:
			continue
		var py := terrain_height(px, pz)
		var pos := Vector3(px, py, pz)
		box(self, Vector3(0.32, 2.0, 0.32), pos + Vector3.UP, Color("634940"))
		for j in 2:
			var crown := CylinderMesh.new()
			crown.top_radius = 0.05
			crown.bottom_radius = 1.5 - j * 0.4
			crown.radial_segments = 7
			crown.height = 2.6
			mesh(self, crown, pos + Vector3.UP * (2.5 + j * 1.2), Color("295949") if j == 0 else Color("38745b"))

func _ready():
	preview = "--preview" in OS.get_cmdline_user_args()
	peer_check = "--peers" in OS.get_cmdline_user_args()
	smoke = "--smoke" in OS.get_cmdline_user_args()
	terrain()
	add_child(edge)
	hero = figure(Color("2b6cb0"), "[守望] YOU")
	hero.add_child(rings)
	ring(rings, 10, Color("8ee8dd"))
	var tr_shape := TorusMesh.new()
	tr_shape.inner_radius = 0.62
	tr_shape.outer_radius = 0.72
	target_ring = mesh(self, tr_shape, Vector3.ZERO, Color("ffcf40"))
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
	controls.text = "WASD 移动 | Tab/左键 选目标 | 1斩击 2战吼 3治疗 4火球(吟唱) R复活 | T 主城传送 | I 背包 | G 坐骑 | M 邮件 | Q 任务 | F3 调试 | B 建造"
	controls.add_theme_font_size_override("font_size", 13)
	controls.add_theme_constant_override("outline_size", 5)
	layer.add_child(controls)
	minimap.position = Vector2(1060, 20)
	layer.add_child(minimap)
	_build_combat_ui(layer)
	_build_zone_banner_ui(layer)
	_build_quest_tracker_ui(layer)
	_build_debug_overlay(layer)
	_build_mail_ui(layer)
	_build_bag_ui(layer)
	_build_city_ui(layer)
	_build_chat_ui(layer)
	_build_sys_menu_ui(layer)
	_build_auth_ui(layer)
	net.moved.connect(on_move)
	net.area.connect(on_area)
	net.reset.connect(clear_others)
	net.auth_state_changed.connect(_on_auth_state_changed)
	net.servers_loaded.connect(_on_servers_loaded)
	net.characters_loaded.connect(_on_characters_loaded)
	net.entered_world.connect(_on_entered_world)
	net.auth_error.connect(_on_auth_error)
	net.mails_loaded.connect(_on_mails_loaded)
	net.mail_detail_loaded.connect(_on_mail_detail_loaded)
	net.mail_badge_updated.connect(_on_mail_badge_updated)
	net.inventory_loaded.connect(_on_inventory_loaded)
	net.chat_received.connect(_on_chat_received)
	net.skill_cast_result.connect(_on_skill_cast_result)
	net.combat_action_result.connect(_on_combat_action_result)
	net.combat_event_pushed.connect(_on_combat_event_pushed)
	net.respawned.connect(_on_respawned)
	net.quests_loaded.connect(_on_quests_loaded)
	net.mount_changed.connect(_on_mount_changed)
	net.cities_loaded.connect(_on_cities_loaded)
	net.city_teleported.connect(_on_city_teleported)
	net.red_dots_updated.connect(_on_red_dots_updated)
	net.gameplay_notice.connect(_on_gameplay_notice)
	add_child(net)

func _on_gameplay_notice(msg: String):
	last_notice = msg
	if hero != null and (msg.contains("无法攻击") or msg.contains("安全区") or msg.contains("距离") or msg.contains("冷却") or msg.contains("阵亡") or msg.contains("骑乘") or msg.contains("code 409")):
		_spawn_floating_text(hero.position + Vector3(0, 0.3, 0), msg.split(" (code")[0], Color("fde047"))

func _build_zone_banner_ui(layer: CanvasLayer):
	zone_banner_panel = ColorRect.new()
	zone_banner_panel.color = Color(0.04, 0.16, 0.22, 0.90)
	zone_banner_panel.position = Vector2(360, 96)
	zone_banner_panel.size = Vector2(560, 48)
	zone_banner_panel.visible = false
	zone_banner_panel.mouse_filter = Control.MOUSE_FILTER_IGNORE
	layer.add_child(zone_banner_panel)
	zone_banner_label = Label.new()
	zone_banner_label.position = Vector2(12, 10)
	zone_banner_label.size = Vector2(536, 28)
	zone_banner_label.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	zone_banner_label.add_theme_font_size_override("font_size", 18)
	zone_banner_label.mouse_filter = Control.MOUSE_FILTER_IGNORE
	zone_banner_panel.add_child(zone_banner_label)

func _show_zone_banner(entering_safe: bool):
	if zone_banner_panel == null or zone_banner_label == null:
		return
	if entering_safe:
		zone_banner_panel.color = Color(0.04, 0.20, 0.28, 0.92)
		zone_banner_label.modulate = Color("a5f3fc")
		zone_banner_label.text = "🛡 已进入安全区 — 受到庇护（禁止 PvP）"
		if hero != null:
			_spawn_floating_text(hero.position + Vector3(0, 0.4, 0), "进入安全区", Color("67e8f9"))
	else:
		zone_banner_panel.color = Color(0.32, 0.08, 0.06, 0.92)
		zone_banner_label.modulate = Color("fca5a5")
		zone_banner_label.text = "⚔ 已离开安全区 — 进入野外（开放阵营 PvP）"
		if hero != null:
			_spawn_floating_text(hero.position + Vector3(0, 0.4, 0), "离开安全区 (PvP)", Color("f87171"))
	zone_banner_panel.modulate.a = 1.0
	zone_banner_panel.visible = true
	zone_banner_timer = 3.2

func _build_mail_ui(layer: CanvasLayer):
	mail_panel = ColorRect.new()
	mail_panel.color = Color(0.04, 0.07, 0.11, 0.93)
	mail_panel.position = Vector2(440, 80)
	mail_panel.size = Vector2(480, 560)
	mail_panel.visible = false
	layer.add_child(mail_panel)
	var box_v := VBoxContainer.new()
	box_v.position = Vector2(16, 12)
	box_v.size = Vector2(448, 536)
	mail_panel.add_child(box_v)
	var mail_hdr_row := HBoxContainer.new()
	box_v.add_child(mail_hdr_row)
	var hdr := Label.new()
	hdr.text = "MAILBOX [M]"
	hdr.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	hdr.add_theme_font_size_override("font_size", 18)
	mail_hdr_row.add_child(hdr)
	var b_mail_close := Button.new()
	b_mail_close.text = "X"
	b_mail_close.custom_minimum_size = Vector2(30, 0)
	b_mail_close.pressed.connect(_close_mail)
	mail_hdr_row.add_child(b_mail_close)
	mail_list = ItemList.new()
	mail_list.custom_minimum_size = Vector2(440, 180)
	mail_list.item_selected.connect(func(idx: int):
		if idx >= 0 and idx < known_mails.size():
			net.read_mail(int(known_mails[idx]["id"]))
	)
	box_v.add_child(mail_list)
	mail_body_label = Label.new()
	mail_body_label.custom_minimum_size = Vector2(440, 120)
	mail_body_label.autowrap_mode = TextServer.AUTOWRAP_WORD
	box_v.add_child(mail_body_label)
	var btns := HBoxContainer.new()
	box_v.add_child(btns)
	var b_claim := Button.new()
	b_claim.text = "Claim"
	b_claim.pressed.connect(func():
		var sel := mail_list.get_selected_items()
		if not sel.is_empty():
			net.claim_mail(int(known_mails[sel[0]]["id"]))
	)
	btns.add_child(b_claim)
	var b_all := Button.new()
	b_all.text = "Claim All"
	b_all.pressed.connect(func(): net.claim_all_mails())
	btns.add_child(b_all)
	var b_del := Button.new()
	b_del.text = "Delete"
	b_del.pressed.connect(func():
		var sel := mail_list.get_selected_items()
		if not sel.is_empty():
			net.delete_mail(int(known_mails[sel[0]]["id"]))
	)
	btns.add_child(b_del)
	var b_clean := Button.new()
	b_clean.text = "Clean Read"
	b_clean.pressed.connect(func(): net.delete_read_mails())
	btns.add_child(b_clean)

	var comp_title := Label.new()
	comp_title.text = "Send Player Mail / Gold"
	box_v.add_child(comp_title)
	var comp_row1 := HBoxContainer.new()
	box_v.add_child(comp_row1)
	mail_to_input = LineEdit.new()
	mail_to_input.placeholder_text = "To Char ID"
	mail_to_input.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	comp_row1.add_child(mail_to_input)
	mail_gold_input = LineEdit.new()
	mail_gold_input.placeholder_text = "Gold"
	mail_gold_input.text = "0"
	mail_gold_input.custom_minimum_size = Vector2(90, 0)
	comp_row1.add_child(mail_gold_input)
	mail_title_input = LineEdit.new()
	mail_title_input.placeholder_text = "Title"
	box_v.add_child(mail_title_input)
	var comp_row2 := HBoxContainer.new()
	box_v.add_child(comp_row2)
	mail_content_input = LineEdit.new()
	mail_content_input.placeholder_text = "Message..."
	mail_content_input.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	comp_row2.add_child(mail_content_input)
	var b_send := Button.new()
	b_send.text = "Send"
	b_send.pressed.connect(func():
		var to_id := int(mail_to_input.text)
		if to_id > 0:
			net.send_player_mail(to_id, mail_title_input.text, mail_content_input.text, int(mail_gold_input.text))
			mail_content_input.text = ""
	)
	comp_row2.add_child(b_send)

func _build_bag_ui(layer: CanvasLayer):
	bag_panel = ColorRect.new()
	bag_panel.color = Color(0.04, 0.07, 0.11, 0.95)
	bag_panel.position = Vector2(430, 96)
	bag_panel.size = Vector2(460, 480)
	bag_panel.visible = false
	layer.add_child(bag_panel)
	var v := VBoxContainer.new()
	v.position = Vector2(16, 12)
	v.size = Vector2(428, 456)
	bag_panel.add_child(v)
	var bag_hdr_row := HBoxContainer.new()
	v.add_child(bag_hdr_row)
	var hdr := Label.new()
	hdr.text = "背包与装备栏 [I]"
	hdr.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	hdr.add_theme_font_size_override("font_size", 18)
	bag_hdr_row.add_child(hdr)
	var b_bag_close := Button.new()
	b_bag_close.text = "X"
	b_bag_close.custom_minimum_size = Vector2(30, 0)
	b_bag_close.focus_mode = Control.FOCUS_NONE
	b_bag_close.pressed.connect(_close_bag)
	bag_hdr_row.add_child(b_bag_close)

	bag_stats_label = Label.new()
	bag_stats_label.text = "HP: --  ATK: --  DEF: --  SPD: --"
	bag_stats_label.modulate = Color("d8f3dc")
	v.add_child(bag_stats_label)

	var eq_lbl := Label.new()
	eq_lbl.text = "角色装备格（点击已穿戴装备可直接卸下）:"
	eq_lbl.add_theme_font_size_override("font_size", 14)
	eq_lbl.modulate = Color("f6d365")
	v.add_child(eq_lbl)

	var slot_defs := [
		["weapon", "武器槽"],
		["armor", "护甲槽"],
		["boots", "战靴槽"],
	]
	for sd in slot_defs:
		var skey: String = str(sd[0])
		var sname: String = str(sd[1])
		var sbtn := Button.new()
		sbtn.text = "[%s] 空 (未穿戴)" % sname
		sbtn.alignment = HORIZONTAL_ALIGNMENT_LEFT
		sbtn.custom_minimum_size = Vector2(420, 32)
		sbtn.focus_mode = Control.FOCUS_NONE
		sbtn.disabled = true
		sbtn.pressed.connect(func():
			net.unequip_item(skey)
		)
		v.add_child(sbtn)
		equip_slot_btns[skey] = sbtn

	var bg_lbl := Label.new()
	bg_lbl.text = "背包物品（双击使用/穿戴，支持分类/整理/加锁）:"
	bg_lbl.add_theme_font_size_override("font_size", 14)
	bg_lbl.modulate = Color("93c5fd")
	v.add_child(bg_lbl)

	bag_list = ItemList.new()
	bag_list.custom_minimum_size = Vector2(420, 195)
	bag_list.item_activated.connect(func(idx: int):
		if idx >= 0 and idx < known_bag.size():
			var uid: int = int(known_bag[idx].get("uid", 0))
			if uid > 0:
				net.use_item(uid, 1)
	)
	v.add_child(bag_list)

	var btns := HBoxContainer.new()
	v.add_child(btns)
	var b_use := Button.new()
	b_use.text = "使用 / 穿戴"
	b_use.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	b_use.focus_mode = Control.FOCUS_NONE
	b_use.pressed.connect(func():
		var sel := bag_list.get_selected_items()
		if sel.is_empty():
			last_notice = "请先在背包中点选一件物品"
			return
		net.use_item(int(known_bag[sel[0]].get("uid", 0)), 1)
	)
	btns.add_child(b_use)
	var b_sort := Button.new()
	b_sort.text = "整理背包"
	b_sort.focus_mode = Control.FOCUS_NONE
	b_sort.pressed.connect(func():
		net.sort_bag(0)
	)
	btns.add_child(b_sort)
	var b_lock := Button.new()
	b_lock.text = "锁/解锁"
	b_lock.focus_mode = Control.FOCUS_NONE
	b_lock.pressed.connect(func():
		var sel := bag_list.get_selected_items()
		if sel.is_empty():
			return
		var it: Dictionary = known_bag[sel[0]]
		net.lock_item(int(it.get("uid", 0)), not bool(it.get("locked", false)))
	)
	btns.add_child(b_lock)
	var b_un_all := Button.new()
	b_un_all.text = "全部卸下"
	b_un_all.focus_mode = Control.FOCUS_NONE
	b_un_all.pressed.connect(func():
		for it in known_equipped:
			var sl: String = str(it.get("slot", ""))
			if not sl.is_empty():
				net.unequip_item(sl)
	)
	btns.add_child(b_un_all)

func _on_inventory_loaded(data: Dictionary):
	known_bag = data.get("bag", [])
	known_equipped = data.get("equipped", [])
	var max_hp_v: int = int(data.get("max_hp", 1000))
	var spd_v: int = int(data.get("speed_cm", 600))
	var wm_v: int = int(data.get("weapon_model", 1))
	if max_hp_v > 0:
		combat_max_hp = max_hp_v
		if combat_hp > combat_max_hp:
			combat_hp = combat_max_hp
	if spd_v > 0:
		hero_speed_cm = spd_v
	hero_weapon_model = wm_v
	apply_entity_visuals(hero, hero_faction, false, hero_weapon_model, hero_mount_id, combat_hp, combat_max_hp, hero_name)
	bag_stats_label.text = "HP:%d  ATK:%d  DEF:%d  SPD:%dcm/s" % [
		max_hp_v, int(data.get("attack", 0)),
		int(data.get("defense", 0)), spd_v
	]
	var slot_labels := {"weapon": "武器槽", "armor": "护甲槽", "boots": "战靴槽"}
	var eq_by_slot := {}
	for it in known_equipped:
		var slot_s: String = str(it.get("slot", ""))
		eq_by_slot[slot_s] = it
	for skey in ["weapon", "armor", "boots"]:
		if equip_slot_btns.has(skey):
			var btn: Button = equip_slot_btns[skey]
			var sname: String = str(slot_labels.get(skey, skey))
			if eq_by_slot.has(skey):
				var it: Dictionary = eq_by_slot[skey]
				var tid: int = int(it.get("template_id", 0))
				btn.text = "[%s] %s   (点击卸下)" % [sname, item_display_name(tid)]
				btn.disabled = false
			else:
				btn.text = "[%s] 空 (未穿戴)" % sname
				btn.disabled = true
	bag_list.clear()
	var cat_tags := {1: "[装备]", 2: "[消耗]", 3: "[材料]", 4: "[任务]", 5: "[货币]"}
	for it in known_bag:
		var tid: int = int(it.get("template_id", 0))
		var cnt: int = int(it.get("count", 1))
		var cat: int = int(it.get("category", 0))
		var tag: String = str(cat_tags.get(cat, "[物品]"))
		var flags := ""
		if bool(it.get("locked", false)):
			flags += "[锁]"
		if bool(it.get("bound", false)):
			flags += "[绑]"
		bag_list.add_item("%s%s %s x%d" % [tag, flags, item_display_name(tid), cnt])

func _build_chat_ui(layer: CanvasLayer):
	chat_panel = ColorRect.new()
	chat_panel.color = Color(0.02, 0.05, 0.08, 0.72)
	chat_panel.position = Vector2(18, 520)
	chat_panel.size = Vector2(410, 150)
	layer.add_child(chat_panel)
	var v := VBoxContainer.new()
	v.position = Vector2(8, 6)
	v.size = Vector2(394, 138)
	chat_panel.add_child(v)
	chat_log_label = Label.new()
	chat_log_label.custom_minimum_size = Vector2(390, 96)
	chat_log_label.autowrap_mode = TextServer.AUTOWRAP_WORD
	chat_log_label.add_theme_font_size_override("font_size", 13)
	chat_log_label.text = "[system] Press Enter to chat (/w <charId> <msg> for whisper)"
	v.add_child(chat_log_label)
	chat_input = LineEdit.new()
	chat_input.placeholder_text = "Enter to chat..."
	chat_input.text_submitted.connect(func(txt: String):
		net.send_chat(txt)
		chat_input.text = ""
		chat_input.release_focus()
	)
	v.add_child(chat_input)

func _on_chat_received(line: String):
	chat_lines.append(line)
	if chat_lines.size() > 5:
		chat_lines.pop_front()
	if chat_log_label != null:
		chat_log_label.text = "\n".join(PackedStringArray(chat_lines))

func _on_mails_loaded(data: Dictionary):
	known_mails = data.get("headers", [])
	mail_list.clear()
	for m in known_mails:
		var flags := ""
		if not m.get("read", false): flags += "[NEW] "
		if m.get("has_attachments", false) and not m.get("claimed", false): flags += "[GIFT] "
		mail_list.add_item("%s%s (%s)" % [flags, str(m.get("title", "")), str(m.get("from_name", ""))])

func _on_mail_detail_loaded(detail: Dictionary):
	var h: Dictionary = detail.get("header", {})
	mail_body_label.text = "%s\nFrom: %s  Gold: %d  Gems: %d\n\n%s" % [
		str(h.get("title", "")), str(h.get("from_name", "")),
		int(h.get("gold", 0)), int(h.get("gems", 0)), str(detail.get("content", ""))
	]

func _on_mail_badge_updated(unread: int, unclaimed: int):
	mail_unread = unread
	mail_unclaimed = unclaimed

func _build_combat_ui(layer: CanvasLayer):
	# Top-center target HP frame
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

	# Stamina (精力) & Poise (定力) bars above hotbar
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

	# GAS Active Buff / Tag strip & Cast Windup Progress Bar above skill hotbar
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

	# Bottom-center skill hotbar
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
		[SKILL_ID_SLASH, "[1] 斩击"],
		[SKILL_ID_BATTLECRY, "[2] 战吼"],
		[SKILL_ID_MEND, "[3] 自愈"],
		[SKILL_ID_PYROBLAST, "[4] 火球"],
		[SKILL_SLOT_PARRY, "[E] 弹反"],
		[SKILL_SLOT_DODGE, "[Shift] 闪避"],
		[SKILL_SLOT_KIPULSE, "[C] 残心"],
		[SKILL_SLOT_RESPAWN, "[R] 复活"],
		[SKILL_SLOT_MOUNT, "[G] 坐骑"],
	]
	for sp in specs:
		var sid: int = int(sp[0])
		var lbl_txt: String = str(sp[1])
		var btn := Button.new()
		btn.text = lbl_txt
		btn.size_flags_horizontal = Control.SIZE_EXPAND_FILL
		btn.focus_mode = Control.FOCUS_NONE
		btn.pressed.connect(func(): _trigger_hotbar_action(sid))
		row.add_child(btn)
		skill_btns[sid] = btn

	# Centered death banner
	death_panel = ColorRect.new()
	death_panel.color = Color(0.28, 0.04, 0.05, 0.90)
	death_panel.position = Vector2(450, 290)
	death_panel.size = Vector2(380, 110)
	death_panel.visible = false
	layer.add_child(death_panel)
	var dv := VBoxContainer.new()
	dv.position = Vector2(20, 16)
	dv.size = Vector2(340, 78)
	death_panel.add_child(dv)
	var dlbl := Label.new()
	dlbl.text = "你已阵亡 — 点击或按 [4] 复活"
	dlbl.horizontal_alignment = HORIZONTAL_ALIGNMENT_CENTER
	dlbl.add_theme_font_size_override("font_size", 18)
	dv.add_child(dlbl)
	var dbtn := Button.new()
	dbtn.text = "立即复活 Respawn [4]"
	dbtn.focus_mode = Control.FOCUS_NONE
	dbtn.pressed.connect(func(): net.respawn_self())
	dv.add_child(dbtn)

func _build_quest_tracker_ui(layer: CanvasLayer):
	quest_panel = ColorRect.new()
	quest_panel.color = Color(0.035, 0.08, 0.11, 0.86)
	quest_panel.position = Vector2(1010, 236)
	quest_panel.size = Vector2(250, 134)
	layer.add_child(quest_panel)
	var qv := VBoxContainer.new()
	qv.position = Vector2(12, 10)
	qv.size = Vector2(226, 114)
	quest_panel.add_child(qv)
	var qhdr := Label.new()
	qhdr.text = "QUEST TRACKER [Q]"
	qhdr.add_theme_font_size_override("font_size", 14)
	qhdr.modulate = Color("f6d365")
	qv.add_child(qhdr)
	quest_title_label = Label.new()
	quest_title_label.text = "Clear Frontier Patrol"
	quest_title_label.add_theme_font_size_override("font_size", 14)
	qv.add_child(quest_title_label)
	quest_prog_label = Label.new()
	quest_prog_label.text = "未接取 (0 / 2)"
	quest_prog_label.add_theme_font_size_override("font_size", 13)
	quest_prog_label.modulate = Color("cfe8d5")
	qv.add_child(quest_prog_label)
	quest_action_btn = Button.new()
	quest_action_btn.text = "接取任务 Accept [Q]"
	quest_action_btn.focus_mode = Control.FOCUS_NONE
	quest_action_btn.pressed.connect(_on_quest_action_pressed)
	qv.add_child(quest_action_btn)

func _on_quest_action_pressed():
	if known_quests.is_empty():
		net.accept_default_quest()
		return
	var q: Dictionary = known_quests[0]
	var qid: String = str(q.get("quest_id", "q_frontier_hunt"))
	if not bool(q.get("accepted", false)):
		net.accept_quest(qid)
	elif bool(q.get("completed", false)) and not bool(q.get("claimed", false)):
		net.claim_quest(qid)

func _on_quests_loaded(quests: Array):
	known_quests = quests
	if quests.is_empty():
		return
	var q: Dictionary = quests[0]
	var title: String = str(q.get("title", "Clear Frontier Patrol"))
	var kills: int = int(q.get("kills", 0))
	var req_k: int = int(q.get("required_kills", 2))
	var accepted: bool = bool(q.get("accepted", false))
	var completed: bool = bool(q.get("completed", false))
	var claimed: bool = bool(q.get("claimed", false))
	quest_title_label.text = title
	if claimed:
		quest_status = "%s: 完成" % title
		quest_prog_label.text = "已完成 (%d / %d) ✓" % [kills, req_k]
		quest_action_btn.text = "已领取奖励 ✓"
		quest_action_btn.disabled = true
	elif completed:
		quest_status = "%s: 可领奖!" % title
		quest_prog_label.text = "击杀巡逻兵 (%d / %d) 可领奖!" % [kills, req_k]
		quest_action_btn.text = "领奖 (+500G + 边境大剑)"
		quest_action_btn.disabled = false
	elif accepted:
		quest_status = "%s: %d/%d" % [title, kills, req_k]
		quest_prog_label.text = "击杀巡逻兵: %d / %d" % [kills, req_k]
		quest_action_btn.text = "进行中 (击败巡逻NPC)"
		quest_action_btn.disabled = true
	else:
		quest_status = "%s: 未接取" % title
		quest_prog_label.text = "奖励: 500金币 + 边境大剑"
		quest_action_btn.text = "接取任务 Accept [Q]"
		quest_action_btn.disabled = false

func _on_mount_changed(mount_id: int, speed_cm: int):
	hero_mount_id = mount_id
	mounted = (mount_id > 0)
	if speed_cm > 0:
		hero_speed_cm = speed_cm
	apply_entity_visuals(hero, hero_faction, false, hero_weapon_model, hero_mount_id, combat_hp, combat_max_hp, hero_name)

func _can_spawn_vfx(tier := CUE_TIER_HERO) -> bool:
	if tier == CUE_TIER_HERO:
		if vfx_items.size() >= MAX_ACTIVE_VFX + 8:
			return false
		return true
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
	var inst := mesh(self, arc, origin + Vector3(0, 1.05, 0), Color("5eead4"))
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
	var inst := mesh(self, sh, origin + Vector3(0, 0.25, 0), color)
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
	var next_idx: int = (cur_idx + 1) % candidates.size()
	_select_target_key(str(candidates[next_idx]["key"]))

func _pick_target_at_screen(screen_pos: Vector2):
	var best_key := ""
	var best_px := 58.0
	for k in others:
		var b: Node3D = others[k]["body"]
		var world_pt: Vector3 = b.global_position + Vector3(0, 1.0, 0)
		if camera.is_position_behind(world_pt):
			continue
		var proj: Vector2 = camera.unproject_position(world_pt)
		var d: float = proj.distance_to(screen_pos)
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
	# 原子状态受控门禁：沉默/眩晕/缴械时禁用主动技能
	if slot == SKILL_ID_SLASH and (hero_action_mask & ACT_NO_BASIC_ATTACK) != 0:
		_on_gameplay_notice("受控/缴械状态，无法普攻")
		return
	if slot != SKILL_ID_SLASH and (hero_action_mask & ACT_NO_CAST_ACTIVE) != 0:
		_on_gameplay_notice("受控/沉默状态，无法释放技能")
		return
	# 200ms 动作预输入缓冲：若正在吟唱读条中，写入单槽缓冲等待完成后自动无缝衔接
	if active_cast_skill != 0:
		buffered_action = {"kind": "skill", "id": slot, "expires_ms": now_ms + INPUT_BUFFER_WINDOW_MS}
		return
	if int(skill_cd_until.get(slot, 0)) > now_ms:
		return
	if slot == SKILL_ID_SLASH or slot == SKILL_ID_PYROBLAST:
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
		var tpos: Vector3 = (entry["body"] as Node3D).position
		var face_dir := tpos - hero.position
		if face_dir.length() > 0.05:
			hero.rotation.y = atan2(-face_dir.x, -face_dir.z)
		if slot == SKILL_ID_SLASH:
			_cancel_active_cast("")
			skill_cd_until[SKILL_ID_SLASH] = now_ms + 1500
			_spawn_slash_vfx(hero.position, hero.rotation.y)
			net.select_and_cast(tid, is_npc, SKILL_ID_SLASH, hero.rotation.y)
		else:
			# Skill 4: Pyroblast with 400ms GAS cast windup (interruptible by moving)
			active_cast_skill = SKILL_ID_PYROBLAST
			active_cast_label = "火球术 Pyroblast"
			active_cast_target_id = tid
			active_cast_target_npc = is_npc
			active_cast_start_ms = now_ms
			active_cast_duration_ms = PYROBLAST_WINDUP_MS
			_spawn_ring_vfx(hero.position, Color("fb923c"), 2.2)
	elif slot == SKILL_ID_BATTLECRY:
		skill_cd_until[SKILL_ID_BATTLECRY] = now_ms + BATTLECRY_BUFF_DURATION_MS
		battlecry_buff_until_ms = now_ms + BATTLECRY_BUFF_DURATION_MS
		_spawn_ring_vfx(hero.position, Color("f6c343"), 3.6)
		_spawn_floating_text(hero.position, "战吼 ATK+40!", Color("ffd54f"))
		net.cast_self_skill(SKILL_ID_BATTLECRY, hero.rotation.y)
	elif slot == SKILL_ID_MEND:
		skill_cd_until[SKILL_ID_MEND] = now_ms + 5000
		_spawn_ring_vfx(hero.position, Color("4ade80"), 2.8)
		net.cast_self_skill(SKILL_ID_MEND, hero.rotation.y)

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
		# 客户端主动冲锋/闪避预测：沿朝向前冲 3m，服务端 Move/CombatEventPush 平滑校正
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
					var dest := Vector3(float(motion.get("dest_x", 0)) / 100.0, terrain_height(float(motion.get("dest_x", 0)) / 100.0, float(motion.get("dest_y", 0)) / 100.0), float(motion.get("dest_y", 0)) / 100.0)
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
				var broken_now := (kind == COMBAT_EV_POISE_BREAK) or (int(oe.get("poise", 1)) <= 0 and int(oe.get("max_poise", 0)) > 0)
				oe["broken"] = broken_now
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
	var cdead: bool = bool(res.get("caster_dead", false))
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
	combat_dead = cdead
	if death_panel != null:
		death_panel.visible = combat_dead
	apply_entity_visuals(hero, hero_faction, false, hero_weapon_model, hero_mount_id, combat_hp, combat_max_hp, hero_name)
	var tkey := ("NPC " if t_npc else "P ") + str(tid)
	if others.has(tkey):
		var e: Dictionary = others[tkey]
		if tmax > 0:
			e["max_hp"] = tmax
			e["hp"] = thp
			e["local_hit_ms"] = Time.get_ticks_msec()
			apply_entity_visuals(e["body"], int(e.get("faction", 3 if t_npc else 1)), t_npc, int(e.get("weapon_model", 1)), int(e.get("mount_id", 0)), thp, tmax, str(e.get("title", tkey)))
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
	var spawn_vec := Vector3(rx, terrain_height(rx, rz), rz)
	net.pending_inputs.clear()
	goal = spawn_vec
	hero.position = spawn_vec
	if death_panel != null:
		death_panel.visible = false
	_spawn_ring_vfx(hero.position, Color("60a5fa"), 3.2)
	_spawn_floating_text(hero.position, "安全区复活!", Color("93c5fd"))
	apply_entity_visuals(hero, hero_faction, false, hero_weapon_model, hero_mount_id, combat_hp, combat_max_hp, hero_name)
	net.step(Vector2i.ZERO)

func _build_city_ui(layer: CanvasLayer):
	city_panel = ColorRect.new()
	city_panel.color = Color(0.04, 0.08, 0.13, 0.94)
	city_panel.position = Vector2(360, 110)
	city_panel.size = Vector2(560, 440)
	city_panel.visible = false
	layer.add_child(city_panel)
	var v := VBoxContainer.new()
	v.position = Vector2(14, 12)
	v.size = Vector2(532, 416)
	city_panel.add_child(v)
	var hdr := HBoxContainer.new()
	var title := Label.new()
	title.text = "多主城自由传送 & 溢出卫星城镇 [T]"
	title.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	title.add_theme_font_size_override("font_size", 16)
	title.modulate = Color("7dd3fc")
	hdr.add_child(title)
	var close_btn := Button.new()
	close_btn.text = "X"
	close_btn.pressed.connect(_close_city)
	hdr.add_child(close_btn)
	v.add_child(hdr)

	city_info_label = Label.new()
	city_info_label.text = "点击刷新加载主城实时负载..."
	city_info_label.add_theme_font_size_override("font_size", 12)
	city_info_label.modulate = Color("cbd5e1")
	v.add_child(city_info_label)

	city_list = ItemList.new()
	city_list.custom_minimum_size = Vector2(528, 280)
	v.add_child(city_list)

	var opt_row := HBoxContainer.new()
	city_auto_fallback_cb = CheckBox.new()
	city_auto_fallback_cb.text = "主城爆满时自动导流至开放中卫星城镇/空闲主城"
	city_auto_fallback_cb.button_pressed = true
	city_auto_fallback_cb.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	opt_row.add_child(city_auto_fallback_cb)
	v.add_child(opt_row)

	var btn_row := HBoxContainer.new()
	var refresh_btn := Button.new()
	refresh_btn.text = "刷新负载"
	refresh_btn.pressed.connect(func(): net.list_cities())
	btn_row.add_child(refresh_btn)
	var tp_btn := Button.new()
	tp_btn.text = "立即传送选中目标"
	tp_btn.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	tp_btn.pressed.connect(func():
		var sel := city_list.get_selected_items()
		if sel.is_empty():
			return
		var idx: int = int(sel[0])
		if idx >= 0 and idx < known_city_targets.size():
			var item: Dictionary = known_city_targets[idx]
			net.teleport_city(str(item.get("id", "")), city_auto_fallback_cb.button_pressed)
	)
	btn_row.add_child(tp_btn)
	v.add_child(btn_row)

func _close_city():
	city_visible = false
	if city_panel != null:
		city_panel.visible = false

func _on_cities_loaded(data: Dictionary):
	known_city_targets.clear()
	if city_list == null:
		return
	city_list.clear()
	var rec_id: String = str(data.get("recommended_city_id", ""))
	if city_info_label != null:
		city_info_label.text = "世界: %s | 推荐空闲主城: %s | 无位面唯一大世界（满载自动开放周边城镇服务）" % [str(data.get("world_id", "")), rec_id]
	for c in data.get("cities", []):
		var cid: String = str(c.get("city_id", ""))
		var cname: String = str(c.get("name", cid))
		var load_lv: String = str(c.get("load_level", "idle"))
		var ov: String = str(c.get("overflow_state", "idle"))
		var rec_tag := " [推荐]" if cid == rec_id else ""
		var ov_tag := ""
		if ov == "active":
			ov_tag = " | 卫星城镇已开临时集市"
		elif ov == "closing":
			ov_tag = " | 卫星城镇收摊倒计时"
		var line := "[主城] %s%s (%d/%d, %s) (%d,%d)%s" % [
			cname, rec_tag, int(c.get("population", 0)), int(c.get("capacity", 0)),
			load_lv, int(c.get("spawn_x", 0)), int(c.get("spawn_y", 0)), ov_tag,
		]
		known_city_targets.append({"id": cid, "kind": "city"})
		city_list.add_item(line)
	for s in data.get("satellites", []):
		var tid: String = str(s.get("town_id", ""))
		var tname: String = str(s.get("name", tid))
		var active: bool = bool(s.get("active", false))
		var closing: bool = bool(s.get("closing", false))
		var status_txt := "未开放"
		if closing:
			status_txt = "收摊倒计时中"
		elif active:
			status_txt = "临时集市开放中: " + ",".join(PackedStringArray(s.get("open_services", [])))
		var sline := "  ↳ [卫星城镇] %s (归属:%s) (%d,%d) [%s]" % [
			tname, str(s.get("parent_city_id", "")), int(s.get("spawn_x", 0)), int(s.get("spawn_y", 0)), status_txt,
		]
		known_city_targets.append({"id": tid, "kind": "satellite"})
		city_list.add_item(sline)

func _on_city_teleported(res: Dictionary):
	var rx: float = float(res.get("x", 0)) / 100.0
	var rz: float = float(res.get("y", 0)) / 100.0
	var dst := Vector3(rx, terrain_height(rx, rz), rz)
	net.pending_inputs.clear()
	goal = dst
	if hero != null:
		hero.position = dst
		_spawn_ring_vfx(hero.position, Color("38bdf8"), 3.4)
		_spawn_floating_text(hero.position, "传送: %s" % str(res.get("actual_target_name", "")), Color("7dd3fc"))
	_close_city()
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
	var base_labels := {
		SKILL_ID_SLASH: "[1] 斩击",
		SKILL_ID_BATTLECRY: "[2] 战吼",
		SKILL_ID_MEND: "[3] 治疗",
		SKILL_ID_PYROBLAST: "[4] 火球",
	}
	for sid in [SKILL_ID_SLASH, SKILL_ID_BATTLECRY, SKILL_ID_MEND, SKILL_ID_PYROBLAST]:
		if skill_btns.has(sid):
			var btn: Button = skill_btns[sid]
			var rem: int = int(skill_cd_until.get(sid, 0)) - now_ms
			var cc_blocked: bool = ((sid == SKILL_ID_SLASH and (hero_action_mask & ACT_NO_BASIC_ATTACK) != 0) or (sid != SKILL_ID_SLASH and (hero_action_mask & ACT_NO_CAST_ACTIVE) != 0))
			if cc_blocked:
				btn.text = "[%d] 受控" % sid
				btn.disabled = true
				btn.modulate = Color(0.55, 0.55, 0.62)
			elif (sid == SKILL_ID_SLASH or sid == SKILL_ID_PYROBLAST) and mounted:
				btn.text = "[%d] 下马可攻" % sid
				btn.disabled = true
				btn.modulate = Color(0.7, 0.7, 0.7)
			elif rem > 0:
				btn.text = "%s (%.1fs)" % [base_labels[sid], float(rem) / 1000.0]
				btn.disabled = false
				btn.modulate = Color(0.85, 0.85, 0.9)
			else:
				btn.text = base_labels[sid]
				btn.disabled = false
				# 目标破防失衡时高亮斩击提示可处决
				var tgt_broken := (not selected_target_key.is_empty() and others.has(selected_target_key) and bool(others[selected_target_key].get("broken", false)))
				btn.modulate = Color("fde047") if (sid == SKILL_ID_SLASH and tgt_broken) else Color(1, 1, 1)
	if skill_btns.has(SKILL_SLOT_PARRY):
		var pbtn: Button = skill_btns[SKILL_SLOT_PARRY]
		pbtn.modulate = Color("fde047") if (hero_defense_mask & DEF_PERFECT_PARRY) != 0 else Color(1, 1, 1)
	if skill_btns.has(SKILL_SLOT_DODGE):
		var dbtn: Button = skill_btns[SKILL_SLOT_DODGE]
		var dodge_blocked := (hero_action_mask & (ACT_NO_MOVE | ACT_NO_CAST_MOVEMENT)) != 0
		dbtn.disabled = dodge_blocked
		dbtn.modulate = Color(0.55, 0.55, 0.62) if dodge_blocked else Color(1, 1, 1)
	if stamina_bar_fill != null:
		var s_ratio := clampf(float(hero_stamina) / float(maxi(1, hero_max_stamina)), 0.0, 1.0)
		stamina_bar_fill.size.x = RESOURCE_BAR_WIDTH * s_ratio
	if poise_bar_fill != null:
		var p_ratio := clampf(float(hero_poise) / float(maxi(1, hero_max_poise)), 0.0, 1.0)
		poise_bar_fill.size.x = RESOURCE_BAR_WIDTH * p_ratio
	if resource_label != null:
		resource_label.text = "精力 %d/%d   |   定力 %d/%d" % [hero_stamina, hero_max_stamina, hero_poise, hero_max_poise]
	if skill_btns.has(SKILL_SLOT_RESPAWN):
		(skill_btns[SKILL_SLOT_RESPAWN] as Button).disabled = not combat_dead
	if skill_btns.has(SKILL_SLOT_MOUNT):
		(skill_btns[SKILL_SLOT_MOUNT] as Button).text = "[G] 下马" if mounted else "[G] 坐骑"

	# Update GAS CastBar progress and fire completed windup skill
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
			skill_cd_until[sid] = now_ms + PYROBLAST_COOLDOWN_MS
			_spawn_ring_vfx(hero.position, Color("ef4444"), 4.2)
			net.select_and_cast(tid, tnpc, sid)
		elif cast_bar_panel != null:
			var frac: float = clampf(float(elapsed) / float(active_cast_duration_ms), 0.0, 1.0)
			cast_bar_panel.visible = true
			cast_bar_fill.size.x = CAST_BAR_INNER_WIDTH * frac
			var rem_s: float = maxf(0.0, float(active_cast_duration_ms - elapsed) / 1000.0)
			cast_bar_label.text = "%s 吟唱中... %.2fs" % [active_cast_label, rem_s]
	elif cast_bar_panel != null:
		cast_bar_panel.visible = false

	# Update GAS Active Buff & GameplayTag strip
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
		var dist_m: float = hero.position.distance_to(tb.position)
		target_name_label.text = "[%s] %s   (%.1fm)" % [faction_tag(fac, is_npc), str(e.get("title", selected_target_key)), dist_m]
		var ratio: float = clampf(float(hp_v) / float(max_v), 0.0, 1.0)
		target_hp_fill.size.x = 336.0 * ratio
		target_hp_fill.color = faction_color(fac, is_npc)
		target_hp_label.text = "%d / %d" % [hp_v, max_v]
		if target_poise_fill != null:
			var tp_v: int = int(e.get("poise", 100))
			var tp_max: int = maxi(1, int(e.get("max_poise", 100)))
			target_poise_fill.size.x = 336.0 * clampf(float(tp_v) / float(tp_max), 0.0, 1.0)

func _build_debug_overlay(layer: CanvasLayer):
	debug_panel = ColorRect.new()
	debug_panel.color = Color(0.02, 0.05, 0.08, 0.88)
	debug_panel.position = Vector2(20, 212)
	debug_panel.size = Vector2(440, 250)
	debug_panel.visible = false
	layer.add_child(debug_panel)
	debug_label = Label.new()
	debug_label.position = Vector2(12, 10)
	debug_label.add_theme_font_size_override("font_size", 14)
	debug_label.modulate = Color("d8f3dc")
	debug_panel.add_child(debug_label)
	var b_dbg_close := Button.new()
	b_dbg_close.text = "X"
	b_dbg_close.position = Vector2(404, 6)
	b_dbg_close.size = Vector2(30, 26)
	b_dbg_close.pressed.connect(_close_debug)
	debug_panel.add_child(b_dbg_close)

func _build_sys_menu_ui(layer: CanvasLayer):
	sys_menu_panel = ColorRect.new()
	sys_menu_panel.color = Color(0.03, 0.06, 0.10, 0.94)
	sys_menu_panel.position = Vector2(490, 240)
	sys_menu_panel.size = Vector2(300, 190)
	sys_menu_panel.visible = false
	layer.add_child(sys_menu_panel)
	var v := VBoxContainer.new()
	v.position = Vector2(18, 14)
	v.size = Vector2(264, 162)
	sys_menu_panel.add_child(v)
	var hdr_row := HBoxContainer.new()
	v.add_child(hdr_row)
	var title := Label.new()
	title.text = "MENU [ESC]"
	title.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	title.add_theme_font_size_override("font_size", 18)
	hdr_row.add_child(title)
	var b_close := Button.new()
	b_close.text = "X"
	b_close.custom_minimum_size = Vector2(30, 0)
	b_close.pressed.connect(_close_sys_menu)
	hdr_row.add_child(b_close)
	var b_resume := Button.new()
	b_resume.text = "Resume Game"
	b_resume.pressed.connect(_close_sys_menu)
	v.add_child(b_resume)
	var b_chars := Button.new()
	b_chars.text = "Return to Character Select"
	b_chars.pressed.connect(func():
		_close_all_panels()
		if net.formal_mode and net.joined:
			net.leave_world()
	)
	v.add_child(b_chars)

func _close_mail():
	mail_visible = false
	if mail_panel != null:
		mail_panel.visible = false

func _close_bag():
	bag_visible = false
	if bag_panel != null:
		bag_panel.visible = false

func _close_debug():
	debug_visible = false
	if debug_panel != null:
		debug_panel.visible = false

func _close_sys_menu():
	sys_menu_visible = false
	if sys_menu_panel != null:
		sys_menu_panel.visible = false

func _close_build_mode():
	build_mode = false
	if ghost_mesh != null:
		ghost_mesh.visible = false

func _close_all_panels():
	_close_mail()
	_close_bag()
	_close_debug()
	_close_sys_menu()
	_close_build_mode()

func _build_auth_ui(layer: CanvasLayer):
	auth_overlay = ColorRect.new()
	auth_overlay.color = Color(0.03, 0.06, 0.09, 0.92)
	auth_overlay.position = Vector2(390, 100)
	auth_overlay.size = Vector2(490, 490)
	auth_overlay.visible = false
	layer.add_child(auth_overlay)

	var root := VBoxContainer.new()
	root.position = Vector2(24, 20)
	root.size = Vector2(442, 450)
	auth_overlay.add_child(root)

	var title := Label.new()
	title.text = "GRAIN FRONTIER — ACCOUNT"
	title.add_theme_font_size_override("font_size", 20)
	root.add_child(title)

	auth_err_label = Label.new()
	auth_err_label.modulate = Color("ff8080")
	auth_err_label.autowrap_mode = TextServer.AUTOWRAP_WORD
	root.add_child(auth_err_label)

	# Login stage
	login_box = VBoxContainer.new()
	root.add_child(login_box)
	var preset_row := HBoxContainer.new()
	login_box.add_child(preset_row)
	var preset_lbl := Label.new()
	preset_lbl.text = "登录服:"
	preset_lbl.custom_minimum_size = Vector2(68, 0)
	preset_row.add_child(preset_lbl)
	auth_preset_select = OptionButton.new()
	auth_preset_select.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	for i in Config.AUTH_SERVERS.size():
		var item: Dictionary = Config.AUTH_SERVERS[i]
		auth_preset_select.add_item(str(item.get("label", item.get("url", ""))), i)
	var custom_idx: int = Config.AUTH_SERVERS.size()
	auth_preset_select.add_item("自定义地址 (手动输入)", custom_idx)
	auth_preset_select.item_selected.connect(func(idx: int):
		if idx >= 0 and idx < Config.AUTH_SERVERS.size():
			var chosen: Dictionary = Config.AUTH_SERVERS[idx]
			auth_url_input.text = str(chosen.get("url", ""))
		else:
			auth_url_input.grab_focus()
			auth_url_input.select_all()
	)
	preset_row.add_child(auth_preset_select)

	auth_url_input = LineEdit.new()
	auth_url_input.placeholder_text = "登录服务器地址 (例如 https://127.0.0.1:8443)"
	auth_url_input.text = Config.DEFAULT_AUTH_URL
	auth_url_input.text_changed.connect(func(txt: String):
		_sync_auth_preset_selection(txt)
	)
	login_box.add_child(auth_url_input)

	var net_row := HBoxContainer.new()
	login_box.add_child(net_row)
	var tr_lbl := Label.new()
	tr_lbl.text = "协议:"
	tr_lbl.custom_minimum_size = Vector2(52, 0)
	net_row.add_child(tr_lbl)
	transport_select = OptionButton.new()
	transport_select.add_item("TCP+TLS (PC推荐)", 0)
	transport_select.add_item("WSS (WebSocket)", 1)
	transport_select.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	transport_select.item_selected.connect(func(idx: int):
		net.set_transport_mode("tcp" if idx == 0 else "ws")
	)
	net_row.add_child(transport_select)
	insecure_tls_check = CheckBox.new()
	insecure_tls_check.text = "允许自签证书"
	insecure_tls_check.button_pressed = true
	insecure_tls_check.toggled.connect(func(pressed: bool):
		net.set_insecure_tls(pressed)
	)
	net_row.add_child(insecure_tls_check)

	user_input = LineEdit.new()
	user_input.placeholder_text = "Username (3-32 ASCII)"
	login_box.add_child(user_input)
	pass_input = LineEdit.new()
	pass_input.placeholder_text = "Password (8+ chars)"
	pass_input.secret = true
	login_box.add_child(pass_input)
	var login_btns := HBoxContainer.new()
	login_box.add_child(login_btns)
	var btn_login := Button.new()
	btn_login.text = "Login"
	btn_login.pressed.connect(func():
		auth_err_label.text = ""
		net.set_transport_mode("tcp" if transport_select.selected == 0 else "ws")
		net.set_insecure_tls(insecure_tls_check.button_pressed)
		net.login_account(auth_url_input.text, user_input.text, pass_input.text)
	)
	login_btns.add_child(btn_login)
	var btn_reg := Button.new()
	btn_reg.text = "Register"
	btn_reg.pressed.connect(func():
		auth_err_label.text = ""
		net.set_transport_mode("tcp" if transport_select.selected == 0 else "ws")
		net.set_insecure_tls(insecure_tls_check.button_pressed)
		net.register_account(auth_url_input.text, user_input.text, pass_input.text)
	)
	login_btns.add_child(btn_reg)

	# Server stage
	server_box = VBoxContainer.new()
	server_box.visible = false
	root.add_child(server_box)
	server_list = ItemList.new()
	server_list.custom_minimum_size = Vector2(380, 160)
	server_box.add_child(server_list)
	var srv_btns := HBoxContainer.new()
	server_box.add_child(srv_btns)
	var btn_conn := Button.new()
	btn_conn.text = "Connect Server"
	btn_conn.pressed.connect(func():
		var sel := server_list.get_selected_items()
		if sel.is_empty():
			auth_err_label.text = "Select a server first"
			return
		var idx: int = sel[0]
		var entry: Dictionary = known_servers[idx]
		auth_err_label.text = ""
		net.select_server(str(entry.get("serverId", "")))
	)
	srv_btns.add_child(btn_conn)
	var btn_logout := Button.new()
	btn_logout.text = "Logout"
	btn_logout.pressed.connect(func(): net.logout_account())
	srv_btns.add_child(btn_logout)

	# Character stage
	char_box = VBoxContainer.new()
	char_box.visible = false
	root.add_child(char_box)
	char_list = ItemList.new()
	char_list.custom_minimum_size = Vector2(380, 140)
	char_box.add_child(char_list)
	var btn_enter := Button.new()
	btn_enter.text = "Enter World"
	btn_enter.pressed.connect(func():
		var sel := char_list.get_selected_items()
		if sel.is_empty():
			auth_err_label.text = "Select a character first"
			return
		var c: Dictionary = known_chars[sel[0]]
		auth_err_label.text = ""
		net.select_character(int(c.get("id", 0)))
	)
	char_box.add_child(btn_enter)
	var create_row := HBoxContainer.new()
	char_box.add_child(create_row)
	char_name_input = LineEdit.new()
	char_name_input.placeholder_text = "输入新角色名 (2-24字)"
	char_name_input.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	create_row.add_child(char_name_input)
	char_faction_select = OptionButton.new()
	char_faction_select.custom_minimum_size = Vector2(155, 0)
	char_faction_select.add_item("守望 Dawn (蓝)", 1)
	char_faction_select.add_item("灰烬 Ember (红)", 2)
	char_faction_select.select(0)
	create_row.add_child(char_faction_select)
	var btn_create := Button.new()
	btn_create.text = "创建角色 Create Character"
	btn_create.pressed.connect(func():
		auth_err_label.text = ""
		var sel_idx: int = char_faction_select.selected
		var fac_id: int = char_faction_select.get_item_id(sel_idx) if sel_idx >= 0 else 1
		if fac_id != 1 and fac_id != 2:
			fac_id = 1
		net.create_character(char_name_input.text, fac_id)
		char_name_input.text = ""
	)
	char_box.add_child(btn_create)

func _sync_auth_preset_selection(raw_url: String):
	if auth_preset_select == null:
		return
	var clean := raw_url.strip_edges().trim_suffix("/")
	for i in Config.AUTH_SERVERS.size():
		var item: Dictionary = Config.AUTH_SERVERS[i]
		if str(item.get("url", "")).strip_edges().trim_suffix("/") == clean:
			auth_preset_select.select(i)
			return
	auth_preset_select.select(Config.AUTH_SERVERS.size())

func _on_auth_state_changed(st: String, _msg: String):
	if not net.formal_mode:
		auth_overlay.visible = false
		return
	if not net.auth_url.is_empty():
		auth_url_input.text = net.auth_url
		_sync_auth_preset_selection(net.auth_url)
	if transport_select != null:
		transport_select.select(0 if net.transport_mode == "tcp" else 1)
		transport_select.disabled = OS.has_feature("web")
	if insecure_tls_check != null:
		insecure_tls_check.button_pressed = net.insecure_tls
	auth_overlay.visible = (st != "world")
	login_box.visible = (st == "login")
	server_box.visible = (st == "server")
	char_box.visible = (st == "character")

func _on_servers_loaded(servers: Array):
	known_servers = servers
	server_list.clear()
	for s in servers:
		var trs: Array = s.get("transports", [])
		var tr_text := ",".join(PackedStringArray(trs)) if not trs.is_empty() else "ws"
		server_list.add_item("%s  [%s | %s]" % [str(s.get("serverId", "")), str(s.get("status", "online")), tr_text])
	if servers.size() > 0:
		server_list.select(0)

func _on_characters_loaded(chars: Array):
	known_chars = chars
	char_list.clear()
	for c in chars:
		var fac: int = int(c.get("faction", 1))
		char_list.add_item("[%s] %s  (#%d)" % [faction_tag(fac, false), str(c.get("name", "")), int(c.get("id", 0))])
	if chars.size() > 0:
		char_list.select(0)

func _on_entered_world(character: Dictionary):
	auth_err_label.text = ""
	auth_overlay.visible = false
	hero_name = str(character.get("name", "YOU"))
	hero_faction = int(character.get("faction", 1))
	if hero_faction <= 0:
		hero_faction = 1
	apply_entity_visuals(hero, hero_faction, false, hero_weapon_model, hero_mount_id, combat_hp, combat_max_hp, hero_name)

func _on_auth_error(msg: String):
	auth_err_label.text = msg

func terrain_height(x: float, z: float) -> float:
	var dist := Vector2(x, z).length()
	if dist <= 12.0:
		return 0.0
	var blend := minf(1.0, (dist - 12.0) / 12.0)
	return (sin(x * 0.09) * cos(z * 0.09) + 0.5 * sin((x + z) * 0.05)) * 1.2 * blend

func on_move(data: Dictionary):
	state = data
	var ax := Wire.signed(data.get(1,0))
	var ay := Wire.signed(data.get(2,0))
	for item in net.pending_inputs:
		ax += int(item["dx"])
		ay += int(item["dy"])
	var gx := ax / 100.0
	var gz := ay / 100.0
	goal = Vector3(gx, terrain_height(gx, gz), gz)
	var cur_safe: int = 1 if int(data.get(12, 0)) != 0 else 0
	if prev_in_safe_zone != -1 and cur_safe != prev_in_safe_zone:
		_show_zone_banner(cur_safe == 1)
	prev_in_safe_zone = cur_safe
	var bound: int = data.get(15,51200)
	if bound != last_bound:
		last_bound = bound
		for child in edge.get_children():
			child.queue_free()
		var meters := bound/100.0
		for side in [-1,1]:
			box(edge,Vector3(0.1,0.2,meters*2),Vector3(meters*side,0.1,0),Color("ed8148"))
			box(edge,Vector3(meters*2,0.2,0.1),Vector3(0,0.1,meters*side),Color("ed8148"))
	var ep: int = data.get(7,0)
	var rx := Wire.signed(data.get(5,0))
	var ry := Wire.signed(data.get(6,0))
	var nd: int = data.get(11,0)
	if prev_epoch > 0 and (ep > prev_epoch or rx != prev_region.x or ry != prev_region.y or nd != prev_node):
		var ev := "ep %d->%d  (%d,%d)->(%d,%d)  node %d->%d" % [prev_epoch, ep, prev_region.x, prev_region.y, rx, ry, prev_node, nd]
		migration_log.append(ev)
		if migration_log.size() > 6:
			migration_log.pop_front()
	prev_epoch = ep
	prev_region = Vector2i(rx, ry)
	prev_node = nd
	if ep>1:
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
		var lid: int = int(lrow.get("id", 0))
		var lnpc: bool = bool(lrow.get("npc", false))
		var lkey := ("NPC " if lnpc else "P ") + str(lid)
		if others.has(lkey):
			var le: Dictionary = others[lkey]
			if bool(le.get("npc", false)) and int(le.get("hp", 240)) < int(le.get("max_hp", 240)):
				le["leaving_at"] = now_ms - REMOTE_DESPAWN_GRACE_MS
			else:
				le["leaving_at"] = now_ms

	for group_name in ["entered", "updated"]:
		var is_update: bool = (group_name == "updated")
		for row in change.get(group_name, []):
			var eid: int = int(row.get("id", 0))
			var npc: bool = bool(row.get("npc", false))
			var key := ("NPC " if npc else "P ") + str(eid)
			var tx: float = float(int(row.get("x", 0))) / 100.0
			var tz: float = float(int(row.get("y", 0))) / 100.0
			var target := Vector3(tx, terrain_height(tx, tz), tz)
			var has_app: bool = bool(row.get("has_appearance", false))
			var has_hp: bool = bool(row.get("has_hp", false))
			var tier2_lite: bool = bool(row.get("tier2_lite", false))
			var has_heading: bool = bool(row.get("has_heading", false))
			var heading_bucket: int = int(row.get("heading", 0))
			var base_title := ("巡逻兵#" + str(eid)) if npc else ("玩家#" + str(eid).right(4))
			if not others.has(key):
				var wm: int = int(row.get("weapon_model", 1)) if has_app else 1
				var fac: int = int(row.get("faction", 3 if npc else 1)) if has_app else (3 if npc else 1)
				if fac == 0:
					fac = 3 if npc else 1
				var hp_v: int = int(row.get("hp", 240 if npc else 1000)) if has_hp else (240 if npc else 1000)
				var max_hp_v: int = int(row.get("max_hp", 240 if npc else 1000)) if has_hp else (240 if npc else 1000)
				var mid: int = int(row.get("mount_id", 0)) if has_app else 0
				var body := figure(faction_color(fac, npc), base_title)
				body.position = target
				if has_heading:
					var rad := (float(heading_bucket) / AOI_HEADING_BUCKETS) * TAU
					body.rotation.y = atan2(-cos(rad), -sin(rad))
				apply_entity_visuals(body, fac, npc, wm, mid, hp_v, max_hp_v, base_title)
				others[key] = {
					"id": eid,
					"npc": npc,
					"title": base_title,
					"faction": fac,
					"weapon_model": wm,
					"mount_id": mid,
					"hp": hp_v,
					"max_hp": max_hp_v,
					"tier2_lite": tier2_lite,
					"body": body,
					"target": target,
					"snapshots": [{"t": now_ms, "pos": target}],
					"vel": Vector3.ZERO,
					"leaving_at": 0,
				}
			else:
				var entry: Dictionary = others[key]
				var prev_hp: int = int(entry.get("hp", 240 if npc else 1000))
				entry["leaving_at"] = 0
				entry["target"] = target
				entry["tier2_lite"] = tier2_lite
				if has_app:
					var fac_u: int = int(row.get("faction", int(entry.get("faction", 3 if npc else 1))))
					if fac_u == 0:
						fac_u = 3 if npc else 1
					entry["faction"] = fac_u
					entry["weapon_model"] = int(row.get("weapon_model", int(entry.get("weapon_model", 1))))
					entry["mount_id"] = int(row.get("mount_id", int(entry.get("mount_id", 0))))
				if has_hp:
					var hp_u: int = int(row.get("hp", prev_hp))
					var max_hp_u: int = int(row.get("max_hp", int(entry.get("max_hp", 240 if npc else 1000))))
					if max_hp_u > 0:
						entry["max_hp"] = max_hp_u
						entry["hp"] = hp_u
						var last_local: int = int(entry.get("local_hit_ms", 0))
						if prev_hp > hp_u and now_ms - last_local > 350:
							var epos: Vector3 = (entry["body"] as Node3D).position
							_spawn_floating_text(epos, "-%d" % (prev_hp - hp_u), Color("ff5c5c"))
				apply_entity_visuals(
					entry["body"],
					int(entry.get("faction", 3 if npc else 1)),
					npc,
					int(entry.get("weapon_model", 1)),
					int(entry.get("mount_id", 0)),
					int(entry.get("hp", 240 if npc else 1000)),
					int(entry.get("max_hp", 240 if npc else 1000)),
					base_title
				)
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
						var prev_pos: Vector3 = prev["pos"]
						var inst_vel: Vector3 = (target - prev_pos) / (float(dt_ms) / 1000.0)
						entry["vel"] = (entry["vel"] as Vector3).lerp(inst_vel, 0.5)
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
		if net.joined and not (get_viewport().gui_get_focus_owner() is LineEdit) and not auth_overlay.visible:
			_cycle_target()
			get_viewport().set_input_as_handled()
			return
	if event is InputEventKey and event.pressed and not event.echo and event.keycode == KEY_ESCAPE:
		var focused := get_viewport().gui_get_focus_owner()
		if focused is LineEdit:
			focused.release_focus()
			get_viewport().set_input_as_handled()
			return
		if sys_menu_visible:
			_close_sys_menu()
			get_viewport().set_input_as_handled()
			return
		if mail_visible or bag_visible or city_visible or debug_visible or build_mode:
			_close_mail()
			_close_bag()
			_close_city()
			_close_debug()
			_close_build_mode()
			get_viewport().set_input_as_handled()
			return
		if net.formal_mode and net.joined:
			sys_menu_visible = true
			sys_menu_panel.visible = true
			get_viewport().set_input_as_handled()
			return

func _unhandled_input(event):
	if event is InputEventMouseMotion and Input.is_mouse_button_pressed(MOUSE_BUTTON_RIGHT):
		yaw -= event.relative.x*0.005
		pitch = clampf(pitch+event.relative.y*0.005,0.2,1.48)
	if event is InputEventMouseButton and event.pressed:
		if event.button_index == MOUSE_BUTTON_WHEEL_UP:
			zoom = maxf(4, zoom - 1)
		elif event.button_index == MOUSE_BUTTON_WHEEL_DOWN:
			zoom = minf(36, zoom + 1)
		elif event.button_index == MOUSE_BUTTON_LEFT and net.joined:
			_pick_target_at_screen(event.position)
	if event is InputEventKey and event.pressed and not event.echo and event.keycode == KEY_ENTER:
		if net.joined and net.formal_mode and chat_input != null and not chat_input.has_focus():
			chat_input.grab_focus()
			return
	if get_viewport().gui_get_focus_owner() is LineEdit:
		return
	if event is InputEventKey and event.pressed and not event.echo and event.keycode == KEY_F:
		rings.visible = not rings.visible
	if event is InputEventKey and event.pressed and not event.echo and event.keycode == KEY_F3:
		debug_visible = not debug_visible
		debug_panel.visible = debug_visible
	if event is InputEventKey and event.pressed and not event.echo and event.keycode == KEY_M:
		if net.joined and net.formal_mode:
			mail_visible = not mail_visible
			mail_panel.visible = mail_visible
			if mail_visible:
				net.list_mails()
	if event is InputEventKey and event.pressed and not event.echo and event.keycode == KEY_I:
		if net.joined and net.formal_mode:
			bag_visible = not bag_visible
			bag_panel.visible = bag_visible
			if bag_visible:
				net.get_inventory()
	if event is InputEventKey and event.pressed and not event.echo and event.keycode == KEY_T:
		if net.joined and net.formal_mode:
			city_visible = not city_visible
			city_panel.visible = city_visible
			if city_visible:
				net.list_cities()
	if event is InputEventKey and event.pressed and not event.echo and event.keycode == KEY_SPACE:
		_trigger_hotbar_action(1)
	if not build_mode and event is InputEventKey and event.pressed and not event.echo:
		if event.keycode == KEY_1:
			_trigger_hotbar_action(SKILL_ID_SLASH)
		elif event.keycode == KEY_2:
			_trigger_hotbar_action(SKILL_ID_BATTLECRY)
		elif event.keycode == KEY_3:
			_trigger_hotbar_action(SKILL_ID_MEND)
		elif event.keycode == KEY_4:
			_trigger_hotbar_action(SKILL_ID_PYROBLAST)
		elif event.keycode == KEY_E:
			_trigger_combat_action(ACTION_INPUT_PARRY)
		elif event.keycode == KEY_SHIFT:
			_trigger_combat_action(ACTION_INPUT_DODGE)
		elif event.keycode == KEY_C:
			_trigger_combat_action(ACTION_INPUT_KI_PULSE)
		elif event.keycode == KEY_V:
			_trigger_combat_action(ACTION_INPUT_TECH_ROLL)
		elif event.keycode == KEY_R:
			_trigger_hotbar_action(SKILL_SLOT_RESPAWN)
	if event is InputEventKey and event.pressed and not event.echo and event.keycode == KEY_Q:
		_on_quest_action_pressed()
	if event is InputEventKey and event.pressed and not event.echo and event.keycode == KEY_G:
		_trigger_hotbar_action(SKILL_SLOT_MOUNT)
	if event is InputEventKey and event.pressed and not event.echo and event.keycode==KEY_B:
		build_mode = not build_mode
		if build_mode and net.formal_mode and net.joined:
			net.claim_default_plot()
		if build_mode and ghost_mesh == null:
			var shape := BoxMesh.new()
			shape.size = Vector3(2.0, 2.0, 2.0)
			ghost_mesh = mesh(self, shape, goal + Vector3(2.5, 1.0, 0), Color(0.3, 0.85, 0.55, 0.5))
		if ghost_mesh != null:
			ghost_mesh.visible = build_mode
	if build_mode and event is InputEventKey and event.pressed and not event.echo:
		if event.keycode == KEY_1 and ghost_mesh != null:
			var placed := box(self, Vector3(2.0, 2.0, 2.0), ghost_mesh.position, Color("c49a6c"))
			placed_structures.append(placed)
		elif event.keycode == KEY_2 and not placed_structures.is_empty():
			var last_s: Node3D = placed_structures.pop_back()
			last_s.queue_free()
		elif event.keycode == KEY_3:
			blueprint_cache.clear()
			for s in placed_structures:
				blueprint_cache.append({"pos": s.position - hero.position})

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
			var s0: Dictionary = snaps[0]
			var s1: Dictionary = snaps[1]
			var t0: int = int(s0["t"])
			var t1: int = int(s1["t"])
			var p0: Vector3 = s0["pos"]
			var p1: Vector3 = s1["pos"]
			if render_t <= t0:
				desired = p0
			elif render_t <= t1 and t1 > t0:
				var alpha: float = clampf(float(render_t - t0) / float(t1 - t0), 0.0, 1.0)
				desired = p0.lerp(p1, alpha)
			else:
				desired = p1
		elif snaps.size() == 1:
			desired = snaps[0]["pos"]
		var prev_pos := body.position
		if prev_pos.distance_to(desired) > REMOTE_SNAP_DISTANCE:
			body.position = desired
		else:
			body.position = prev_pos.lerp(desired, 1.0 - exp(-dt * 24.0))
		var move_xz := Vector2(body.position.x - prev_pos.x, body.position.z - prev_pos.z)
		if move_xz.length() > 0.005:
			var want_yaw := atan2(-move_xz.x, -move_xz.y)
			body.rotation.y = lerp_angle(body.rotation.y, want_yaw, 1.0 - exp(-dt * 14.0))
	for k in expired_keys:
		if k == selected_target_key:
			_select_target_key("")
		(others[k]["body"] as Node3D).queue_free()
		others.erase(k)

func _process(dt):
	if preview and Engine.get_process_frames()==120:
		save_preview()
	minimap.origin = Vector2(goal.x,goal.z)
	minimap.half = maxf(64, last_bound/100.0)
	minimap.facing = yaw
	minimap.contacts.clear()
	for k in others:
		var at: Vector3 = others[k].target
		minimap.contacts.append([Vector2(at.x,at.z),k.begins_with("NPC")])
	minimap.queue_redraw()
	var typing := get_viewport().gui_get_focus_owner() is LineEdit
	var dir := Vector3.ZERO if typing else Vector3(int(Input.is_key_pressed(KEY_D))-int(Input.is_key_pressed(KEY_A)),0,int(Input.is_key_pressed(KEY_S))-int(Input.is_key_pressed(KEY_W))).normalized().rotated(Vector3.UP,yaw)
	if peer_check:
		if player_seen and Time.get_ticks_msec()>5000:
			print("PEER OK")
			get_tree().quit()
		elif Time.get_ticks_msec()>15000:
			get_tree().quit(1)
	if smoke:
		dir = Vector3.LEFT if goal.x > SMOKE_WEST_TARGET_M else Vector3.ZERO
		if crossed and seen_npc and gates.size()>=2 and last_bound==6400:
			print("SMOKE OK: cross-node, NPC delta, 128m world, bitpack=%d proto=%d" % [net.aoi_bitpack_frames, net.aoi_proto_frames])
			get_tree().quit()
		if Time.get_ticks_msec()>20000:
			print("SMOKE FAILED ",net.status," ",goal," ",gates," npc=",seen_npc," bp=",net.aoi_bitpack_frames)
			get_tree().quit(1)
	crowd_vfx_this_frame = 0
	var now_ms_tick := Time.get_ticks_msec()
	# 消费 200ms 客户端预输入缓冲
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
	# HitstopMs 命中顿帧（仅轻微定格视觉子节点，不阻塞网络收发与位移权威同步）
	if hitstop_remaining_sec > 0.0:
		hitstop_remaining_sec = maxf(0.0, hitstop_remaining_sec - dt)
		var vroot := hero.get_node_or_null("VisualRoot") if hero != null else null
		if vroot != null:
			vroot.position.x = sin(float(now_ms_tick) * 0.25) * 0.06
	else:
		var vroot2 := hero.get_node_or_null("VisualRoot") if hero != null else null
		if vroot2 != null:
			vroot2.position.x = 0.0
	# 主动冲锋/闪避预测推进
	if dash_predict_timer > 0.0:
		dash_predict_timer = maxf(0.0, dash_predict_timer - dt)
		goal += dash_predict_vel * dt
		goal.y = terrain_height(goal.x, goal.z)
	# 被动强制运动快进插值（击飞抛物线 / 击落砸地 / 击退）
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
		goal.y = terrain_height(goal.x, goal.z)
		net.step(step_delta)
		hero.rotation.y = atan2(-dir.x, -dir.z)
	if forced_motion_state.is_empty():
		hero.position = hero.position.lerp(goal, 1 - exp(-dt * 22))
	_update_remote_entities(dt)
	_update_vfx(dt)
	_update_combat_hud()
	if not safe_barrier_mats.is_empty():
		var pulse: float = 0.16 + 0.05 * sin(float(Time.get_ticks_msec()) * 0.0022)
		for bm in safe_barrier_mats:
			bm.albedo_color.a = pulse
	if zone_banner_timer > 0.0:
		zone_banner_timer -= dt
		if zone_banner_timer <= 0.0:
			zone_banner_timer = 0.0
			if zone_banner_panel != null:
				zone_banner_panel.visible = false
		elif zone_banner_timer < 0.8 and zone_banner_panel != null:
			zone_banner_panel.modulate.a = clampf(zone_banner_timer / 0.8, 0.0, 1.0)
	camera.position = hero.position + Vector3(0, sin(pitch), cos(pitch)).rotated(Vector3.UP, yaw) * zoom
	camera.look_at(hero.position + Vector3.UP)
	var zone := "TOWN" if state.get(12,0) else "FIELD"
	if state.get(10,0): zone += " / ISOLATED"
	if state.get(14,0): zone += " / HOT"
	if state.get(9,0): zone += " / DENIED"
	elif state.get(3,0): zone += " / BLOCKED"
	hud.text = "G R A I N  /  FRONTIER  •  %s  •  阵营:%s\n%s    %.0f m world   Mail: %d new / %d gift\nPosition   %.2f, %.2f m   %s\nRegion   %d, %d    Node   %d    Epoch   %d\nVisible   %d    AOI   #%d    Packets   %d\nHP   %d/%d (%s)   RTT   %d ms   FPS   %d" % [net.status,faction_tag(hero_faction, false),zone,last_bound/50.0,mail_unread,mail_unclaimed,goal.x,goal.z,last_notice,Wire.signed(state.get(5,0)),Wire.signed(state.get(6,0)),state.get(11,0),state.get(7,0),others.size(),net.sequence,net.packets,combat_hp,combat_max_hp,"DEAD" if combat_dead else "ALIVE",net.rtt,Engine.get_frames_per_second()]
	if debug_visible:
		var rx := Wire.signed(state.get(5,0))
		var ry := Wire.signed(state.get(6,0))
		var side := "WEST" if rx < 0 else "EAST"
		var cap: int = state.get(13, 0)
		var reopen := int(floor(cap * 0.8))
		var npc_count := 0
		var tier2_count := 0
		for k in others:
			if k.begins_with("NPC"):
				npc_count += 1
			if bool(others[k].get("tier2_lite", false)):
				tier2_count += 1
		var player_count := others.size() - npc_count
		var codec_name := "BitPack v1" if net.last_aoi_codec == Wire.AOI_CODEC_BITPACK else "Protobuf"
		var reason := "OK"
		if state.get(9,0):
			reason = "ENTRY_DENIED (HOTSPOT)" if state.get(14,0) else "ENTRY_DENIED (CELL_CAP)"
		elif state.get(10,0):
			reason = "ISOLATED (HOTSPOT)" if state.get(14,0) else "ISOLATED (CELL_CAP)"
		elif state.get(3,0):
			reason = "BLOCKED (COLLISION/BOUND)"
		var lines := [
			"DEBUG LAYER (F3)",
			"Region: (%d,%d) [%s]  Node: %d  Epoch: %d" % [rx, ry, side, state.get(11,0), state.get(7,0)],
			"Entities: %d players, %d NPCs (total %d, Tier2Lite %d)" % [player_count, npc_count, others.size(), tier2_count],
			"AOI Codec: %s | Last: %d B | BP=%d PB=%d" % [codec_name, net.last_aoi_bytes, net.aoi_bitpack_frames, net.aoi_proto_frames],
			"Zone: %s  Cap: %d  Reopen<=%d" % ["TOWN" if state.get(12,0) else "FIELD", cap, reopen],
			"Hotspot: %s  Admission: %s" % ["CLOSED" if state.get(14,0) else "OPEN", reason],
			"Migrations (%d):" % migration_log.size(),
		]
		for ev in migration_log:
			lines.append("  " + ev)
		debug_label.text = "\n".join(lines)

func save_preview():
	await RenderingServer.frame_post_draw
	var shot := get_viewport().get_texture().get_image()
	shot.resize(960,540)
	print("Preview result ",shot.save_png("res://preview.png"))
	get_tree().quit()
