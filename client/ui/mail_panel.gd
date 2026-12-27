extends RefCounted
# 正式版邮箱面板组件 [M]。

var net
var panel: ColorRect
var mail_list: ItemList
var mail_body_label: Label
var to_input: LineEdit
var title_input: LineEdit
var gold_input: LineEdit
var content_input: LineEdit
var visible := false
var known_mails: Array = []
var unread := 0
var unclaimed := 0

func _init(layer: CanvasLayer, network):
	net = network
	_build(layer)

func toggle():
	visible = not visible
	panel.visible = visible
	if visible:
		net.list_mails()

func close():
	visible = false
	if panel != null:
		panel.visible = false

func _build(layer: CanvasLayer):
	panel = ColorRect.new()
	panel.color = Color(0.04, 0.07, 0.11, 0.93)
	panel.position = Vector2(440, 80)
	panel.size = Vector2(480, 560)
	panel.visible = false
	layer.add_child(panel)
	var box_v := VBoxContainer.new()
	box_v.position = Vector2(16, 12)
	box_v.size = Vector2(448, 536)
	panel.add_child(box_v)
	var hdr_row := HBoxContainer.new()
	box_v.add_child(hdr_row)
	var hdr := Label.new()
	hdr.text = "MAILBOX [M]"
	hdr.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	hdr.add_theme_font_size_override("font_size", 18)
	hdr_row.add_child(hdr)
	var b_close := Button.new()
	b_close.text = "X"
	b_close.custom_minimum_size = Vector2(30, 0)
	b_close.pressed.connect(close)
	hdr_row.add_child(b_close)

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
	to_input = LineEdit.new()
	to_input.placeholder_text = "To Char ID"
	to_input.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	comp_row1.add_child(to_input)
	gold_input = LineEdit.new()
	gold_input.placeholder_text = "Gold"
	gold_input.text = "0"
	gold_input.custom_minimum_size = Vector2(90, 0)
	comp_row1.add_child(gold_input)
	title_input = LineEdit.new()
	title_input.placeholder_text = "Title"
	box_v.add_child(title_input)
	var comp_row2 := HBoxContainer.new()
	box_v.add_child(comp_row2)
	content_input = LineEdit.new()
	content_input.placeholder_text = "Message..."
	content_input.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	comp_row2.add_child(content_input)
	var b_send := Button.new()
	b_send.text = "Send"
	b_send.pressed.connect(func():
		var to_id := int(to_input.text)
		if to_id > 0:
			net.send_player_mail(to_id, title_input.text, content_input.text, int(gold_input.text))
			content_input.text = ""
	)
	comp_row2.add_child(b_send)

func on_mails_loaded(data: Dictionary):
	known_mails = data.get("headers", [])
	mail_list.clear()
	for m in known_mails:
		var flags := ""
		if not m.get("read", false):
			flags += "[NEW] "
		if m.get("has_attachments", false) and not m.get("claimed", false):
			flags += "[GIFT] "
		mail_list.add_item("%s%s (%s)" % [flags, str(m.get("title", "")), str(m.get("from_name", ""))])

func on_detail_loaded(detail: Dictionary):
	var h: Dictionary = detail.get("header", {})
	mail_body_label.text = "%s\nFrom: %s  Gold: %d  Gems: %d\n\n%s" % [
		str(h.get("title", "")), str(h.get("from_name", "")),
		int(h.get("gold", 0)), int(h.get("gems", 0)), str(detail.get("content", "")),
	]

func on_badge_updated(u: int, c: int):
	unread = u
	unclaimed = c
