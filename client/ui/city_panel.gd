extends RefCounted
# 多主城自由传送与溢出卫星城镇面板组件 [T]。

var net
var panel: ColorRect
var city_list: ItemList
var info_label: Label
var auto_fallback_cb: CheckBox
var visible := false
var known_targets: Array = []

func _init(layer: CanvasLayer, network):
	net = network
	_build(layer)

func toggle():
	visible = not visible
	panel.visible = visible
	if visible:
		net.list_cities()

func close():
	visible = false
	if panel != null:
		panel.visible = false

func _build(layer: CanvasLayer):
	panel = ColorRect.new()
	panel.color = Color(0.04, 0.08, 0.13, 0.94)
	panel.position = Vector2(360, 110)
	panel.size = Vector2(560, 440)
	panel.visible = false
	layer.add_child(panel)
	var v := VBoxContainer.new()
	v.position = Vector2(14, 12)
	v.size = Vector2(532, 416)
	panel.add_child(v)
	var hdr := HBoxContainer.new()
	var title := Label.new()
	title.text = "多主城自由传送 & 溢出卫星城镇 [T]"
	title.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	title.add_theme_font_size_override("font_size", 16)
	title.modulate = Color("7dd3fc")
	hdr.add_child(title)
	var close_btn := Button.new()
	close_btn.text = "X"
	close_btn.pressed.connect(close)
	hdr.add_child(close_btn)
	v.add_child(hdr)

	info_label = Label.new()
	info_label.text = "点击刷新加载主城实时负载..."
	info_label.add_theme_font_size_override("font_size", 12)
	info_label.modulate = Color("cbd5e1")
	v.add_child(info_label)

	city_list = ItemList.new()
	city_list.custom_minimum_size = Vector2(528, 280)
	v.add_child(city_list)

	var opt_row := HBoxContainer.new()
	auto_fallback_cb = CheckBox.new()
	auto_fallback_cb.text = "主城爆满时自动导流至开放中卫星城镇/空闲主城"
	auto_fallback_cb.button_pressed = true
	auto_fallback_cb.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	opt_row.add_child(auto_fallback_cb)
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
		if idx >= 0 and idx < known_targets.size():
			net.teleport_city(str(known_targets[idx].get("id", "")), auto_fallback_cb.button_pressed)
	)
	btn_row.add_child(tp_btn)
	v.add_child(btn_row)

func on_cities_loaded(data: Dictionary):
	known_targets.clear()
	if city_list == null:
		return
	city_list.clear()
	var rec_id: String = str(data.get("recommended_city_id", ""))
	if info_label != null:
		info_label.text = "世界: %s | 推荐空闲主城: %s | 无位面唯一大世界（满载自动开放周边城镇服务）" % [str(data.get("world_id", "")), rec_id]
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
		known_targets.append({"id": cid, "kind": "city"})
		city_list.add_item("[主城] %s%s (%d/%d, %s) (%d,%d)%s" % [
			cname, rec_tag, int(c.get("population", 0)), int(c.get("capacity", 0)),
			load_lv, int(c.get("spawn_x", 0)), int(c.get("spawn_y", 0)), ov_tag,
		])
	for s in data.get("satellites", []):
		var tid: String = str(s.get("town_id", ""))
		var tname: String = str(s.get("name", tid))
		var status_txt := "未开放"
		if bool(s.get("closing", false)):
			status_txt = "收摊倒计时中"
		elif bool(s.get("active", false)):
			status_txt = "临时集市开放中: " + ",".join(PackedStringArray(s.get("open_services", [])))
		known_targets.append({"id": tid, "kind": "satellite"})
		city_list.add_item("  ↳ [卫星城镇] %s (归属:%s) (%d,%d) [%s]" % [
			tname, str(s.get("parent_city_id", "")), int(s.get("spawn_x", 0)), int(s.get("spawn_y", 0)), status_txt,
		])
