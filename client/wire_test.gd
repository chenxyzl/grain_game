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

	print("WIRE COMPAT OK")
	quit(0)
