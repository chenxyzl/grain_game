extends Node
const Wire = preload("res://wire.gd")

signal moved(state: Dictionary)
signal area(delta: Dictionary)
signal reset
signal auth_state_changed(stage: String, message: String)
signal servers_loaded(servers: Array)
signal characters_loaded(characters: Array)
signal entered_world(character: Dictionary)
signal auth_error(message: String)

var peer := WebSocketPeer.new()
var endpoint := "ws://127.0.0.1:8080/ws"
var auth_url := ""
var insecure_tls := false
var formal_mode := false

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

	for arg in OS.get_cmdline_user_args():
		if arg.begins_with("--url="):
			endpoint = arg.trim_prefix("--url=")
		elif arg.begins_with("--auth="):
			auth_url = arg.trim_prefix("--auth=").trim_suffix("/")
			formal_mode = true
		elif arg == "--formal":
			formal_mode = true
		elif arg == "--insecure-tls":
			insecure_tls = true
		elif arg.begins_with("--user="):
			cli_user = arg.trim_prefix("--user=")
		elif arg.begins_with("--pass="):
			cli_pass = arg.trim_prefix("--pass=")
		elif arg.begins_with("--server="):
			cli_server = arg.trim_prefix("--server=")
		elif arg.begins_with("--char="):
			cli_char = arg.trim_prefix("--char=")

	if formal_mode:
		stage = "login"
		status = "Login required"
		auth_state_changed.emit(stage, status)
		if not auth_url.is_empty() and not cli_user.is_empty() and not cli_pass.is_empty():
			register_or_login_auto(auth_url, cli_user, cli_pass)
	else:
		stage = "guest"
		connect_guest_gate()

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
				list = [{"serverId": "grain_game_dev", "gateUrl": endpoint}]
			servers_loaded.emit(list)
			if not cli_user.is_empty():
				var target_id := cli_server if not cli_server.is_empty() else str(list[0].get("serverId", "grain_game_dev"))
				var target_url := endpoint
				for s in list:
					if str(s.get("serverId", "")) == target_id and not str(s.get("gateUrl", "")).is_empty():
						target_url = str(s["gateUrl"])
				select_server(target_id, target_url)
		"ticket":
			if parsed is Dictionary:
				pending_ticket = str(parsed.get("ticket", ""))
				var gate_url := str(parsed.get("gateUrl", ""))
				if not gate_url.is_empty():
					endpoint = gate_url
				connect_formal_gate()

func connect_guest_gate():
	peer = WebSocketPeer.new()
	opened = Time.get_ticks_msec()
	status = "Connecting"
	if peer.connect_to_url(endpoint + "?token=" + key) != OK:
		disconnect_gate(true)

func connect_formal_gate():
	peer = WebSocketPeer.new()
	opened = Time.get_ticks_msec()
	authenticated = false
	joined = false
	status = "Connecting to Gate..."
	var clean_url := endpoint.split("?")[0]
	var err := peer.connect_to_url(clean_url, _tls_options()) if clean_url.begins_with("wss://") else peer.connect_to_url(clean_url)
	if err != OK:
		auth_error.emit("Failed to connect to Gate")
		disconnect_gate(false)

func disconnect_gate(auto_retry := true):
	peer.close()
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

func send(rpc: int, body := PackedByteArray()):
	sn += 1
	if peer.send(Wire.request(sn, rpc, body)) != OK:
		disconnect_gate(not formal_mode)
		return
	sent[sn] = [rpc, Time.get_ticks_msec()]

func create_character(char_name: String):
	if not authenticated:
		return
	var req_id := "gd-" + Crypto.new().generate_random_bytes(8).hex_encode()
	status = "Creating character..."
	send(10011, Wire.create_character(char_name.strip_edges(), req_id))

func select_character(char_id: int):
	if not authenticated:
		return
	status = "Entering world..."
	send(10012, Wire.select_character(char_id))

func leave_world():
	if not joined or not formal_mode:
		return
	send(10013)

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
	send(10006, Wire.move(delta, seq))

func subscribe():
	sequence = 0
	send(10007, PackedByteArray([8, 1]))

func receive(buf: PackedByteArray):
	packets += 1
	var packet := wire.decode(buf)
	var id: int = packet.get(1, 0)
	var rpc: int = packet.get(2, 0)
	var code: int = packet.get(3, 0)
	var payload: PackedByteArray = packet.get(4, PackedByteArray())
	var err_msg := Wire.decode_string(packet.get(5, PackedByteArray()))
	if rpc == 10008 and id == 0:
		var change := wire.decode(payload, true)
		if change.get(1) != sequence + 1:
			disconnect_gate(not formal_mode)
			return
		sequence += 1
		area.emit(change)
		return
	if not sent.has(id) or sent[id][0] != rpc:
		disconnect_gate(not formal_mode)
		return
	if rpc == 10000:
		rtt = Time.get_ticks_msec() - sent[id][1]
	sent.erase(id)
	if rpc == 10006:
		inflight = false
	if code != 0:
		var full_err := "%s (code %d)" % [err_msg if not err_msg.is_empty() else "RPC error", code]
		status = full_err
		auth_error.emit(full_err)
		if rpc == 10009 or not formal_mode:
			disconnect_gate(not formal_mode)
		return
	match rpc:
		10009:
			authenticated = true
			pending_ticket = ""
			stage = "character"
			status = "Loading characters..."
			auth_state_changed.emit(stage, status)
			send(10010)
		10010:
			characters = Wire.decode_character_list(payload)
			status = "Select character"
			characters_loaded.emit(characters)
			if not cli_user.is_empty():
				if characters.is_empty():
					create_character(cli_char if not cli_char.is_empty() else "Hero_" + cli_user.right(4))
				else:
					select_character(int(characters[0]["id"]))
		10011:
			send(10010)
		10012:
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
		10013:
			joined = false
			stage = "character"
			status = "Select character"
			reset.emit()
			auth_state_changed.emit(stage, status)
			send(10010)
		10006:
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

func _process(_dt):
	var now := Time.get_ticks_msec()
	if retry > 0:
		if now >= retry:
			retry = 0
			connect_guest_gate()
		return
	if formal_mode and stage in ["login", "server"] and pending_ticket.is_empty():
		return
	peer.poll()
	if peer.get_ready_state() != WebSocketPeer.STATE_OPEN:
		if online or peer.get_ready_state() == WebSocketPeer.STATE_CLOSED or (opened > 0 and now - opened > 5000):
			if online or not pending_ticket.is_empty() or not formal_mode:
				disconnect_gate(not formal_mode)
		return
	if not online:
		online = true
		if formal_mode:
			send(10009, Wire.auth_handshake(pending_ticket))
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
		send(10000)
	if joined and now - last_move >= 10000:
		step(Vector2i.ZERO)
