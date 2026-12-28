extends RefCounted
# 装备打造、强化精炼（祝福值保底不碎装）与随机词条洗练面板组件 [N]。

const ITEM_NAMES := {
	1010001: "铁剑",
	1010002: "边境大剑",
	1020001: "斥候皮甲",
	1030001: "游侠战靴",
	1040001: "守护指环",
}

var net
var panel: ColorRect
var recipe_list: ItemList
var equip_list: ItemList
var detail_label: Label
var status_label: Label
var visible := false
var known_recipes: Array = []
var known_affixes: Dictionary = {} # effect_id -> {name, desc}
var known_items: Array = [] # equipped + bag equipment items
var max_enhance_level := 15
var max_blessing := 100

func _init(layer: CanvasLayer, network):
	net = network
	_build(layer)

func toggle():
	visible = not visible
	panel.visible = visible
	if visible:
		net.list_forge_recipes()
		net.get_inventory()

func close():
	visible = false
	if panel != null:
		panel.visible = false

func _build(layer: CanvasLayer):
	panel = ColorRect.new()
	panel.color = Color(0.06, 0.05, 0.09, 0.95)
	panel.position = Vector2(310, 88)
	panel.size = Vector2(660, 500)
	panel.visible = false
	layer.add_child(panel)
	var v := VBoxContainer.new()
	v.position = Vector2(14, 12)
	v.size = Vector2(632, 476)
	panel.add_child(v)

	var hdr := HBoxContainer.new()
	var title := Label.new()
	title.text = "装备锻造 · 强化保底 · 词条洗练（接入复式账本与 SkillModifier） [N]"
	title.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	title.add_theme_font_size_override("font_size", 15)
	title.modulate = Color("fdba74")
	hdr.add_child(title)
	var close_btn := Button.new()
	close_btn.text = "X"
	close_btn.pressed.connect(close)
	hdr.add_child(close_btn)
	v.add_child(hdr)

	status_label = Label.new()
	status_label.text = "强化失败绝不碎装/掉级，每次失败累计祝福值，满 100 保底必成；洗练词条穿戴即刻改写技能！"
	status_label.add_theme_font_size_override("font_size", 12)
	status_label.modulate = Color("fde68a")
	v.add_child(status_label)

	var r_lbl := Label.new()
	r_lbl.text = "打造配方（消耗金币 + 狼皮材料，产出带随机词条装备）:"
	r_lbl.add_theme_font_size_override("font_size", 13)
	r_lbl.modulate = Color("93c5fd")
	v.add_child(r_lbl)

	recipe_list = ItemList.new()
	recipe_list.custom_minimum_size = Vector2(628, 128)
	v.add_child(recipe_list)

	var btn_craft := Button.new()
	btn_craft.text = "打造选中装备"
	btn_craft.pressed.connect(func():
		var sel := recipe_list.get_selected_items()
		if sel.is_empty():
			return
		var idx: int = int(sel[0])
		if idx >= 0 and idx < known_recipes.size():
			net.craft_equipment(str(known_recipes[idx].get("recipe_id", "")))
	)
	v.add_child(btn_craft)

	var e_lbl := Label.new()
	e_lbl.text = "可强化 / 洗练装备（含已穿戴与背包装备，点选查看词条详情）:"
	e_lbl.add_theme_font_size_override("font_size", 13)
	e_lbl.modulate = Color("86efac")
	v.add_child(e_lbl)

	equip_list = ItemList.new()
	equip_list.custom_minimum_size = Vector2(628, 145)
	equip_list.item_selected.connect(func(idx: int): _refresh_detail(idx))
	v.add_child(equip_list)

	detail_label = Label.new()
	detail_label.text = "未选中装备"
	detail_label.add_theme_font_size_override("font_size", 12)
	detail_label.modulate = Color("e2e8f0")
	v.add_child(detail_label)

	var op_row := HBoxContainer.new()
	var btn_enh := Button.new()
	btn_enh.text = "强化精炼 (+1 / 祝福值保底)"
	btn_enh.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	btn_enh.pressed.connect(func():
		var uid := _selected_uid()
		if uid > 0:
			net.enhance_equipment(uid)
	)
	op_row.add_child(btn_enh)
	var btn_ref := Button.new()
	btn_ref.text = "洗练随机词条 (200G + 2材料)"
	btn_ref.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	btn_ref.pressed.connect(func():
		var uid := _selected_uid()
		if uid > 0:
			net.reforge_affixes(uid)
	)
	op_row.add_child(btn_ref)
	v.add_child(op_row)

func _selected_uid() -> int:
	var sel := equip_list.get_selected_items()
	if sel.is_empty():
		return 0
	var idx: int = int(sel[0])
	if idx >= 0 and idx < known_items.size():
		return int(known_items[idx].get("uid", 0))
	return 0

func _format_affixes(affixes: Array) -> String:
	if affixes.is_empty():
		return "无词条"
	var parts: Array[String] = []
	for eid in affixes:
		var key: String = str(eid)
		if known_affixes.has(key):
			var a: Dictionary = known_affixes[key]
			parts.append("%s(%s)" % [str(a.get("name", key)), str(a.get("desc", ""))])
		else:
			parts.append(key)
	return " | ".join(PackedStringArray(parts))

func _refresh_detail(idx: int):
	if idx < 0 or idx >= known_items.size():
		detail_label.text = "未选中装备"
		return
	var it: Dictionary = known_items[idx]
	var tid: int = int(it.get("template_id", 0))
	var lv: int = int(it.get("enhance_level", 0))
	var bless: int = int(it.get("enhance_blessing", 0))
	var affs: Array = it.get("affix_effects", [])
	detail_label.text = "%s +%d/%d | 祝福值: %d/%d | 词条: %s" % [
		str(ITEM_NAMES.get(tid, "装备#%d" % tid)), lv, max_enhance_level, bless, max_blessing, _format_affixes(affs),
	]

func on_recipes_loaded(data: Dictionary):
	known_recipes = data.get("recipes", [])
	max_enhance_level = int(data.get("max_enhance_level", 15))
	max_blessing = int(data.get("max_blessing", 100))
	known_affixes.clear()
	for a in data.get("affixes", []):
		known_affixes[str(a.get("effect_id", ""))] = a
	recipe_list.clear()
	for r in known_recipes:
		recipe_list.add_item("%s | 消耗:%dG + 材料x%d | 词条槽:%d (%s)" % [
			str(r.get("name", "")), int(r.get("gold_cost", 0)),
			int(r.get("material_count", 0)), int(r.get("affix_slots", 0)), str(r.get("pool_tag", "")),
		])
	if known_recipes.size() > 0:
		recipe_list.select(0)

func on_inventory_updated(data: Dictionary):
	known_items.clear()
	for it in data.get("equipped", []):
		known_items.append(it)
	for it in data.get("bag", []):
		if int(it.get("category", 0)) == 1:
			known_items.append(it)
	equip_list.clear()
	for it in known_items:
		var tid: int = int(it.get("template_id", 0))
		var sl: String = str(it.get("slot", ""))
		var prefix := "[已穿:%s]" % sl if not sl.is_empty() else "[背包]"
		var lv: int = int(it.get("enhance_level", 0))
		var bless: int = int(it.get("enhance_blessing", 0))
		var affs: Array = it.get("affix_effects", [])
		equip_list.add_item("%s %s +%d (祝福%d/%d) · %d词条" % [
			prefix, str(ITEM_NAMES.get(tid, "装备#%d" % tid)), lv, bless, max_blessing, affs.size(),
		])
	if known_items.size() > 0:
		equip_list.select(0)
		_refresh_detail(0)
	else:
		detail_label.text = "当前没有可强化/洗练的装备"

func on_forge_result(msg: String):
	status_label.text = msg
