extends RefCounted
# 战斗 HUD 组件：目标血条/定力框、精力/定力资源条、GAS Buff 状态条、吟唱进度条、10 槽动态技能/动作快捷键栏与阵亡复活浮层。

const WorldView = preload("res://world_view.gd")

const CAST_BAR_INNER_WIDTH := 312.0
const RESOURCE_BAR_WIDTH := 280.0
const TARGET_BAR_WIDTH := 336.0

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

const ACT_NO_MOVE := 1 << 0
const ACT_NO_BASIC_ATTACK := 1 << 4
const ACT_NO_CAST_ACTIVE := 1 << 5
const ACT_NO_CAST_MOVEMENT := 1 << 6

const DEF_EVADE := 1 << 2
const DEF_PERFECT_PARRY := 1 << 3
const DEF_UNSTOPPABLE := 1 << 5
const DEF_STEALTH := 1 << 10
const DEF_HEAL_BLOCK := 1 << 15

var target_panel: ColorRect
var target_name_label: Label
var target_hp_fill: ColorRect
var target_hp_label: Label
var target_poise_fill: ColorRect
var stamina_bar_fill: ColorRect
var poise_bar_fill: ColorRect
var resource_label: Label
var buff_strip_label: Label
var cast_bar_panel: ColorRect
var cast_bar_fill: ColorRect
var cast_bar_label: Label
var death_panel: ColorRect
var skill_btns := {}

func _init(layer: CanvasLayer, on_hotbar_action: Callable, on_respawn: Callable):
	_build(layer, on_hotbar_action, on_respawn)

func _build(layer: CanvasLayer, on_hotbar_action: Callable, on_respawn: Callable):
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
	var target_hp_bg := ColorRect.new()
	target_hp_bg.color = Color(0.22, 0.08, 0.08, 0.95)
	target_hp_bg.position = Vector2(12, 32)
	target_hp_bg.size = Vector2(TARGET_BAR_WIDTH, 20)
	target_panel.add_child(target_hp_bg)
	target_hp_fill = ColorRect.new()
	target_hp_fill.color = Color("d93838")
	target_hp_fill.position = Vector2(12, 32)
	target_hp_fill.size = Vector2(TARGET_BAR_WIDTH, 20)
	target_panel.add_child(target_hp_fill)
	target_hp_label = Label.new()
	target_hp_label.position = Vector2(120, 32)
	target_hp_label.add_theme_font_size_override("font_size", 13)
	target_hp_label.modulate = Color("ffffff")
	target_panel.add_child(target_hp_label)
	var t_poise_bg := ColorRect.new()
	t_poise_bg.color = Color(0.16, 0.14, 0.06, 0.95)
	t_poise_bg.position = Vector2(12, 56)
	t_poise_bg.size = Vector2(TARGET_BAR_WIDTH, 8)
	target_panel.add_child(t_poise_bg)
	target_poise_fill = ColorRect.new()
	target_poise_fill.color = Color("facc15")
	target_poise_fill.position = Vector2(12, 56)
	target_poise_fill.size = Vector2(TARGET_BAR_WIDTH, 8)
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

	var skill_panel := ColorRect.new()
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
		btn.pressed.connect(func(): on_hotbar_action.call(sid))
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
	dbtn.pressed.connect(func(): on_respawn.call())
	dv.add_child(dbtn)

func set_dead(dead: bool):
	if death_panel != null:
		death_panel.visible = dead

func hide_cast_bar():
	if cast_bar_panel != null:
		cast_bar_panel.visible = false

func hide_target():
	if target_panel != null:
		target_panel.visible = false

func update_cast_bar(visible_flag: bool, progress_frac := 0.0, label_text := ""):
	if cast_bar_panel == null:
		return
	cast_bar_panel.visible = visible_flag
	if visible_flag:
		cast_bar_fill.size.x = CAST_BAR_INNER_WIDTH * clampf(progress_frac, 0.0, 1.0)
		cast_bar_label.text = label_text

func update_hotbar_and_resources(ctx: Dictionary):
	var now_ms: int = int(ctx.get("now_ms", 0))
	var slots: Array = ctx.get("active_skill_slots", [])
	var cd_until: Dictionary = ctx.get("skill_cd_until", {})
	var act_mask: int = int(ctx.get("action_mask", 0))
	var def_mask: int = int(ctx.get("defense_mask", 0))
	var is_mounted: bool = bool(ctx.get("mounted", false))
	var is_dead: bool = bool(ctx.get("dead", false))
	var tgt_broken: bool = bool(ctx.get("target_broken", false))

	for slot_idx in [HOTBAR_SLOT_1, HOTBAR_SLOT_2, HOTBAR_SLOT_3, HOTBAR_SLOT_4]:
		if not skill_btns.has(slot_idx):
			continue
		var btn: Button = skill_btns[slot_idx]
		var i: int = int(slot_idx) - 1
		var meta: Dictionary = slots[i] if (i >= 0 and i < slots.size()) else {"id": slot_idx, "label": "[%d]" % slot_idx, "self": false, "basic": slot_idx == 1}
		var sid: int = int(meta.get("id", slot_idx))
		var lbl: String = str(meta.get("label", "[%d]" % slot_idx))
		var is_basic: bool = bool(meta.get("basic", false))
		var is_self: bool = bool(meta.get("self", false))
		var rem: int = int(cd_until.get(sid, 0)) - now_ms
		var cc_blocked: bool = ((is_basic and (act_mask & ACT_NO_BASIC_ATTACK) != 0) or (not is_basic and (act_mask & ACT_NO_CAST_ACTIVE) != 0))
		if cc_blocked:
			btn.text = "[%d] 受控" % slot_idx
			btn.disabled = true
			btn.modulate = Color(0.55, 0.55, 0.62)
		elif (not is_self) and is_mounted:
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
			btn.modulate = Color("fde047") if (is_basic and tgt_broken) else Color(1, 1, 1)

	if skill_btns.has(SKILL_SLOT_PARRY):
		(skill_btns[SKILL_SLOT_PARRY] as Button).modulate = Color("fde047") if (def_mask & DEF_PERFECT_PARRY) != 0 else Color(1, 1, 1)
	if skill_btns.has(SKILL_SLOT_DODGE):
		var dbtn: Button = skill_btns[SKILL_SLOT_DODGE]
		var dodge_blocked := (act_mask & (ACT_NO_MOVE | ACT_NO_CAST_MOVEMENT)) != 0
		dbtn.disabled = dodge_blocked
		dbtn.modulate = Color(0.55, 0.55, 0.62) if dodge_blocked else Color(1, 1, 1)
	if skill_btns.has(SKILL_SLOT_RESPAWN):
		(skill_btns[SKILL_SLOT_RESPAWN] as Button).disabled = not is_dead
	if skill_btns.has(SKILL_SLOT_MOUNT):
		(skill_btns[SKILL_SLOT_MOUNT] as Button).text = "[G] 下马" if is_mounted else "[G] 坐骑"

	var stam: int = int(ctx.get("stamina", 100))
	var max_stam: int = maxi(1, int(ctx.get("max_stamina", 100)))
	var poise: int = int(ctx.get("poise", 100))
	var max_poise: int = maxi(1, int(ctx.get("max_poise", 100)))
	stamina_bar_fill.size.x = RESOURCE_BAR_WIDTH * clampf(float(stam) / float(max_stam), 0.0, 1.0)
	poise_bar_fill.size.x = RESOURCE_BAR_WIDTH * clampf(float(poise) / float(max_poise), 0.0, 1.0)
	resource_label.text = "精力 %d/%d   |   定力 %d/%d" % [stam, max_stam, poise, max_poise]

	var tags: Array[String] = []
	var bc_rem: int = int(ctx.get("battlecry_until_ms", 0)) - now_ms
	if bc_rem > 0:
		tags.append("[BUFF] 战吼 ATK+40 (%.1fs)" % (float(bc_rem) / 1000.0))
	if bool(ctx.get("in_safe_zone", false)):
		tags.append("[TAG] 安全区庇护")
	if is_mounted:
		tags.append("[TAG] 骑乘加速")
	if is_dead:
		tags.append("[TAG] 阵亡")
	if (def_mask & DEF_UNSTOPPABLE) != 0:
		tags.append("[霸体]")
	if (def_mask & DEF_PERFECT_PARRY) != 0:
		tags.append("[卸势弹反]")
	if (def_mask & DEF_EVADE) != 0:
		tags.append("[闪避无敌]")
	if (def_mask & DEF_STEALTH) != 0:
		tags.append("[潜行]")
	if (def_mask & DEF_HEAL_BLOCK) != 0:
		tags.append("[禁疗]")
	if (act_mask & ACT_NO_MOVE) != 0:
		tags.append("[受控不可移动]")
	for b in ctx.get("buffs", []):
		var eid: String = str(b.get("effect_id", ""))
		if not eid.is_empty():
			var st_cnt: int = int(b.get("stacks", 1))
			tags.append("[%s%s]" % [eid, "x%d" % st_cnt if st_cnt > 1 else ""])
	buff_strip_label.text = "   ".join(PackedStringArray(tags))

func update_target(title: String, faction: int, is_npc: bool, dist_m: float, hp: int, max_hp: int, poise: int, max_poise: int):
	if target_panel == null:
		return
	target_panel.visible = true
	target_name_label.text = "[%s] %s   (%.1fm)" % [WorldView.faction_tag(faction, is_npc), title, dist_m]
	target_hp_fill.size.x = TARGET_BAR_WIDTH * clampf(float(hp) / float(maxi(1, max_hp)), 0.0, 1.0)
	target_hp_fill.color = WorldView.faction_color(faction, is_npc)
	target_hp_label.text = "%d / %d" % [hp, max_hp]
	target_poise_fill.size.x = TARGET_BAR_WIDTH * clampf(float(poise) / float(maxi(1, max_poise)), 0.0, 1.0)
