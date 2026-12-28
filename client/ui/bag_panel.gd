extends RefCounted
# 背包与角色装备槽面板组件 [I]。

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

const EQUIP_SLOTS := [
	["weapon", "武器槽"],
	["armor", "护甲槽"],
	["boots", "战靴槽"],
]

const CATEGORY_TAGS := {1: "[装备]", 2: "[消耗]", 3: "[材料]", 4: "[任务]", 5: "[货币]"}

var net
var on_notice: Callable
var panel: ColorRect
var stats_label: Label
var equip_slot_btns := {}
var bag_list: ItemList
var visible := false
var known_bag: Array = []
var known_equipped: Array = []

static func item_display_name(tpl_id: int) -> String:
	if ITEM_CATALOG.has(tpl_id):
		return str(ITEM_CATALOG[tpl_id])
	return "Item #%d" % tpl_id

func _init(layer: CanvasLayer, network, notice_cb: Callable):
	net = network
	on_notice = notice_cb
	_build(layer)

func toggle():
	visible = not visible
	panel.visible = visible
	if visible:
		net.get_inventory()

func close():
	visible = false
	if panel != null:
		panel.visible = false

func _build(layer: CanvasLayer):
	panel = ColorRect.new()
	panel.color = Color(0.04, 0.07, 0.11, 0.95)
	panel.position = Vector2(430, 96)
	panel.size = Vector2(460, 480)
	panel.visible = false
	layer.add_child(panel)
	var v := VBoxContainer.new()
	v.position = Vector2(16, 12)
	v.size = Vector2(428, 456)
	panel.add_child(v)
	var hdr_row := HBoxContainer.new()
	v.add_child(hdr_row)
	var hdr := Label.new()
	hdr.text = "背包与装备栏 [I]"
	hdr.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	hdr.add_theme_font_size_override("font_size", 18)
	hdr_row.add_child(hdr)
	var b_close := Button.new()
	b_close.text = "X"
	b_close.custom_minimum_size = Vector2(30, 0)
	b_close.focus_mode = Control.FOCUS_NONE
	b_close.pressed.connect(close)
	hdr_row.add_child(b_close)

	stats_label = Label.new()
	stats_label.text = "HP: --  ATK: --  DEF: --  SPD: --"
	stats_label.modulate = Color("d8f3dc")
	v.add_child(stats_label)

	var eq_lbl := Label.new()
	eq_lbl.text = "角色装备格（点击已穿戴装备可直接卸下）:"
	eq_lbl.add_theme_font_size_override("font_size", 14)
	eq_lbl.modulate = Color("f6d365")
	v.add_child(eq_lbl)

	for sd in EQUIP_SLOTS:
		var skey: String = str(sd[0])
		var sname: String = str(sd[1])
		var sbtn := Button.new()
		sbtn.text = "[%s] 空 (未穿戴)" % sname
		sbtn.alignment = HORIZONTAL_ALIGNMENT_LEFT
		sbtn.custom_minimum_size = Vector2(420, 32)
		sbtn.focus_mode = Control.FOCUS_NONE
		sbtn.disabled = true
		sbtn.pressed.connect(func(): net.unequip_item(skey))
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
			if on_notice.is_valid():
				on_notice.call("请先在背包中点选一件物品")
			return
		net.use_item(int(known_bag[sel[0]].get("uid", 0)), 1)
	)
	btns.add_child(b_use)
	var b_sort := Button.new()
	b_sort.text = "整理背包"
	b_sort.focus_mode = Control.FOCUS_NONE
	b_sort.pressed.connect(func(): net.sort_bag(0))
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

func on_loaded(data: Dictionary):
	known_bag = data.get("bag", [])
	known_equipped = data.get("equipped", [])
	stats_label.text = "HP:%d  ATK:%d  DEF:%d  SPD:%dcm/s" % [
		int(data.get("max_hp", 1000)),
		int(data.get("attack", 0)),
		int(data.get("defense", 0)),
		int(data.get("speed_cm", 600)),
	]
	var eq_by_slot := {}
	for it in known_equipped:
		eq_by_slot[str(it.get("slot", ""))] = it
	for sd in EQUIP_SLOTS:
		var skey: String = str(sd[0])
		var sname: String = str(sd[1])
		if equip_slot_btns.has(skey):
			var btn: Button = equip_slot_btns[skey]
			if eq_by_slot.has(skey):
				var eq_it: Dictionary = eq_by_slot[skey]
				var tid: int = int(eq_it.get("template_id", 0))
				var lv: int = int(eq_it.get("enhance_level", 0))
				var aff_cnt: int = eq_it.get("affix_effects", []).size()
				var enh_s := " +%d" % lv if lv > 0 else ""
				var aff_s := " [%d词条]" % aff_cnt if aff_cnt > 0 else ""
				btn.text = "[%s] %s%s%s   (点击卸下)" % [sname, item_display_name(tid), enh_s, aff_s]
				btn.disabled = false
			else:
				btn.text = "[%s] 空 (未穿戴)" % sname
				btn.disabled = true
	bag_list.clear()
	for it in known_bag:
		var tid: int = int(it.get("template_id", 0))
		var cnt: int = int(it.get("count", 1))
		var tag: String = str(CATEGORY_TAGS.get(int(it.get("category", 0)), "[物品]"))
		var flags := ""
		if bool(it.get("locked", false)):
			flags += "[锁]"
		if bool(it.get("bound", false)):
			flags += "[绑]"
		var lv: int = int(it.get("enhance_level", 0))
		var aff_cnt: int = it.get("affix_effects", []).size()
		var enh_s := " +%d" % lv if lv > 0 else ""
		var aff_s := " [%d词条]" % aff_cnt if aff_cnt > 0 else ""
		bag_list.add_item("%s%s %s%s%s x%d" % [tag, flags, item_display_name(tid), enh_s, aff_s, cnt])
