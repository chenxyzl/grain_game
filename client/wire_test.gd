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

	# 5. WatchArea BitPack request flags (accept_packed=true, accept_zstd=false)
	var wa_req := Wire.watch_area_req(true, true, false)
	var wa_dec := wire.decode(wa_req)
	assert(int(wa_dec.get(1, 0)) == 1 and int(wa_dec.get(2, 0)) == 1 and int(wa_dec.get(3, 0)) == 0, "watch_area_req failed")

	# 6. Quantized BitPack AreaDelta decode round-trip (relative int16, abs fallback, Tier2Lite, heading, Left)
	var bp := PackedByteArray([
		Wire.AOI_PACK_MAGIC0,
		Wire.AOI_PACK_MAGIC1,
		Wire.AOI_PACK_VERSION,
		Wire.AOI_HDR_FLAG_INIT,
	])
	Wire.put(bp, 7) # sequence = 7
	Wire.put(bp, Wire.encode_zigzag64(1000)) # originX = 1000
	Wire.put(bp, Wire.encode_zigzag64(-2000)) # originY = -2000
	Wire.put(bp, 2) # enteredCount = 2
	Wire.put(bp, 1) # updatedCount = 1
	Wire.put(bp, 1) # leftCount = 1

	# Entered[0]: Player relative int16 (-350, +420), heading=64, speed=600, rev=9, appearance(2,1,1), hp(850/1000)
	var f0 := Wire.AOI_FLAG_HAS_HEADING | Wire.AOI_FLAG_HAS_SPEED | Wire.AOI_FLAG_HAS_REVISION | Wire.AOI_FLAG_HAS_APPEARANCE | Wire.AOI_FLAG_HAS_HP
	bp.append(f0)
	Wire.put(bp, 10001)
	var dx0 := -350
	var dy0 := 420
	bp.append(dx0 & 0xFF); bp.append((dx0 >> 8) & 0xFF)
	bp.append(dy0 & 0xFF); bp.append((dy0 >> 8) & 0xFF)
	bp.append(64)
	Wire.put(bp, 600)
	Wire.put(bp, 9)
	Wire.put(bp, 2); Wire.put(bp, 1); Wire.put(bp, 1)
	Wire.put(bp, Wire.encode_zigzag64(850))
	Wire.put(bp, Wire.encode_zigzag64(1000))

	# Entered[1]: Far NPC with absolute coords (-50000, 45000) and Tier2Lite
	var f1 := Wire.AOI_FLAG_NPC | Wire.AOI_FLAG_ABS_COORDS | Wire.AOI_FLAG_TIER2_LITE | Wire.AOI_FLAG_HAS_HEADING
	bp.append(f1)
	Wire.put(bp, 42)
	Wire.put(bp, Wire.encode_zigzag64(-50000))
	Wire.put(bp, Wire.encode_zigzag64(45000))
	bp.append(128)

	# Updated[0]: Player relative (+10, -20), no optional fields
	bp.append(0)
	Wire.put(bp, 10002)
	var dx2 := 10
	var dy2 := -20
	bp.append(dx2 & 0xFF); bp.append((dx2 >> 8) & 0xFF)
	bp.append(dy2 & 0xFF); bp.append((dy2 >> 8) & 0xFF)

	# Left[0]: NPC #9
	bp.append(Wire.AOI_FLAG_NPC)
	Wire.put(bp, 9)

	# Wrap inside AreaDelta protobuf envelope (field 1=seq, 2=initial, 6=packed_snapshot, 7=packed_codec)
	var env := PackedByteArray()
	Wire.field(env, 1, 7)
	Wire.field(env, 2, 1)
	Wire.bytes_field(env, 6, bp)
	Wire.field(env, 7, Wire.AOI_CODEC_BITPACK)
	var ad := Wire.decode_area_delta(env)
	assert(bool(ad.get("ok", false)) == true, "bitpack decode ok failed")
	assert(int(ad.get("sequence", 0)) == 7 and bool(ad.get("initial", false)) == true, "bitpack header mismatch")
	assert(int(ad.get("codec", 0)) == Wire.AOI_CODEC_BITPACK, "bitpack codec mismatch")
	var entered: Array = ad.get("entered", [])
	assert(entered.size() == 2, "bitpack entered count mismatch")
	var e0: Dictionary = entered[0]
	assert(int(e0["id"]) == 10001 and not bool(e0["npc"]) and int(e0["x"]) == 650 and int(e0["y"]) == -1580, "bitpack rel coord mismatch")
	assert(int(e0["heading"]) == 64 and int(e0["speed_cm"]) == 600 and int(e0["weapon_model"]) == 2 and int(e0["hp"]) == 850 and int(e0["max_hp"]) == 1000, "bitpack entity fields mismatch")
	var e1: Dictionary = entered[1]
	assert(int(e1["id"]) == 42 and bool(e1["npc"]) and bool(e1["tier2_lite"]) and int(e1["x"]) == -50000 and int(e1["y"]) == 45000 and int(e1["heading"]) == 128, "bitpack abs/tier2 mismatch")
	var updated: Array = ad.get("updated", [])
	assert(updated.size() == 1 and int(updated[0]["x"]) == 1010 and int(updated[0]["y"]) == -2020, "bitpack updated mismatch")
	var left: Array = ad.get("left", [])
	assert(left.size() == 1 and int(left[0]["id"]) == 9 and bool(left[0]["npc"]), "bitpack left mismatch")

	print("WIRE COMPAT OK")
	quit(0)
