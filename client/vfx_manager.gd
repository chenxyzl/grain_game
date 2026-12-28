extends RefCounted
# 3D 战斗特效、飘字伤害、国风剑气/卸势火花与百人同屏 GameplayCue 分级预算管理器。

const CUE_TIER_HERO := 0
const CUE_TIER_PARTY := 1
const CUE_TIER_CROWD := 2
const MAX_ACTIVE_VFX := 48
const MAX_CROWD_VFX_PER_FRAME := 12

const KIND_TEXT := "text"
const KIND_SLASH := "slash"
const KIND_RING := "ring"
const KIND_SPARK := "spark"

var _root: Node3D
var _items: Array = []
var _crowd_this_frame := 0
var camera_shake_trauma := 0.0

func _init(root_node: Node3D):
	_root = root_node

func begin_frame():
	_crowd_this_frame = 0

func add_camera_shake(amount: float):
	camera_shake_trauma = clampf(camera_shake_trauma + amount, 0.0, 1.0)

func sample_camera_shake_offset(dt: float) -> Vector3:
	if camera_shake_trauma <= 0.001:
		camera_shake_trauma = 0.0
		return Vector3.ZERO
	var intensity := camera_shake_trauma * camera_shake_trauma * 0.24
	var t := float(Time.get_ticks_msec()) * 0.065
	var offset := Vector3(sin(t * 1.7) * intensity, cos(t * 2.3) * intensity * 0.7, sin(t * 2.9) * intensity * 0.5)
	camera_shake_trauma = maxf(0.0, camera_shake_trauma - dt * 3.8)
	return offset

func can_spawn(tier := CUE_TIER_HERO) -> bool:
	if _root == null:
		return false
	if tier == CUE_TIER_HERO:
		return _items.size() < MAX_ACTIVE_VFX + 8
	if _items.size() >= MAX_ACTIVE_VFX:
		return false
	if tier >= CUE_TIER_CROWD:
		if _crowd_this_frame >= MAX_CROWD_VFX_PER_FRAME:
			return false
		_crowd_this_frame += 1
	return true

func spawn_floating_text(world_pos: Vector3, text: String, color: Color, tier := CUE_TIER_HERO):
	if not can_spawn(tier):
		return
	var lbl := Label3D.new()
	lbl.text = text
	lbl.font_size = 54
	lbl.outline_size = 14
	lbl.modulate = color
	lbl.billboard = BaseMaterial3D.BILLBOARD_ENABLED
	lbl.position = world_pos + Vector3(0, 2.35, 0)
	_root.add_child(lbl)
	_items.append({"node": lbl, "kind": KIND_TEXT, "age": 0.0, "life": 0.95})

func spawn_slash_vfx(origin: Vector3, yaw_angle: float, color := Color("5eead4"), tier := CUE_TIER_HERO):
	if not can_spawn(tier):
		return
	var arc := TorusMesh.new()
	arc.inner_radius = 0.85
	arc.outer_radius = 1.28
	var inst := _make_emissive_mesh(arc, origin + Vector3(0, 1.05, 0), color, Color("ffd54f"), 2.4)
	inst.rotation = Vector3(0.25, yaw_angle, 0.2)
	_items.append({"node": inst, "kind": KIND_SLASH, "age": 0.0, "life": 0.30, "base_yaw": yaw_angle})

func spawn_ring_vfx(origin: Vector3, color: Color, max_scale: float, tier := CUE_TIER_HERO):
	if not can_spawn(tier):
		return
	var sh := TorusMesh.new()
	sh.inner_radius = 0.45
	sh.outer_radius = 0.62
	var inst := _make_emissive_mesh(sh, origin + Vector3(0, 0.25, 0), color, color, 2.2)
	_items.append({"node": inst, "kind": KIND_RING, "age": 0.0, "life": 0.55, "max_scale": max_scale})

func spawn_parry_sparks(origin: Vector3, tier := CUE_TIER_HERO):
	if not can_spawn(tier):
		return
	spawn_ring_vfx(origin + Vector3(0, 0.95, 0), Color("fef08a"), 2.9, tier)
	var shard := BoxMesh.new()
	shard.size = Vector3(0.06, 0.06, 0.42)
	for i in 6:
		if not can_spawn(tier):
			break
		var ang := float(i) * (TAU / 6.0) + 0.35
		var dir := Vector3(cos(ang), 0.35 + float(i % 2) * 0.25, sin(ang)).normalized()
		var sp := _make_emissive_mesh(shard, origin + Vector3(0, 1.15, 0), Color("fef08a"), Color("f59e0b"), 3.2)
		sp.look_at(sp.global_position + dir, Vector3.UP)
		_items.append({"node": sp, "kind": KIND_SPARK, "age": 0.0, "life": 0.28, "vel": dir * 5.6})
	if tier == CUE_TIER_HERO:
		add_camera_shake(0.45)

func update(dt: float):
	var kept := []
	for item in _items:
		var node: Node3D = item["node"]
		var age: float = float(item["age"]) + dt
		var life: float = float(item["life"])
		item["age"] = age
		if age >= life or not is_instance_valid(node):
			if is_instance_valid(node):
				node.queue_free()
			continue
		var frac: float = clampf(age / life, 0.0, 1.0)
		var kind: String = str(item["kind"])
		if kind == KIND_TEXT:
			node.position.y += dt * 1.45
			if node is Label3D:
				(node as Label3D).modulate.a = 1.0 - frac
		elif kind == KIND_SLASH:
			var base_y: float = float(item.get("base_yaw", 0.0))
			node.rotation.y = base_y + (frac - 0.5) * 2.2
			var sc: float = 0.8 + frac * 0.75
			node.scale = Vector3(sc, sc, sc)
			_fade_material(node, 1.0 - frac)
		elif kind == KIND_RING:
			var ms: float = float(item.get("max_scale", 3.0))
			var sc: float = lerpf(0.6, ms, frac)
			node.scale = Vector3(sc, 1.0, sc)
			node.position.y += dt * 0.9
			_fade_material(node, 1.0 - frac)
		elif kind == KIND_SPARK:
			var vel: Vector3 = item.get("vel", Vector3.ZERO)
			node.position += vel * dt
			var sc: float = lerpf(1.0, 0.2, frac)
			node.scale = Vector3(sc, sc, sc)
			_fade_material(node, 1.0 - frac)
		kept.append(item)
	_items = kept

func _make_emissive_mesh(shape: PrimitiveMesh, pos: Vector3, albedo: Color, emission: Color, energy: float) -> MeshInstance3D:
	var inst := MeshInstance3D.new()
	inst.mesh = shape
	var mat := StandardMaterial3D.new()
	mat.albedo_color = albedo
	mat.emission_enabled = true
	mat.emission = emission
	mat.emission_energy_multiplier = energy
	mat.transparency = BaseMaterial3D.TRANSPARENCY_ALPHA
	inst.material_override = mat
	_root.add_child(inst)
	inst.position = pos
	return inst

func _fade_material(node: Node3D, alpha: float):
	if node is MeshInstance3D and (node as MeshInstance3D).material_override is StandardMaterial3D:
		((node as MeshInstance3D).material_override as StandardMaterial3D).albedo_color.a = alpha
