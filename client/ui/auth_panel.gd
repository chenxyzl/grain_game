extends RefCounted
# 正式账号登录 / 选服 / 选角面板组件。

const Config = preload("res://config.gd")
const WorldView = preload("res://world_view.gd")

var net
var overlay: ColorRect
var login_box: VBoxContainer
var server_box: VBoxContainer
var char_box: VBoxContainer
var auth_preset_select: OptionButton
var auth_url_input: LineEdit
var transport_select: OptionButton
var insecure_tls_check: CheckBox
var user_input: LineEdit
var pass_input: LineEdit
var server_list: ItemList
var char_list: ItemList
var char_name_input: LineEdit
var char_faction_select: OptionButton
var auth_err_label: Label
var known_servers: Array = []
var known_chars: Array = []

func _init(layer: CanvasLayer, network):
	net = network
	_build(layer)

func is_visible() -> bool:
	return overlay != null and overlay.visible

func _build(layer: CanvasLayer):
	overlay = ColorRect.new()
	overlay.color = Color(0.03, 0.06, 0.09, 0.92)
	overlay.position = Vector2(390, 100)
	overlay.size = Vector2(490, 490)
	overlay.visible = false
	layer.add_child(overlay)

	var root := VBoxContainer.new()
	root.position = Vector2(24, 20)
	root.size = Vector2(442, 450)
	overlay.add_child(root)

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
	var preset_row := HBoxContainer.new()
	login_box.add_child(preset_row)
	var preset_lbl := Label.new()
	preset_lbl.text = "登录服:"
	preset_lbl.custom_minimum_size = Vector2(68, 0)
	preset_row.add_child(preset_lbl)
	auth_preset_select = OptionButton.new()
	auth_preset_select.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	for i in Config.AUTH_SERVERS.size():
		var item: Dictionary = Config.AUTH_SERVERS[i]
		auth_preset_select.add_item(str(item.get("label", item.get("url", ""))), i)
	auth_preset_select.add_item("自定义地址 (手动输入)", Config.AUTH_SERVERS.size())
	auth_preset_select.item_selected.connect(func(idx: int):
		if idx >= 0 and idx < Config.AUTH_SERVERS.size():
			auth_url_input.text = str(Config.AUTH_SERVERS[idx].get("url", ""))
		else:
			auth_url_input.grab_focus()
			auth_url_input.select_all()
	)
	preset_row.add_child(auth_preset_select)

	auth_url_input = LineEdit.new()
	auth_url_input.placeholder_text = "登录服务器地址 (例如 https://127.0.0.1:8443)"
	auth_url_input.text = Config.DEFAULT_AUTH_URL
	auth_url_input.text_changed.connect(_sync_preset_selection)
	login_box.add_child(auth_url_input)

	var net_row := HBoxContainer.new()
	login_box.add_child(net_row)
	var tr_lbl := Label.new()
	tr_lbl.text = "协议:"
	tr_lbl.custom_minimum_size = Vector2(52, 0)
	net_row.add_child(tr_lbl)
	transport_select = OptionButton.new()
	transport_select.add_item("TCP+TLS (PC推荐)", 0)
	transport_select.add_item("WSS (WebSocket)", 1)
	transport_select.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	transport_select.item_selected.connect(func(idx: int):
		net.set_transport_mode("tcp" if idx == 0 else "ws")
	)
	net_row.add_child(transport_select)
	insecure_tls_check = CheckBox.new()
	insecure_tls_check.text = "允许自签证书"
	insecure_tls_check.button_pressed = true
	insecure_tls_check.toggled.connect(func(pressed: bool):
		net.set_insecure_tls(pressed)
	)
	net_row.add_child(insecure_tls_check)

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
		net.set_transport_mode("tcp" if transport_select.selected == 0 else "ws")
		net.set_insecure_tls(insecure_tls_check.button_pressed)
		net.login_account(auth_url_input.text, user_input.text, pass_input.text)
	)
	login_btns.add_child(btn_login)
	var btn_reg := Button.new()
	btn_reg.text = "Register"
	btn_reg.pressed.connect(func():
		auth_err_label.text = ""
		net.set_transport_mode("tcp" if transport_select.selected == 0 else "ws")
		net.set_insecure_tls(insecure_tls_check.button_pressed)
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
		var entry: Dictionary = known_servers[sel[0]]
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
	char_name_input.placeholder_text = "输入新角色名 (2-24字)"
	char_name_input.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	create_row.add_child(char_name_input)
	char_faction_select = OptionButton.new()
	char_faction_select.custom_minimum_size = Vector2(155, 0)
	char_faction_select.add_item("守望 Dawn (蓝)", 1)
	char_faction_select.add_item("灰烬 Ember (红)", 2)
	char_faction_select.select(0)
	create_row.add_child(char_faction_select)
	var btn_create := Button.new()
	btn_create.text = "创建角色 Create Character"
	btn_create.pressed.connect(func():
		auth_err_label.text = ""
		var sel_idx: int = char_faction_select.selected
		var fac_id: int = char_faction_select.get_item_id(sel_idx) if sel_idx >= 0 else 1
		if fac_id != 1 and fac_id != 2:
			fac_id = 1
		net.create_character(char_name_input.text, fac_id)
		char_name_input.text = ""
	)
	char_box.add_child(btn_create)

func _sync_preset_selection(raw_url: String):
	if auth_preset_select == null:
		return
	var clean := raw_url.strip_edges().trim_suffix("/")
	for i in Config.AUTH_SERVERS.size():
		if str(Config.AUTH_SERVERS[i].get("url", "")).strip_edges().trim_suffix("/") == clean:
			auth_preset_select.select(i)
			return
	auth_preset_select.select(Config.AUTH_SERVERS.size())

func on_state_changed(st: String):
	if not net.formal_mode:
		overlay.visible = false
		return
	if not net.auth_url.is_empty():
		auth_url_input.text = net.auth_url
		_sync_preset_selection(net.auth_url)
	if transport_select != null:
		transport_select.select(0 if net.transport_mode == "tcp" else 1)
		transport_select.disabled = OS.has_feature("web")
	if insecure_tls_check != null:
		insecure_tls_check.button_pressed = net.insecure_tls
	overlay.visible = (st != "world")
	login_box.visible = (st == "login")
	server_box.visible = (st == "server")
	char_box.visible = (st == "character")

func on_servers_loaded(servers: Array):
	known_servers = servers
	server_list.clear()
	for s in servers:
		var trs: Array = s.get("transports", [])
		var tr_text := ",".join(PackedStringArray(trs)) if not trs.is_empty() else "ws"
		server_list.add_item("%s  [%s | %s]" % [str(s.get("serverId", "")), str(s.get("status", "online")), tr_text])
	if servers.size() > 0:
		server_list.select(0)

func on_characters_loaded(chars: Array):
	known_chars = chars
	char_list.clear()
	for c in chars:
		var fac: int = int(c.get("faction", 1))
		char_list.add_item("[%s] %s  (#%d)" % [WorldView.faction_tag(fac, false), str(c.get("name", "")), int(c.get("id", 0))])
	if chars.size() > 0:
		char_list.select(0)

func on_entered_world():
	auth_err_label.text = ""
	overlay.visible = false

func on_error(msg: String):
	auth_err_label.text = msg
