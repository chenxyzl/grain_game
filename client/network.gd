extends Node
const Wire = preload("res://wire.gd")
const Config = preload("res://config.gd")
const RpcIDs = preload("res://rpc_ids.gen.gd")

signal moved(state: Dictionary)
signal area(delta: Dictionary)
signal reset
signal auth_state_changed(stage: String, message: String)
signal servers_loaded(servers: Array)
signal characters_loaded(characters: Array)
signal entered_world(character: Dictionary)
signal auth_error(message: String)
signal mails_loaded(data: Dictionary)
signal mail_detail_loaded(detail: Dictionary)
signal mail_badge_updated(unread: int, unclaimed: int)
signal inventory_loaded(data: Dictionary)
signal chat_received(line: String)
signal gameplay_notice(message: String)
signal skill_cast_result(res: Dictionary)
signal combat_action_result(res: Dictionary)
signal combat_event_pushed(push: Dictionary)
signal respawned(res: Dictionary)
signal quests_loaded(quests: Array)
signal mount_changed(mount_id: int, speed_cm: int)
signal cities_loaded(data: Dictionary)
signal city_teleported(res: Dictionary)
signal red_dots_updated(dots: Dictionary)
signal sect_profile_loaded(profile: Dictionary)
signal weapon_switched(res: Dictionary)
signal raids_loaded(raids: Array)
signal raid_state_updated(state: Dictionary)
signal raid_progress_loaded(progress: Dictionary)
signal forge_recipes_loaded(data: Dictionary)
signal forge_result_received(msg: String)
signal battlefields_loaded(modes: Array)
signal battlefield_state_updated(state: Dictionary)

var peer := WebSocketPeer.new()
var tcp_peer := StreamPeerTCP.new()
var tls_peer: StreamPeerTLS = null
var tcp_rx_buf := PackedByteArray()
var transport_mode := Config.DEFAULT_TRANSPORT # tcp (PC TCP+TLS default) | ws (Web WSS)
var tcp_endpoint := ""
var tcp_host := ""
var tcp_use_tls := true
var endpoint := "ws://127.0.0.1:8080/ws"
var auth_url := Config.DEFAULT_AUTH_URL
var insecure_tls := Config.DEFAULT_INSECURE_TLS
var formal_mode := true

var key: String
var session_token := ""
var account_id := 0
var session_id := ""
var pending_ticket := ""
var selected_server := ""
var selected_character := {}
var characters: Array = []

var cli_user := ""
var cli_pass := ""
var cli_server := ""
var cli_char := ""

var status := "Idle"
var stage := "guest" # guest | login | server | character | world
var sn := 0
var input_seq := 0
var pending_inputs: Array = []
var sequence := 0
var last_aoi_codec := Wire.AOI_CODEC_PROTOBUF
var last_aoi_bytes := 0
var aoi_bitpack_frames := 0
var aoi_proto_frames := 0
var rtt := 0
var packets := 0
var sent := {}
var inflight := false
var joined := false
var authenticated := false
var online := false
var retry := 0
var last_move := 0
var last_ping := 0
var opened := 0
var wire := Wire.new()
var http_req: HTTPRequest
var pending_http := ""
var pending_login_user := ""
var pending_login_pass := ""

func _ready():
	key = Crypto.new().generate_random_bytes(32).hex_encode()
	http_req = HTTPRequest.new()
	add_child(http_req)
	http_req.request_completed.connect(_on_http_completed)

	var explicit_formal := false
	var guest_requested := false
	for arg in OS.get_cmdline_user_args():
		if arg.begins_with("--url="):
			endpoint = arg.trim_prefix("--url=")
			guest_requested = true
		elif arg == "--guest" or arg == "--smoke" or arg == "--peers" or arg == "--preview":
			guest_requested = true
		elif arg.begins_with("--transport="):
			transport_mode = arg.trim_prefix("--transport=").to_lower()
		elif arg.begins_with("--tcp="):
			tcp_endpoint = arg.trim_prefix("--tcp=")
		elif arg.begins_with("--auth="):
			auth_url = arg.trim_prefix("--auth=").trim_suffix("/")
			explicit_formal = true
		elif arg == "--formal":
			explicit_formal = true
		elif arg == "--insecure-tls":
			insecure_tls = true
		elif arg == "--strict-tls":
			insecure_tls = false
		elif arg.begins_with("--user="):
			cli_user = arg.trim_prefix("--user=")
		elif arg.begins_with("--pass="):
			cli_pass = arg.trim_prefix("--pass=")
		elif arg.begins_with("--server="):
			cli_server = arg.trim_prefix("--server=")
		elif arg.begins_with("--char="):
			cli_char = arg.trim_prefix("--char=")
	if guest_requested and not explicit_formal:
		formal_mode = false
		transport_mode = "ws"
	if OS.has_feature("web") or transport_mode != "tcp":
		transport_mode = "ws"

	if formal_mode:
		stage = "login"
		status = "Login required"
		auth_state_changed.emit(stage, status)
		if not auth_url.is_empty() and not cli_user.is_empty() and not cli_pass.is_empty():
			register_or_login_auto(auth_url, cli_user, cli_pass)
	else:
		stage = "guest"
		connect_guest_gate()

func set_transport_mode(mode: String):
	var m := mode.strip_edges().to_lower()
	if OS.has_feature("web") or m != "tcp":
		transport_mode = "ws"
	else:
		transport_mode = "tcp"

func set_insecure_tls(enabled: bool):
	insecure_tls = enabled

func _tls_options() -> TLSOptions:
	if insecure_tls:
		return TLSOptions.client_unsafe()
	return TLSOptions.client()

func _http_json(kind: String, method: int, path: String, body_dict = null, headers: PackedStringArray = PackedStringArray()):
	if pending_http != "":
		auth_error.emit("Request already in progress")
		return
	var url := auth_url.trim_suffix("/") + path
	if not url.begins_with("https://"):
		auth_error.emit("Auth URL must start with https://")
		return
	var hdrs := PackedStringArray(["Content-Type: application/json"])
	for h in headers:
		hdrs.append(h)
	var body := ""
	if body_dict != null:
		body = JSON.stringify(body_dict)
	http_req.set_tls_options(_tls_options())
	pending_http = kind
	var err := http_req.request(url, hdrs, method, body)
	if err != OK:
		pending_http = ""
		auth_error.emit("HTTPS request failed: error %d" % err)

func register_account(base_url: String, username: String, password: String):
	auth_url = base_url.strip_edges().trim_suffix("/")
	pending_login_user = username.strip_edges()
	pending_login_pass = password
	status = "Registering..."
	_http_json("register", HTTPClient.METHOD_POST, "/v1/accounts", {
		"username": pending_login_user,
		"password": password,
	})

func register_or_login_auto(base_url: String, username: String, password: String):
	auth_url = base_url.strip_edges().trim_suffix("/")
	pending_login_user = username.strip_edges()
	pending_login_pass = password
	status = "Registering..."
	_http_json("auto_register", HTTPClient.METHOD_POST, "/v1/accounts", {
		"username": pending_login_user,
		"password": password,
	})

func login_account(base_url: String, username: String, password: String):
	auth_url = base_url.strip_edges().trim_suffix("/")
	pending_login_user = username.strip_edges()
	pending_login_pass = password
	status = "Logging in..."
	_http_json("login", HTTPClient.METHOD_POST, "/v1/login", {
		"username": pending_login_user,
		"password": password,
	})

func fetch_servers():
	status = "Loading servers..."
	_http_json("servers", HTTPClient.METHOD_GET, "/v1/servers")

func select_server(server_id: String, fallback_gate_url := ""):
	selected_server = server_id
	if not fallback_gate_url.is_empty():
		endpoint = fallback_gate_url
	status = "Requesting admission ticket..."
	_http_json("ticket", HTTPClient.METHOD_POST, "/v1/tickets", {
		"serverId": server_id,
		"transport": transport_mode,
	}, PackedStringArray(["Authorization: Bearer " + session_token]))

func logout_account():
	if not session_token.is_empty():
		_http_json("logout", HTTPClient.METHOD_POST, "/v1/logout", null, PackedStringArray(["Authorization: Bearer " + session_token]))
	session_token = ""
	account_id = 0
	session_id = ""
	pending_ticket = ""
	disconnect_gate(false)
	stage = "login"
	status = "Logged out"
	auth_state_changed.emit(stage, status)

func _on_http_completed(result: int, response_code: int, _headers: PackedStringArray, body: PackedByteArray):
	var kind := pending_http
	pending_http = ""
	if result != HTTPRequest.RESULT_SUCCESS:
		var msg := "Auth service unreachable (HTTP result %d)" % result
		status = msg
		auth_error.emit(msg)
		return
	var text := body.get_string_from_utf8()
	var parsed = JSON.parse_string(text) if not text.is_empty() else {}
	if response_code < 200 or response_code >= 300:
		if kind == "auto_register" and response_code == 409:
			login_account(auth_url, pending_login_user, pending_login_pass)
			return
		var err_msg := "Auth error %d" % response_code
		if parsed is Dictionary and parsed.has("message"):
			err_msg = "%s (%d)" % [str(parsed["message"]), response_code]
		status = err_msg
		auth_error.emit(err_msg)
		return
	match kind:
		"register", "auto_register":
			login_account(auth_url, pending_login_user, pending_login_pass)
		"login":
			if parsed is Dictionary:
				account_id = int(parsed.get("accountId", 0))
				session_id = str(parsed.get("sessionId", ""))
				session_token = str(parsed.get("sessionToken", ""))
				pending_login_pass = ""
				stage = "server"
				status = "Select server"
				auth_state_changed.emit(stage, status)
				fetch_servers()
		"servers":
			var list: Array = []
			if parsed is Dictionary and parsed.get("servers") is Array:
				list = parsed["servers"]
			if list.is_empty():
				list = [{"serverId": "grain_game_dev", "status": "online", "transports": ["ws"]}]
			servers_loaded.emit(list)
			if not cli_user.is_empty():
				var target_id := cli_server if not cli_server.is_empty() else str(list[0].get("serverId", "grain_game_dev"))
				select_server(target_id)
		"ticket":
			if parsed is Dictionary:
				pending_ticket = str(parsed.get("ticket", ""))
				var assigned_tr := str(parsed.get("transport", transport_mode)).to_lower()
				var assigned_ep := str(parsed.get("endpoint", ""))
				if OS.has_feature("web"):
					assigned_tr = "ws"
				if assigned_tr == "tcp":
					transport_mode = "tcp"
					if tcp_endpoint.is_empty() and not assigned_ep.is_empty():
						tcp_endpoint = assigned_ep
				elif assigned_tr == "ws":
					transport_mode = "ws"
					if not assigned_ep.is_empty():
						endpoint = assigned_ep
				connect_formal_gate()

func connect_guest_gate():
	transport_mode = "ws"
	peer = WebSocketPeer.new()
	opened = Time.get_ticks_msec()
	status = "Connecting"
	if peer.connect_to_url(endpoint + "?token=" + key) != OK:
		disconnect_gate(true)

func connect_formal_gate():
	opened = Time.get_ticks_msec()
	authenticated = false
	joined = false
	if transport_mode == "tcp" and not tcp_endpoint.is_empty():
		_connect_formal_tcp()
		return
	transport_mode = "ws"
	peer = WebSocketPeer.new()
	status = "Connecting to Gate (WSS)..."
	var clean_url := endpoint.split("?")[0]
	var err := peer.connect_to_url(clean_url, _tls_options()) if clean_url.begins_with("wss://") else peer.connect_to_url(clean_url)
	if err != OK:
		auth_error.emit("Failed to connect to Gate")
		disconnect_gate(false)

func _connect_formal_tcp():
	tcp_peer = StreamPeerTCP.new()
	tls_peer = null
	tcp_rx_buf = PackedByteArray()
	var raw := tcp_endpoint.strip_edges()
	tcp_use_tls = true
	if raw.begins_with("tcp://"):
		tcp_use_tls = false
		raw = raw.trim_prefix("tcp://")
	elif raw.begins_with("tls://"):
		raw = raw.trim_prefix("tls://")
	var parts := raw.rsplit(":", false, 1)
	if parts.size() != 2 or int(parts[1]) <= 0:
		auth_error.emit("Invalid Gate TCP address: " + tcp_endpoint)
		disconnect_gate(false)
		return
	tcp_host = parts[0]
	var port := int(parts[1])
	status = "Connecting to Gate (TCP+TLS)..." if tcp_use_tls else "Connecting to Gate (TCP)..."
	var err := tcp_peer.connect_to_host(tcp_host, port)
	if err != OK:
		auth_error.emit("Failed to connect to Gate TCP (%d)" % err)
		disconnect_gate(false)

func disconnect_gate(auto_retry := true):
	peer.close()
	if tls_peer != null:
		tls_peer.disconnect_from_stream()
		tls_peer = null
	tcp_peer.disconnect_from_host()
	tcp_rx_buf = PackedByteArray()
	online = false
	authenticated = false
	joined = false
	inflight = false
	sequence = 0
	pending_inputs.clear()
	sent.clear()
	if not formal_mode and auto_retry:
		retry = Time.get_ticks_msec() + 2000
		status = "Offline / retrying"
	elif formal_mode:
		retry = 0
		if stage == "world" or stage == "character":
			stage = "server"
			status = "Disconnected — select server to reconnect"
			auth_state_changed.emit(stage, status)
	reset.emit()

func _active_tcp_stream() -> StreamPeer:
	if tcp_use_tls:
		return tls_peer
	return tcp_peer

func send(rpc: int, body := PackedByteArray()):
	sn += 1
	var packet := Wire.request(sn, rpc, body)
	var err := OK
	if transport_mode == "tcp":
		var stream := _active_tcp_stream()
		if stream == null:
			disconnect_gate(false)
			return
		var n := packet.size()
		var framed := PackedByteArray([
			(n >> 24) & 0xFF,
			(n >> 16) & 0xFF,
			(n >> 8) & 0xFF,
			n & 0xFF,
		])
		framed.append_array(packet)
		err = stream.put_data(framed)
	else:
		err = peer.send(packet)
	if err != OK:
		disconnect_gate(not formal_mode)
		return
	sent[sn] = [rpc, Time.get_ticks_msec()]

func create_character(char_name: String, faction := 1):
	if not authenticated:
		return
	var req_id := "gd-" + Crypto.new().generate_random_bytes(8).hex_encode()
	status = "Creating character..."
	send(RpcIDs.CREATE_CHARACTER, Wire.create_character(char_name.strip_edges(), req_id, faction))

func select_character(char_id: int):
	if not authenticated:
		return
	status = "Entering world..."
	send(RpcIDs.SELECT_CHARACTER, Wire.select_character(char_id))

func leave_world():
	if not joined or not formal_mode:
		return
	send(RpcIDs.LEAVE_WORLD)

func list_mails():
	if joined and formal_mode:
		send(RpcIDs.LIST_MAIL_HEADERS, Wire.list_mails_req(0, 50))

func read_mail(mail_id: int):
	if joined and formal_mode:
		send(RpcIDs.READ_MAIL, Wire.mail_id_req(mail_id))

func claim_mail(mail_id: int):
	if joined and formal_mode:
		send(RpcIDs.CLAIM_MAIL, Wire.mail_id_req(mail_id))

func claim_all_mails():
	if joined and formal_mode:
		send(RpcIDs.CLAIM_ALL_MAILS)

func delete_mail(mail_id: int):
	if joined and formal_mode:
		send(RpcIDs.DELETE_MAIL, Wire.mail_id_req(mail_id))

func delete_read_mails():
	if joined and formal_mode:
		send(RpcIDs.DELETE_READ_MAILS)

func send_player_mail(to_uid: int, title: String, content: String, gold: int):
	if joined and formal_mode:
		var req_id := "pm-" + Crypto.new().generate_random_bytes(6).hex_encode()
		send(RpcIDs.SEND_PLAYER_MAIL, Wire.send_player_mail_req(to_uid, title, content, gold, req_id))

func select_and_cast(target_id: int, is_npc: bool, skill_id: int, aim_yaw := 0.0):
	if joined and formal_mode:
		send(RpcIDs.SELECT_TARGET, Wire.select_target_req(target_id, is_npc))
		var cid := "cast-" + Crypto.new().generate_random_bytes(6).hex_encode()
		send(RpcIDs.CAST_SKILL, Wire.cast_skill_req(skill_id, cid, 0, 0, aim_yaw, 0, Time.get_ticks_msec(), 0))

func cast_self_skill(skill_id: int, aim_yaw := 0.0):
	if joined and formal_mode:
		var cid := "cast-" + Crypto.new().generate_random_bytes(6).hex_encode()
		send(RpcIDs.CAST_SKILL, Wire.cast_skill_req(skill_id, cid, 0, 0, aim_yaw, 0, Time.get_ticks_msec(), 0))

func send_combat_action(action_type: int, aim_yaw := 0.0):
	if joined and formal_mode:
		send(RpcIDs.COMBAT_ACTION, Wire.combat_action_req(action_type, aim_yaw, Time.get_ticks_msec()))

func get_sect_profile():
	if joined and formal_mode:
		send(RpcIDs.GET_SECT_PROFILE)

func join_sect(sect_id: String):
	if joined and formal_mode and not sect_id.is_empty():
		send(RpcIDs.JOIN_SECT, Wire.join_sect_req(sect_id))

func learn_martial(martial_id: String):
	if joined and formal_mode and not martial_id.is_empty():
		send(RpcIDs.LEARN_MARTIAL_FROM_MASTER, Wire.learn_martial_req(martial_id))

func equip_martials(primary_id: String, secondary_id: String):
	if joined and formal_mode:
		send(RpcIDs.EQUIP_MARTIALS, Wire.equip_martials_req(primary_id, secondary_id))

func set_acupoint(martial_id: String, tier: int, acupoint_id: String):
	if joined and formal_mode:
		send(RpcIDs.SET_ACUPOINT, Wire.set_acupoint_req(martial_id, tier, acupoint_id))

func claim_sect_daily():
	if joined and formal_mode:
		send(RpcIDs.CLAIM_SECT_DAILY)

func switch_weapon(target_slot := 2, aim_yaw := 0.0):
	if joined and formal_mode:
		send(RpcIDs.SWITCH_WEAPON, Wire.switch_weapon_req(target_slot, aim_yaw, Time.get_ticks_msec()))

func list_raids():
	if joined and formal_mode:
		send(RpcIDs.LIST_RAIDS)

func create_raid(raid_id: String):
	if joined and formal_mode and not raid_id.is_empty():
		send(RpcIDs.CREATE_RAID, Wire.raid_id_req(raid_id))

func join_raid(instance_id: String, raid_id := ""):
	if joined and formal_mode and not instance_id.is_empty():
		send(RpcIDs.JOIN_RAID, Wire.join_raid_req(instance_id, raid_id))

func leave_raid():
	if joined and formal_mode:
		send(RpcIDs.LEAVE_RAID)

func get_raid_state():
	if joined and formal_mode:
		send(RpcIDs.GET_RAID_STATE)

func interact_raid_mechanism(mechanism_id: String):
	if joined and formal_mode and not mechanism_id.is_empty():
		send(RpcIDs.INTERACT_RAID_MECHANISM, Wire.interact_raid_mechanism_req(mechanism_id))

func claim_raid_weekly_reward(raid_id: String):
	if joined and formal_mode and not raid_id.is_empty():
		send(RpcIDs.CLAIM_RAID_WEEKLY_REWARD, Wire.raid_id_req(raid_id))

func get_raid_progress():
	if joined and formal_mode:
		send(RpcIDs.GET_RAID_PROGRESS)

func list_forge_recipes():
	if joined and formal_mode:
		send(RpcIDs.LIST_FORGE_RECIPES)

func craft_equipment(recipe_id: String):
	if joined and formal_mode and not recipe_id.is_empty():
		send(RpcIDs.CRAFT_EQUIPMENT, Wire.craft_equipment_req(recipe_id))

func enhance_equipment(item_uid: int):
	if joined and formal_mode and item_uid > 0:
		send(RpcIDs.ENHANCE_EQUIPMENT, Wire.forge_item_uid_req(item_uid))

func reforge_affixes(item_uid: int):
	if joined and formal_mode and item_uid > 0:
		send(RpcIDs.REFORGE_AFFIXES, Wire.forge_item_uid_req(item_uid))

func list_battlefields():
	if joined and formal_mode:
		send(RpcIDs.LIST_BATTLEFIELDS)

func join_battlefield(battle_id: String, mode_id := "guild_war", guild_id := ""):
	if joined and formal_mode:
		send(RpcIDs.JOIN_BATTLEFIELD, Wire.join_battlefield_req(battle_id, mode_id, guild_id))

func leave_battlefield():
	if joined and formal_mode:
		send(RpcIDs.LEAVE_BATTLEFIELD)

func get_battlefield_state():
	if joined and formal_mode:
		send(RpcIDs.GET_BATTLEFIELD_STATE)

func move_battlefield_unit(target_x: int, target_y: int, use_phase_step := false):
	if joined and formal_mode:
		send(RpcIDs.MOVE_BATTLEFIELD_UNIT, Wire.move_battlefield_unit_req(target_x, target_y, use_phase_step))

func cast_slash_npc(npc_id := 1):
	select_and_cast(npc_id, true, 1)

func respawn_self():
	if joined and formal_mode:
		send(RpcIDs.RESPAWN)

func list_quests():
	if joined and formal_mode:
		send(RpcIDs.LIST_QUESTS)

func accept_quest(quest_id: String):
	if joined and formal_mode:
		send(RpcIDs.ACCEPT_QUEST, Wire.quest_id_req(quest_id))

func claim_quest(quest_id: String):
	if joined and formal_mode:
		send(RpcIDs.CLAIM_QUEST_REWARD, Wire.quest_id_req(quest_id))

func accept_default_quest():
	accept_quest("q_frontier_hunt")

func claim_default_quest():
	claim_quest("q_frontier_hunt")

func toggle_mount(mount_id: int):
	if joined and formal_mode:
		send(RpcIDs.TOGGLE_MOUNT, Wire.toggle_mount_req(mount_id))

func claim_default_plot():
	if joined and formal_mode:
		send(RpcIDs.CLAIM_PLOT, Wire.claim_plot_req("plot_frontier_1"))

func get_inventory():
	if joined and formal_mode:
		send(RpcIDs.GET_INVENTORY)

func equip_item(item_uid: int):
	if joined and formal_mode and item_uid > 0:
		send(RpcIDs.EQUIP_ITEM, Wire.equip_item_req(item_uid))

func unequip_item(slot: String):
	if joined and formal_mode and not slot.is_empty():
		send(RpcIDs.UNEQUIP_ITEM, Wire.unequip_item_req(slot))

func use_item(item_uid: int, count := 1):
	if joined and formal_mode and item_uid > 0:
		send(RpcIDs.USE_ITEM, Wire.use_item_req(item_uid, count))

func discard_item(item_uid: int, count := 0):
	if joined and formal_mode and item_uid > 0:
		send(RpcIDs.DISCARD_ITEM, Wire.discard_item_req(item_uid, count))

func lock_item(item_uid: int, locked: bool):
	if joined and formal_mode and item_uid > 0:
		send(RpcIDs.LOCK_ITEM, Wire.lock_item_req(item_uid, locked))

func sort_bag(bag_type := 0):
	if joined and formal_mode:
		send(RpcIDs.SORT_BAG, Wire.sort_bag_req(bag_type))

func list_cities():
	if joined and formal_mode:
		send(RpcIDs.LIST_CITIES)

func teleport_city(target_id: String, auto_fallback := true):
	if joined and formal_mode and not target_id.strip_edges().is_empty():
		send(RpcIDs.TELEPORT_CITY, Wire.teleport_city_req(target_id.strip_edges(), auto_fallback))

func get_red_dots():
	if joined and formal_mode:
		send(RpcIDs.GET_RED_DOTS)

func send_chat(raw_text: String):
	if not joined or not formal_mode:
		return
	var txt := raw_text.strip_edges()
	if txt.is_empty():
		return
	var channel := "world"
	var to_id := 0
	if txt.begins_with("/w "):
		var parts := txt.split(" ", false, 2)
		if parts.size() == 3 and int(parts[1]) > 0:
			channel = "whisper"
			to_id = int(parts[1])
			txt = parts[2]
	send(RpcIDs.SEND_CHAT, Wire.send_chat_req(channel, to_id, txt))
	chat_received.emit("[%s] You: %s" % [channel, txt])

func step(delta: Vector2i):
	if not online or inflight:
		return
	if formal_mode and not joined:
		return
	inflight = true
	last_move = Time.get_ticks_msec()
	var seq := 0
	if delta != Vector2i.ZERO:
		input_seq += 1
		seq = input_seq
		pending_inputs.append({"seq": seq, "dx": delta.x, "dy": delta.y})
	send(RpcIDs.MOVE, Wire.move(delta, seq))

func subscribe():
	sequence = 0
	send(RpcIDs.WATCH_AREA, Wire.watch_area_req(true, true, false))

func receive(buf: PackedByteArray):
	packets += 1
	var packet := wire.decode(buf)
	var id: int = packet.get(1, 0)
	var rpc: int = packet.get(2, 0)
	var code: int = packet.get(3, 0)
	var payload: PackedByteArray = packet.get(4, PackedByteArray())
	var err_msg := Wire.decode_string(packet.get(5, PackedByteArray()))
	if rpc == RpcIDs.AREA_DELTA and id == 0:
		var change := Wire.decode_area_delta(payload)
		if not bool(change.get("ok", false)) or int(change.get("sequence", 0)) != sequence + 1:
			disconnect_gate(not formal_mode)
			return
		sequence += 1
		last_aoi_codec = int(change.get("codec", Wire.AOI_CODEC_PROTOBUF))
		last_aoi_bytes = int(change.get("raw_bytes", payload.size()))
		if last_aoi_codec == Wire.AOI_CODEC_BITPACK:
			aoi_bitpack_frames += 1
		else:
			aoi_proto_frames += 1
		area.emit(change)
		return
	if rpc == RpcIDs.NEW_MAIL and id == 0:
		var notify := wire.decode(payload)
		mail_badge_updated.emit(int(notify.get(2, 0)), int(notify.get(3, 0)))
		gameplay_notice.emit("New mail received!")
		return
	if rpc == RpcIDs.CHAT_PUSH and id == 0:
		var chat := wire.decode(payload)
		var from_id := int(chat.get(2, 0))
		var sender_name := "SYSTEM" if from_id == 0 else ("#" + str(from_id))
		var line := "[%s] %s: %s" % [Wire.decode_string(chat.get(1, PackedByteArray())), sender_name, Wire.decode_string(chat.get(5, PackedByteArray()))]
		chat_received.emit(line)
		gameplay_notice.emit(line)
		return
	if rpc == RpcIDs.RED_DOT_PUSH and id == 0:
		red_dots_updated.emit(Wire.decode_reddot_entries(payload))
		return
	if rpc == RpcIDs.COMBAT_EVENT_PUSH and id == 0:
		combat_event_pushed.emit(Wire.decode_combat_event_push(payload))
		return
	if not sent.has(id) or sent[id][0] != rpc:
		disconnect_gate(not formal_mode)
		return
	if rpc == RpcIDs.HEARTBEAT:
		rtt = Time.get_ticks_msec() - sent[id][1]
	sent.erase(id)
	if rpc == RpcIDs.MOVE:
		inflight = false
	if code != 0:
		var friendly := err_msg
		match err_msg:
			"cannot attack friendly faction":
				friendly = "无法攻击同阵营玩家"
			"pvp disabled in safe zone":
				friendly = "安全区禁止 PvP，请走出安全区进入野外"
			"combat disabled in safe zone":
				friendly = "安全区禁止攻击，请走出安全区进入野外"
			"target out of skill range":
				friendly = "目标超出攻击距离，请走近些"
			"skill is on cooldown":
				friendly = "技能冷却中"
			"invalid or dead target":
				friendly = "目标无效或已阵亡"
			"caster is dead":
				friendly = "你已阵亡，请按 [R] 复活"
			"cannot attack while mounted":
				friendly = "骑乘状态下无法攻击，请按 [G] 下马"
		var full_err := "%s (code %d)" % [friendly if not friendly.is_empty() else "RPC error", code]
		if joined and rpc != RpcIDs.AUTH_HANDSHAKE:
			gameplay_notice.emit(full_err)
		else:
			status = full_err
			auth_error.emit(full_err)
		if rpc == RpcIDs.AUTH_HANDSHAKE or not formal_mode:
			disconnect_gate(not formal_mode)
		return
	match rpc:
		RpcIDs.AUTH_HANDSHAKE:
			authenticated = true
			pending_ticket = ""
			stage = "character"
			status = "Loading characters..."
			auth_state_changed.emit(stage, status)
			send(RpcIDs.LIST_CHARACTERS)
		RpcIDs.LIST_CHARACTERS:
			characters = Wire.decode_character_list(payload)
			status = "Select character"
			characters_loaded.emit(characters)
			if not cli_user.is_empty():
				if characters.is_empty():
					create_character(cli_char if not cli_char.is_empty() else "Hero_" + cli_user.right(4))
				else:
					select_character(int(characters[0]["id"]))
		RpcIDs.CREATE_CHARACTER:
			send(RpcIDs.LIST_CHARACTERS)
		RpcIDs.SELECT_CHARACTER:
			var sel := Wire.decode_select_reply(payload)
			selected_character = sel.get("character", {})
			joined = true
			stage = "world"
			status = "Connected"
			auth_state_changed.emit(stage, status)
			entered_world.emit(selected_character)
			var spawn: Dictionary = sel.get("spawn", {})
			if not spawn.is_empty():
				moved.emit(spawn)
			subscribe()
			list_mails()
			get_inventory()
			list_quests()
			get_red_dots()
			list_cities()
			get_sect_profile()
		RpcIDs.LIST_MAIL_HEADERS:
			var mdata := Wire.decode_mail_headers_reply(payload)
			mail_badge_updated.emit(int(mdata.get("unread", 0)), int(mdata.get("unclaimed", 0)))
			mails_loaded.emit(mdata)
		RpcIDs.READ_MAIL:
			mail_detail_loaded.emit(Wire.decode_mail_detail_reply(payload))
			list_mails()
		RpcIDs.CLAIM_MAIL, RpcIDs.CLAIM_ALL_MAILS, RpcIDs.DELETE_MAIL, RpcIDs.DELETE_READ_MAILS:
			gameplay_notice.emit("Mail action succeeded")
			list_mails()
		RpcIDs.SEND_PLAYER_MAIL:
			gameplay_notice.emit("Mail sent!")
		RpcIDs.GET_INVENTORY:
			inventory_loaded.emit(Wire.decode_inventory_reply(payload))
		RpcIDs.EQUIP_ITEM:
			gameplay_notice.emit("Item equipped!")
			get_inventory()
		RpcIDs.UNEQUIP_ITEM:
			gameplay_notice.emit("Item unequipped!")
			get_inventory()
		RpcIDs.USE_ITEM:
			var u := Wire.decode_use_item_reply(payload)
			var eff: String = str(u.get("effect_type", ""))
			if int(u.get("healed", 0)) > 0:
				gameplay_notice.emit("Restored +%d HP!" % int(u.get("healed", 0)))
			elif bool(u.get("buff_applied", false)):
				gameplay_notice.emit("Elixir buff activated!")
			elif int(u.get("gold_delta", 0)) > 0:
				gameplay_notice.emit("Gained +%d Gold!" % int(u.get("gold_delta", 0)))
			elif int(u.get("unlocked_mount_id", 0)) > 0:
				gameplay_notice.emit("Unlocked Mount #%d!" % int(u.get("unlocked_mount_id", 0)))
			elif int(u.get("new_bag_capacity", 0)) > 0:
				gameplay_notice.emit("Bag expanded to %d slots!" % int(u.get("new_bag_capacity", 0)))
			elif not str(u.get("equipped_slot", "")).is_empty():
				gameplay_notice.emit("Equipped to %s!" % str(u.get("equipped_slot", "")))
			else:
				gameplay_notice.emit("Item used (%s)" % eff)
			get_inventory()
		RpcIDs.DISCARD_ITEM:
			gameplay_notice.emit("Item discarded")
			get_inventory()
		RpcIDs.LOCK_ITEM:
			gameplay_notice.emit("Item lock updated")
			get_inventory()
		RpcIDs.SORT_BAG:
			gameplay_notice.emit("Bag sorted!")
			get_inventory()
		RpcIDs.SEND_CHAT:
			pass
		RpcIDs.SELECT_TARGET:
			pass
		RpcIDs.CAST_SKILL:
			var c := Wire.decode_cast_skill_reply(payload)
			skill_cast_result.emit(c)
			if int(c.get("damage", 0)) > 0:
				gameplay_notice.emit("Dealt %d dmg (target HP %d)" % [int(c.get("damage", 0)), int(c.get("target_hp", 0))])
			elif int(c.get("healed", 0)) > 0:
				gameplay_notice.emit("Healed +%d HP" % int(c.get("healed", 0)))
			elif bool(c.get("buff_applied", false)):
				gameplay_notice.emit("BattleCry activated (+40 ATK)")
			if bool(c.get("target_dead", false)):
				list_quests()
				get_inventory()
		RpcIDs.COMBAT_ACTION:
			var act := Wire.decode_combat_action_reply(payload)
			combat_action_result.emit(act)
			if int(act.get("stamina_restored", 0)) > 0:
				gameplay_notice.emit("残心回精 +%d%s" % [int(act.get("stamina_restored", 0)), " (净化常世!)" if bool(act.get("zone_purged", false)) else ""])
			elif int(act.get("parry_window_end_ms", 0)) > 0:
				gameplay_notice.emit("卸势弹反窗开启!")
		RpcIDs.RESPAWN:
			var resp := Wire.decode_respawn_reply(payload)
			respawned.emit(resp)
			gameplay_notice.emit("Respawned (%d/%d HP)" % [int(resp.get("hp", 1000)), int(resp.get("max_hp", 1000))])
		RpcIDs.LIST_QUESTS:
			quests_loaded.emit(Wire.decode_quests_reply(payload))
		RpcIDs.ACCEPT_QUEST:
			gameplay_notice.emit("Quest accepted: Frontier Hunt")
			list_quests()
		RpcIDs.CLAIM_QUEST_REWARD:
			gameplay_notice.emit("Quest reward claimed! (+500G + Frontier Greatsword)")
			list_quests()
			get_inventory()
		RpcIDs.TOGGLE_MOUNT:
			var m := wire.decode(payload)
			var mid: int = int(m.get(1, 0))
			var spd: int = int(m.get(2, 600))
			mount_changed.emit(mid, spd)
			gameplay_notice.emit("Mount %s (speed %d cm/s)" % ["ON" if mid > 0 else "OFF", spd])
		RpcIDs.CLAIM_PLOT:
			gameplay_notice.emit("Plot claimed!")
		RpcIDs.GET_RED_DOTS:
			red_dots_updated.emit(Wire.decode_reddot_entries(payload))
		RpcIDs.LIST_CITIES:
			cities_loaded.emit(Wire.decode_list_cities_reply(payload))
		RpcIDs.TELEPORT_CITY:
			var tp := Wire.decode_teleport_city_reply(payload)
			city_teleported.emit(tp)
			if bool(tp.get("redirected", false)):
				gameplay_notice.emit("目标主城已满，已自动导流至 %s (%d,%d)" % [str(tp.get("actual_target_name", "")), int(tp.get("x", 0)), int(tp.get("y", 0))])
			else:
				gameplay_notice.emit("已传送至 %s (%d,%d)" % [str(tp.get("actual_target_name", "")), int(tp.get("x", 0)), int(tp.get("y", 0))])
			list_cities()
		RpcIDs.GET_SECT_PROFILE:
			sect_profile_loaded.emit(Wire.decode_sect_profile_reply(payload))
		RpcIDs.JOIN_SECT, RpcIDs.LEARN_MARTIAL_FROM_MASTER, RpcIDs.EQUIP_MARTIALS, RpcIDs.SET_ACUPOINT:
			gameplay_notice.emit("门派/心法/奇穴配置已更新")
			get_sect_profile()
		RpcIDs.CLAIM_SECT_DAILY:
			gameplay_notice.emit("已领取门派日常奖励!")
			get_sect_profile()
		RpcIDs.SWITCH_WEAPON:
			var sw := Wire.decode_switch_weapon_reply(payload)
			weapon_switched.emit(sw)
			gameplay_notice.emit("易武切换: %s%s" % [str(sw.get("active_martial_id", "")), " (触发易武技!)" if bool(sw.get("switch_skill_triggered", false)) else ""])
		RpcIDs.LIST_RAIDS:
			raids_loaded.emit(Wire.decode_list_raids_reply(payload))
		RpcIDs.CREATE_RAID, RpcIDs.JOIN_RAID:
			var f := wire.decode(payload)
			var inst := Wire.decode_raid_instance(f.get(1, PackedByteArray()))
			raid_state_updated.emit({"in_raid": not inst.is_empty(), "instance": inst})
			gameplay_notice.emit("已进入团本: %s" % str(inst.get("raid_name", "")))
			get_raid_progress()
		RpcIDs.LEAVE_RAID:
			raid_state_updated.emit({"in_raid": false, "instance": {}})
			gameplay_notice.emit("已退出团本实例")
			get_raid_progress()
		RpcIDs.GET_RAID_STATE:
			raid_state_updated.emit(Wire.decode_raid_state_reply(payload))
		RpcIDs.INTERACT_RAID_MECHANISM:
			var f := wire.decode(payload)
			var inst := Wire.decode_raid_instance(f.get(5, PackedByteArray()))
			raid_state_updated.emit({"in_raid": not inst.is_empty(), "instance": inst})
			gameplay_notice.emit("已触发场景机关: %s" % Wire.decode_string(f.get(1, PackedByteArray())))
		RpcIDs.CLAIM_RAID_WEEKLY_REWARD:
			gameplay_notice.emit("已领取本周团本掉落奖励!")
			get_raid_progress()
		RpcIDs.GET_RAID_PROGRESS:
			raid_progress_loaded.emit(Wire.decode_raid_progress_reply(payload))
		RpcIDs.LIST_FORGE_RECIPES:
			forge_recipes_loaded.emit(Wire.decode_list_forge_recipes_reply(payload))
		RpcIDs.CRAFT_EQUIPMENT:
			var f := wire.decode(payload)
			var it := Wire.decode_bag_item(f.get(1, PackedByteArray()))
			var msg := "打造成功! 获得装备(词条数: %d)" % it.get("affix_effects", []).size()
			forge_result_received.emit(msg)
			gameplay_notice.emit(msg)
			get_inventory()
		RpcIDs.ENHANCE_EQUIPMENT:
			var enh := Wire.decode_enhance_equipment_reply(payload)
			var it: Dictionary = enh.get("item", {})
			var msg := ""
			if bool(enh.get("succeeded", false)):
				msg = "强化成功%s! 当前 +%d" % ["(祝福保底!)" if bool(enh.get("guaranteed_by_blessing", false)) else "", int(it.get("enhance_level", 0))]
			else:
				msg = "强化未成(装备未损坏)，当前祝福值 %d/100" % int(it.get("enhance_blessing", 0))
			forge_result_received.emit(msg)
			gameplay_notice.emit(msg)
			get_inventory()
		RpcIDs.REFORGE_AFFIXES:
			var f := wire.decode(payload)
			var it := Wire.decode_bag_item(f.get(1, PackedByteArray()))
			var msg := "洗练成功! 新词条数: %d" % it.get("affix_effects", []).size()
			forge_result_received.emit(msg)
			gameplay_notice.emit(msg)
			get_inventory()
		RpcIDs.LIST_BATTLEFIELDS:
			battlefields_loaded.emit(Wire.decode_list_battlefields_reply(payload))
		RpcIDs.JOIN_BATTLEFIELD:
			var f := wire.decode(payload)
			var st := Wire.decode_battlefield_state(f.get(1, PackedByteArray()))
			battlefield_state_updated.emit({"in_battlefield": not st.is_empty(), "state": st})
			gameplay_notice.emit("已进入战场: %s" % str(st.get("mode_name", "")))
		RpcIDs.LEAVE_BATTLEFIELD:
			battlefield_state_updated.emit({"in_battlefield": false, "state": {}})
			gameplay_notice.emit("已退出战场")
		RpcIDs.GET_BATTLEFIELD_STATE:
			battlefield_state_updated.emit(Wire.decode_battlefield_state_reply(payload))
		RpcIDs.MOVE_BATTLEFIELD_UNIT:
			var f := wire.decode(payload)
			var st := Wire.decode_battlefield_state(f.get(5, PackedByteArray()))
			battlefield_state_updated.emit({"in_battlefield": not st.is_empty(), "state": st})
			if int(f.get(2, 0)) == 1:
				gameplay_notice.emit("潜行穿人破阵成功! 已绕过城门防线")
		RpcIDs.LEAVE_WORLD:
			joined = false
			stage = "character"
			status = "Select character"
			reset.emit()
			auth_state_changed.emit(stage, status)
			send(RpcIDs.LIST_CHARACTERS)
		RpcIDs.MOVE:
			var mv := wire.decode(payload)
			var ack: int = mv.get(16, 0)
			if mv.get(3, 0) != 0 or mv.get(9, 0) != 0:
				pending_inputs.clear()
			elif ack > 0:
				var kept := []
				for item in pending_inputs:
					if int(item["seq"]) > ack:
						kept.append(item)
				pending_inputs = kept
			moved.emit(mv)
			if not joined:
				joined = true
				status = "Connected"
				subscribe()

func _poll_tcp(now: int) -> bool:
	tcp_peer.poll()
	var st := tcp_peer.get_status()
	if st == StreamPeerTCP.STATUS_ERROR or st == StreamPeerTCP.STATUS_NONE:
		if online or not pending_ticket.is_empty():
			disconnect_gate(false)
		return false
	if st == StreamPeerTCP.STATUS_CONNECTING:
		if opened > 0 and now - opened > 5000:
			disconnect_gate(false)
		return false
	# TCP connected
	tcp_peer.set_no_delay(true)
	var stream: StreamPeer = tcp_peer
	if tcp_use_tls:
		if tls_peer == null:
			tls_peer = StreamPeerTLS.new()
			if tls_peer.connect_to_stream(tcp_peer, tcp_host, _tls_options()) != OK:
				disconnect_gate(false)
				return false
		tls_peer.poll()
		var tst := tls_peer.get_status()
		if tst == StreamPeerTLS.STATUS_HANDSHAKING:
			if opened > 0 and now - opened > 5000:
				disconnect_gate(false)
			return false
		if tst != StreamPeerTLS.STATUS_CONNECTED:
			disconnect_gate(false)
			return false
		stream = tls_peer
	if not online:
		online = true
		send(RpcIDs.AUTH_HANDSHAKE, Wire.auth_handshake(pending_ticket))
	var avail := stream.get_available_bytes()
	if avail > 0:
		var got := stream.get_partial_data(avail)
		if got[0] != OK:
			disconnect_gate(false)
			return false
		var chunk: PackedByteArray = got[1]
		if chunk.size() > 0:
			tcp_rx_buf.append_array(chunk)
	while tcp_rx_buf.size() >= 4 and online:
		var pkt_len := (int(tcp_rx_buf[0]) << 24) | (int(tcp_rx_buf[1]) << 16) | (int(tcp_rx_buf[2]) << 8) | int(tcp_rx_buf[3])
		if pkt_len <= 0 or pkt_len > 65536:
			disconnect_gate(false)
			return false
		if tcp_rx_buf.size() < 4 + pkt_len:
			break
		var payload := tcp_rx_buf.slice(4, 4 + pkt_len)
		tcp_rx_buf = tcp_rx_buf.slice(4 + pkt_len)
		receive(payload)
	return online

func _process(_dt):
	var now := Time.get_ticks_msec()
	if retry > 0:
		if now >= retry:
			retry = 0
			connect_guest_gate()
		return
	if formal_mode and stage in ["login", "server"] and pending_ticket.is_empty():
		return
	if transport_mode == "tcp":
		if not _poll_tcp(now):
			return
	else:
		peer.poll()
		if peer.get_ready_state() != WebSocketPeer.STATE_OPEN:
			if online or peer.get_ready_state() == WebSocketPeer.STATE_CLOSED or (opened > 0 and now - opened > 5000):
				if online or not pending_ticket.is_empty() or not formal_mode:
					disconnect_gate(not formal_mode)
			return
		if not online:
			online = true
			if formal_mode:
				send(RpcIDs.AUTH_HANDSHAKE, Wire.auth_handshake(pending_ticket))
			else:
				step(Vector2i.ZERO)
		while peer.get_available_packet_count() > 0 and online:
			receive(peer.get_packet())
	if not online:
		return
	for record in sent.values():
		if now - record[1] > 12000:
			disconnect_gate(not formal_mode)
			return
	if now - last_ping >= 3000 and (not formal_mode or authenticated):
		last_ping = now
		send(RpcIDs.HEARTBEAT)
	if joined and now - last_move >= 10000:
		step(Vector2i.ZERO)
