extends RefCounted
# 3D 世界场景渲染、程序化起伏地形、安全区光幕以及国风武侠程序化兜底模型构建模块。

const AssetCatalog = preload("res://asset_catalog.gd")

const SAFE_ZONE_HALF_M := 32.0
const PLAZA_RADIUS_M := 12.0
const TERRAIN_HALF_M := 64.0
const TERRAIN_STEP_M := 2.0

static func terrain_height(x: float, z: float) -> float:
	var dist := Vector2(x, z).length()
	if dist <= PLAZA_RADIUS_M:
		return 0.0
	var blend := minf(1.0, (dist - PLAZA_RADIUS_M) / PLAZA_RADIUS_M)
	return (sin(x * 0.09) * cos(z * 0.09) + 0.5 * sin((x + z) * 0.05)) * 1.2 * blend

static func faction_color(faction: int, is_npc: bool) -> Color:
	if is_npc or faction == AssetCatalog.FACTION_HOSTILE:
		return Color("dd6b20")
	if faction == AssetCatalog.FACTION_EMBER:
		return Color("c53030")
	return Color("2b6cb0")

static func faction_tag(faction: int, is_npc: bool) -> String:
	if is_npc or faction == AssetCatalog.FACTION_HOSTILE:
		return "敌对"
	if faction == AssetCatalog.FACTION_EMBER:
		return "灰烬"
	return "守望"

static func mesh(parent: Node3D, shape: PrimitiveMesh, pos: Vector3, color: Color) -> MeshInstance3D:
	var inst := MeshInstance3D.new()
	var mat := StandardMaterial3D.new()
	mat.albedo_color = color
	mat.metallic_specular = 0.1
	mat.roughness = 0.85
	inst.material_override = mat
	inst.mesh = shape
	parent.add_child(inst)
	inst.position = pos
	return inst

static func box(parent: Node3D, size: Vector3, pos: Vector3, color: Color) -> MeshInstance3D:
	var shape := BoxMesh.new()
	shape.size = size
	return mesh(parent, shape, pos, color)

static func ring(parent: Node3D, radius: float, color: Color) -> MeshInstance3D:
	var shape := TorusMesh.new()
	shape.inner_radius = radius - 0.024
	shape.outer_radius = radius + 0.024
	return mesh(parent, shape, Vector3.UP * 0.04, color)

static func build_procedural_wuxia_humanoid(parent: Node3D, color: Color):
	var cloak := CylinderMesh.new()
	cloak.top_radius = 0.24
	cloak.bottom_radius = 0.39
	cloak.height = 1.05
	var cloak_inst := mesh(parent, cloak, Vector3.UP * 0.69, color)
	cloak_inst.name = "CloakMesh"
	var head := SphereMesh.new()
	head.radius = 0.25
	head.height = 0.52
	mesh(parent, head, Vector3.UP * 1.44, Color("f4c9a0"))
	var hat := CylinderMesh.new()
	hat.top_radius = 0.035
	hat.bottom_radius = 0.50
	hat.height = 0.29
	mesh(parent, hat, Vector3.UP * 1.73, Color("473b38"))
	box(parent, Vector3(0.53, 0.1, 0.53), Vector3.UP * 0.89, Color("efb963"))
	box(parent, Vector3(0.18, 0.78, 0.08), Vector3(0, 0.78, 0.31), Color("9b4038"))
	for side in [-1, 1]:
		box(parent, Vector3(0.17, 0.26, 0.24), Vector3(side * 0.14, 0.14, 0), Color("263434"))

static func build_procedural_wolf(parent: Node3D, color: Color):
	var torso := box(parent, Vector3(0.46, 0.42, 1.05), Vector3(0, 0.56, 0), Color("64748b").lerp(color, 0.25))
	torso.name = "CloakMesh"
	box(parent, Vector3(0.32, 0.30, 0.42), Vector3(0, 0.74, -0.62), Color("475569"))
	box(parent, Vector3(0.18, 0.16, 0.24), Vector3(0, 0.66, -0.88), Color("334155"))
	for side in [-1, 1]:
		box(parent, Vector3(0.08, 0.16, 0.08), Vector3(side * 0.11, 0.94, -0.56), Color("334155"))
		var eye := box(parent, Vector3(0.05, 0.05, 0.05), Vector3(side * 0.09, 0.77, -0.82), Color("fde047"))
		var emat := StandardMaterial3D.new()
		emat.albedo_color = Color("fde047")
		emat.emission_enabled = true
		emat.emission = Color("facc15")
		emat.emission_energy_multiplier = 2.0
		eye.material_override = emat
	box(parent, Vector3(0.12, 0.12, 0.48), Vector3(0, 0.62, 0.68), Color("475569"))
	for lx in [-0.15, 0.15]:
		for lz in [-0.36, 0.36]:
			box(parent, Vector3(0.11, 0.44, 0.11), Vector3(lx, 0.22, lz), Color("334155"))

static func build_procedural_boss(parent: Node3D, color: Color):
	var body := CylinderMesh.new()
	body.top_radius = 0.56
	body.bottom_radius = 0.78
	body.height = 1.95
	var body_inst := mesh(parent, body, Vector3.UP * 1.18, color.darkened(0.35))
	body_inst.name = "CloakMesh"
	for side in [-1, 1]:
		box(parent, Vector3(0.45, 0.38, 0.48), Vector3(side * 0.74, 1.92, 0), Color("3f3f46"))
		box(parent, Vector3(0.30, 0.52, 0.38), Vector3(side * 0.32, 0.26, 0), Color("18181b"))
	var helm := SphereMesh.new()
	helm.radius = 0.42
	helm.height = 0.84
	mesh(parent, helm, Vector3.UP * 2.48, Color("27272a"))
	for side in [-1, 1]:
		box(parent, Vector3(0.10, 0.46, 0.10), Vector3(side * 0.36, 2.88, -0.06), Color("d97706"))
		var eye := box(parent, Vector3(0.10, 0.07, 0.08), Vector3(side * 0.15, 2.52, -0.38), Color("ef4444"))
		var emat := StandardMaterial3D.new()
		emat.albedo_color = Color("ef4444")
		emat.emission_enabled = true
		emat.emission = Color("dc2626")
		emat.emission_energy_multiplier = 2.8
		eye.material_override = emat

static func rebuild_weapon_mesh(weapon_slot: Node3D, weapon_model: int, weapon_kind := ""):
	for ch in weapon_slot.get_children():
		ch.queue_free()
	var resolved_kind := weapon_kind if not weapon_kind.is_empty() else AssetCatalog.resolve_weapon_kind(weapon_model)
	if resolved_kind == AssetCatalog.WEAPON_KIND_SWORD:
		box(weapon_slot, Vector3(0.06, 0.26, 0.06), Vector3(0, -0.12, 0), Color("5a3d2b"))
		box(weapon_slot, Vector3(0.28, 0.06, 0.08), Vector3(0, 0.02, 0), Color("c49a6c"))
		var blade := box(weapon_slot, Vector3(0.09, 0.98, 0.03), Vector3(0, 0.54, 0), Color("d9e4ec"))
		var bmat := StandardMaterial3D.new()
		bmat.albedo_color = Color("d9e4ec")
		bmat.metallic = 0.78
		bmat.roughness = 0.22
		blade.material_override = bmat
		weapon_slot.rotation_degrees = Vector3(-24, 0, -12)
	elif resolved_kind == AssetCatalog.WEAPON_KIND_GREATSWORD:
		box(weapon_slot, Vector3(0.08, 0.34, 0.08), Vector3(0, -0.16, 0), Color("3c2415"))
		box(weapon_slot, Vector3(0.42, 0.09, 0.11), Vector3(0, 0.04, 0), Color("f5b73b"))
		var gblade := box(weapon_slot, Vector3(0.16, 1.38, 0.05), Vector3(0, 0.76, 0), Color("ffe082"))
		var gmat := StandardMaterial3D.new()
		gmat.albedo_color = Color("ffd54f")
		gmat.metallic = 0.85
		gmat.roughness = 0.18
		gmat.emission_enabled = true
		gmat.emission = Color("ffae00")
		gmat.emission_energy_multiplier = 1.6
		gblade.material_override = gmat
		weapon_slot.rotation_degrees = Vector3(-28, 0, -15)
	elif resolved_kind == AssetCatalog.WEAPON_KIND_SPEAR:
		var shaft := CylinderMesh.new()
		shaft.top_radius = 0.032
		shaft.bottom_radius = 0.036
		shaft.height = 2.05
		mesh(weapon_slot, shaft, Vector3(0, 0.55, 0), Color("5c3a21"))
		var tassel := CylinderMesh.new()
		tassel.top_radius = 0.09
		tassel.bottom_radius = 0.04
		tassel.height = 0.22
		mesh(weapon_slot, tassel, Vector3(0, 1.46, 0), Color("dc2626"))
		var tip := CylinderMesh.new()
		tip.top_radius = 0.005
		tip.bottom_radius = 0.075
		tip.height = 0.42
		var tip_inst := mesh(weapon_slot, tip, Vector3(0, 1.76, 0), Color("e2e8f0"))
		var tmat := StandardMaterial3D.new()
		tmat.albedo_color = Color("f1f5f9")
		tmat.metallic = 0.88
		tmat.roughness = 0.16
		tip_inst.material_override = tmat
		weapon_slot.rotation_degrees = Vector3(-18, 0, -10)
	elif resolved_kind == AssetCatalog.WEAPON_KIND_STAFF:
		var pole := CylinderMesh.new()
		pole.top_radius = 0.036
		pole.bottom_radius = 0.040
		pole.height = 1.80
		mesh(weapon_slot, pole, Vector3(0, 0.48, 0), Color("334155"))
		var orb := SphereMesh.new()
		orb.radius = 0.16
		orb.height = 0.32
		var orb_inst := mesh(weapon_slot, orb, Vector3(0, 1.48, 0), Color("7dd3fc"))
		var omat := StandardMaterial3D.new()
		omat.albedo_color = Color("bae6fd")
		omat.emission_enabled = true
		omat.emission = Color("38bdf8")
		omat.emission_energy_multiplier = 2.4
		orb_inst.material_override = omat
		weapon_slot.rotation_degrees = Vector3(-14, 0, -8)

static func rebuild_mount_mesh(mount_slot: Node3D, mount_id: int):
	for ch in mount_slot.get_children():
		ch.queue_free()
	if mount_id <= 0:
		return
	box(mount_slot, Vector3(0.68, 0.56, 1.55), Vector3(0, 0.82, 0), Color("7c4a2d"))
	box(mount_slot, Vector3(0.72, 0.12, 0.62), Vector3(0, 1.12, 0.04), Color("d49b35"))
	box(mount_slot, Vector3(0.34, 0.62, 0.36), Vector3(0, 1.24, -0.68), Color("6b3e24"))
	box(mount_slot, Vector3(0.32, 0.30, 0.56), Vector3(0, 1.48, -0.92), Color("5d331d"))
	box(mount_slot, Vector3(0.14, 0.45, 0.18), Vector3(0, 0.78, 0.86), Color("2b1910"))
	for lx in [-0.22, 0.22]:
		for lz in [-0.55, 0.55]:
			box(mount_slot, Vector3(0.14, 0.64, 0.14), Vector3(lx, 0.32, lz), Color("4f2d19"))

static func _terrain_vertex_color(x: float, z: float, h: float) -> Color:
	var dist := Vector2(x, z).length()
	if dist <= 12.2:
		if dist >= 11.2:
			return Color("9e9a87")
		var checker := (int(floor(x * 0.5)) + int(floor(z * 0.5))) & 1
		return Color("b8b39c") if checker == 0 else Color("a9a48d")
	if absf(x) <= 0.85:
		return Color("d6a44b")
	if absf(z) <= 1.35:
		return Color("9e9578")
	if h > 0.75:
		return Color("527d5f")
	if h < -0.45:
		return Color("3e6c5a")
	return Color("5e8f66").lerp(Color("78a16b"), clampf((h + 0.5) * 0.5, 0.0, 1.0))

static func _build_terrain_mesh(root: Node3D):
	var st := SurfaceTool.new()
	st.begin(Mesh.PRIMITIVE_TRIANGLES)
	var steps := int((TERRAIN_HALF_M * 2.0) / TERRAIN_STEP_M)
	for ix in steps:
		var x0 := -TERRAIN_HALF_M + float(ix) * TERRAIN_STEP_M
		var x1 := x0 + TERRAIN_STEP_M
		for iz in steps:
			var z0 := -TERRAIN_HALF_M + float(iz) * TERRAIN_STEP_M
			var z1 := z0 + TERRAIN_STEP_M
			var h00 := terrain_height(x0, z0)
			var h10 := terrain_height(x1, z0)
			var h01 := terrain_height(x0, z1)
			var h11 := terrain_height(x1, z1)
			var v00 := Vector3(x0, h00, z0)
			var v10 := Vector3(x1, h10, z0)
			var v01 := Vector3(x0, h01, z1)
			var v11 := Vector3(x1, h11, z1)
			var c00 := _terrain_vertex_color(x0, z0, h00)
			var c10 := _terrain_vertex_color(x1, z0, h10)
			var c01 := _terrain_vertex_color(x0, z1, h01)
			var c11 := _terrain_vertex_color(x1, z1, h11)
			st.set_color(c00); st.add_vertex(v00)
			st.set_color(c10); st.add_vertex(v10)
			st.set_color(c11); st.add_vertex(v11)
			st.set_color(c00); st.add_vertex(v00)
			st.set_color(c11); st.add_vertex(v11)
			st.set_color(c01); st.add_vertex(v01)
	st.generate_normals()
	var inst := MeshInstance3D.new()
	inst.mesh = st.commit()
	var mat := StandardMaterial3D.new()
	mat.vertex_color_use_as_albedo = true
	mat.roughness = 0.92
	mat.metallic_specular = 0.08
	inst.material_override = mat
	root.add_child(inst)

static func _build_safe_zone_barrier(root: Node3D, safe_barrier_mats: Array[StandardMaterial3D]):
	var wall_mat := StandardMaterial3D.new()
	wall_mat.albedo_color = Color(0.28, 0.85, 0.95, 0.16)
	wall_mat.emission_enabled = true
	wall_mat.emission = Color(0.22, 0.78, 0.92)
	wall_mat.emission_energy_multiplier = 1.15
	wall_mat.transparency = BaseMaterial3D.TRANSPARENCY_ALPHA
	wall_mat.cull_mode = BaseMaterial3D.CULL_DISABLED
	wall_mat.shading_mode = BaseMaterial3D.SHADING_MODE_UNSHADED
	safe_barrier_mats.append(wall_mat)

	var rim_mat := StandardMaterial3D.new()
	rim_mat.albedo_color = Color(0.98, 0.86, 0.42, 0.78)
	rim_mat.emission_enabled = true
	rim_mat.emission = Color(0.95, 0.78, 0.30)
	rim_mat.emission_energy_multiplier = 1.8
	rim_mat.transparency = BaseMaterial3D.TRANSPARENCY_ALPHA
	rim_mat.cull_mode = BaseMaterial3D.CULL_DISABLED
	rim_mat.shading_mode = BaseMaterial3D.SHADING_MODE_UNSHADED

	var segs := int((SAFE_ZONE_HALF_M * 2.0) / TERRAIN_STEP_M)
	var wall_h := 5.2
	var st_wall := SurfaceTool.new()
	st_wall.begin(Mesh.PRIMITIVE_TRIANGLES)
	var st_rim := SurfaceTool.new()
	st_rim.begin(Mesh.PRIMITIVE_TRIANGLES)

	var sides := [
		[Vector2(-SAFE_ZONE_HALF_M, -SAFE_ZONE_HALF_M), Vector2(1.0, 0.0)],
		[Vector2(-SAFE_ZONE_HALF_M, SAFE_ZONE_HALF_M), Vector2(1.0, 0.0)],
		[Vector2(-SAFE_ZONE_HALF_M, -SAFE_ZONE_HALF_M), Vector2(0.0, 1.0)],
		[Vector2(SAFE_ZONE_HALF_M, -SAFE_ZONE_HALF_M), Vector2(0.0, 1.0)],
	]
	for sd in sides:
		var start_p: Vector2 = sd[0]
		var dir_p: Vector2 = sd[1]
		for i in segs:
			var p0 := start_p + dir_p * (float(i) * TERRAIN_STEP_M)
			var p1 := start_p + dir_p * (float(i + 1) * TERRAIN_STEP_M)
			var h0 := terrain_height(p0.x, p0.y)
			var h1 := terrain_height(p1.x, p1.y)
			var b0 := Vector3(p0.x, h0 - 0.4, p0.y)
			var b1 := Vector3(p1.x, h1 - 0.4, p1.y)
			var t0 := Vector3(p0.x, h0 + wall_h, p0.y)
			var t1 := Vector3(p1.x, h1 + wall_h, p1.y)
			st_wall.add_vertex(b0); st_wall.add_vertex(b1); st_wall.add_vertex(t1)
			st_wall.add_vertex(b0); st_wall.add_vertex(t1); st_wall.add_vertex(t0)
			var r0 := Vector3(p0.x, h0 + wall_h - 0.28, p0.y)
			var r1 := Vector3(p1.x, h1 + wall_h - 0.28, p1.y)
			st_rim.add_vertex(r0); st_rim.add_vertex(r1); st_rim.add_vertex(t1)
			st_rim.add_vertex(r0); st_rim.add_vertex(t1); st_rim.add_vertex(t0)
			var g0 := Vector3(p0.x, h0 + 0.05, p0.y)
			var g1 := Vector3(p1.x, h1 + 0.05, p1.y)
			var g2 := Vector3(p0.x, h0 + 0.27, p0.y)
			var g3 := Vector3(p1.x, h1 + 0.27, p1.y)
			st_rim.add_vertex(g0); st_rim.add_vertex(g1); st_rim.add_vertex(g3)
			st_rim.add_vertex(g0); st_rim.add_vertex(g3); st_rim.add_vertex(g2)

	var wall_inst := MeshInstance3D.new()
	wall_inst.mesh = st_wall.commit()
	wall_inst.material_override = wall_mat
	root.add_child(wall_inst)

	var rim_inst := MeshInstance3D.new()
	rim_inst.mesh = st_rim.commit()
	rim_inst.material_override = rim_mat
	root.add_child(rim_inst)

	for cx in [-SAFE_ZONE_HALF_M, SAFE_ZONE_HALF_M]:
		for cz in [-SAFE_ZONE_HALF_M, SAFE_ZONE_HALF_M]:
			var cy := terrain_height(cx, cz)
			box(root, Vector3(0.7, 5.8, 0.7), Vector3(cx, cy + 2.9, cz), Color("36505c"))
			var crystal := SphereMesh.new()
			crystal.radius = 0.42
			crystal.height = 0.9
			var c_inst := mesh(root, crystal, Vector3(cx, cy + 6.2, cz), Color("67e8f9"))
			var cmat := StandardMaterial3D.new()
			cmat.albedo_color = Color("a5f3fc")
			cmat.emission_enabled = true
			cmat.emission = Color("38bdf8")
			cmat.emission_energy_multiplier = 2.4
			c_inst.material_override = cmat

static func build_world(root: Node3D, safe_barrier_mats: Array[StandardMaterial3D]):
	var env := Environment.new()
	env.background_mode = Environment.BG_COLOR
	env.background_color = Color("b9d6db")
	env.ambient_light_source = Environment.AMBIENT_SOURCE_COLOR
	env.ambient_light_color = Color("e6f2ff")
	env.ambient_light_energy = 0.42
	env.fog_enabled = true
	env.fog_light_color = Color("b9d6db")
	env.fog_density = 0.0045
	var world := WorldEnvironment.new()
	world.environment = env
	root.add_child(world)
	var sun := DirectionalLight3D.new()
	sun.rotation_degrees = Vector3(-46, -32, 0)
	sun.shadow_enabled = true
	sun.light_color = Color("ffebce")
	sun.light_energy = 0.85
	root.add_child(sun)
	box(root, Vector3(1024, 0.2, 1024), Vector3(0, -2.4, 0), Color("4f7865"))
	_build_terrain_mesh(root)
	_build_safe_zone_barrier(root, safe_barrier_mats)
	ring(root, PLAZA_RADIUS_M, Color("f0d18a"))
	for x in [-1, 1]:
		for z in [-1, 1]:
			var gx := float(x) * 7.0
			var gz := float(z) * 7.0
			var gh := terrain_height(gx, gz)
			var at := Vector3(gx, gh, gz)
			for side in [-1, 1]:
				box(root, Vector3(0.24, 3.0, 0.24), at + Vector3(side * 1.6, 1.5, 0), Color("954130"))
				box(root, Vector3(0.44, 0.42, 0.44), at + Vector3(side * 1.6, 0.21, 0), Color("535e5b"))
			box(root, Vector3(4.0, 0.32, 0.28), at + Vector3.UP * 2.85, Color("ad4832"))
			box(root, Vector3(4.6, 0.18, 0.85), at + Vector3.UP * 3.1, Color("29424a"))
			box(root, Vector3(1.2, 0.56, 0.35), at + Vector3.UP * 2.65, Color("cf9947"))
	for a_idx in 4:
		var ang := float(a_idx) * (PI * 0.5) + PI * 0.25
		var lx := cos(ang) * 11.4
		var lz := sin(ang) * 11.4
		var lpos := Vector3(lx, terrain_height(lx, lz), lz)
		box(root, Vector3(0.18, 2.5, 0.18), lpos + Vector3.UP * 1.25, Color("3c3d3f"))
		var orb := SphereMesh.new()
		orb.radius = 0.22
		orb.height = 0.44
		var lantern := mesh(root, orb, lpos + Vector3.UP * 2.62, Color("ffdd88"))
		var lmat := StandardMaterial3D.new()
		lmat.albedo_color = Color("ffe699")
		lmat.emission_enabled = true
		lmat.emission = Color("ffbb44")
		lmat.emission_energy_multiplier = 2.0
		lantern.material_override = lmat
	var rng := RandomNumberGenerator.new()
	rng.seed = 186
	for i in 96:
		var a := rng.randf_range(0, TAU)
		var r := rng.randf_range(15.0, 60.0)
		var px := cos(a) * r
		var pz := sin(a) * r
		if absf(px) < 2.2 or absf(pz) < 2.2:
			continue
		var py := terrain_height(px, pz)
		var pos := Vector3(px, py, pz)
		box(root, Vector3(0.32, 2.0, 0.32), pos + Vector3.UP, Color("634940"))
		for j in 2:
			var crown := CylinderMesh.new()
			crown.top_radius = 0.05
			crown.bottom_radius = 1.5 - j * 0.4
			crown.radial_segments = 7
			crown.height = 2.6
			mesh(root, crown, pos + Vector3.UP * (2.5 + j * 1.2), Color("295949") if j == 0 else Color("38745b"))
