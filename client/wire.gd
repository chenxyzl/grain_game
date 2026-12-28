extends RefCounted
# Small protobuf wire adapter for the demo & formal auth/character protocol.
# Keeps uint63/int63 IDs as native 64-bit GDScript integers.

const AOI_CODEC_PROTOBUF := 0
const AOI_CODEC_BITPACK := 1
const AOI_CODEC_BITPACK_ZSTD := 2

const AOI_PACK_MAGIC0 := 0x47 # 'G'
const AOI_PACK_MAGIC1 := 0x41 # 'A'
const AOI_PACK_VERSION := 1
const AOI_HDR_FLAG_INIT := 1 << 0

const AOI_FLAG_NPC := 1 << 0
const AOI_FLAG_ABS_COORDS := 1 << 1
const AOI_FLAG_HAS_APPEARANCE := 1 << 2
const AOI_FLAG_HAS_HP := 1 << 3
const AOI_FLAG_HAS_SPEED := 1 << 4
const AOI_FLAG_HAS_REVISION := 1 << 5
const AOI_FLAG_TIER2_LITE := 1 << 6
const AOI_FLAG_HAS_HEADING := 1 << 7

const AOI_PACK_FIXED_HDR_BYTES := 4
const AOI_REL_COORD_PAIR_BYTES := 4
const INT16_SIGN_BIT := 32768
const INT16_MODULO := 65536
const MASK_63_BITS := 0x7FFFFFFFFFFFFFFF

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

static func float_field(buf: PackedByteArray, tag: int, val: float):
	if val == 0.0:
		return
	put(buf, (tag << 3) | 5)
	var fb := PackedByteArray()
	fb.resize(4)
	fb.encode_float(0, val)
	buf.append_array(fb)

static func decode_float32(raw) -> float:
	if raw is PackedByteArray and raw.size() == 4:
		return raw.decode_float(0)
	return 0.0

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

static func create_character(char_name: String, request_id: String, faction := 1) -> PackedByteArray:
	var buf := PackedByteArray()
	str_field(buf, 1, char_name)
	str_field(buf, 2, request_id)
	if faction > 0:
		field(buf, 3, faction)
	return buf

static func select_character(char_id: int) -> PackedByteArray:
	var buf := PackedByteArray()
	field(buf, 1, char_id)
	return buf

static func mail_id_req(mail_id: int) -> PackedByteArray:
	var buf := PackedByteArray()
	field(buf, 1, mail_id)
	return buf

static func list_mails_req(offset := 0, limit := 50) -> PackedByteArray:
	var buf := PackedByteArray()
	if offset > 0:
		field(buf, 1, offset)
	if limit > 0:
		field(buf, 2, limit)
	return buf

static func send_player_mail_req(to_uid: int, title: String, content: String, gold: int, req_id: String) -> PackedByteArray:
	var buf := PackedByteArray()
	field(buf, 1, to_uid)
	str_field(buf, 2, title)
	str_field(buf, 3, content)
	if gold > 0:
		field(buf, 4, gold)
	str_field(buf, 5, req_id)
	return buf

static func equip_item_req(item_uid: int) -> PackedByteArray:
	var buf := PackedByteArray()
	field(buf, 1, item_uid)
	return buf

static func select_target_req(target_id: int, is_npc: bool) -> PackedByteArray:
	var buf := PackedByteArray()
	field(buf, 1, target_id)
	if is_npc:
		field(buf, 2, 1)
	return buf

static func cast_skill_req(skill_id: int, cast_id: String, aim_x := 0, aim_y := 0, aim_yaw := 0.0, charge_ms := 0, client_ts_ms := 0, chain_slot := 0) -> PackedByteArray:
	var buf := PackedByteArray()
	field(buf, 1, skill_id)
	str_field(buf, 2, cast_id)
	if aim_x != 0:
		field(buf, 3, encode_zigzag64(aim_x))
	if aim_y != 0:
		field(buf, 4, encode_zigzag64(aim_y))
	if aim_yaw != 0.0:
		float_field(buf, 5, aim_yaw)
	if charge_ms > 0:
		field(buf, 6, charge_ms)
	if client_ts_ms > 0:
		field(buf, 7, client_ts_ms)
	if chain_slot > 0:
		field(buf, 8, chain_slot)
	return buf

static func combat_action_req(action_type: int, aim_yaw := 0.0, client_ts_ms := 0) -> PackedByteArray:
	var buf := PackedByteArray()
	if action_type > 0:
		field(buf, 1, action_type)
	if aim_yaw != 0.0:
		float_field(buf, 2, aim_yaw)
	if client_ts_ms > 0:
		field(buf, 3, client_ts_ms)
	return buf

static func join_sect_req(sect_id: String) -> PackedByteArray:
	var buf := PackedByteArray()
	str_field(buf, 1, sect_id)
	return buf

static func learn_martial_req(martial_id: String) -> PackedByteArray:
	var buf := PackedByteArray()
	str_field(buf, 1, martial_id)
	return buf

static func equip_martials_req(primary_id: String, secondary_id: String) -> PackedByteArray:
	var buf := PackedByteArray()
	str_field(buf, 1, primary_id)
	str_field(buf, 2, secondary_id)
	return buf

static func set_acupoint_req(martial_id: String, tier: int, acupoint_id: String) -> PackedByteArray:
	var buf := PackedByteArray()
	str_field(buf, 1, martial_id)
	if tier > 0:
		field(buf, 2, tier)
	str_field(buf, 3, acupoint_id)
	return buf

static func switch_weapon_req(target_slot := 2, aim_yaw := 0.0, client_ts_ms := 0) -> PackedByteArray:
	var buf := PackedByteArray()
	if target_slot > 0:
		field(buf, 1, target_slot)
	if aim_yaw != 0.0:
		float_field(buf, 2, aim_yaw)
	if client_ts_ms > 0:
		field(buf, 3, client_ts_ms)
	return buf

static func decode_switch_weapon_reply(payload: PackedByteArray) -> Dictionary:
	var f := new().decode(payload)
	return {
		"active_slot": int(f.get(1, 0)),
		"active_martial_id": decode_string(f.get(2, PackedByteArray())),
		"weapon_model": int(f.get(3, 0)),
		"switch_skill_id": int(f.get(4, 0)),
		"switch_skill_triggered": int(f.get(5, 0)) == 1,
		"damage": int(f.get(6, 0)),
		"cooldown_ms": int(f.get(7, 1500)),
	}

static func decode_sect_daily(raw: PackedByteArray) -> Dictionary:
	if raw.is_empty():
		return {}
	var f := new().decode(raw)
	return {
		"quest_id": decode_string(f.get(1, PackedByteArray())),
		"title": decode_string(f.get(2, PackedByteArray())),
		"progress": int(f.get(3, 0)),
		"target_count": int(f.get(4, 3)),
		"completed": int(f.get(5, 0)) == 1,
		"claimed": int(f.get(6, 0)) == 1,
		"reward_gold": int(f.get(7, 0)),
		"reward_rep": int(f.get(8, 0)),
	}

static func decode_sect_profile_reply(payload: PackedByteArray) -> Dictionary:
	var f := new().decode(payload, true)
	var first_str := func(tag: int) -> String:
		var arr = f.get(tag, [])
		if arr is Array and not arr.is_empty():
			return decode_string(arr[arr.size() - 1])
		return ""
	var unlocked := []
	for uraw in f.get(7, []):
		unlocked.append(decode_string(uraw))
	var daily_arr = f.get(10, [])
	var daily := {}
	if daily_arr is Array and not daily_arr.is_empty():
		daily = decode_sect_daily(daily_arr[daily_arr.size() - 1])
	return {
		"sect_id": first_str.call(1),
		"sect_name": first_str.call(2),
		"reputation": int(f.get(3, 0)),
		"primary_martial_id": first_str.call(4),
		"secondary_martial_id": first_str.call(5),
		"active_slot": int(f.get(6, 0)),
		"unlocked_martials": unlocked,
		"daily": daily,
	}

static func quest_id_req(quest_id: String) -> PackedByteArray:
	var buf := PackedByteArray()
	str_field(buf, 1, quest_id)
	return buf

static func raid_id_req(raid_id: String) -> PackedByteArray:
	var buf := PackedByteArray()
	str_field(buf, 1, raid_id)
	return buf

static func join_raid_req(instance_id: String, raid_id := "") -> PackedByteArray:
	var buf := PackedByteArray()
	str_field(buf, 1, instance_id)
	str_field(buf, 2, raid_id)
	return buf

static func interact_raid_mechanism_req(mechanism_id: String) -> PackedByteArray:
	var buf := PackedByteArray()
	str_field(buf, 1, mechanism_id)
	return buf

static func decode_raid_template(raw: PackedByteArray) -> Dictionary:
	var f := new().decode(raw)
	return {
		"raid_id": decode_string(f.get(1, PackedByteArray())),
		"name": decode_string(f.get(2, PackedByteArray())),
		"raid_size": int(f.get(3, 5)),
		"difficulty": decode_string(f.get(4, PackedByteArray())),
		"boss_name": decode_string(f.get(5, PackedByteArray())),
		"enrage_sec": int(f.get(6, 360)),
		"reward_gold": int(f.get(7, 0)),
		"reward_material_id": int(f.get(8, 0)),
		"reward_material_count": int(f.get(9, 0)),
		"phase_count": int(f.get(10, 1)),
	}

static func decode_list_raids_reply(payload: PackedByteArray) -> Array:
	var f := new().decode(payload, true)
	var out := []
	for raw in f.get(1, []):
		out.append(decode_raid_template(raw))
	return out

static func decode_raid_mechanism(raw: PackedByteArray) -> Dictionary:
	var f := new().decode(raw)
	return {
		"mechanism_id": decode_string(f.get(1, PackedByteArray())),
		"name": decode_string(f.get(2, PackedByteArray())),
		"is_scene_mechanism": int(f.get(3, 0)) == 1,
		"cooldown_remaining_ms": int(f.get(4, 0)),
	}

static func decode_raid_instance(raw: PackedByteArray) -> Dictionary:
	if raw.is_empty():
		return {}
	var f := new().decode(raw, true)
	var first_str := func(tag: int) -> String:
		var arr = f.get(tag, [])
		if arr is Array and not arr.is_empty():
			return decode_string(arr[arr.size() - 1])
		return ""
	var mechs := []
	for mraw in f.get(22, []):
		mechs.append(decode_raid_mechanism(mraw))
	return {
		"instance_id": first_str.call(1),
		"raid_id": first_str.call(2),
		"raid_name": first_str.call(3),
		"raid_size": int(f.get(4, 5)),
		"difficulty": first_str.call(5),
		"boss_name": first_str.call(6),
		"boss_hp": int(f.get(7, 0)),
		"boss_max_hp": int(f.get(8, 0)),
		"boss_poise": int(f.get(9, 0)),
		"boss_max_poise": int(f.get(10, 0)),
		"boss_shield": int(f.get(11, 0)),
		"current_phase": int(f.get(12, 1)),
		"total_phases": int(f.get(13, 1)),
		"active_mechanic": first_str.call(14),
		"phase_banner": first_str.call(15),
		"enrage_remaining_sec": int(f.get(16, 0)),
		"enraged": int(f.get(17, 0)) == 1,
		"cleared": int(f.get(18, 0)) == 1,
		"wipe_count": int(f.get(19, 0)),
		"member_count": int(f.get(20, 0)),
		"alive_count": int(f.get(21, 0)),
		"mechanisms": mechs,
	}

static func decode_raid_state_reply(payload: PackedByteArray) -> Dictionary:
	var f := new().decode(payload)
	return {
		"in_raid": int(f.get(1, 0)) == 1,
		"instance": decode_raid_instance(f.get(2, PackedByteArray())),
	}

static func decode_raid_progress_reply(payload: PackedByteArray) -> Dictionary:
	var f := new().decode(payload, true)
	var first_str := func(tag: int) -> String:
		var arr = f.get(tag, [])
		if arr is Array and not arr.is_empty():
			return decode_string(arr[arr.size() - 1])
		return ""
	var clears := []
	for craw in f.get(5, []):
		var cf := new().decode(craw)
		clears.append({
			"raid_id": decode_string(cf.get(1, PackedByteArray())),
			"cleared": int(cf.get(2, 0)) == 1,
			"reward_claimed": int(cf.get(3, 0)) == 1,
			"cleared_at_unix": int(cf.get(4, 0)),
			"clear_count": int(cf.get(5, 0)),
		})
	return {
		"weekly_reset_week": int(f.get(1, 0)),
		"total_clears": int(f.get(2, 0)),
		"active_instance_id": first_str.call(3),
		"active_raid_id": first_str.call(4),
		"weekly_clears": clears,
	}

static func toggle_mount_req(mount_id: int) -> PackedByteArray:
	var buf := PackedByteArray()
	if mount_id > 0:
		field(buf, 1, mount_id)
	return buf

static func claim_plot_req(plot_id: String) -> PackedByteArray:
	var buf := PackedByteArray()
	str_field(buf, 1, plot_id)
	return buf

static func decode_mail_header(raw: PackedByteArray) -> Dictionary:
	var f := new().decode(raw)
	return {
		"id": f.get(1, 0),
		"from_name": decode_string(f.get(4, PackedByteArray())),
		"title": decode_string(f.get(5, PackedByteArray())),
		"read": f.get(8, 0) == 1,
		"claimed": f.get(9, 0) == 1,
		"has_attachments": f.get(10, 0) == 1,
		"gold": f.get(11, 0),
		"gems": f.get(12, 0),
		"is_system": f.get(13, 0) == 1,
	}

static func decode_mail_headers_reply(payload: PackedByteArray) -> Dictionary:
	var f := new().decode(payload, true)
	var list := []
	for item in f.get(1, []):
		list.append(decode_mail_header(item))
	return {
		"headers": list,
		"total": f.get(2, 0),
		"unread": f.get(3, 0),
		"unclaimed": f.get(4, 0),
	}

static func decode_mail_detail_reply(payload: PackedByteArray) -> Dictionary:
	var outer := new().decode(payload)
	var detail_raw: PackedByteArray = outer.get(1, PackedByteArray())
	var f := new().decode(detail_raw)
	return {
		"header": decode_mail_header(f.get(1, PackedByteArray())),
		"content": decode_string(f.get(2, PackedByteArray())),
	}

static func unequip_item_req(slot: String) -> PackedByteArray:
	var buf := PackedByteArray()
	if not slot.is_empty():
		bytes_field(buf, 1, slot.to_utf8_buffer())
	return buf

static func use_item_req(item_uid: int, count := 1, target_id := 0, param := "") -> PackedByteArray:
	var buf := PackedByteArray()
	if item_uid > 0:
		field(buf, 1, item_uid)
	if count > 0:
		field(buf, 2, count)
	if target_id > 0:
		field(buf, 3, target_id)
	if not param.is_empty():
		bytes_field(buf, 4, param.to_utf8_buffer())
	return buf

static func discard_item_req(item_uid: int, count := 0) -> PackedByteArray:
	var buf := PackedByteArray()
	if item_uid > 0:
		field(buf, 1, item_uid)
	if count > 0:
		field(buf, 2, count)
	return buf

static func lock_item_req(item_uid: int, locked: bool) -> PackedByteArray:
	var buf := PackedByteArray()
	if item_uid > 0:
		field(buf, 1, item_uid)
	if locked:
		field(buf, 2, 1)
	return buf

static func sort_bag_req(bag_type := 0) -> PackedByteArray:
	var buf := PackedByteArray()
	if bag_type > 0:
		field(buf, 1, bag_type)
	return buf

static func send_chat_req(channel: String, to_id: int, text: String) -> PackedByteArray:
	var buf := PackedByteArray()
	if not channel.is_empty():
		bytes_field(buf, 1, channel.to_utf8_buffer())
	if to_id > 0:
		field(buf, 2, to_id)
	if not text.is_empty():
		bytes_field(buf, 3, text.to_utf8_buffer())
	return buf

static func decode_bag_item(raw: PackedByteArray) -> Dictionary:
	if raw.is_empty():
		return {}
	var f := new().decode(raw, true)
	var first_str := func(tag: int) -> String:
		var arr = f.get(tag, [])
		if arr is Array and not arr.is_empty():
			return decode_string(arr[arr.size() - 1])
		return ""
	var affixes := []
	for araw in f.get(16, []):
		var s := decode_string(araw)
		if not s.is_empty():
			affixes.append(s)
	return {
		"uid": int(f.get(1, 0)),
		"template_id": int(f.get(2, 0)),
		"count": int(f.get(3, 0)),
		"slot": first_str.call(4),
		"bag_type": int(f.get(5, 1)),
		"category": int(f.get(6, 0)),
		"sub_type": int(f.get(7, 0)),
		"quality": int(f.get(8, 1)),
		"bound": int(f.get(9, 0)) == 1,
		"locked": int(f.get(10, 0)) == 1,
		"expire_at": int(f.get(11, 0)),
		"obtain_time": int(f.get(12, 0)),
		"cooldown_group": first_str.call(13),
		"enhance_level": int(f.get(14, 0)),
		"enhance_blessing": int(f.get(15, 0)),
		"affix_effects": affixes,
	}

static func craft_equipment_req(recipe_id: String, request_id := "") -> PackedByteArray:
	var buf := PackedByteArray()
	str_field(buf, 1, recipe_id)
	str_field(buf, 2, request_id)
	return buf

static func forge_item_uid_req(item_uid: int, request_id := "") -> PackedByteArray:
	var buf := PackedByteArray()
	if item_uid > 0:
		field(buf, 1, item_uid)
	str_field(buf, 2, request_id)
	return buf

static func decode_list_forge_recipes_reply(payload: PackedByteArray) -> Dictionary:
	var f := new().decode(payload, true)
	var recipes := []
	for rraw in f.get(1, []):
		var rf := new().decode(rraw)
		recipes.append({
			"recipe_id": decode_string(rf.get(1, PackedByteArray())),
			"name": decode_string(rf.get(2, PackedByteArray())),
			"output_template_id": int(rf.get(3, 0)),
			"gold_cost": int(rf.get(4, 0)),
			"material_id": int(rf.get(5, 0)),
			"material_count": int(rf.get(6, 0)),
			"affix_slots": int(rf.get(7, 0)),
			"pool_tag": decode_string(rf.get(8, PackedByteArray())),
			"bound_on_craft": int(rf.get(9, 0)) == 1,
		})
	var affixes := []
	for araw in f.get(2, []):
		var af := new().decode(araw)
		affixes.append({
			"id": decode_string(af.get(1, PackedByteArray())),
			"name": decode_string(af.get(2, PackedByteArray())),
			"pool_tag": decode_string(af.get(3, PackedByteArray())),
			"effect_id": decode_string(af.get(4, PackedByteArray())),
			"weight": int(af.get(5, 0)),
			"rarity": int(af.get(6, 0)),
			"desc": decode_string(af.get(7, PackedByteArray())),
		})
	return {
		"recipes": recipes,
		"affixes": affixes,
		"max_enhance_level": int(f.get(3, 15)),
		"max_blessing": int(f.get(4, 100)),
	}

static func decode_enhance_equipment_reply(payload: PackedByteArray) -> Dictionary:
	var f := new().decode(payload)
	return {
		"succeeded": int(f.get(1, 0)) == 1,
		"guaranteed_by_blessing": int(f.get(2, 0)) == 1,
		"item": decode_bag_item(f.get(3, PackedByteArray())),
		"gold_spent": int(f.get(4, 0)),
		"material_spent": int(f.get(5, 0)),
		"success_rate_bps": int(f.get(6, 0)),
		"ledger_tx_id": decode_string(f.get(7, PackedByteArray())),
	}

static func join_battlefield_req(battle_id: String, mode_id: String, guild_id := "") -> PackedByteArray:
	var buf := PackedByteArray()
	str_field(buf, 1, battle_id)
	str_field(buf, 2, mode_id)
	str_field(buf, 3, guild_id)
	return buf

static func zigzag32(v: int) -> int:
	return (v << 1) ^ (v >> 31)

static func move_battlefield_unit_req(target_x: int, target_y: int, use_phase_step := false) -> PackedByteArray:
	var buf := PackedByteArray()
	if target_x != 0:
		field(buf, 1, zigzag32(target_x))
	if target_y != 0:
		field(buf, 2, zigzag32(target_y))
	if use_phase_step:
		field(buf, 3, 1)
	return buf

static func decode_list_battlefields_reply(payload: PackedByteArray) -> Array:
	var f := new().decode(payload, true)
	var out := []
	for mraw in f.get(1, []):
		var mf := new().decode(mraw)
		out.append({
			"mode_id": decode_string(mf.get(1, PackedByteArray())),
			"name": decode_string(mf.get(2, PackedByteArray())),
			"max_players": int(mf.get(3, 100)),
			"target_score": int(mf.get(4, 1000)),
			"duration_sec": int(mf.get(5, 600)),
			"win_gold": int(mf.get(6, 0)),
			"lose_gold": int(mf.get(7, 0)),
			"win_season_score": int(mf.get(8, 0)),
		})
	return out

static func decode_stronghold(raw: PackedByteArray) -> Dictionary:
	var f := new().decode(raw)
	return {
		"id": decode_string(f.get(1, PackedByteArray())),
		"name": decode_string(f.get(2, PackedByteArray())),
		"x": signed(int(f.get(3, 0))),
		"y": signed(int(f.get(4, 0))),
		"radius_cm": int(f.get(5, 500)),
		"owner_faction": int(f.get(6, 0)),
		"capture_progress": signed(int(f.get(7, 0))),
		"score_per_sec": int(f.get(8, 0)),
		"dawn_present": int(f.get(9, 0)),
		"ember_present": int(f.get(10, 0)),
	}

static func decode_battlefield_state(raw: PackedByteArray) -> Dictionary:
	if raw.is_empty():
		return {}
	var f := new().decode(raw, true)
	var first_str := func(tag: int) -> String:
		var arr = f.get(tag, [])
		if arr is Array and not arr.is_empty():
			return decode_string(arr[arr.size() - 1])
		return ""
	var shs := []
	for sraw in f.get(13, []):
		shs.append(decode_stronghold(sraw))
	return {
		"battle_id": first_str.call(1),
		"mode_id": first_str.call(2),
		"mode_name": first_str.call(3),
		"dawn_score": int(f.get(4, 0)),
		"ember_score": int(f.get(5, 0)),
		"target_score": int(f.get(6, 1000)),
		"remaining_sec": int(f.get(7, 0)),
		"dawn_players": int(f.get(8, 0)),
		"ember_players": int(f.get(9, 0)),
		"gate_blockers": int(f.get(10, 0)),
		"finished": int(f.get(11, 0)) == 1,
		"winner_faction": int(f.get(12, 0)),
		"strongholds": shs,
	}

static func decode_battlefield_state_reply(payload: PackedByteArray) -> Dictionary:
	var f := new().decode(payload)
	return {
		"in_battlefield": int(f.get(1, 0)) == 1,
		"state": decode_battlefield_state(f.get(2, PackedByteArray())),
	}

static func decode_bag_container(raw: PackedByteArray) -> Dictionary:
	var f := new().decode(raw)
	return {
		"bag_type": int(f.get(1, 0)),
		"used": int(f.get(2, 0)),
		"capacity": int(f.get(3, 0)),
		"max_capacity": int(f.get(4, 0)),
	}

static func decode_inventory_reply(payload: PackedByteArray) -> Dictionary:
	var f := new().decode(payload, true)
	var bag := []
	for raw in f.get(1, []):
		bag.append(decode_bag_item(raw))
	var equipped := []
	for raw in f.get(2, []):
		equipped.append(decode_bag_item(raw))
	var containers := []
	for raw in f.get(8, []):
		containers.append(decode_bag_container(raw))
	return {
		"bag": bag,
		"equipped": equipped,
		"max_hp": f.get(3, 0),
		"attack": f.get(4, 0),
		"defense": f.get(5, 0),
		"speed_cm": f.get(6, 0),
		"weapon_model": f.get(7, 0),
		"containers": containers,
	}

static func decode_use_item_reply(payload: PackedByteArray) -> Dictionary:
	var f := new().decode(payload)
	return {
		"item_uid": int(f.get(1, 0)),
		"template_id": int(f.get(2, 0)),
		"consumed_count": int(f.get(3, 0)),
		"remaining_count": int(f.get(4, 0)),
		"effect_type": decode_string(f.get(5, PackedByteArray())),
		"equipped_slot": decode_string(f.get(6, PackedByteArray())),
		"healed": int(f.get(7, 0)),
		"current_hp": int(f.get(8, 0)),
		"max_hp": int(f.get(9, 0)),
		"buff_applied": int(f.get(10, 0)) == 1,
		"gold_delta": int(f.get(11, 0)),
		"gems_delta": int(f.get(12, 0)),
		"unlocked_mount_id": int(f.get(13, 0)),
		"expanded_bag_type": int(f.get(14, 0)),
		"new_bag_capacity": int(f.get(15, 0)),
	}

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
	var fac: int = int(f.get(4, 1))
	if fac == 0:
		fac = 1
	return {
		"id": f.get(1, 0),
		"name": decode_string(f.get(2, PackedByteArray())),
		"schema": f.get(3, 0),
		"faction": fac,
	}

static func decode_cast_skill_reply(payload: PackedByteArray) -> Dictionary:
	var f := new().decode(payload)
	return {
		"target_id": int(f.get(1, 0)),
		"target_npc": int(f.get(2, 0)) == 1,
		"damage": int(f.get(3, 0)),
		"healed": int(f.get(4, 0)),
		"target_hp": int(f.get(5, 0)),
		"target_dead": int(f.get(6, 0)) == 1,
		"buff_applied": int(f.get(7, 0)) == 1,
		"target_max_hp": int(f.get(8, 0)),
		"caster_hp": int(f.get(9, 0)),
		"caster_max_hp": int(f.get(10, 0)),
		"counter_damage": int(f.get(11, 0)),
		"caster_dead": int(f.get(12, 0)) == 1,
		"hitstop_ms": int(f.get(13, 0)),
		"poise_damaged": int(f.get(14, 0)),
		"target_broken": int(f.get(15, 0)) == 1,
		"empowered": int(f.get(16, 0)) == 1,
		"action_mask": int(f.get(17, 0)),
		"defense_mask": int(f.get(18, 0)),
		"stamina": int(f.get(19, 0)),
		"max_stamina": int(f.get(20, 0)),
		"poise": int(f.get(21, 0)),
		"max_poise": int(f.get(22, 0)),
	}

static func decode_combat_action_reply(payload: PackedByteArray) -> Dictionary:
	var f := new().decode(payload)
	return {
		"ok": int(f.get(1, 0)) == 1,
		"stamina_restored": int(f.get(2, 0)),
		"zone_purged": int(f.get(3, 0)) == 1,
		"parry_window_end_ms": int(f.get(4, 0)),
		"action_mask": int(f.get(5, 0)),
		"defense_mask": int(f.get(6, 0)),
		"stamina": int(f.get(7, 0)),
		"max_stamina": int(f.get(8, 0)),
		"poise": int(f.get(9, 0)),
		"max_poise": int(f.get(10, 0)),
	}

static func decode_combat_buff_brief(raw: PackedByteArray) -> Dictionary:
	var f := new().decode(raw)
	return {
		"effect_id": decode_string(f.get(1, PackedByteArray())),
		"stacks": int(f.get(2, 1)),
		"expires_at_ms": int(f.get(3, 0)),
		"cue_id": int(f.get(4, 0)),
		"hostile": int(f.get(5, 0)) == 1,
		"sync_scope": int(f.get(6, 0)),
	}

static func decode_combat_motion_push(raw: PackedByteArray) -> Dictionary:
	if raw.is_empty():
		return {}
	var f := new().decode(raw)
	return {
		"motion_type": int(f.get(1, 0)),
		"dest_x": signed(int(f.get(2, 0))),
		"dest_y": signed(int(f.get(3, 0))),
		"dest_z": signed(int(f.get(4, 0))),
		"speed_cm": int(f.get(5, 0)),
		"vel_z": int(f.get(6, 0)),
		"duration_ms": int(f.get(7, 0)),
	}

static func decode_combat_event_item(raw: PackedByteArray) -> Dictionary:
	var f := new().decode(raw, true)
	var buffs := []
	for braw in f.get(20, []):
		buffs.append(decode_combat_buff_brief(braw))
	var motion_arr = f.get(21, [])
	var motion := {}
	if motion_arr is Array and not motion_arr.is_empty():
		motion = decode_combat_motion_push(motion_arr[motion_arr.size() - 1])
	return {
		"kind": int(f.get(1, 0)),
		"source_id": int(f.get(2, 0)),
		"source_npc": int(f.get(3, 0)) == 1,
		"target_id": int(f.get(4, 0)),
		"target_npc": int(f.get(5, 0)) == 1,
		"skill_id": int(f.get(6, 0)),
		"damage": int(f.get(7, 0)),
		"healed": int(f.get(8, 0)),
		"poise_damaged": int(f.get(9, 0)),
		"hitstop_ms": int(f.get(10, 0)),
		"cue_id": int(f.get(11, 0)),
		"action_mask": int(f.get(12, 0)),
		"defense_mask": int(f.get(13, 0)),
		"stamina": int(f.get(14, 0)),
		"max_stamina": int(f.get(15, 0)),
		"poise": int(f.get(16, 0)),
		"max_poise": int(f.get(17, 0)),
		"hp": int(f.get(18, 0)),
		"max_hp": int(f.get(19, 0)),
		"buffs": buffs,
		"motion": motion,
		"cue_anim": int(f.get(22, 0)),
	}

static func decode_combat_event_push(payload: PackedByteArray) -> Dictionary:
	var f := new().decode(payload, true)
	var events := []
	for eraw in f.get(2, []):
		events.append(decode_combat_event_item(eraw))
	return {
		"server_ts_ms": int(f.get(1, 0)),
		"events": events,
	}

static func decode_respawn_reply(payload: PackedByteArray) -> Dictionary:
	var f := new().decode(payload)
	return {
		"hp": int(f.get(1, 1000)),
		"max_hp": int(f.get(2, 1000)),
		"x": signed(int(f.get(3, 0))),
		"y": signed(int(f.get(4, 0))),
	}

static func decode_quest_view(raw: PackedByteArray) -> Dictionary:
	var f := new().decode(raw)
	return {
		"quest_id": decode_string(f.get(1, PackedByteArray())),
		"title": decode_string(f.get(2, PackedByteArray())),
		"accepted": int(f.get(3, 0)) == 1,
		"kills": int(f.get(4, 0)),
		"required_kills": int(f.get(5, 0)),
		"completed": int(f.get(6, 0)) == 1,
		"claimed": int(f.get(7, 0)) == 1,
	}

static func decode_quests_reply(payload: PackedByteArray) -> Array:
	var f := new().decode(payload, true)
	var out := []
	for item in f.get(1, []):
		out.append(decode_quest_view(item))
	return out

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

static func decode_city_info(raw: PackedByteArray) -> Dictionary:
	var f := new().decode(raw, true)
	var sat_ids := []
	for sraw in f.get(10, []):
		sat_ids.append(decode_string(sraw))
	var city_id_arr = f.get(1, [])
	var name_arr = f.get(2, [])
	var load_arr = f.get(7, [])
	var ov_arr = f.get(8, [])
	return {
		"city_id": decode_string(city_id_arr[0]) if city_id_arr is Array and not city_id_arr.is_empty() else "",
		"name": decode_string(name_arr[0]) if name_arr is Array and not name_arr.is_empty() else "",
		"spawn_x": signed(int(f.get(3, 0))),
		"spawn_y": signed(int(f.get(4, 0))),
		"population": int(f.get(5, 0)),
		"capacity": int(f.get(6, 0)),
		"load_level": decode_string(load_arr[0]) if load_arr is Array and not load_arr.is_empty() else "idle",
		"overflow_state": decode_string(ov_arr[0]) if ov_arr is Array and not ov_arr.is_empty() else "idle",
		"close_at_unix": int(f.get(9, 0)),
		"satellite_ids": sat_ids,
	}

static func decode_satellite_town_info(raw: PackedByteArray) -> Dictionary:
	var f := new().decode(raw, true)
	var svcs := []
	for sraw in f.get(9, []):
		svcs.append(decode_string(sraw))
	var tid_arr = f.get(1, [])
	var name_arr = f.get(2, [])
	var pid_arr = f.get(3, [])
	return {
		"town_id": decode_string(tid_arr[0]) if tid_arr is Array and not tid_arr.is_empty() else "",
		"name": decode_string(name_arr[0]) if name_arr is Array and not name_arr.is_empty() else "",
		"parent_city_id": decode_string(pid_arr[0]) if pid_arr is Array and not pid_arr.is_empty() else "",
		"spawn_x": signed(int(f.get(4, 0))),
		"spawn_y": signed(int(f.get(5, 0))),
		"active": int(f.get(6, 0)) == 1,
		"closing": int(f.get(7, 0)) == 1,
		"close_at_unix": int(f.get(8, 0)),
		"open_services": svcs,
	}

static func decode_list_cities_reply(payload: PackedByteArray) -> Dictionary:
	var f := new().decode(payload, true)
	var wid_arr = f.get(1, [])
	var rec_arr = f.get(2, [])
	var cities := []
	for raw in f.get(3, []):
		cities.append(decode_city_info(raw))
	var satellites := []
	for raw in f.get(4, []):
		satellites.append(decode_satellite_town_info(raw))
	return {
		"world_id": decode_string(wid_arr[0]) if wid_arr is Array and not wid_arr.is_empty() else "",
		"recommended_city_id": decode_string(rec_arr[0]) if rec_arr is Array and not rec_arr.is_empty() else "",
		"cities": cities,
		"satellites": satellites,
	}

static func teleport_city_req(target_id: String, auto_fallback: bool) -> PackedByteArray:
	var buf := PackedByteArray()
	str_field(buf, 1, target_id)
	if auto_fallback:
		field(buf, 2, 1)
	return buf

static func decode_teleport_city_reply(payload: PackedByteArray) -> Dictionary:
	var f := new().decode(payload)
	return {
		"actual_target_id": decode_string(f.get(1, PackedByteArray())),
		"actual_target_name": decode_string(f.get(2, PackedByteArray())),
		"redirected": int(f.get(3, 0)) == 1,
		"redirect_reason": decode_string(f.get(4, PackedByteArray())),
		"x": signed(int(f.get(5, 0))),
		"y": signed(int(f.get(6, 0))),
	}

static func encode_zigzag64(v: int) -> int:
	return (v << 1) ^ (v >> 63)

static func decode_zigzag64(u: int) -> int:
	return ((u >> 1) & MASK_63_BITS) ^ -(u & 1)

static func watch_area_req(enabled := true, accept_packed := true, accept_zstd := false) -> PackedByteArray:
	var buf := PackedByteArray()
	if enabled:
		field(buf, 1, 1)
	if accept_packed:
		field(buf, 2, 1)
	if accept_zstd:
		field(buf, 3, 1)
	return buf

static func _decode_nearby_proto(raw: PackedByteArray) -> Dictionary:
	var f := new().decode(raw)
	var has_app: bool = f.has(7) or f.has(8) or f.has(11)
	var has_hp: bool = f.has(9) or f.has(10)
	return {
		"id": int(f.get(1, 0)),
		"npc": int(f.get(2, 0)) == 1,
		"x": signed(int(f.get(3, 0))),
		"y": signed(int(f.get(4, 0))),
		"speed_cm": int(f.get(5, 0)),
		"revision": int(f.get(6, 0)),
		"weapon_model": int(f.get(7, 0)),
		"faction": int(f.get(8, 0)),
		"hp": signed(int(f.get(9, 0))),
		"max_hp": signed(int(f.get(10, 0))),
		"mount_id": int(f.get(11, 0)),
		"z": signed(int(f.get(12, 0))),
		"yaw": decode_float32(f.get(13, PackedByteArray())),
		"action_mask": int(f.get(14, 0)),
		"defense_mask": int(f.get(15, 0)),
		"poise": int(f.get(16, 0)),
		"max_poise": int(f.get(17, 0)),
		"stamina": int(f.get(18, 0)),
		"max_stamina": int(f.get(19, 0)),
		"has_appearance": has_app,
		"has_hp": has_hp,
		"tier2_lite": false,
		"heading": 0,
		"has_heading": false,
	}

static func decode_area_delta_bitpack(raw: PackedByteArray) -> Dictionary:
	if raw.size() < AOI_PACK_FIXED_HDR_BYTES:
		return {"ok": false}
	if raw[0] != AOI_PACK_MAGIC0 or raw[1] != AOI_PACK_MAGIC1 or raw[2] != AOI_PACK_VERSION:
		return {"ok": false}
	var h_flags: int = int(raw[3])
	var r := new()
	r.data = raw
	r.offset = AOI_PACK_FIXED_HDR_BYTES

	var seq: int = r.number()
	var ox_u: int = r.number()
	var oy_u: int = r.number()
	var entered_n: int = r.number()
	var updated_n: int = r.number()
	var left_n: int = r.number()
	if seq < 0 or ox_u < 0 or oy_u < 0 or entered_n < 0 or updated_n < 0 or left_n < 0:
		return {"ok": false}
	var origin_x: int = decode_zigzag64(ox_u)
	var origin_y: int = decode_zigzag64(oy_u)

	var entered: Array = []
	var updated: Array = []
	var left: Array = []

	for group_idx in 2:
		var count: int = entered_n if group_idx == 0 else updated_n
		var dest: Array = entered if group_idx == 0 else updated
		for _i in count:
			if r.offset >= raw.size():
				return {"ok": false}
			var flags: int = int(raw[r.offset])
			r.offset += 1
			var uid: int = r.number()
			if uid < 0:
				return {"ok": false}
			var x_val := 0
			var y_val := 0
			if (flags & AOI_FLAG_ABS_COORDS) != 0:
				var xu: int = r.number()
				var yu: int = r.number()
				if xu < 0 or yu < 0:
					return {"ok": false}
				x_val = decode_zigzag64(xu)
				y_val = decode_zigzag64(yu)
			else:
				if r.offset + AOI_REL_COORD_PAIR_BYTES > raw.size():
					return {"ok": false}
				var dx_u: int = int(raw[r.offset]) | (int(raw[r.offset + 1]) << 8)
				var dy_u: int = int(raw[r.offset + 2]) | (int(raw[r.offset + 3]) << 8)
				r.offset += AOI_REL_COORD_PAIR_BYTES
				if dx_u >= INT16_SIGN_BIT:
					dx_u -= INT16_MODULO
				if dy_u >= INT16_SIGN_BIT:
					dy_u -= INT16_MODULO
				x_val = origin_x + dx_u
				y_val = origin_y + dy_u
			var has_heading: bool = (flags & AOI_FLAG_HAS_HEADING) != 0
			var heading_val := 0
			if has_heading:
				if r.offset >= raw.size():
					return {"ok": false}
				heading_val = int(raw[r.offset])
				r.offset += 1
			var tier2_lite: bool = (flags & AOI_FLAG_TIER2_LITE) != 0
			var speed_cm := 0
			var revision := 0
			var weapon_model := 0
			var faction := 0
			var mount_id := 0
			var hp_val := 0
			var max_hp_val := 0
			var has_app := false
			var has_hp := false
			if not tier2_lite:
				if (flags & AOI_FLAG_HAS_SPEED) != 0:
					speed_cm = r.number()
					if speed_cm < 0:
						return {"ok": false}
				if (flags & AOI_FLAG_HAS_REVISION) != 0:
					revision = r.number()
					if revision < 0:
						return {"ok": false}
				if (flags & AOI_FLAG_HAS_APPEARANCE) != 0:
					has_app = true
					weapon_model = r.number()
					faction = r.number()
					mount_id = r.number()
					if weapon_model < 0 or faction < 0 or mount_id < 0:
						return {"ok": false}
				if (flags & AOI_FLAG_HAS_HP) != 0:
					has_hp = true
					var hpu: int = r.number()
					var mhpu: int = r.number()
					if hpu < 0 or mhpu < 0:
						return {"ok": false}
					hp_val = decode_zigzag64(hpu)
					max_hp_val = decode_zigzag64(mhpu)
			dest.append({
				"id": uid,
				"npc": (flags & AOI_FLAG_NPC) != 0,
				"x": x_val,
				"y": y_val,
				"speed_cm": speed_cm,
				"revision": revision,
				"weapon_model": weapon_model,
				"faction": faction,
				"mount_id": mount_id,
				"hp": hp_val,
				"max_hp": max_hp_val,
				"has_appearance": has_app,
				"has_hp": has_hp,
				"tier2_lite": tier2_lite,
				"heading": heading_val,
				"has_heading": has_heading,
			})

	for _l in left_n:
		if r.offset >= raw.size():
			return {"ok": false}
		var lf: int = int(raw[r.offset])
		r.offset += 1
		var lid: int = r.number()
		if lid < 0:
			return {"ok": false}
		left.append({
			"id": lid,
			"npc": (lf & AOI_FLAG_NPC) != 0,
		})

	return {
		"ok": true,
		"sequence": seq,
		"initial": (h_flags & AOI_HDR_FLAG_INIT) != 0,
		"codec": AOI_CODEC_BITPACK,
		"packed_bytes": raw.size(),
		"entered": entered,
		"updated": updated,
		"left": left,
	}

static func decode_area_delta(payload: PackedByteArray) -> Dictionary:
	var f := new().decode(payload, true)
	var seq: int = int(f.get(1, 0))
	var initial: bool = int(f.get(2, 0)) == 1
	var codec: int = int(f.get(7, AOI_CODEC_PROTOBUF))
	var packed_arr = f.get(6, [])
	var packed_raw := PackedByteArray()
	if packed_arr is Array and not packed_arr.is_empty():
		packed_raw = packed_arr[packed_arr.size() - 1]
	if codec == AOI_CODEC_BITPACK and not packed_raw.is_empty():
		var bp := decode_area_delta_bitpack(packed_raw)
		if not bool(bp.get("ok", false)):
			return {"ok": false}
		bp["raw_bytes"] = payload.size()
		return bp
	var entered: Array = []
	for raw in f.get(3, []):
		entered.append(_decode_nearby_proto(raw))
	var updated: Array = []
	for raw in f.get(4, []):
		updated.append(_decode_nearby_proto(raw))
	var left: Array = []
	for raw in f.get(5, []):
		var lf := new().decode(raw)
		left.append({
			"id": int(lf.get(1, 0)),
			"npc": int(lf.get(2, 0)) == 1,
		})
	return {
		"ok": true,
		"sequence": seq,
		"initial": initial,
		"codec": AOI_CODEC_PROTOBUF,
		"raw_bytes": payload.size(),
		"packed_bytes": 0,
		"entered": entered,
		"updated": updated,
		"left": left,
	}

static func decode_reddot_entries(payload: PackedByteArray) -> Dictionary:
	var f := new().decode(payload, true)
	var dots := {}
	for raw in f.get(1, []):
		var e := new().decode(raw)
		var dtype: int = int(e.get(1, 0))
		if dtype > 0:
			dots[dtype] = int(e.get(2, 0))
	return dots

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
				fields[tag] = data.slice(offset, offset + 4)
				offset += 4
			_:
				return {}
	return fields
