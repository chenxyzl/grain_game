extends RefCounted
# 门派归属、双武器/同武器多心法、剑三式奇穴与门派日常面板组件 [K]。
# 同时维护心法 -> 技能栏 1..4 动态元数据映射，切武后客户端技能栏实时切换招式名、技能 ID 与冷却。

const DEFAULT_MARTIAL_ID := "ma_wuming_sword"
const WEAPON_SLOT_TOGGLE := 2

const SECONDARY_MARTIAL_OPTIONS := [
	["九剑心经(剑D)", "ma_jiujian_sword"],
	["镇岳枪诀(枪T)", "ma_zhenyue_spear"],
	["极寒玄诀(法D)", "ma_hanshuang_staff"],
]

const ACUPOINT_QUICK_OPTIONS := [
	["一重·清风剑意", "ma_wuming_sword", 1, "ap_wm_1_1"],
	["一重·疾影步", "ma_wuming_sword", 1, "ap_wm_1_2"],
	["二重·剑气纵横", "ma_wuming_sword", 2, "ap_wm_2_2"],
]

# 心法驱动的 4 槽位技能元数据（对齐 table/心法.xlsx 与 table/技能.xlsx）
const MARTIAL_SKILL_LOADOUTS := {
	"ma_wuming_sword": [
		{"id": 1, "label": "[1] 斩击", "cd_ms": 1500, "windup_ms": 0, "self": false, "basic": true},
		{"id": 2, "label": "[2] 战吼", "cd_ms": 8000, "windup_ms": 0, "self": true, "basic": false},
		{"id": 3, "label": "[3] 自愈", "cd_ms": 5000, "windup_ms": 0, "self": true, "basic": false},
		{"id": 1010002, "label": "[4] 剑气解控", "cd_ms": 12000, "windup_ms": 0, "self": true, "basic": false},
	],
	"ma_jiujian_sword": [
		{"id": 1, "label": "[1] 九剑斩", "cd_ms": 1500, "windup_ms": 0, "self": false, "basic": true},
		{"id": 1010101, "label": "[2] 烈焰冲锋", "cd_ms": 10000, "windup_ms": 0, "self": false, "basic": false},
		{"id": 1010002, "label": "[3] 剑意解控", "cd_ms": 12000, "windup_ms": 0, "self": true, "basic": false},
		{"id": 4, "label": "[4] 炎爆火球", "cd_ms": 6000, "windup_ms": 400, "self": false, "basic": false},
	],
	"ma_zhenyue_spear": [
		{"id": 1, "label": "[1] 破军刺", "cd_ms": 1500, "windup_ms": 0, "self": false, "basic": true},
		{"id": 2, "label": "[2] 镇岳吼", "cd_ms": 8000, "windup_ms": 0, "self": true, "basic": false},
		{"id": 3, "label": "[3] 铁骨调息", "cd_ms": 5000, "windup_ms": 0, "self": true, "basic": false},
		{"id": 1030101, "label": "[4] 惊鸿击落", "cd_ms": 8000, "windup_ms": 0, "self": false, "basic": false},
	],
	"ma_hanshuang_staff": [
		{"id": 1, "label": "[1] 霜刃", "cd_ms": 1500, "windup_ms": 0, "self": false, "basic": true},
		{"id": 1020102, "label": "[2] 极寒新星", "cd_ms": 10000, "windup_ms": 0, "self": false, "basic": false},
		{"id": 3, "label": "[3] 凝霜调息", "cd_ms": 5000, "windup_ms": 0, "self": true, "basic": false},
		{"id": 4, "label": "[4] 炽焰爆裂", "cd_ms": 6000, "windup_ms": 400, "self": false, "basic": false},
	],
}

var net
var on_switch_weapon: Callable
var panel: ColorRect
var info_label: Label
var daily_label: Label
var visible := false
var profile := {}

static func skills_for_martial(martial_id: String) -> Array:
	if MARTIAL_SKILL_LOADOUTS.has(martial_id):
		return MARTIAL_SKILL_LOADOUTS[martial_id]
	return MARTIAL_SKILL_LOADOUTS[DEFAULT_MARTIAL_ID]

func _init(layer: CanvasLayer, network, switch_cb: Callable):
	net = network
	on_switch_weapon = switch_cb
	_build(layer)

func toggle():
	visible = not visible
	panel.visible = visible
	if visible:
		net.get_sect_profile()

func close():
	visible = false
	if panel != null:
		panel.visible = false

func active_martial_id() -> String:
	var slot := int(profile.get("active_slot", 0))
	if slot == 1:
		var sec := str(profile.get("secondary_martial_id", ""))
		if not sec.is_empty():
			return sec
	var pri := str(profile.get("primary_martial_id", DEFAULT_MARTIAL_ID))
	return pri if not pri.is_empty() else DEFAULT_MARTIAL_ID

func _build(layer: CanvasLayer):
	panel = ColorRect.new()
	panel.color = Color(0.05, 0.06, 0.12, 0.94)
	panel.position = Vector2(360, 120)
	panel.size = Vector2(560, 410)
	panel.visible = false
	layer.add_child(panel)
	var v := VBoxContainer.new()
	v.position = Vector2(14, 12)
	v.size = Vector2(532, 386)
	panel.add_child(v)
	var hdr := HBoxContainer.new()
	var title := Label.new()
	title.text = "门派归属 / 双武器心法 / 剑三式奇穴 [K]"
	title.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	title.add_theme_font_size_override("font_size", 16)
	title.modulate = Color("fde68a")
	hdr.add_child(title)
	var close_btn := Button.new()
	close_btn.text = "X"
	close_btn.pressed.connect(close)
	hdr.add_child(close_btn)
	v.add_child(hdr)

	info_label = Label.new()
	info_label.text = "主门派: 无名剑庐 | 主心法: 无名剑法 | 副心法: 未装配"
	info_label.add_theme_font_size_override("font_size", 13)
	info_label.modulate = Color("e2e8f0")
	v.add_child(info_label)

	daily_label = Label.new()
	daily_label.text = "门派日常: 加载中..."
	daily_label.add_theme_font_size_override("font_size", 13)
	daily_label.modulate = Color("bbf7d0")
	v.add_child(daily_label)

	var daily_btn := Button.new()
	daily_btn.text = "领取门派日常奖励 (金币 + 门派声望)"
	daily_btn.pressed.connect(func(): net.claim_sect_daily())
	v.add_child(daily_btn)

	var sec_hdr := Label.new()
	sec_hdr.text = "拜访他派掌门偷师并装配副武器心法（支持同武器不同心法双修）:"
	sec_hdr.add_theme_font_size_override("font_size", 12)
	sec_hdr.modulate = Color("93c5fd")
	v.add_child(sec_hdr)
	var sec_row := HBoxContainer.new()
	for spec in SECONDARY_MARTIAL_OPTIONS:
		var b := Button.new()
		b.text = str(spec[0])
		b.size_flags_horizontal = Control.SIZE_EXPAND_FILL
		var mid := str(spec[1])
		b.pressed.connect(func():
			net.learn_martial(mid)
			var pm: String = str(profile.get("primary_martial_id", DEFAULT_MARTIAL_ID))
			net.equip_martials(pm, mid)
		)
		sec_row.add_child(b)
	v.add_child(sec_row)

	var ap_hdr := Label.new()
	ap_hdr.text = "快捷切换奇穴（脱战可切，战斗中锁定）:"
	ap_hdr.add_theme_font_size_override("font_size", 12)
	ap_hdr.modulate = Color("fcd34d")
	v.add_child(ap_hdr)
	var ap_row := HBoxContainer.new()
	for ap in ACUPOINT_QUICK_OPTIONS:
		var ab := Button.new()
		ab.text = str(ap[0])
		ab.size_flags_horizontal = Control.SIZE_EXPAND_FILL
		var m_id := str(ap[1])
		var tier_i := int(ap[2])
		var ap_id := str(ap[3])
		ab.pressed.connect(func(): net.set_acupoint(m_id, tier_i, ap_id))
		ap_row.add_child(ab)
	v.add_child(ap_row)

	var sw_btn := Button.new()
	sw_btn.text = "战中一键易武切武 [X] (触发易武连招)"
	sw_btn.pressed.connect(func():
		if on_switch_weapon.is_valid():
			on_switch_weapon.call()
	)
	v.add_child(sw_btn)

func on_profile_loaded(p: Dictionary):
	profile = p
	if info_label != null:
		var slot_txt := "主武器" if int(p.get("active_slot", 0)) == 0 else "副武器"
		info_label.text = "主门派: %s (声望 %d) | 当前: %s\n主心法: %s | 副心法: %s" % [
			str(p.get("sect_name", "")),
			int(p.get("reputation", 0)),
			slot_txt,
			str(p.get("primary_martial_id", "")),
			str(p.get("secondary_martial_id", "未装配")),
		]
	if daily_label != null:
		var d: Dictionary = p.get("daily", {})
		var st := "已领奖 ✓" if bool(d.get("claimed", false)) else ("已完成可领!" if bool(d.get("completed", false)) else "进行中")
		daily_label.text = "门派日常: %s (%d/%d) [%s]" % [str(d.get("title", "")), int(d.get("progress", 0)), int(d.get("target_count", 3)), st]
