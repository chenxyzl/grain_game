# P6 核心玩法演进设计：门派双武器心法与奇穴、5/10/20 人机制团本、打造词条与帮会阵营战（M01–M04）

本设计建立在已完成并验收的 **P0–P5** 架构之上（全业务 0 锁 Actor 边界、`gsgen` 增量持久化、三层 Excel 配表热更、六大原子状态层、无 GCD 动作打铁、动态 `SkillModifier`/`SkillOverride`、`ROUTE_AVATAR` 高频直连与 `SyncScope` 三级推送）。所有系统严格延续以下已定案红线：
- **去奶妈化原则**：仅设 **T（防御/控场/堵门/援护/护盾）** 与 **D（输出/破定/爆发/净化）** 两大职业与心法定位；副本通关依赖机制交互、动作打铁与团队协作（回血仅限个人自愈、有限消耗品、脱战回血及显式 `isSceneMechanism == true` 的副本场景机关）。
- **零业务锁与数据独占**：`PlayerActor` 单角色养成模块一律采用 `iface.BasePlayerModule[M]` 独占对应 `gsgen` 子模型，对外仅暴露不可变快照；副本与战场由无锁 `World` 侧 Actor 驱动。
- **配置驱动、零历史包袱、零魔法值**：核心玩法数据统一由 Excel 配表驱动并接入 `make table` 启动/热更期 Fail-Fast 强校验。

---

## 1. M01：门派归属、双武器/同武器多心法实时切武、剑三式奇穴与门派日常

### 1.1 核心玩法定位与参考标杆
融合《燕云十六声》**双武器实时切武 & 同武器多门派不同武学心法**（如剑类并存《无名剑法》与《九剑心经》）与《剑网三》**门派归属、门派日常及多重互斥奇穴**的深度构筑体验：

| 维度 | 生产级设计规则 |
|---|---|
| **主门派归属（Sect）** | 角色加入一个**主门派**，决定门派归属、门派声望、主门派专属心法解锁与**每日门派日常任务**（接入 `I02 IDailyResettable` 逻辑日自动刷新）。支持脱战转投其他门派（保留已习得副心法，重置当前门派日常）。 |
| **同武器多心法（Martial Art）** | 心法归属特定门派并绑定**武器类型**（剑/长枪/重刃/重盾/双刀/法器等）与**定位（仅限 `T` 或 `D`，禁止 `H` 奶妈）**。**不同门派可共用同一武器类型但拥有截然不同的心法技能组与奇穴树**（例如同为「剑」武器：天策/剑庐《无名剑法》主打灵动破招与易武追击，玄剑阁《九剑心经》主打剑气叠层与流血爆发）。 |
| **双武器实时切武（Dual-Weapon Loadout）** | 角色装备 **槽位 0（主武器心法，需为当前主门派心法）** 与 **槽位 1（副武器心法，可拜访其他门派掌门偷师/修习并自由装配任意已解锁心法）**。战斗中通过高频 `ROUTE_AVATAR` 指令 **`SwitchWeapon`**（1.5s 切武冷却）瞬间切换当前激活槽位：零跨 `Game` 绕路，原子卸载旧槽位心法被动与奇穴效果、挂载新槽位心法被动与奇穴效果、触发新心法的**易武连招技（`switchSkillId`）**、同步 3D 武器外观与 `CombatEventPush`，并异步通知 `PlayerActor` 持久化当前槽位。 |
| **剑三式奇穴系统（Acupoints）** | 每个心法拥有 **6 重奇穴（Tier 1..6）**，每重提供 **2~3 选 1 互斥奇穴**。每个奇穴 100% 复用 P5 `table/战斗效果.xlsx` 中的 `eff_acupoint_*`（`durationType="infinite"`），通过 `SkillModifier`（改冷却/射程/伤害/附加效果/覆盖投送形态）、`SkillOverride`（技能变招）、`AttrModifiers`、`Triggers` 与 `AuraID` 实现流派质变，**零业务硬编码**。支持保存多套奇穴预设方案；**战斗中禁止切换奇穴**（脱战可自由切换）。 |
| **门派日常（Sect Daily）** | 每个门派配置专属日常任务（如练武切磋、野外除魔、门派巡防），通过 `PlayerActor` 内部无锁 `EventBus`（`EventMonsterKilled` / 切武与打铁事件）自动推进进度，领奖走 `I03` 原子发奖管线发放门派声望、金币与修为道具。 |

### 1.2 初始示范门派与心法矩阵（零奶妈，覆盖同武器多心法）

| 门派 ID | 门派名称 | 掌门 NPC | 专属心法 ID | 心法名称 | 武器类型 | 定位 | 易武技 ID | 特色定位 |
|---|---|---|---|---|---|---|---|---|
| `sect_wuming` | 无名剑庐 | 无名剑主 | `ma_wuming_sword` | 无名剑法 | `sword`（剑） | `D` | `1`（斩击/剑影） | 灵动剑法、卸势打铁削韧与快节奏破招 |
| `sect_jiujian` | 玄剑阁 | 独孤掌门 | `ma_jiujian_sword` | 九剑心经 | `sword`（剑） | `D` | `1010101`（烈焰剑冲） | **同为剑武器但截然不同心法**：剑气/灼烧叠层与爆发处决 |
| `sect_zhenyue` | 镇岳枪府 | 镇岳大将军 | `ma_zhenyue_spear` | 镇岳枪诀 | `spear`（长枪） | `T` | `1030101`（惊鸿击落） | 霸体堵门、圣光守护光环、空战击落与援护转伤 |
| `sect_hanshuang` | 寒霜书院 | 霜华院主 | `ma_hanshuang_blade` | 极寒玄诀 | `staff`（冰剑/法器） | `D` | `1020102`（极寒新星） | 范围冰冻减速、与火系触发仁王混沌与领域联携 |

> 玩家示例构筑：主门派选择 **无名剑庐**（主心法《无名剑法》），拜访 **玄剑阁掌门** 偷师并装配副心法《九剑心经》（双剑切武，两套完全不同的剑法与奇穴），或拜访 **镇岳枪府掌门** 装配副心法《镇岳枪诀》（剑枪双修，战中切枪开守护光环/击落破招，再切剑打爆发）！

### 1.3 配表、持久化、协议与 Actor 边界

1. **三张新增 Excel 配表**（`make table` + Fail-Fast 校验）：
   - `table/门派.xlsx`（`sect_table.go`）：`id`、`name`、`masterNpcName`、`defaultMartialId`、`dailyQuestId`、`dailyTitle`、`dailyTargetCount`、`dailyRewardGold`、`dailyRewardRep`。
   - `table/心法.xlsx`（`martial_table.go`）：`id`、`name`、`sectId`、`weaponType`、`weaponModel`、`role`（**静态守卫：仅允许 `"T"` 或 `"D"`，拒绝任何奶妈定位**）、`skillIds`、`passiveEffectIds`、`switchSkillId`、`switchCooldownMs`。
   - `table/奇穴.xlsx`（`acupoint_table.go`）：`id`、`martialId`、`tier`（`1..6`）、`slotIndex`（`1..3`）、`name`、`effectId`（**外键强检：必存在 `战斗效果.xlsx`、必以 `eff_acupoint_` 开头且 `durationType == "infinite"`**）。
   - 同步在 `table/战斗效果.xlsx` 补充各心法示范奇穴效果（`eff_acupoint_*`）。
2. **`Character` 新增 `CharSect` 嵌套子模型**（`apps/game/internal/player_model/character.model.go` + `make model`）：
   - `sectId string`、`reputation int64`、`primaryMartialId string`、`secondaryMartialId string`、`activeSlot uint32`（`0`=主/`1`=副）；
   - `unlockedMartials *gsmodel.DMap[string, bool]`；
   - `acupoints *gsmodel.DMap[string, *CharMartialAcupoints]`（每个心法独立的 `tier -> acupointId` 映射）；
   - `presets *gsmodel.DMap[string, *CharAcupointPreset]`（可保存多套奇穴方案）；
   - `dailyQuestId string`、`dailyProgress int32`、`dailyClaimed bool`、`dailyResetDay int32`。
3. **`PlayerActor` 新增第 12 模块 `iface.ISect` + `impl/sect/`**：
   - 嵌入 `iface.BasePlayerModule[model.CharSect]`（自动绑定第 9 个子模型），实现 `IDailyResettable`；
   - 严守数据独占红线：对外仅返回不可变 `SectProfileSnapshot`；订阅 `EventMonsterKilled` 自动推进门派日常进度。
4. **Protobuf 契约（`proto/file/ret/sect.proto`，`SectService` 号段 `11700..11799`）**：
   - 低频 `ROUTE_PLAYER`：`11700 GetSectProfile`、`11701 JoinSect`、`11702 LearnMartialFromMaster`、`11703 EquipMartials`、`11704 SetAcupoint`、`11705 SaveAcupointPreset`、`11706 ApplyAcupointPreset`、`11707 ClaimSectDaily`；
   - 高频 `ROUTE_AVATAR`：**`11708 SwitchWeapon`**（Gate 直达同 World `AvatarActor -> CombatActor`，校验 `conn_gen` 与切武冷却，原子切换主/副心法技能、奇穴与 3D 武器外观并释放易武技，通过 `CombatPlayerEvent_WEAPON_SWITCHED` 异步回写 `PlayerActor.activeSlot`）。
   - 内部消息（`proto/file/inner/world.proto`）：`CombatSyncLoadout`（下发主/副两套心法的技能集合、奇穴/被动效果 ID、易武技、切武冷却、武器外观与当前 `active_slot`）与 `CombatSwitchWeaponReq/Reply`。

---

## 2. M02：5 人 / 10 人 / 20 人 × 普通 / 英雄 去奶妈机制团本与多阶段 Boss AI

### 2.1 三档团本规模 × 双难度规格矩阵

| 规模 | 编队要求 | 推荐 T/D 比例 | 普通难度（Normal） | 英雄难度（Heroic） |
|---|---|---|---|---|
| **5 人小队本** | 1~5 人（`Party`） | 1T + 4D | 2 阶段机制、容错高、个人自愈与场景晶泉充足 | 3 阶段机制、新增看眼 `Gaze` 与红光连打、狂暴压缩、掉史诗打造材料 |
| **10 人小团本** | 1~10 人（`Raid10`） | 2T + 8D | 3 阶段机制、含集合分摊 `Split` 与副 T 抢连线 `Tether` | 4 阶段机制、叠加常世领域残心 `ZonePurge` 与冰墙挡射线、掉高阶打造材料 |
| **20 人大团本** | 1~20 人（`Raid20`） | 2~3T + 17~18D | 全机制协同（分摊分组 + 双线抢断 + 副本内玩家无碰撞防卡位）、启用 `SyncScope` 裁剪与小队光环直连 | 终极开荒难度：多 Boss 联动仇恨、狂暴倒计时严格、首通/周常进度锁定与传奇打造图纸掉落 |

### 2.2 核心架构与无锁 Actor 设计
- **复用 `world.SceneInstance` 实例隔离** + **`World / RaidActor`（无锁）**：每个开启的副本实例独占一套 Boss 状态机与隔离的 `combat.Engine`（复用 P5 全引擎），杜绝跨副本串影/串伤害。
- **数据驱动多阶段 Boss AI（`table/副本.xlsx` + `table/Boss阶段.xlsx`）**：
  - 按血量阈值（如 `70%`、`35%`）或时间轴切换阶段，每阶段挂载独立技能循环脚本（红光 `AttackFormBurst` 蓄力、看眼 `Gaze`、点名 `Tether`、集合分摊 `Split`、铺设 `zone.corrupt` 常世圈）；
  - **显式场景机关（`isSceneMechanism == true`）**：支持在副本内刷出可交互场景机关（如每 60s 激活一次的“灵泉晶柱”有限回血或“破盾符柱”打断 Boss 护盾），严格遵守去奶妈红线；
  - **全团灭重置与周常 CD 锁定**：团灭自动重置 Boss 血量/阶段/清空仇恨/回收场景法阵，击杀后写入 `Character` 周常副本进度（接入 `I02 IWeeklyResettable` 逻辑周自动重置），防止重复刷取周常掉落；
  - 协议：`RaidService`（`11800..11899`），涵盖创建/进入/退出副本、切换规模（`5/10/20`）与难度（`Normal/Heroic`）、交互副本机关、查询周常进度与战利品分配。

---

## 3. M03：装备打造、强化精炼与随机词条（接入 `SkillModifier` 与复式账本）

- **数据扩展**：`CharItem` 扩展 `enhanceLevel`（强化等级）与 `affixEffectIds`（随机/洗练词条 `eff_affix_*`，直接复用 P5 `SkillModifier` / `AttrModifiers`）；新增 `table/打造配方.xlsx` 与 `table/词条池.xlsx`。
- **经济闭环**：打造/强化/洗练材料与货币扣减严格走 `I03` 原子消耗管线 + `E05 AssetLedger` 复式记账（`system:sink` 零和守恒审计），强化内置祝福值保底与失败不碎装规则；穿戴带词条装备时自动经 `CombatSyncLoadout` 挂载对应 `eff_affix_*` 生效。
- **协议**：`ForgeService`（`11900..11999`：`ROUTE_PLAYER` 打造、强化、洗练与配方查询）。

---

## 4. M04：帮会战与阵营据点攻防战（堵门地形、据点占领与百人团战）

- **无锁 `World / BattlefieldActor`**：基于 3 据点 + 狭窄隘口城门静态地形，完整发挥“**战斗区保留角色碰撞体作为战术堵门特色**”——T 开霸体与守护光环卡门、刺客/轻功流派借 `DefenseNoUnitCollision` 潜行穿人绕后偷点。
- **百人团战性能闭环**：实战验证 `SyncScope` 三级 Buff 裁剪、小队光环 O(N) 直连短路、AOE 默认 10 人上限与 Godot 4 三级 `GameplayCue` 渲染预算。
- **结算与协议**：`BattlefieldService`（`12000..12099`）负责报名/进场/据点状态推送/积分结算与战后帮会声望、赛季分及拍卖分红发放。

---

## 5. 分阶段实施路线与验收标准（对应 Roadmap M01–M04）

| 编号 | 精确交付范围 | 必跑验收标准 |
|---|---|---|
| **M01（已完成）** | `门派.xlsx`/`心法.xlsx`/`奇穴.xlsx` + `战斗效果.xlsx` 奇穴效果 + `CharSect`（`make model`）+ `iface.ISect`/`impl/sect/`（含 `IDailyResettable` 门派日常）+ `SectService (11700..11799)` + `ROUTE_AVATAR SwitchWeapon` 实时切武与易武技 + Godot 4 切武与门派/奇穴 UI | `make table && make model && make proto` + `go build ./apps/...` + 全仓 `-race` 与 0 业务锁审计；验证同武器双门派不同心法、战中切武热换奇穴与易武技、战斗中禁止切奇穴、去奶妈配表守卫与门派日常跨天重置 |
| **M02（已完成）** | `副本.xlsx`/`Boss阶段.xlsx` + `CharRaidProgress`（`IWeeklyResettable`）+ `RaidService (11800..11899)` + 无锁 `World / RaidActor`（5/10/20 人 × 普通/英雄、多阶段 Boss AI、打铁/看眼/连线/分摊/残心净化/护盾与显式场景机关、团灭重置）+ 客户端 `P` 键团本 HUD | `make table && make model && make proto` + 全仓 `-race` 与 0 业务锁审计；验证 3 档人数 × 2 难度缩放、全机制交互、团灭完整重置与周常防重刷 |
| **M03（已完成）** | `打造配方.xlsx`/`词条池.xlsx` + `CharItem` 强化/祝福值/词条扩展 + `ForgeService (11900..11999)` + `PlayerActor IForge` + `AssetLedger` 复式记账接入 + 装备词条 `SkillModifier` 同步至 `CombatActor` + Godot `N` 键锻造面板 | `make table && make model && make proto` + 全仓 `-race`；验证打造/强化保底/洗练账本零和平衡及穿戴词条实时改写技能 |
| **M04（已完成）** | `BattlefieldService (12000..12099)` + 无锁 `World / BattlefieldActor`（3 据点 + 2.8m 堵门隘口 + 潜行破阵 + 积分结算 + 帮会/阵营发奖与赛季分）+ 100 单位团战压测单测 + Godot `U` 键战场 HUD | `make proto` + 全仓 `-race` + 0 业务锁审计；已实测堵门碰撞体与 `NoUnitCollision` 破阵、据点占领结算及百人团战 `SyncScope` 64.7% 裁剪收益与 AOE 10 人上限 |
