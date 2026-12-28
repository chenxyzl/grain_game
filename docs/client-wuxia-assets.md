# 国风武侠 3D 客户端美术与动作接入指南（方案 B：VRoid/VRM + Mixamo）

本文档说明如何为 `grain_game` 的 Godot 4.8 客户端接入**免费可商用的国风武侠古风 3D 模型、骨骼动作、东方武器与坐骑**。客户端已内置 [asset_catalog.gd](../client/asset_catalog.gd) 与 [entity_rig.gd](../client/entity_rig.gd)，采用**约定目录自动探测 + 无资源优雅兜底**机制：按本文约定放入文件后，无需修改 GDScript 即可自动切换为真实骨骼模型、VRM 衣袂发丝物理（`VRMC_springBone`）、`AnimationTree` 动作状态机、`BoneAttachment3D` 易武挂点与真正的骨骼定格顿帧（`HitstopMs`）。

---

## 一、架构与自动加载机制

- **单一资产注册表**：[client/asset_catalog.gd](../client/asset_catalog.gd) 集中维护角色原型（玩家阵营 / 人形巡逻兵 / 野狼 / 巨型 Boss）、心法→武器映射（[心法.xlsx](../table/心法.xlsx)）、技能→剪辑映射（[技能.xlsx](../table/技能.xlsx)）、`SkeletonProfileHumanoid` 骨骼名候选集、剪辑别名表与资源缓存。
- **实体骨骼控制器**：[client/entity_rig.gd](../client/entity_rig.gd) 在每个实体创建时：
  1. 探测 `res://assets/characters/` 是否存在对应 `.tscn` → `.vrm` → `.glb`；
  2. 自动查找 `Skeleton3D` 与 `AnimationPlayer`，并将共享动画库 `res://assets/animations/wuxia_humanoid.res` 注入为 `"wuxia"` 库；
  3. 自动构建运行期 `AnimationTree`（`AnimationNodeBlendTree`：`loco`/`ride` 一维速度混合空间 + `cast`/`knockdown`/`death` 状态切换器 + `oneshot` 动作叠加 + `timescale` 顿帧定格）；
  4. 自动在 `RightHand` 与 `UpperChest`/`Spine` 上创建 `BoneAttachment3D` 挂载武器，在 `MountSlot` 实例化战马并同步驱动战马 `idle`/`gallop` 动画；
  5. 若对应文件不存在（或运行无头 `--smoke`/`--peers` 测试），自动回退至按原型分型的国风程序化模型（侠客/野狼/巨像 + 剑/大剑/红缨枪/冰晶杖）与程序化动作。
- **F3 调试验证**：游戏中按 `F3` 可看到 `Rig: VRM/GLB Skeleton`（已加载真模型）或 `Rig: Wuxia Procedural Fallback`（兜底模式）。

---

## 二、第一步：安装 Godot 4 VRM 插件（支持 VRoid 人物与衣袂物理）

1. 在 Windows Godot 4.8 编辑器中打开 [client/project.godot](../client/project.godot)。
2. 打开顶部 **AssetLib（资产库）**，搜索 **`VRM`**（作者 **V-Sekai / godot-vrm**，MIT 开源），下载安装到 `client/addons/vrm/`。
3. 进入 `Project -> Project Settings -> Plugins`，启用 **VRM** 插件。
4. 启用后，Godot 4 即可直接识别 `.vrm` 文件，自动保留 **MToon 国风/二次元描边材质** 与 **`VRMC_springBone` 长发/长袖/衣摆动态物理**。

---

## 三、第二步：用 VRoid Studio 免费制作国风武侠角色（`.vrm`）

1. 下载免费的 **VRoid Studio**（Steam 或官网），创作两套阵营主角与一套敌对巡逻兵（自创模型可免费商用）：
   - **`hero_dawn.vrm`（守望联盟）**：青白/玄蓝侠客长衫、束发/高马尾，导出为 VRM 1.0（或 0.x）。
   - **`hero_ember.vrm`（灰烬部落）**：赤黑/暗红江湖劲装、飘带，导出为 VRM。
   - **`npc_raider.vrm`（边境巡逻兵）**：玄甲/匪徒外观，导出为 VRM（也可用 Mixamo 自带写实铠甲角色导出 `.glb`/`.fbx`）。
2. 将文件放入 `client/assets/characters/`。
3. 在 Godot 编辑器 FileSystem 中双击每个 `.vrm` 进入高级导入设置：
   - 选中内部 `Skeleton3D` 节点；
   - 在 `Retarget -> Bone Map` 创建/复用同一个 `BoneMap`，将 `Profile` 设为 **`SkeletonProfileHumanoid`**（VRM 标准骨骼会自动完成映射）；
   - 点击 **Reimport**。
4. **朝向校准**：Godot 前向为 `-Z`。如果某模型导入后面朝 `+Z`（背对镜头移动），在 [client/asset_catalog.gd](../client/asset_catalog.gd) 的 `CHARACTER_MODEL_YAW_DEG` 中将对应项改为 `180.0` 即可，无需在 3D 软件重导。

---

## 四、第三步：从 Mixamo 下载武侠战斗动捕并打包 `wuxia_humanoid.res`

Mixamo（需免费 Adobe 账号，商业游戏免费使用）提供完整的高精度动捕动作。下载时统一选择：**Format = `FBX Binary (.fbx)`**、**Skin = `Without Skin`**、**Frames per Second = `30`**，移动/翻滚类动作务必勾选 **`In Place`**（避免根骨骼漂移与服务端权威位置冲突）。

### 推荐下载清单（18 个核心动作，对齐 S04/M01 战斗协议）

| 规范剪辑名（`AssetCatalog`） | Mixamo 推荐搜索词 | 对应玩法场景 | 是否勾选 In Place |
|---|---|---|---|
| `idle` | `Sword And Shield Idle` / `Great Sword Idle` | 持剑待机 | 是 |
| `run` | `Sword And Shield Run` / `Fast Run` | 轻功奔跑 | **必须勾选** |
| `slash` | `Sword And Shield Slash` | `[1]` 斩击 / 九剑斩 / 霜刃 | 是 |
| `heavy_slash` | `Great Sword Slash` | 烈焰冲锋 / 重斩 | 是 |
| `thrust` | `Spear Thrust` / `Stable Sword Outward Slash` | 破军刺 / 惊鸿击落 | 是 |
| `cast_loop` | `Standing 1H Magic Attack 01`（循环段）或 `Magic Channel` | 炎爆火球 400ms 吟唱 | 是 |
| `cast_release` | `Standing 2H Magic Area Attack` / `Fireball` | 炎爆释放 / 极寒新星 | 是 |
| `warcry` | `Taunt` / `Standing Taunt Battlecry` | `[2]` 战吼 / 镇岳吼 | 是 |
| `parry` | `Sword And Shield Block Idle` | `[E]` 卸势弹反架势 | 是 |
| `parry_clang` | `Sword And Shield Block` / `Sword And Shield Impact` | 弹反命中「叮!」反震 | 是 |
| `dodge` | `Sprinting Forward Roll` / `Standing Dodge Backward` | `[Shift]` 闪避无敌帧 | **必须勾选** |
| `ki_pulse` | `Sheathing Sword` / `Power Up` | `[C]` 仁王残心 / 自愈调息 | 是 |
| `hit_react` | `Sword And Shield Impact` / `Hit Reaction` | 受击硬直 | 是 |
| `knockdown` | `Knocked Down` / `Falling Flat Impact` | 击飞 / 击落 / 倒地 | 是 |
| `tech_roll` | `Kip Up` / `Stand Up` | `[V]` 倒地受身鲤鱼打挺 | 是 |
| `death` | `Sword And Shield Death` | 阵亡倒地 | 是 |
| `switch_weapon` | `Draw A Great Sword` / `Sword Equip` | `[X]` 战中易武拔剑 | 是 |
| `ride_idle` / `ride_gallop` | `Sitting Idle` | `[G]` 骑乘边境战马 | 是 |

### 在 Godot 4 中打包共享动画库（一次配置，全员复用）

1. 将下载的 Mixamo `.fbx` 放进临时导入目录（或用 Blender 合并为一个多动作 `.glb`）。
2. 在 Godot 导入设置中将 **Import As** 设为 **`AnimationLibrary`**，选中 `Skeleton3D` 绑定同一个 **`SkeletonProfileHumanoid`** `BoneMap` 并点击 **Reimport**。
3. 在 `AnimationPlayer` 面板中点击 `Animation -> Manage Animations`，新建库并汇总上述剪辑（剪辑名使用上表左列规范名，或保留 Mixamo 原名由 `AssetCatalog.CLIP_ALIASES` 自动模糊匹配），保存为：
   - **`client/assets/animations/wuxia_humanoid.res`**
4. 保存后重启客户端，`EntityRig` 会自动将该库注入所有玩家与人形 NPC，零代码切换为动捕动作。

---

## 五、第四步：东方武器、战马与野狼/Boss（100% CC0 免费补齐）

| 约定路径 | 推荐免费 CC0 来源 | 自动接入说明 |
|---|---|---|
| `client/assets/weapons/jian_iron.glb` | Godot AssetLib `Chinese Sword Pack` / Poly Pizza（搜 `sword` / `katana` CC0） | 对应铁剑 /《无名剑法》，自动挂至 `RightHand` `BoneAttachment3D` |
| `client/assets/weapons/jian_frontier.glb` | Poly Pizza / Quaternius `Medieval Weapons`（CC0 大剑） | 对应边境大剑 /《九剑心经》 |
| `client/assets/weapons/spear_zhenyue.glb` | Poly Pizza / Quaternius（CC0 长枪） | 对应《镇岳枪诀》 |
| `client/assets/weapons/staff_hanshuang.glb` | Poly Pizza / KayKit（CC0 法杖） | 对应《极寒玄诀》 |
| `client/assets/mounts/horse_frontier.glb` | Quaternius `Ultimate Animated Animals` / Poly Pizza `Horse`（CC0 自带动画） | 自动识别马匹 `idle`/`gallop` 剪辑并随移动速度切换 |
| `client/assets/characters/npc_wolf.glb` | Quaternius `Ultimate Animated Animals` `Wolf`（CC0 自带动画） | 自动匹配 [怪物.xlsx](../table/怪物.xlsx) 中 ID `5,6,11,12` 的 `WildWolf` |
| `client/assets/characters/boss_colossus.glb` | Quaternius `Ultimate Monsters` / Sketchfab CC0（巨像/骸骨领主） | 自动匹配 ID `>= 100` 的 `WastelandColossus` 与团本 Boss |

> **握柄微调提示**：如果外部武器 `.glb` 轴向与手掌略偏，只需在 Godot 中右键该 `.glb` → `New Inherited Scene`，微调子 Mesh 的 `position`/`rotation` 后保存为同名 `.tscn`（如 `client/assets/weapons/jian_iron.tscn`），`AssetCatalog` 会**优先加载 `.tscn`** 覆盖 `.glb`。

---

## 六、Windows 宿主机 Godot 4.8 验收命令

在 Windows PowerShell 中执行（WSL 发行版名称按实际替换）：

```powershell
# 1. 全量 21 份 GDScript 静态语法与类型校验
& 'D:\apps\Godot\godot_console.exe' --headless --path '\\wsl.localhost\Ubuntu\home\shifang\wpace\gopoj\grain_game\client' --check-only --quit

# 2. 协议与 BitPack v1 11 组往返断言
& 'D:\apps\Godot\godot_console.exe' --headless --path '\\wsl.localhost\Ubuntu\home\shifang\wpace\gopoj\grain_game\client' --script res://wire_test.gd

# 3. 启动正式客户端联机目检（按 F3 核对 Rig 模式与按 X/E/Shift/C/G 测试动作与武器挂点）
& 'D:\apps\Godot\godot.exe' --path '\\wsl.localhost\Ubuntu\home\shifang\wpace\gopoj\grain_game\client'
```
