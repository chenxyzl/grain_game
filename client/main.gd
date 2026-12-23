extends Node3D
const Wire = preload("res://wire.gd")
const Network = preload("res://network.gd")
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
var auth_url_input: LineEdit
var user_input: LineEdit
var pass_input: LineEdit
var server_list: ItemList
var char_list: ItemList
var char_name_input: LineEdit
var auth_err_label: Label
var known_servers: Array = []
var known_chars: Array = []
var hero_label: Label3D
var debug_panel: ColorRect
var debug_label: Label
var debug_visible := false
var migration_log: Array[String] = []
var prev_epoch := 0
var prev_region := Vector2i(0, 0)
var prev_node := 0
var combat_hp := 1000
var combat_max_hp := 1000
var combat_target := "None"
var combat_dead := false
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
var bag_list: ItemList
var equip_list: ItemList
var bag_visible := false
var known_bag: Array = []
var known_equipped: Array = []

var chat_panel: ColorRect
var chat_log_label: Label
var chat_input: LineEdit
var chat_lines: Array = []
var sys_menu_panel: ColorRect
var sys_menu_visible := false
var last_notice := ""
var mounted := false

const REMOTE_INTERP_DELAY_MS := 140
const REMOTE_DESPAWN_GRACE_MS := 400
const REMOTE_SNAP_DISTANCE := 8.0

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

func ring(parent: Node3D, radius: float, color: Color):
	var shape := TorusMesh.new()
	shape.inner_radius = radius - 0.024
	shape.outer_radius = radius + 0.024
	mesh(parent, shape, Vector3.UP * 0.04, color)

func figure(color: Color, title: String) -> Node3D:
	var body := Node3D.new()
	add_child(body)
	var cloak := CylinderMesh.new()
	cloak.top_radius = 0.24
	cloak.bottom_radius = 0.39
	cloak.height = 1.05
	mesh(body, cloak, Vector3.UP * 0.69, color)
	var head := SphereMesh.new()
	head.radius = 0.25
	head.height = 0.52
	mesh(body, head, Vector3.UP * 1.44, Color("f4c9a0"))
	var hat := CylinderMesh.new()
	hat.top_radius = 0.035
	hat.bottom_radius = 0.48
	hat.height = 0.29
	mesh(body, hat, Vector3.UP * 1.73, Color("473b38"))
	box(body, Vector3(0.53,0.1,0.53), Vector3.UP*0.89, Color("efb963"))
	box(body, Vector3(0.16,0.72,0.09), Vector3(0,0.82,0.31), Color("9b4038"))
	for side in [-1,1]:
		box(body,Vector3(0.17,0.26,0.24),Vector3(side*0.14,0.14,0),Color("263434"))
	var label := Label3D.new()
	label.text = title
	label.position.y = 2.2
	label.font_size = 48
	label.outline_size = 12
	label.billboard = BaseMaterial3D.BILLBOARD_ENABLED
	body.add_child(label)
	ring(body,0.4,color)
	return body

func terrain():
	var env := Environment.new()
	env.background_mode = Environment.BG_COLOR
	env.background_color = Color("b9d6db")
	env.ambient_light_source = Environment.AMBIENT_SOURCE_COLOR
	env.ambient_light_color = Color("e6f2ff")
	env.ambient_light_energy = 0.33
	env.fog_enabled = true
	env.fog_light_color = Color("b9d6db")
	env.fog_density = 0.006
	var world := WorldEnvironment.new()
	world.environment = env
	add_child(world)
	var sun := DirectionalLight3D.new()
	sun.rotation_degrees = Vector3(-46,-32,0)
	sun.shadow_enabled = true
	sun.light_color = Color("ffebce")
	sun.light_energy = 0.74
	add_child(sun)
	var colors := ["618a73","659383","799976","759587"]
	for x in [-1,1]:
		for z in [-1,1]:
			box(self,Vector3(512,0.2,512),Vector3(x*256,-0.11,z*256),Color(colors.pop_back()))
			# Decorative gates mark the four approaches, without blocking the origin.
			var at := Vector3(x*7,0,z*7)
			for side in [-1,1]:
				box(self,Vector3(0.21,3,0.21),at+Vector3(side*1.6,1.5,0),Color("954130"))
				box(self,Vector3(0.4,0.4,0.4),at+Vector3(side*1.6,0.2,0),Color("535e5b"))
			box(self,Vector3(4,0.32,0.28),at+Vector3.UP*2.85,Color("ad4832"))
			box(self,Vector3(4.6,0.18,0.85),at+Vector3.UP*3.1,Color("29424a"))
			box(self,Vector3(1.2,0.56,0.35),at+Vector3.UP*2.65,Color("cf9947"))
	for i in range(-16,17):
		var col := Color("ffbd48") if i==0 else (Color("91efcf") if i%8==0 else Color("719583"))
		var width := 0.11 if i==0 else (0.07 if i%8==0 else 0.016)
		box(self,Vector3(width,0.01,128),Vector3(i*4,0,0),col)
		box(self,Vector3(128,0.01,width),Vector3(0,0.003,i*4),col)
	var rng := RandomNumberGenerator.new()
	rng.seed = 186
	for i in 96:
		var a := rng.randf_range(0,TAU)
		var pos := Vector3(cos(a),0,sin(a))*rng.randf_range(14,61)
		box(self,Vector3(0.32,2,0.32),pos+Vector3.UP,Color("634940"))
		for j in 2:
			var crown := CylinderMesh.new()
			crown.top_radius = 0.05
			crown.bottom_radius = 1.5-j*0.4
			crown.radial_segments = 7
			crown.height = 2.6
			mesh(self,crown,pos+Vector3.UP*(2.5+j*1.2),Color("295949") if j==0 else Color("38745b"))

func _ready():
	preview = "--preview" in OS.get_cmdline_user_args()
	peer_check = "--peers" in OS.get_cmdline_user_args()
	smoke = "--smoke" in OS.get_cmdline_user_args()
	terrain()
	add_child(edge)
	hero = figure(Color("245d85"),"YOU")
	hero.add_child(rings)
	ring(rings,10,Color("8ee8dd"))
	add_child(camera)
	camera.current = true
	var layer := CanvasLayer.new()
	add_child(layer)
	var panel := ColorRect.new()
	panel.color = Color(0.035,0.09,0.12,0.88)
	panel.position = Vector2(20,20)
	panel.size = Vector2(402,180)
	layer.add_child(panel)
	hud.position = Vector2(36,30)
	hud.add_theme_font_size_override("font_size",17)
	hud.modulate = Color("eef8ed")
	layer.add_child(hud)
	var controls := Label.new()
	controls.text = "WASD Move / RMB Orbit / F AOI / F3 Debug / M Mail / B Build / Space Attack / Q Quest / G Mount / ESC Char"
	controls.position = Vector2(20,680)
	controls.text = "WASD Move | M Mail | I Bag | Enter Chat | Space Slash | Q Quest | G Mount | B Plot | F AOI | F3 Debug | ESC Close/Menu"
	controls.add_theme_constant_override("outline_size",5)
	layer.add_child(controls)
	minimap.position = Vector2(1060,20)
	layer.add_child(minimap)
	_build_debug_overlay(layer)
	_build_mail_ui(layer)
	_build_bag_ui(layer)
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
	net.gameplay_notice.connect(func(msg: String): last_notice = msg)
	add_child(net)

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
	bag_panel.color = Color(0.04, 0.07, 0.11, 0.93)
	bag_panel.position = Vector2(20, 210)
	bag_panel.size = Vector2(400, 390)
	bag_panel.visible = false
	layer.add_child(bag_panel)
	var v := VBoxContainer.new()
	v.position = Vector2(12, 10)
	v.size = Vector2(376, 370)
	bag_panel.add_child(v)
	var bag_hdr_row := HBoxContainer.new()
	v.add_child(bag_hdr_row)
	var hdr := Label.new()
	hdr.text = "INVENTORY & EQUIPMENT [I]"
	hdr.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	hdr.add_theme_font_size_override("font_size", 16)
	bag_hdr_row.add_child(hdr)
	var b_bag_close := Button.new()
	b_bag_close.text = "X"
	b_bag_close.custom_minimum_size = Vector2(30, 0)
	b_bag_close.pressed.connect(_close_bag)
	bag_hdr_row.add_child(b_bag_close)
	bag_stats_label = Label.new()
	bag_stats_label.text = "HP: --  ATK: --  DEF: --  SPD: --"
	v.add_child(bag_stats_label)
	var eq_lbl := Label.new()
	eq_lbl.text = "Equipped:"
	v.add_child(eq_lbl)
	equip_list = ItemList.new()
	equip_list.custom_minimum_size = Vector2(360, 95)
	v.add_child(equip_list)
	var bg_lbl := Label.new()
	bg_lbl.text = "Bag:"
	v.add_child(bg_lbl)
	bag_list = ItemList.new()
	bag_list.custom_minimum_size = Vector2(360, 145)
	v.add_child(bag_list)
	var btns := HBoxContainer.new()
	v.add_child(btns)
	var b_eq := Button.new()
	b_eq.text = "Equip Selected"
	b_eq.pressed.connect(func():
		var sel := bag_list.get_selected_items()
		if not sel.is_empty():
			net.equip_item(str(known_bag[sel[0]].get("uid", "")))
	)
	btns.add_child(b_eq)
	var b_un := Button.new()
	b_un.text = "Unequip Selected"
	b_un.pressed.connect(func():
		var sel := equip_list.get_selected_items()
		if not sel.is_empty():
			net.unequip_item(str(known_equipped[sel[0]].get("slot", "")))
	)
	btns.add_child(b_un)

func _on_inventory_loaded(data: Dictionary):
	known_bag = data.get("bag", [])
	known_equipped = data.get("equipped", [])
	bag_stats_label.text = "HP:%d  ATK:%d  DEF:%d  SPD:%dcm/s" % [
		int(data.get("max_hp", 0)), int(data.get("attack", 0)),
		int(data.get("defense", 0)), int(data.get("speed_cm", 0))
	]
	equip_list.clear()
	for it in known_equipped:
		equip_list.add_item("[%s] Tpl#%d (%s)" % [str(it.get("slot", "")), int(it.get("template_id", 0)), str(it.get("uid", ""))])
	bag_list.clear()
	for it in known_bag:
		bag_list.add_item("Tpl#%d x%d (%s)" % [int(it.get("template_id", 0)), int(it.get("count", 1)), str(it.get("uid", ""))])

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
	auth_overlay.position = Vector2(400, 140)
	auth_overlay.size = Vector2(460, 420)
	auth_overlay.visible = false
	layer.add_child(auth_overlay)

	var root := VBoxContainer.new()
	root.position = Vector2(24, 20)
	root.size = Vector2(412, 380)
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
	auth_url_input = LineEdit.new()
	auth_url_input.placeholder_text = "Auth HTTPS URL (e.g. https://127.0.0.1:8443)"
	auth_url_input.text = "https://127.0.0.1:8443"
	login_box.add_child(auth_url_input)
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
		net.login_account(auth_url_input.text, user_input.text, pass_input.text)
	)
	login_btns.add_child(btn_login)
	var btn_reg := Button.new()
	btn_reg.text = "Register"
	btn_reg.pressed.connect(func():
		auth_err_label.text = ""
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
	char_name_input.placeholder_text = "New character name"
	char_name_input.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	create_row.add_child(char_name_input)
	var btn_create := Button.new()
	btn_create.text = "Create"
	btn_create.pressed.connect(func():
		auth_err_label.text = ""
		net.create_character(char_name_input.text)
		char_name_input.text = ""
	)
	create_row.add_child(btn_create)

func _on_auth_state_changed(st: String, _msg: String):
	if not net.formal_mode:
		auth_overlay.visible = false
		return
	if not net.auth_url.is_empty():
		auth_url_input.text = net.auth_url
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
		char_list.add_item("%s  (#%d)" % [str(c.get("name", "")), int(c.get("id", 0))])
	if chars.size() > 0:
		char_list.select(0)

func _on_entered_world(character: Dictionary):
	auth_err_label.text = ""
	auth_overlay.visible = false
	for child in hero.get_children():
		if child is Label3D:
			child.text = str(character.get("name", "YOU"))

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
	for entry in others.values():
		(entry["body"] as Node3D).queue_free()
	others.clear()

func on_area(change: Dictionary):
	var now_ms := Time.get_ticks_msec()
	if change.get(2,0):
		clear_others()
	for op in [5,3,4]:
		for raw in change.get(op,[]):
			var row := wire.decode(raw)
			var npc: bool = row.get(2,0)==1
			var key := ("NPC " if npc else "P ") + str(row.get(1,0))
			if op==5:
				# Grace window prevents flicker/teleport during cross-region handoff.
				if others.has(key):
					others[key]["leaving_at"] = now_ms
				continue
			var tx := Wire.signed(row.get(3,0))/100.0
			var tz := Wire.signed(row.get(4,0))/100.0
			var target := Vector3(tx, terrain_height(tx, tz), tz)
			if not others.has(key):
				var body := figure(Color("ce6a36") if npc else Color("54419d"),key if npc else "P"+key.right(3))
				body.position = target
				others[key] = {
					"body": body,
					"target": target,
					"snapshots": [{"t": now_ms, "pos": target}],
					"vel": Vector3.ZERO,
					"leaving_at": 0,
				}
			else:
				var entry: Dictionary = others[key]
				entry["leaving_at"] = 0
				entry["target"] = target
				var snaps: Array = entry["snapshots"]
				if not snaps.is_empty():
					var prev: Dictionary = snaps[snaps.size() - 1]
					var dt_ms: int = now_ms - int(prev["t"])
					if dt_ms <= 0:
						prev["pos"] = target
					else:
						# If entity was idle for >250ms before moving again, anchor the idle snapshot
						# one server tick (100ms) prior so the first step glides smoothly instead of jumping.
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
			if npc and op==4:
				seen_npc = true

func _input(event):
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
		if mail_visible or bag_visible or debug_visible or build_mode:
			_close_mail()
			_close_bag()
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
		if event.button_index==MOUSE_BUTTON_WHEEL_UP:
			zoom = maxf(4,zoom-1)
		if event.button_index==MOUSE_BUTTON_WHEEL_DOWN:
			zoom = minf(36,zoom+1)
	if event is InputEventKey and event.pressed and not event.echo and event.keycode==KEY_ENTER:
		if net.joined and net.formal_mode and chat_input != null and not chat_input.has_focus():
			chat_input.grab_focus()
			return
	if get_viewport().gui_get_focus_owner() is LineEdit:
		return
	if event is InputEventKey and event.pressed and not event.echo and event.keycode==KEY_F:
		rings.visible = not rings.visible
	if event is InputEventKey and event.pressed and not event.echo and event.keycode==KEY_F3:
		debug_visible = not debug_visible
		debug_panel.visible = debug_visible
	if event is InputEventKey and event.pressed and not event.echo and event.keycode==KEY_M:
		if net.joined and net.formal_mode:
			mail_visible = not mail_visible
			mail_panel.visible = mail_visible
			if mail_visible:
				net.list_mails()
	if event is InputEventKey and event.pressed and not event.echo and event.keycode==KEY_I:
		if net.joined and net.formal_mode:
			bag_visible = not bag_visible
			bag_panel.visible = bag_visible
			if bag_visible:
				net.get_inventory()
	if event is InputEventKey and event.pressed and not event.echo and event.keycode==KEY_SPACE:
		net.cast_slash_npc(1)
	if event is InputEventKey and event.pressed and not event.echo and event.keycode==KEY_Q:
		net.accept_default_quest()
	if event is InputEventKey and event.pressed and not event.echo and event.keycode==KEY_G:
		mounted = not mounted
		net.toggle_mount(1 if mounted else 0)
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
		dir = Vector3.LEFT if goal.x > -2 else Vector3.ZERO
		if crossed and seen_npc and gates.size()>=2 and last_bound==6400:
			print("SMOKE OK: cross-node, NPC delta, 128m world")
			get_tree().quit()
		if Time.get_ticks_msec()>20000:
			print("SMOKE FAILED ",net.status," ",goal," ",gates," npc=",seen_npc)
			get_tree().quit(1)
	timer += dt
	if net.joined and not net.inflight and timer>=0.05 and dir.length()>0:
		timer = 0
		var step_delta := Vector2i(roundi(dir.x*29),roundi(dir.z*29))
		goal += Vector3(step_delta.x, 0, step_delta.y) / 100.0
		net.step(step_delta)
		hero.rotation.y = atan2(-dir.x,-dir.z)
	hero.position = hero.position.lerp(goal,1-exp(-dt*22))
	_update_remote_entities(dt)
	camera.position = hero.position + Vector3(0,sin(pitch),cos(pitch)).rotated(Vector3.UP,yaw)*zoom
	camera.look_at(hero.position+Vector3.UP)
	var zone := "TOWN" if state.get(12,0) else "FIELD"
	if state.get(10,0): zone += " / ISOLATED"
	if state.get(14,0): zone += " / HOT"
	if state.get(9,0): zone += " / DENIED"
	elif state.get(3,0): zone += " / BLOCKED"
	hud.text = "G R A I N    /    FRONTIER     •     %s\n%s    %.0f m world   Mail: %d new / %d gift\nPosition   %.2f, %.2f m   %s\nRegion   %d, %d    Node   %d    Epoch   %d\nVisible   %d    AOI   #%d    Packets   %d\nHP   %d/%d (%s)   RTT   %d ms   FPS   %d" % [net.status,zone,last_bound/50.0,mail_unread,mail_unclaimed,goal.x,goal.z,last_notice,Wire.signed(state.get(5,0)),Wire.signed(state.get(6,0)),state.get(11,0),state.get(7,0),others.size(),net.sequence,net.packets,combat_hp,combat_max_hp,"DEAD" if combat_dead else "ALIVE",net.rtt,Engine.get_frames_per_second()]
	if debug_visible:
		var rx := Wire.signed(state.get(5,0))
		var ry := Wire.signed(state.get(6,0))
		var side := "WEST" if rx < 0 else "EAST"
		var cap: int = state.get(13, 0)
		var reopen := int(floor(cap * 0.8))
		var npc_count := 0
		for k in others:
			if k.begins_with("NPC"):
				npc_count += 1
		var player_count := others.size() - npc_count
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
			"Entities: %d players, %d NPCs (total %d)" % [player_count, npc_count, others.size()],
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
