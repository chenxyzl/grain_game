extends RefCounted
# 帮会战与阵营据点攻防战（50v50 · 三据点 + 狭窄隘口城门堵门/潜行破阵）面板组件 [U]。

var net
var panel: ColorRect
var mode_list: ItemList
var score_label: Label
var stronghold_list: ItemList
var status_label: Label
var visible := false
var known_modes: Array = []
var current_state := {}

func _init(layer: CanvasLayer, network):
	net = network
	_build(layer)

func toggle():
	visible = not visible
	panel.visible = visible
	if visible:
		net.list_battlefields()
		net.get_battlefield_state()

func close():
	visible = false
	if panel != null:
		panel.visible = false

func _build(layer: CanvasLayer):
	panel = ColorRect.new()
	panel.color = Color(0.05, 0.06, 0.11, 0.95)
	panel.position = Vector2(310, 90)
	panel.size = Vector2(660, 490)
	panel.visible = false
	layer.add_child(panel)
	var v := VBoxContainer.new()
	v.position = Vector2(14, 12)
	v.size = Vector2(632, 466)
	panel.add_child(v)

	var hdr := HBoxContainer.new()
	var title := Label.new()
	title.text = "帮会战 / 阵营据点攻防战 (50v50 · 2.8m 隘口堵门 & 无碰撞破阵) [U]"
	title.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	title.add_theme_font_size_override("font_size", 15)
	title.modulate = Color("fca5a5")
	hdr.add_child(title)
	var close_btn := Button.new()
	close_btn.text = "X"
	close_btn.pressed.connect(close)
	hdr.add_child(close_btn)
	v.add_child(hdr)

	score_label = Label.new()
	score_label.text = "当前未进入战场（选择下方帮会战/阵营攻防战立即参战）"
	score_label.add_theme_font_size_override("font_size", 14)
	score_label.modulate = Color("fef08a")
	v.add_child(score_label)

	status_label = Label.new()
	status_label.text = "战术提示: 中路 2.8m 城门可双 T 并排碰撞体堵门；潜行穿步 (NoUnitCollision) 可穿敌方防线绕后偷点!"
	status_label.add_theme_font_size_override("font_size", 12)
	status_label.modulate = Color("93c5fd")
	v.add_child(status_label)

	mode_list = ItemList.new()
	mode_list.custom_minimum_size = Vector2(628, 100)
	v.add_child(mode_list)

	var op_row := HBoxContainer.new()
	var btn_join := Button.new()
	btn_join.text = "加入选中战场"
	btn_join.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	btn_join.pressed.connect(func():
		var sel := mode_list.get_selected_items()
		if sel.is_empty():
			return
		var idx: int = int(sel[0])
		if idx >= 0 and idx < known_modes.size():
			net.join_battlefield("", str(known_modes[idx].get("mode_id", "guild_war")))
	)
	op_row.add_child(btn_join)
	var btn_refresh := Button.new()
	btn_refresh.text = "刷新态势"
	btn_refresh.pressed.connect(func(): net.get_battlefield_state())
	op_row.add_child(btn_refresh)
	var btn_leave := Button.new()
	btn_leave.text = "退出战场"
	btn_leave.pressed.connect(func(): net.leave_battlefield())
	op_row.add_child(btn_leave)
	v.add_child(op_row)

	var sh_lbl := Label.new()
	sh_lbl.text = "三据点实时争夺态势（西关哨塔 / 中路隘口 / 东营烽火）:"
	sh_lbl.add_theme_font_size_override("font_size", 13)
	sh_lbl.modulate = Color("86efac")
	v.add_child(sh_lbl)

	stronghold_list = ItemList.new()
	stronghold_list.custom_minimum_size = Vector2(628, 140)
	v.add_child(stronghold_list)

	var tac_row := HBoxContainer.new()
	var btn_gate := Button.new()
	btn_gate.text = "推进至中路隘口堵门 (0, 0)"
	btn_gate.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	btn_gate.pressed.connect(func(): net.move_battlefield_unit(0, 0, false))
	tac_row.add_child(btn_gate)
	var btn_flank := Button.new()
	btn_flank.text = "潜行穿人破阵绕后 (NoUnitCollision → 东营)"
	btn_flank.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	btn_flank.pressed.connect(func(): net.move_battlefield_unit(2200, 0, true))
	tac_row.add_child(btn_flank)
	v.add_child(tac_row)

func on_modes_loaded(modes: Array):
	known_modes = modes
	mode_list.clear()
	for m in modes:
		mode_list.add_item("%s | 上限%d人 | 目标%d分 | 胜:%dG / 负:%dG | 赛季分+%d" % [
			str(m.get("name", "")), int(m.get("max_players", 100)), int(m.get("target_score", 1000)),
			int(m.get("win_gold", 0)), int(m.get("lose_gold", 0)), int(m.get("win_season_score", 0)),
		])
	if modes.size() > 0:
		mode_list.select(0)

func on_state_updated(res: Dictionary):
	var in_bf: bool = bool(res.get("in_battlefield", false))
	current_state = res.get("state", {}) if in_bf else {}
	stronghold_list.clear()
	if not in_bf or current_state.is_empty():
		score_label.text = "当前未进入战场（选择下方帮会战/阵营攻防战立即参战）"
		return
	var s := current_state
	var fin_tag := ""
	if bool(s.get("finished", false)):
		var win_f: int = int(s.get("winner_faction", 0))
		fin_tag = " [已结算 · %s胜]" % ("守望联盟" if win_f == 1 else "灰烬部落")
	score_label.text = "%s | 守望 %d : %d 灰烬 (目标%d) | 参战 %d vs %d | 城门堵门人数:%d | 剩余:%ds%s" % [
		str(s.get("mode_name", "")),
		int(s.get("dawn_score", 0)), int(s.get("ember_score", 0)), int(s.get("target_score", 1000)),
		int(s.get("dawn_players", 0)), int(s.get("ember_players", 0)),
		int(s.get("gate_blockers", 0)), int(s.get("remaining_sec", 0)), fin_tag,
	]
	for sh in s.get("strongholds", []):
		var own: int = int(sh.get("owner_faction", 0))
		var own_name := "中立"
		if own == 1:
			own_name = "守望联盟"
		elif own == 2:
			own_name = "灰烬部落"
		stronghold_list.add_item("[%s] %s | 进度:%d | +%d分/s | 守望%d人 vs 灰烬%d人" % [
			own_name, str(sh.get("name", "")), int(sh.get("capture_progress", 0)),
			int(sh.get("score_per_sec", 0)), int(sh.get("dawn_present", 0)), int(sh.get("ember_present", 0)),
		])
