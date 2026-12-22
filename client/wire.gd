extends RefCounted
# Small protobuf wire adapter for the demo & formal auth/character protocol.
# Keeps uint63/int63 IDs as native 64-bit GDScript integers.

static func put(buf: PackedByteArray, value: int):
	var v := value
	if v < 0:
		# Two's complement 64-bit varint encoding for negative int64 if ever needed
		for i in 10:
			var b := v & 127
			v = (v >> 7) & 0x01ffffffffffffff
			if i < 9:
				buf.append(b | 128)
			else:
				buf.append(b)
		return
	while v >= 128:
		buf.append((v & 127) | 128)
		v >>= 7
	buf.append(v)

static func field(buf: PackedByteArray, tag: int, value: int):
	put(buf, tag << 3)
	put(buf, value)

static func bytes_field(buf: PackedByteArray, tag: int, raw: PackedByteArray):
	if raw.is_empty():
		return
	put(buf, (tag << 3) | 2)
	put(buf, raw.size())
	buf.append_array(raw)

static func str_field(buf: PackedByteArray, tag: int, text: String):
	if text.is_empty():
		return
	bytes_field(buf, tag, text.to_utf8_buffer())

static func request(sn: int, rpc: int, payload: PackedByteArray) -> PackedByteArray:
	var buf := PackedByteArray()
	field(buf, 1, sn)
	field(buf, 2, rpc)
	bytes_field(buf, 4, payload)
	return buf

static func auth_handshake(ticket: String) -> PackedByteArray:
	var buf := PackedByteArray()
	str_field(buf, 1, ticket)
	return buf

static func create_character(char_name: String, request_id: String) -> PackedByteArray:
	var buf := PackedByteArray()
	str_field(buf, 1, char_name)
	str_field(buf, 2, request_id)
	return buf

static func select_character(char_id: int) -> PackedByteArray:
	var buf := PackedByteArray()
	field(buf, 1, char_id)
	return buf

static func move(delta: Vector2i, input_seq := 0) -> PackedByteArray:
	var buf := PackedByteArray()
	field(buf, 1, (delta.x << 1) ^ (delta.x >> 31))
	field(buf, 2, (delta.y << 1) ^ (delta.y >> 31))
	if input_seq > 0:
		field(buf, 3, input_seq)
	return buf

static func signed(n: int) -> int:
	return (n >> 1) ^ -(n & 1)

static func decode_string(raw) -> String:
	if raw is PackedByteArray:
		return raw.get_string_from_utf8()
	return ""

static func decode_character_summary(raw: PackedByteArray) -> Dictionary:
	var w := new()
	var f := w.decode(raw)
	return {
		"id": f.get(1, 0),
		"name": decode_string(f.get(2, PackedByteArray())),
		"schema": f.get(3, 0),
	}

static func decode_character_list(payload: PackedByteArray) -> Array:
	var w := new()
	var f := w.decode(payload, true)
	var out := []
	for item in f.get(1, []):
		out.append(decode_character_summary(item))
	return out

static func decode_select_reply(payload: PackedByteArray) -> Dictionary:
	var w := new()
	var f := w.decode(payload)
	var char_raw: PackedByteArray = f.get(1, PackedByteArray())
	var spawn_raw: PackedByteArray = f.get(2, PackedByteArray())
	var spawn := {}
	if not spawn_raw.is_empty():
		spawn = new().decode(spawn_raw)
	return {
		"character": decode_character_summary(char_raw),
		"spawn": spawn,
	}

var data: PackedByteArray
var offset := 0

func number() -> int:
	var result := 0
	for i in 10:
		if offset >= data.size():
			return -1
		var b := data[offset]
		offset += 1
		result |= (b & 127) << (7 * i)
		if b < 128:
			return result
	return -1

func decode(buf: PackedByteArray, repeated := false) -> Dictionary:
	data = buf
	offset = 0
	var fields := {}
	while offset < data.size():
		var key := number()
		if key < 0:
			return {}
		var tag := key >> 3
		if tag < 1:
			return {}
		var wt := key & 7
		match wt:
			0:
				var n := number()
				if n < 0:
					return {}
				fields[tag] = n
			2:
				var ln := number()
				if ln < 0 or ln > data.size() - offset:
					return {}
				var raw := data.slice(offset, offset + ln)
				offset += ln
				if repeated:
					if not fields.has(tag):
						fields[tag] = []
					fields[tag].append(raw)
				else:
					fields[tag] = raw
			1:
				if offset + 8 > data.size():
					return {}
				offset += 8
			5:
				if offset + 4 > data.size():
					return {}
				offset += 4
			_:
				return {}
	return fields
