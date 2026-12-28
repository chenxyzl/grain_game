# 国风武侠客户端 3D 美术资产目录（Plan B：VRoid/VRM + Mixamo + 东方武器/坐骑）

本目录按 [asset_catalog.gd](../asset_catalog.gd) 与 [entity_rig.gd](../entity_rig.gd) 约定自动发现并加载外部模型与动作库；**未放入外部资产时客户端自动使用按原型分型的国风程序化兜底模型与程序化动作**，确保仓库开箱可运行且不破坏 `--smoke` / `--peers` 无头回归。

完整制作、重定向与导入教程请见 [docs/client-wuxia-assets.md](../../docs/client-wuxia-assets.md)。

## 快速放入清单

| 目录 | 约定文件名（按优先级自动探测） | 用途与来源建议 |
|---|---|---|
| `characters/` | `hero_dawn.vrm` / `.glb` / `.tscn` | 守望联盟玩家（VRoid Studio 自捏青衫/蓝白侠客） |
| `characters/` | `hero_ember.vrm` / `.glb` / `.tscn` | 灰烬部落玩家（VRoid Studio 自捏赤袍/玄黑侠客） |
| `characters/` | `npc_raider.vrm` / `.glb` / `.tscn` | 边境巡逻兵 / 斥候（人形敌怪） |
| `characters/` | `npc_wolf.glb` / `.tscn` | 荒原野狼 `WildWolf`（Quaternius CC0 动画狼） |
| `characters/` | `boss_colossus.vrm` / `.glb` / `.tscn` | 荒原巨像与团本 Boss |
| `animations/` | `wuxia_humanoid.res`（或 `.tres`） | 经 `SkeletonProfileHumanoid` 重定向后的共享 Mixamo 战斗/移动 `AnimationLibrary` |
| `weapons/` | `jian_iron.glb` / `jian_frontier.glb` / `spear_zhenyue.glb` / `staff_hanshuang.glb` | 铁剑、边境大剑、镇岳长枪、极寒法杖（自动挂右手 `BoneAttachment3D`） |
| `mounts/` | `horse_frontier.glb` / `.tscn` | 边境战马（Quaternius CC0 动画马，自动匹配 `idle`/`gallop`） |
