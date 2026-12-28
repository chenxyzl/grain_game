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
	Wire.field(city_pb, 3, Wire.encode_zigzag64(-25600))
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
	Wire.field(tp_rep_pb, 5, Wire.encode_zigzag64(6400))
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

	# 7. S04 CombatAction, extended CastSkill, CombatEventPush & extended Nearby state masks
	var act_req := Wire.combat_action_req(3, 1.25, 1735000000000)
	var act_dec := wire.decode(act_req)
	assert(int(act_dec.get(1, 0)) == 3 and absf(Wire.decode_float32(act_dec.get(2, PackedByteArray())) - 1.25) < 0.001, "combat_action_req round-trip failed")

	var cs_req := Wire.cast_skill_req(1010101, "cast-s04", 300, -150, 0.75, 200, 1735000001000, 1)
	var cs_dec := wire.decode(cs_req)
	assert(int(cs_dec.get(1, 0)) == 1010101 and Wire.signed(int(cs_dec.get(3, 0))) == 300 and Wire.signed(int(cs_dec.get(4, 0))) == -150, "extended cast_skill_req failed")
	assert(absf(Wire.decode_float32(cs_dec.get(5, PackedByteArray())) - 0.75) < 0.001 and int(cs_dec.get(8, 0)) == 1, "cast_skill_req yaw/chain failed")

	var buff_pb := PackedByteArray()
	Wire.str_field(buff_pb, 1, "eff_burn_dot")
	Wire.field(buff_pb, 2, 2)
	Wire.field(buff_pb, 3, 1735000005000)
	Wire.field(buff_pb, 5, 1)
	var motion_pb := PackedByteArray()
	Wire.field(motion_pb, 1, 3)
	Wire.field(motion_pb, 2, Wire.encode_zigzag64(1200))
	Wire.field(motion_pb, 4, Wire.encode_zigzag64(180))
	Wire.field(motion_pb, 7, 350)
	var ev_pb := PackedByteArray()
	Wire.field(ev_pb, 1, 3)
	Wire.field(ev_pb, 2, 9001)
	Wire.field(ev_pb, 4, 42)
	Wire.field(ev_pb, 5, 1)
	Wire.field(ev_pb, 7, 220)
	Wire.field(ev_pb, 10, 55)
	Wire.field(ev_pb, 12, 1 << 0)
	Wire.field(ev_pb, 13, 1 << 5)
	Wire.bytes_field(ev_pb, 20, buff_pb)
	Wire.bytes_field(ev_pb, 21, motion_pb)
	var push_pb := PackedByteArray()
	Wire.field(push_pb, 1, 1735000002000)
	Wire.bytes_field(push_pb, 2, ev_pb)
	var push_dec := Wire.decode_combat_event_push(push_pb)
	assert(int(push_dec.get("server_ts_ms", 0)) == 1735000002000 and push_dec.get("events", []).size() == 1, "combat_event_push header failed")
	var ev0: Dictionary = push_dec["events"][0]
	assert(int(ev0["kind"]) == 3 and int(ev0["damage"]) == 220 and int(ev0["hitstop_ms"]) == 55 and int(ev0["action_mask"]) == 1 and int(ev0["defense_mask"]) == 32, "combat_event_item fields failed")
	assert(ev0["buffs"].size() == 1 and ev0["buffs"][0]["effect_id"] == "eff_burn_dot" and int(ev0["buffs"][0]["stacks"]) == 2, "combat_event_item buffs failed")
	assert(int(ev0["motion"]["motion_type"]) == 3 and int(ev0["motion"]["dest_x"]) == 1200 and int(ev0["motion"]["dest_z"]) == 180, "combat_event_item motion failed")

	# 8. P6 M01 SectService: SwitchWeapon & SetAcupoint & GetSectProfile round-trip
	var sw_req := Wire.switch_weapon_req(2, 0.5, 1735000009000)
	var sw_dec := wire.decode(sw_req)
	assert(int(sw_dec.get(1, 0)) == 2 and absf(Wire.decode_float32(sw_dec.get(2, PackedByteArray())) - 0.5) < 0.001, "switch_weapon_req failed")

	var sw_rep_pb := PackedByteArray()
	Wire.field(sw_rep_pb, 1, 1)
	Wire.str_field(sw_rep_pb, 2, "ma_jiujian_sword")
	Wire.field(sw_rep_pb, 3, 5)
	Wire.field(sw_rep_pb, 4, 1010101)
	Wire.field(sw_rep_pb, 5, 1)
	Wire.field(sw_rep_pb, 6, 180)
	Wire.field(sw_rep_pb, 7, 1500)
	var sw_rep := Wire.decode_switch_weapon_reply(sw_rep_pb)
	assert(int(sw_rep["active_slot"]) == 1 and sw_rep["active_martial_id"] == "ma_jiujian_sword" and int(sw_rep["weapon_model"]) == 5 and bool(sw_rep["switch_skill_triggered"]), "decode_switch_weapon_reply failed")

	var ap_req := Wire.set_acupoint_req("ma_wuming_sword", 1, "ap_wm_1_1")
	var ap_dec := wire.decode(ap_req)
	assert(Wire.decode_string(ap_dec.get(1, PackedByteArray())) == "ma_wuming_sword" and int(ap_dec.get(2, 0)) == 1 and Wire.decode_string(ap_dec.get(3, PackedByteArray())) == "ap_wm_1_1", "set_acupoint_req failed")

	var daily_pb := PackedByteArray()
	Wire.str_field(daily_pb, 1, "daily_wuming_spar")
	Wire.str_field(daily_pb, 2, "剑庐试剑")
	Wire.field(daily_pb, 3, 2)
	Wire.field(daily_pb, 4, 3)
	Wire.field(daily_pb, 5, 0)
	Wire.field(daily_pb, 6, 0)
	Wire.field(daily_pb, 7, 250)
	Wire.field(daily_pb, 8, 120)
	var prof_pb := PackedByteArray()
	Wire.str_field(prof_pb, 1, "sect_wuming")
	Wire.str_field(prof_pb, 2, "无名剑庐")
	Wire.field(prof_pb, 3, 360)
	Wire.str_field(prof_pb, 4, "ma_wuming_sword")
	Wire.str_field(prof_pb, 5, "ma_jiujian_sword")
	Wire.field(prof_pb, 6, 1)
	Wire.str_field(prof_pb, 7, "ma_wuming_sword")
	Wire.str_field(prof_pb, 7, "ma_jiujian_sword")
	Wire.bytes_field(prof_pb, 10, daily_pb)
	var prof_dec := Wire.decode_sect_profile_reply(prof_pb)
	assert(prof_dec["sect_id"] == "sect_wuming" and int(prof_dec["reputation"]) == 360 and int(prof_dec["active_slot"]) == 1, "decode_sect_profile_reply scalar fields failed")
	assert(prof_dec["unlocked_martials"].size() == 2 and int(prof_dec["daily"]["progress"]) == 2 and int(prof_dec["daily"]["reward_gold"]) == 250, "decode_sect_profile_reply nested fields failed")

	# 9. P6 M02 RaidService: CreateRaid / InteractMechanism / RaidInstanceView round-trip
	var cr_req := Wire.raid_id_req("raid_throne_20h")
	var cr_dec := wire.decode(cr_req)
	assert(Wire.decode_string(cr_dec.get(1, PackedByteArray())) == "raid_throne_20h", "raid_id_req failed")

	var mech_pb := PackedByteArray()
	Wire.str_field(mech_pb, 1, "heal_spring")
	Wire.str_field(mech_pb, 2, "灵泉晶柱")
	Wire.field(mech_pb, 3, 1)
	Wire.field(mech_pb, 4, 15000)
	var inst_pb := PackedByteArray()
	Wire.str_field(inst_pb, 1, "raid_throne_20h_99")
	Wire.str_field(inst_pb, 2, "raid_throne_20h")
	Wire.str_field(inst_pb, 3, "赤焰王座(20人英雄)")
	Wire.field(inst_pb, 4, 20)
	Wire.str_field(inst_pb, 5, "heroic")
	Wire.str_field(inst_pb, 6, "焚天魔尊·赤霄(英雄)")
	Wire.field(inst_pb, 7, 180000)
	Wire.field(inst_pb, 8, 325000)
	Wire.field(inst_pb, 12, 3)
	Wire.field(inst_pb, 13, 4)
	Wire.field(inst_pb, 20, 20)
	Wire.field(inst_pb, 21, 18)
	Wire.bytes_field(inst_pb, 22, mech_pb)
	var inst_dec := Wire.decode_raid_instance(inst_pb)
	assert(inst_dec["raid_id"] == "raid_throne_20h" and int(inst_dec["raid_size"]) == 20 and int(inst_dec["current_phase"]) == 3 and inst_dec["mechanisms"].size() == 1 and bool(inst_dec["mechanisms"][0]["is_scene_mechanism"]), "decode_raid_instance failed")

	# 10. P6 M03 ForgeService: CraftEquipment / EnhanceEquipment / BagItemView enhance+affixes round-trip
	var craft_req := Wire.craft_equipment_req("craft_frontier_sword", "req-1")
	var craft_dec := wire.decode(craft_req)
	assert(Wire.decode_string(craft_dec.get(1, PackedByteArray())) == "craft_frontier_sword", "craft_equipment_req failed")

	var item_pb := PackedByteArray()
	Wire.field(item_pb, 1, 9001001)
	Wire.field(item_pb, 2, 1010002)
	Wire.field(item_pb, 3, 1)
	Wire.str_field(item_pb, 4, "weapon")
	Wire.field(item_pb, 14, 7)
	Wire.field(item_pb, 15, 70)
	Wire.str_field(item_pb, 16, "eff_affix_keen_edge")
	Wire.str_field(item_pb, 16, "eff_affix_slash_haste")
	var enh_pb := PackedByteArray()
	Wire.field(enh_pb, 1, 1)
	Wire.field(enh_pb, 2, 1)
	Wire.bytes_field(enh_pb, 3, item_pb)
	Wire.field(enh_pb, 4, 760)
	Wire.field(enh_pb, 5, 3)
	Wire.field(enh_pb, 6, 6000)
	Wire.str_field(enh_pb, 7, "forge_enhance:req-2")
	var enh_dec := Wire.decode_enhance_equipment_reply(enh_pb)
	assert(bool(enh_dec["succeeded"]) and bool(enh_dec["guaranteed_by_blessing"]) and int(enh_dec["item"]["enhance_level"]) == 7 and int(enh_dec["item"]["enhance_blessing"]) == 70 and enh_dec["item"]["affix_effects"].size() == 2, "decode_enhance_equipment_reply failed")

	# 11. P6 M04 BattlefieldService: Join / MoveBattlefieldUnit / BattlefieldStateView round-trip
	var bf_mv_req := Wire.move_battlefield_unit_req(2200, -140, true)
	var bf_mv_dec := wire.decode(bf_mv_req)
	assert(Wire.signed(int(bf_mv_dec.get(1, 0))) == 2200 and Wire.signed(int(bf_mv_dec.get(2, 0))) == -140 and int(bf_mv_dec.get(3, 0)) == 1, "move_battlefield_unit_req failed")

	var sh_pb := PackedByteArray()
	Wire.str_field(sh_pb, 1, "cp_gate")
	Wire.str_field(sh_pb, 2, "中路隘口")
	Wire.field(sh_pb, 3, Wire.zigzag32(-2200))
	Wire.field(sh_pb, 6, 1)
	Wire.field(sh_pb, 7, Wire.zigzag32(-65))
	Wire.field(sh_pb, 8, 25)
	var bf_pb := PackedByteArray()
	Wire.str_field(bf_pb, 1, "bf_public_guild_war")
	Wire.str_field(bf_pb, 2, "guild_war")
	Wire.str_field(bf_pb, 3, "帮会据点争霸战")
	Wire.field(bf_pb, 4, 620)
	Wire.field(bf_pb, 5, 480)
	Wire.field(bf_pb, 6, 1000)
	Wire.field(bf_pb, 8, 50)
	Wire.field(bf_pb, 9, 50)
	Wire.field(bf_pb, 10, 4)
	Wire.bytes_field(bf_pb, 13, sh_pb)
	var bf_dec := Wire.decode_battlefield_state(bf_pb)
	assert(bf_dec["mode_id"] == "guild_war" and int(bf_dec["dawn_score"]) == 620 and int(bf_dec["dawn_players"]) == 50 and int(bf_dec["gate_blockers"]) == 4 and bf_dec["strongholds"].size() == 1 and int(bf_dec["strongholds"][0]["x"]) == -2200 and int(bf_dec["strongholds"][0]["capture_progress"]) == -65, "decode_battlefield_state failed")

	print("WIRE COMPAT OK")
	quit(0)
