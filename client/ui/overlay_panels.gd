extends RefCounted
# 聊天框、任务追踪栏、ESC 系统菜单、F3 调试层与安全区横幅组合模块。

var net
var on_leave_world: Callable
var zone_banner_panel: ColorRect
var zone_banner_label: Label
var zone_banner_timer := 0.0

var chat_panel: ColorRect
var chat_log_label: Label
var chat_input: LineEdit
var chat_lines: Array = []

var quest_panel: ColorRect
var quest_title_label: Label
var quest_prog_label: Label
var quest_action_btn: Button
var known_quests: Array = []

var debug_panel: ColorRect
var debug_label: Label
var debug_visible := false

var sys_menu_panel: ColorRect
var sys_menu_visible := false

func _init(layer: CanvasLayer, network, leave_cb: Callable):
	net = network
	on_leave_world = leave_cb
	_build_zone_banner(layer)
	_build_quest_tracker(layer)
	_build_debug_overlay(layer)
	_build_chat(layer)
	_build_sys_menu(layer)

func toggle_debug():
	debug_visible = not debug_visible
	debug_panel.visible = debug_visible

func close_debug():
	debug_visible = false
	if debug_panel != null:
		debug_panel.visible = false

func open_sys_menu():
	sys_menu_visible = true
	if sys_menu_panel != null:
		sys_menu_panel.visible = true

func close_sys_menu():
	sys_menu_visible = false
	if sys_menu_panel != null:
		sys_menu_panel.visible = false

func focus_chat():
	if chat_input != null and not chat_input.has_focus():
		chat_input.grab_focus()

func _build_zone_banner(layer: CanvasLayer):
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

func show_zone_banner(entering_safe: bool):
	if zone_banner_panel == null or zone_banner_label == null:
		return
	if entering_safe:
		zone_banner_panel.color = Color(0.04, 0.20, 0.28, 0.92)
		zone_banner_label.modulate = Color("a5f3fc")
		zone_banner_label.text = "🛡 已进入安全区 — 受到庇护（禁止 PvP）"
	else:
		zone_banner_panel.color = Color(0.32, 0.08, 0.06, 0.92)
		zone_banner_label.modulate = Color("fca5a5")
		zone_banner_label.text = "⚔ 已离开安全区 — 进入野外（开放阵营 PvP）"
	zone_banner_panel.modulate.a = 1.0
	zone_banner_panel.visible = true
	zone_banner_timer = 3.2

func tick_zone_banner(dt: float):
	if zone_banner_timer <= 0.0:
		return
	zone_banner_timer -= dt
	if zone_banner_timer <= 0.0:
		zone_banner_timer = 0.0
		if zone_banner_panel != null:
			zone_banner_panel.visible = false
	elif zone_banner_timer < 0.8 and zone_banner_panel != null:
		zone_banner_panel.modulate.a = clampf(zone_banner_timer / 0.8, 0.0, 1.0)

func _build_quest_tracker(layer: CanvasLayer):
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
	quest_action_btn.pressed.connect(on_quest_action_pressed)
	qv.add_child(quest_action_btn)

func on_quest_action_pressed():
	if known_quests.is_empty():
		net.accept_default_quest()
		return
	var q: Dictionary = known_quests[0]
	var qid: String = str(q.get("quest_id", "q_frontier_hunt"))
	if not bool(q.get("accepted", false)):
		net.accept_quest(qid)
	elif bool(q.get("completed", false)) and not bool(q.get("claimed", false)):
		net.claim_quest(qid)

func on_quests_loaded(quests: Array):
	known_quests = quests
	if quests.is_empty():
		return
	var q: Dictionary = quests[0]
	var title: String = str(q.get("title", "Clear Frontier Patrol"))
	var kills: int = int(q.get("kills", 0))
	var req_k: int = int(q.get("required_kills", 2))
	quest_title_label.text = title
	if bool(q.get("claimed", false)):
		quest_prog_label.text = "已完成 (%d / %d) ✓" % [kills, req_k]
		quest_action_btn.text = "已领取奖励 ✓"
		quest_action_btn.disabled = true
	elif bool(q.get("completed", false)):
		quest_prog_label.text = "击杀巡逻兵 (%d / %d) 可领奖!" % [kills, req_k]
		quest_action_btn.text = "领奖 (+500G + 边境大剑)"
		quest_action_btn.disabled = false
	elif bool(q.get("accepted", false)):
		quest_prog_label.text = "击杀巡逻兵: %d / %d" % [kills, req_k]
		quest_action_btn.text = "进行中 (击败巡逻NPC)"
		quest_action_btn.disabled = true
	else:
		quest_prog_label.text = "奖励: 500金币 + 边境大剑"
		quest_action_btn.text = "接取任务 Accept [Q]"
		quest_action_btn.disabled = false

func _build_chat(layer: CanvasLayer):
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

func on_chat_received(line: String):
	chat_lines.append(line)
	if chat_lines.size() > 5:
		chat_lines.pop_front()
	if chat_log_label != null:
		chat_log_label.text = "\n".join(PackedStringArray(chat_lines))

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
	var b_close := Button.new()
	b_close.text = "X"
	b_close.position = Vector2(404, 6)
	b_close.size = Vector2(30, 26)
	b_close.pressed.connect(close_debug)
	debug_panel.add_child(b_close)

func set_debug_text(txt: String):
	if debug_label != null:
		debug_label.text = txt

func _build_sys_menu(layer: CanvasLayer):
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
	b_close.pressed.connect(close_sys_menu)
	hdr_row.add_child(b_close)
	var b_resume := Button.new()
	b_resume.text = "Resume Game"
	b_resume.pressed.connect(close_sys_menu)
	v.add_child(b_resume)
	var b_chars := Button.new()
	b_chars.text = "Return to Character Select"
	b_chars.pressed.connect(func():
		if on_leave_world.is_valid():
			on_leave_world.call()
	)
	v.add_child(b_chars)
