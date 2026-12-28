extends RefCounted
# 5/10/20 人 × 普通/英雄 去奶妈机制团本与场景机关面板组件 [P]。

const MECH_HEAL_SPRING := "heal_spring"
const MECH_BREAK_PILLAR := "break_pillar"

var net
var panel: ColorRect
var raid_list: ItemList
var state_label: Label
var banner_label: Label
var progress_label: Label
var visible := false
var known_raids: Array = []
var current_instance := {}

func _init(layer: CanvasLayer, network):
	net = network
	_build(layer)

func toggle():
	visible = not visible
	panel.visible = visible
	if visible:
		net.list_raids()
		net.get_raid_progress()
		net.get_raid_state()

func close():
	visible = false
	if panel != null:
		panel.visible = false

func _build(layer: CanvasLayer):
	panel = ColorRect.new()
	panel.color = Color(0.05, 0.05, 0.11, 0.95)
	panel.position = Vector2(320, 96)
	panel.size = Vector2(640, 480)
	panel.visible = false
	layer.add_child(panel)
	var v := VBoxContainer.new()
	v.position = Vector2(14, 12)
	v.size = Vector2(612, 456)
	panel.add_child(v)

	var hdr := HBoxContainer.new()
	var title := Label.new()
	title.text = "机制团本大厅 (5/10/20人 × 普通/英雄 · 无奶妈硬核开荒) [P]"
	title.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	title.add_theme_font_size_override("font_size", 16)
	title.modulate = Color("fda4af")
	hdr.add_child(title)
	var close_btn := Button.new()
	close_btn.text = "X"
	close_btn.pressed.connect(close)
	hdr.add_child(close_btn)
	v.add_child(hdr)

	state_label = Label.new()
	state_label.text = "当前未进入团本（点选下方 5/10/20 人副本开启独立隔离实例）"
	state_label.add_theme_font_size_override("font_size", 13)
	state_label.modulate = Color("e2e8f0")
	v.add_child(state_label)

	banner_label = Label.new()
	banner_label.text = "机制提示: 去奶妈设计 — 善用卸势弹反、看眼背对、残心净化常世与场景机关!"
	banner_label.add_theme_font_size_override("font_size", 12)
	banner_label.modulate = Color("fde047")
	v.add_child(banner_label)

	raid_list = ItemList.new()
	raid_list.custom_minimum_size = Vector2(608, 190)
	v.add_child(raid_list)

	var op_row := HBoxContainer.new()
	var btn_create := Button.new()
	btn_create.text = "创建并进入选中团本"
	btn_create.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	btn_create.pressed.connect(func():
		var sel := raid_list.get_selected_items()
		if sel.is_empty():
			return
		var idx: int = int(sel[0])
		if idx >= 0 and idx < known_raids.size():
			net.create_raid(str(known_raids[idx].get("raid_id", "")))
	)
	op_row.add_child(btn_create)
	var btn_refresh := Button.new()
	btn_refresh.text = "刷新状态"
	btn_refresh.pressed.connect(func():
		net.get_raid_state()
		net.get_raid_progress()
	)
	op_row.add_child(btn_refresh)
	var btn_leave := Button.new()
	btn_leave.text = "退出团本"
	btn_leave.pressed.connect(func(): net.leave_raid())
	op_row.add_child(btn_leave)
	v.add_child(op_row)

	var mech_row := HBoxContainer.new()
	var btn_spring := Button.new()
	btn_spring.text = "交互[灵泉晶柱] (场景有限回血)"
	btn_spring.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	btn_spring.pressed.connect(func(): net.interact_raid_mechanism(MECH_HEAL_SPRING))
	mech_row.add_child(btn_spring)
	var btn_pillar := Button.new()
	btn_pillar.text = "交互[破盾符柱] (破Boss护盾+削定力)"
	btn_pillar.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	btn_pillar.pressed.connect(func(): net.interact_raid_mechanism(MECH_BREAK_PILLAR))
	mech_row.add_child(btn_pillar)
	v.add_child(mech_row)

	progress_label = Label.new()
	progress_label.text = "本周周常进度: 加载中..."
	progress_label.add_theme_font_size_override("font_size", 12)
	progress_label.modulate = Color("bbf7d0")
	v.add_child(progress_label)

	var claim_btn := Button.new()
	claim_btn.text = "领取选中团本本周周常奖励 (金币 + 打造材料)"
	claim_btn.pressed.connect(func():
		var sel := raid_list.get_selected_items()
		if sel.is_empty():
			return
		var idx: int = int(sel[0])
		if idx >= 0 and idx < known_raids.size():
			net.claim_raid_weekly_reward(str(known_raids[idx].get("raid_id", "")))
	)
	v.add_child(claim_btn)

func on_raids_loaded(raids: Array):
	known_raids = raids
	raid_list.clear()
	for r in raids:
		var diff_tag := "英雄" if str(r.get("difficulty", "")) == "heroic" else "普通"
		raid_list.add_item("[%d人·%s] %s | Boss:%s | %d阶段 | 狂暴%ds | 周常:%dG" % [
			int(r.get("raid_size", 5)), diff_tag, str(r.get("name", "")),
			str(r.get("boss_name", "")), int(r.get("phase_count", 1)),
			int(r.get("enrage_sec", 360)), int(r.get("reward_gold", 0)),
		])
	if raids.size() > 0:
		raid_list.select(0)

func on_state_updated(st: Dictionary):
	var in_raid: bool = bool(st.get("in_raid", false))
	current_instance = st.get("instance", {}) if in_raid else {}
	if not in_raid or current_instance.is_empty():
		state_label.text = "当前未进入团本（点选下方 5/10/20 人副本开启独立隔离实例）"
		return
	var ci := current_instance
	state_label.text = "%s | 阶段 P%d/%d | Boss HP:%d/%d 护盾:%d 定力:%d/%d | 存活:%d/%d | 团灭:%d | 狂暴:%ds%s" % [
		str(ci.get("raid_name", "")), int(ci.get("current_phase", 1)), int(ci.get("total_phases", 1)),
		int(ci.get("boss_hp", 0)), int(ci.get("boss_max_hp", 0)), int(ci.get("boss_shield", 0)),
		int(ci.get("boss_poise", 0)), int(ci.get("boss_max_poise", 0)),
		int(ci.get("alive_count", 0)), int(ci.get("member_count", 0)),
		int(ci.get("wipe_count", 0)), int(ci.get("enrage_remaining_sec", 0)),
		" [已通关✓]" if bool(ci.get("cleared", false)) else "",
	]
	var banner: String = str(ci.get("phase_banner", ""))
	if not banner.is_empty():
		banner_label.text = banner

func on_progress_loaded(prog: Dictionary):
	var clears: Array = prog.get("weekly_clears", [])
	var parts: Array[String] = []
	for c in clears:
		var st := "已领✓" if bool(c.get("reward_claimed", false)) else "可领!"
		parts.append("%s(%s)" % [str(c.get("raid_id", "")), st])
	var summary := ", ".join(PackedStringArray(parts)) if not parts.is_empty() else "本周尚未通关"
	progress_label.text = "逻辑周 #%d | 累计通关 %d 次 | 本周进度: %s" % [
		int(prog.get("weekly_reset_week", 0)), int(prog.get("total_clears", 0)), summary,
	]
