extends SceneTree
# Standalone Godot headless compatibility test for client/wire.gd:
#   godot_console.exe --headless --path client --script res://wire_test.gd
const Wire = preload("res://wire.gd")
const RpcIDs = preload("res://rpc_ids.gen.gd")

func _init():
	var wire := Wire.new()
	# 1. 63-bit big int ID round-trip
	var big_id: int = (1 << 62) + 987654321
	var req := Wire.request(big_id, RpcIDs.SELECT_CHARACTER, Wire.select_character(big_id))
	var dec := wire.decode(req)
	assert(dec.get(1, 0) == big_id, "63-bit sn round-trip failed")
	var inner := wire.decode(dec.get(4, PackedByteArray()))
	assert(inner.get(1, 0) == big_id, "63-bit character_id round-trip failed")

	# 2. Negative sint32 ZigZag coordinates
	var mv := Wire.move(Vector2i(-6400, -51200))
	var mdec := wire.decode(mv)
	assert(Wire.signed(mdec.get(1, 0)) == -6400, "negative dx failed")
	assert(Wire.signed(mdec.get(2, 0)) == -51200, "negative dy failed")

	# 3. Unknown fields (varint, fixed64, bytes, fixed32) safely skipped
	var ext := PackedByteArray()
	ext.append_array(mv)
	Wire.put(ext, (99 << 3) | 0); Wire.put(ext, 42)
	Wire.put(ext, (100 << 3) | 1); for _i in 8: ext.append(0xAA)
	Wire.str_field(ext, 101, "unknown-future")
	Wire.put(ext, (102 << 3) | 5); for _i in 4: ext.append(0x55)
	var edec := wire.decode(ext)
	assert(Wire.signed(edec.get(1, 0)) == -6400 and Wire.signed(edec.get(2, 0)) == -51200, "unknown field skip failed")

	# 4. CityService request/reply & RedDotNotify decode round-trip
	var tp_req := Wire.teleport_city_req("city_ember", true)
	var tp_dec := wire.decode(tp_req)
	assert(Wire.decode_string(tp_dec.get(1, PackedByteArray())) == "city_ember" and int(tp_dec.get(2, 0)) == 1, "teleport_city_req failed")

	var city_pb := PackedByteArray()
	Wire.str_field(city_pb, 1, "city_ember")
	Wire.str_field(city_pb, 2, "Ember Citadel")
	Wire.field(city_pb, 3, (-25600 << 1) ^ (-25600 >> 31))
	Wire.field(city_pb, 5, 120)
	Wire.field(city_pb, 6, 256)
	Wire.str_field(city_pb, 7, "busy")
	Wire.str_field(city_pb, 8, "idle")
	Wire.str_field(city_pb, 10, "town_forge_outpost")
	var list_pb := PackedByteArray()
	Wire.str_field(list_pb, 1, "s1")
	Wire.str_field(list_pb, 2, "city_harbor")
	Wire.bytes_field(list_pb, 3, city_pb)
	var list_dec := Wire.decode_list_cities_reply(list_pb)
	assert(list_dec.get("world_id") == "s1" and list_dec.get("recommended_city_id") == "city_harbor", "list_cities header decode failed")
	assert(list_dec.get("cities", []).size() == 1 and list_dec["cities"][0]["spawn_x"] == -25600, "list_cities city decode failed")

	var tp_rep_pb := PackedByteArray()
	Wire.str_field(tp_rep_pb, 1, "town_morningbreeze")
	Wire.str_field(tp_rep_pb, 2, "Morningbreeze")
	Wire.field(tp_rep_pb, 3, 1)
	Wire.str_field(tp_rep_pb, 4, "city_full_redirect_satellite")
	Wire.field(tp_rep_pb, 5, (6400 << 1) ^ (6400 >> 31))
	var tp_rep := Wire.decode_teleport_city_reply(tp_rep_pb)
	assert(tp_rep.get("redirected") == true and tp_rep.get("x") == 6400, "teleport_city_reply decode failed")

	var rd_entry := PackedByteArray()
	Wire.field(rd_entry, 1, 1)
	Wire.field(rd_entry, 2, 3)
	var rd_msg := PackedByteArray()
	Wire.bytes_field(rd_msg, 1, rd_entry)
	var rd_dec := Wire.decode_reddot_entries(rd_msg)
	assert(int(rd_dec.get(1, 0)) == 3, "reddot decode failed")

	print("WIRE COMPAT OK")
	quit(0)
