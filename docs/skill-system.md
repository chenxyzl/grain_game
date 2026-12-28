# MMORPG 技能、原子效果、Buff、光环与动作打铁系统架构设计

本文记录 `grain_game` 生产级技能、战斗效果（原子状态拆解）、Buff/Debuff、光环（Aura）、动作打铁与破防博弈、动态技能改写、状态反应、仇恨与进战闭环、团战性能优化及客户端手感对齐的完整架构设计（对应 [实施清单](roadmap.md#p5-生产级技能原子效果buff-与光环体系s01-至-s04) 中的 **S01–S04**）。

---

## 1. 背景、现有基线与业界方案选型

### 1.1 现有实现诊断

当前仓库在 [apps/shared/combat/combat.go](../apps/shared/combat/combat.go) 与 [apps/shared/combat/gas.go](../apps/shared/combat/gas.go) 中已落地初版 GAS 雏形（3 阶段施法、`GameplayTag`、基础 `GameplayEffectDef`、500ms 延迟补偿与 `CombatSnapshot` 热移交），但在支撑完整动作武侠/MMO 战斗体系时存在 6 处结构性缺口：

1. **双轨残留**：`SkillDef` 仍残留 `BaseDamage / HealAmount / BuffAttackBonus` 等硬编码扁平字段，与 `Effects []GameplayEffectDef`、`ActiveBuff` 与 `ActiveEffect` 双轨并存，新增机制需改动 Go 代码；
2. **投送层与效果层未解耦**：仅支持单体目标锁定，无法通过配置自由组合圆形/扇形/矩形 AOE、穿透/可拦截弹道、地面法阵、链式弹射与光环；
3. **控制与受击状态不完整**：缺少原子化的能力禁令、行为接管、完整受击物理链（受击硬直/击飞/击落/击退/倒地受身/牵引/冲锋/抓取）、防御特权、属性分层管线与表现层解耦；
4. **缺少无奶妈动作博弈核心原语**：缺少通用精力条（`Stamina`）、定力/架势/Boss 破防条（`Poise`）、攻击形态克制与连续打铁弹反（`AttackForm + Parry`）、残心精力回收与污染阵净化、状态反应表（混沌/碎冰）及动态技能改写（`SkillModifier`）；
5. **缺少光环、进战/仇恨统一闭环与团战带宽治理**：技能结算与 [npc_ai.go](../apps/world/internal/scene/npc_ai.go) 仇恨松散割裂，缺少一等公民光环引擎、Buff 三级同步裁剪（`SyncScope`）、小队光环直连与百人同屏特效预算；
6. **配置表达力有限**：[skill_table.go](../apps/shared/table/skill_table.go) 仅有基础单行数值字段，缺乏“状态预设 + 原子组合 + 反应表 + 时间轴”的搭积木式配置体系。

### 1.2 业界标杆融合选型

| 业界标杆 | 吸收的核心思想 | 在本架构中的统一落点 |
|---|---|---|
| **Unreal Engine GAS** | Ability + GameplayEffect + GameplayTag + AttributeSet + GameplayCue 五权分立 | **主骨架**：逻辑状态、数值修饰与表现层彻底解耦，天然适配多人网络同步 |
| **Dota 2 / WoW / LoL** | 万物皆 Modifier、Aura Sticky 粘滞、同类型 DR 递减、韧性、打断封系、护盾优先级、朝向背刺、伤害援护/分摊 | **统一 Effect/Modifier 与规则引擎**：95% 机制纯数据驱动，光环进出 Diff + 500ms 粘滞 + 高优无缝顶替 |
| **剑网3 / 天涯明月刀 / 逆水寒** | 击落 + 封轻功、下马、定力条与破定、解控附带短霸体、盾墙/冰墙路障、弹道拦截/反弹、瞬移/换位/回溯 | **空战/受击原子层 + `Poise` 定力系统 + 空间算子 + `SpawnObstacle` 路障** |
| **燕云十六声 / 只狼（打铁）** | 连续节奏弹反拼刀、攻击形态危招博弈（普通/突刺/下段横扫/抓投/红光蓄力）、闪避无敌帧与极限闪避、失衡处决 | **`AttackForm` 克制矩阵 + 弹反成功重置 CD（含 RTT 校准）+ 双模式处决（`FullLock / OpenStagger`）** |
| **仁王 / 影之刃 / 红白机街机** | 受击硬直（Hitstun）、倒地受身与扫地保护、顿帧卡肉（Hitstop）、残心回精与常世祓除、双异常混沌反应、杀意强化、自定义技能链、架势切换 | **精力回收窗 + `ZonePurge` + `TagReaction` 反应表 + `EmpowerCost` + `SkillChain` + `SkillOverride`** |
| **激战2（GW2）/ 最终幻想14（FFXIV）** | 跨职业「领域 × 终结技（Combo Field × Finisher）」配合、无奶妈副本操作机制（背对躲看眼 `Gaze`、双人连线拉断与 T 抢断接管 `Tether`） | **复用 `TagReaction` 扩展 `Zone × Delivery` 领域联携 + `TargetFilter.Facing` 看眼判定 + 双端 `Tether` 连线效果** |

### 1.3 已定案的核心战斗与体验规则（全项目唯一标准）

以下 **16 项核心规则**已全部定案，策划配表、服务端引擎与 Godot 客户端必须严格对齐：

| # | 规则项 | 定案标准 | 说明与工程意义 |
|---|---|---|---|
| 1 | **职业定位（去奶妈化）** | **仅设 T（坦克/承伤控场卡位）与 D（输出/爆发破招）两大类，取消专职奶妈职业** | 副本通关依赖**关卡机制与玩家操作**（走位、打铁弹反、打断、闪避、破防、援护开盾、卡位），非站桩刷血；回复限定于脱战自然回血、有限个人药水、职业自身有限吸血/自愈与副本交互点，**禁止设计对队友持续刷血的专职治疗技** |
| 2 | **战斗节奏与输入缓冲** | **无 GCD 的即时动作 / ARPG 节奏 + 200ms 预输入缓冲（Input Buffer）** | 无公共冷却；节奏由前摇/后摇/取消窗口（`CancelWindow`）、独立 CD/充能、通用精力与自定义技能链（`SkillChain`）驱动 |
| 3 | **场景玩家碰撞体分区规则** | **野外战斗区与帮战/阵营战保留玩家碰撞体作为战术堵门特色；副本/团本实例与主城安全区域内玩家间无碰撞** | 副本/团本与安全区关闭人碰避免队友卡位与挡分摊（保留静态墙体及动态障碍碰撞）；野外/帮战支持“盾墙堵门/卡桥”阵型博弈，攻方通过击退、冲锋、绕背（`FromBehind`）、穿人（`DefenseNoUnitCollision`）或打破临时墙体（`SpawnObstacle`）破阵 |
| 4 | **减速叠加规则** | **不可叠加，取最强减速（`SlowMax`）+ 全局保底最低移速 `MinMoveSpeedCmPerSec`** | 杜绝多减速相加成 100% 伪定身；加速（Haste）仍走 `PctAdd` 叠加 |
| 5 | **百分比减伤叠加规则** | **不可叠加，取最高值（`DamageReduceMax`）** | 与 `SlowMax` 心智统一，杜绝多个减伤 Buff 叠出 100% 无敌 |
| 6 | **霸体（`DefenseUnstoppable`）与解控** | **完全免疫模式**：直接拒绝挂入硬控与强制位移；**解控技能标配 `1.5s` 短霸体** | 霸体期间受控不产生 Buff、不消耗 DR、不残留控制；解控附带短霸体保证大规模团战必有反打/撤退窗口 |
| 7 | **控制递减（DR）规则** | **同类型分组独立递减，10 秒窗口、3 档阶梯：`100% → 50% → 0%（免疫）`** | 仅对 **Boss 与 PvP 玩家**启用；**非 Boss 怪物不引入 DR**；不同类型（眩晕/定身/沉默/失能/强制位移）互不影响递减；轻受击硬直（`Hitstun`）不进入 DR |
| 8 | **护盾与睡眠惊醒交互** | **伤害被护盾完全吸收时依然惊醒** | 睡眠默认监听 `OnTakeDamage(RawDamage > 0)` 立即惊醒（事件同时携带 `RawDamage`/`ShieldAbsorbed`/`HPLoss`） |
| 9 | **AOE 目标上限** | **默认上限 `10` 人**（单技能可按需覆写） | 防止团战超大 AOE 数值崩坏与单帧计算尖峰 |
| 10 | **动作双资源与残心/杀意** | **通用精力条（`Stamina`）+ 职业专属战意/杀意（`EmpowerResource`）+ 残心回收窗** | 精力约束翻滚/格挡/受身/轻功防无限滚；攻击收招 0.8s 内可触发残心返还精力并净化地面污染阵（`ZonePurge`）；满战意/杀意触发技能强化版（`EmpowerCost`） |
| 11 | **定力/架势条与连续打铁** | **定力/破防条（`Poise`）+ `AttackForm` 形态克制 + 网游校准弹反（`250~350ms` + RTT Rewind）** | 弹反成功 0 伤 + 暴削攻方架势 + **立即重置弹反 CD** 支持连续“叮叮当当”拼刀（空挥走 300ms 后摇惩罚）；打空定力/精力进入虚弱可处决 |
| 12 | **多人副本处决防坑队友** | **双模式处决：`FullLock`（1v1/小怪锁位演出） vs `OpenStagger`（Boss 失衡倒地开放集火）** | 杜绝多人本里 1 人触发处决动画导致 Boss 无敌 2 秒坑害队友空大 |
| 13 | **状态反应、领域联携与动态改写** | **`TagReaction`（单位双异常混沌 + `Zone × Delivery` 领域终结技）+ `SkillModifier` + `SkillOverride`** | 两种属性异常触发“混沌”；弹道/爆发技穿过友方火圈/烟雾圈/冰圈自动派生火焰箭/群隐/冰刃跨职业联携；天赋/装备/架势动态改写技能无需复制 ID |
| 14 | **打击感、精细免疫与副本机制原语** | **客户端顿帧（`HitstopMs`）+ 单标签免疫（`ImmuneTags`）+ 看眼（`Gaze`）与双端连线（`Tether`）** | 重击命中客户端暂停动画 `40~90ms`；支持仅免位移/仅免减速；支持 Boss 面向石化背对躲避（`Gaze`）与连线拉断/T 穿线抢断接管（`Tether`） |
| 15 | **团战网络与渲染治理** | **小队光环直连 + Buff 三级 `SyncScope` 裁剪 + 百人同屏 `GameplayCue` 分级渲染预算** | 省 80%+ 战斗带宽并消除无谓空间扫描；同屏路人仅渲染地面红圈预警、大招与关键控场/霸体轮廓 |
| 16 | **进战与仇恨闭环** | **统一 `InCombat`（`state.combat`）+ 纯伤害/嘲讽仇恨 + T 援护转伤/集合分摊** | 去奶妈后仇恨回归纯净伤害与嘲讽模型；T 通过援护转伤、护盾、卡位与集合分摊机制保护团队 |

> **工程红线（遵循 `AGENTS.md`）**：
> - 未发布阶段**不保留历史兼容包袱**：重构时直接删除旧 `ActiveBuff` 与 `SkillDef` 扁平伤害/治疗字段，彻底收口到统一 `Effect` 模型；
> - 战斗引擎运行在 `World / CombatActor` 单写者无锁边界内，**零 `sync.Mutex`**；
> - 精力消耗、残心回收窗、弹反判定与闪避无敌帧均以服务端权威时间戳为准（结合 500ms `RewindBuffer` 做 RTT 校准），杜绝客户端外挂锁精/无限无敌；
> - 全部状态位、标签、攻击形态、触发器、叠加策略、驱散类型、同步级别均为强类型枚举/常量，**严禁魔法数字与魔法字符串**。

---

## 2. 技能系统整体六层架构

将一个技能从按下按键到目标受击表现，正交拆分为 **6 个独立可扩展的层次**：

```mermaid
flowchart TB
    subgraph L1["1. Ability 技能载体层（无 GCD + 200ms 预输入 + 技能链 + 动态改写 + 杀意强化）"]
        A1["门禁与资源<br/>IgnoreStates / Stamina / EmpowerCost / SkillChain / SkillOverride"]
        A2["SkillModifier 动态求值<br/>天赋/装备/架势实时改写 CD/射程/系数/附加效果/投送"]
        A3["无 GCD 时间轴 Timeline<br/>前摇Windup → 判定Impact(AttackForm) → 取消窗/残心窗 → 后摇Recovery"]
    end

    subgraph L2["2. Delivery & TargetSelector 投送与目标选择层（默认 AOE 上限 10 人 + 弹道拦截）"]
        D1["SingleTarget 锁定"]
        D2["ShapeAOE 圆/扇/矩/环<br/>支持 Split 分摊与朝向判定"]
        D3["Projectile 可拦截/反弹弹道"]
        D4["GroundZone 法阵/陷阱<br/>可被 ZonePurge 净化"]
        D5["Chain 链式弹射 / Obstacle 路障"]
        D6["AuraEmitter 光环源<br/>空间Diff / 小队直连"]
    end

    subgraph L3["3. Effect / Modifier 统一效果层（Instant / Buff / Debuff / Passive / Aura / Stance）"]
        E1["瞬时算子<br/>伤害/破定/护盾/驱散/下马/瞬移换位回溯/净化阵/仇恨"]
        E2["持续状态容器<br/>6种叠层/挂起顶替/10s同组DR/韧性/SyncScope"]
        E3["事件触发器 & TagReaction 状态反应<br/>OnParry/OnEvade/OnInterrupt/OnBreak/OnWallHit/OnLand/混沌"]
    end

    subgraph L4["4. Atomic State & Tag 原子状态层（6大正交状态维度）"]
        S1["能力禁止位<br/>RefCount OR（含禁跳/禁骑）"]
        S2["行为接管<br/>单槽互斥+优先级"]
        S3["强制物理运动<br/>击飞/击落/击退/倒地受身/牵引/冲锋/抓取"]
        S4["交互与防御特权<br/>RefCount OR（含弹反/闪避无敌帧）"]
        S5["属性/定力/精力/护盾<br/>SlowMax / DRMax / Poise / Stamina"]
        S6["层级 GameplayTag<br/>免疫/驱散/反应/进战/可处决"]
    end

    subgraph L5["5. Execution Pipeline 统一结算管线（形态克制/打铁/圆桌/援护分摊/破防/事件总线）"]
        P1["AttackForm克制(弹反/识破/跳踩/闪避) → 朝向/格挡/暴击 → 减伤/援护转伤/护盾 → 扣血&破定&仇恨 → 事件与反应"]
    end

    subgraph L6["6. GameplayCue & 动作同步层（Godot 4 解耦渲染 + 顿帧卡肉 + 快进插值 + 百人预算）"]
        C1["StateMask 位掩码 + SyncScope 裁剪 Buff + Motion 快进插值 + HitstopMs + 百人 Cue 渲染预算"]
    end

    L1 --> L2 --> L3 --> L4 --> L5 --> L6
    E3 -.->|"链式触发/状态反应（MaxTriggerDepth=8 熔断）"| L3
    D6 -.->|"进出 Diff + Linger 粘滞托管"| E2
    L3 -.->|"SkillModifier / SkillOverride 反向修饰与变招"| A2
```

---

## 3. 技能效果与原子状态的科学拆解

### 3.1 核心正交边界澄清

1. **区分「定身（Root）」、「封轻功（NoJump）」与「冰冻/石化（Freeze/Petrify）」**：
   - **定身（Root）** = 禁走 + 禁位移技（允许转身、普攻、非位移施法）；
   - **封轻功（NoJump）** = 允许地面走位，但禁跳跃/二段跳/轻功起飞（常与“击落”组合）；
   - **冰冻/石化** = 全动作禁止 + 冻结动画表现的硬控。
2. **区分「轻受击硬直（Hitstun）」与「眩晕（Stun）」**：
   - **受击硬直（Hitstun）** 是动作打击感核心：仅持续 `150~350ms`、可打断普攻/普通起手、**被定力（`Poise`）与霸体免疫、不进入 DR 递减**；
   - **眩晕（Stun）** 是正式控制效果：持续时间更长、进入 `DR.Stun` 递减。
3. **区分「动作禁止」粒度与解控白名单**：细拆禁走/禁转/禁跳/禁骑/缴械/沉默/禁位移技/禁解控技/禁物/破坏；解控技经 `IgnoreStates: [ActionNoCastActive]` 在眩晕/冰冻时可按并附带 `1.5s` 短霸体，仅被**压制/金身**封锁。
4. **物理运动与受击链独立为「运动控制器（Motion Controller）」**：覆盖冲锋、击飞、**击落（Air Slam）**、击退、**倒地与受身（Knockdown & Tech Roll）**、牵引漩涡、抓取，统一在 20Hz Tick 经 `Region` 做 3D 地形/NavMesh 碰撞裁决，并派发 `OnWallCollide` 与 `OnLand` 事件。

### 3.2 六大正交原子层与叠加规则（Aggregation Policy）

| 原子层 | 数据结构 | 叠加 / 合并规则 | 完整原子成员 |
|---|---|---|---|
| **第 1 层：能力禁止位 (`ActionFlags`)** | `uint64` 位掩码 + `[64]uint16` 引用计数 | **不可数值叠加（逻辑 OR）** | `ActionNoMove`（禁走）、`ActionNoTurn`（禁转）、`ActionNoJump`（封轻功/禁跳）、`ActionNoMount`（禁骑乘）、`ActionNoBasicAttack`（缴械）、`ActionNoCastActive`（沉默）、`ActionNoCastMovement`（禁位移技）、`ActionNoCastCleanse`（禁解控技）、`ActionNoUseItem`（禁物）、`ActionNoPassive`（破坏）、`ActionBreakChannel`（瞬时打断引导） |
| **第 2 层：行为接管 (`BehaviorOverride`)** | 活跃列表 + 优先级仲裁 | **单槽互斥（Priority + 后到覆盖）** | `BehaviorSleep(10)`、`BehaviorFear(20)`、`BehaviorCharm(25)`、`BehaviorTaunt(30)`、`BehaviorPolymorph(35)`、`BehaviorMindControl(50)` |
| **第 3 层：强制物理运动 (`ForcedMotion`)** | 分通道运动控制器（20Hz + 3D NavMesh 碰撞） | **分通道仲裁**：抓取独占(100) > **击落下砸(75，强制中断浮空)** > 冲锋/翻滚(60) > Z轴浮空刷新连招(50) > XY击退覆盖/混叠(40) > 倒地态(30) > XY持续牵引**矢量叠加**(20) | `MotionAttach`（抓取/处决锁位）、`MotionSlamDown`（击落下砸 + `OnLand`）、`MotionDash`（冲锋/闪避翻滚）、`MotionAirborne`（击飞抛物线 + `OnLand`）、`MotionKnockback`（击退 + `OnWallCollide`）、`MotionKnockdown`（倒地 + 受身窗 + 扫地保护）、`MotionPull`（牵引漩涡） |
| **第 4 层：交互与防御特权 (`DefenseFlags`)** | `uint64` 位掩码 + `[64]uint16` 引用计数 | **不可数值叠加（逻辑 OR）** | `DefenseUntargetable`（不可选中）、`DefenseInvulnerable`（无敌）、`DefenseEvade`（闪避无敌帧，触发 `OnEvadeHit`）、`DefensePerfectParry`（精准弹反打铁窗，触发 `OnParrySuccess`）、`DefenseBlocking`（普通举盾格挡）、`DefenseUnstoppable`（霸体：完全免疫硬控与强制位移）、`DefenseImmuneCC`（全免控）、`DefenseImmunePhysical/Magic/True`（系别免伤）、`DefenseStealth`（隐身）、`DefenseTrueSight`（真视）、`DefenseUndying`（锁血不死）、`DefenseNoUnitCollision`（穿人破堵门）、`DefenseIgnoreTerrain`（穿墙）、`DefenseHealBlock`（禁疗）、`DefenseBlind`（致盲）、`DefenseGroundProtect`（倒地扫地保护） |
| **第 5 层：数值修饰、定力/精力与护盾 (`NumericModifiers`)** | `AttrPipeline` + `Poise/Stamina` + 护盾队列 | 普通属性按分层公式叠加；**减速 `SlowMax` 取最强 + 保底移速**；**减伤 `DamageReduceMax` 不可叠加取最高**；护盾按**最快到期优先消耗** | 攻/防/血/移速/攻速/暴击/暴伤/闪避/格挡/增伤/减伤/韧性/仇恨倍率 + **`Stamina` 通用精力 & 残心回收窗** + **`Poise` 定力/架势条** + **`EmpowerResource` 杀意/战意** + 物理/魔法/全能护盾池 |
| **第 6 层：表现指令 (`CueFlags & Hitstop`)** | 动画单槽优先级 + 材质混合 + 特效计数 + 顿帧 | 动画/材质按优先级覆盖；粒子特效按百人预算叠加 | `AnimStasis(100) > AnimFreeze(90) > AnimPetrify(85) > AnimSlamDown(75) > AnimAirborne(70) > AnimKnockdown(65) > AnimKnockback(60) > AnimStun(50) > AnimBroken(45) > AnimSleep(40) > AnimHitstun(20)` + **`HitstopMs` 客户端顿帧卡肉** |

#### 易混淆防御状态对照：`ImmuneCC` vs `ImmuneTags` vs `Unstoppable` vs `DR 免疫` vs `Invulnerable`

| 状态 / 机制 | 拦截范围 | 典型用法 |
|---|---|---|
| **`ImmuneCC`** (`DefenseImmuneCC`) | **全控免疫**：拦截所有 `state.cc.*`（硬控 + 软控减速/沉默/定身/位移全部拒绝） | Boss 狂暴阶段、全免控药水/机制怪 |
| **`ImmuneTags`**（单标签精细免疫） | 仅拦截指定层级标签（如 `immune.displacement` 只免击退/击飞/击落，`immune.slow` 只免减速） | 坦克“稳如磐石”防被踢下悬崖但仍吃沉默 |
| **`Unstoppable`** (`DefenseUnstoppable`) | **霸体（完全免疫模式）**：直接拒绝挂入**硬控与强制位移**（不产 Buff、不耗 DR），仍正常吃伤害 | 冲锋/大招起手、解控后 `1.5s` 短霸体 |
| **`DR 递减免疫`** | 仅对 **Boss 与 PvP 玩家**生效：同类型控制 10 秒内 `100% → 50% → 免疫`，10 秒重置 | 防止团战/Boss 战同类无限连控 |
| **`Invulnerable`** / **`Evade`** | `Invulnerable` 全免伤全免控；`Evade` 为闪避无敌帧，躲过攻击额外触发 `OnEvadeHit`（极限闪避） | 翻滚无敌帧、金身、阶段转场 |

---

### 3.3 常见 30 种技能与动作效果标准拆解配方表（Recipe Matrix）

| # | 效果名 | 层级 Tag | 能力禁止位 (`ActionFlags`) | 行为接管 / 强制运动 | 防御特权 / 数值修饰 | 触发器 / 关键规则 | 表现指令 (`Cue`) | 吃韧性 | 吃 DR（仅 Boss/PvP） | 默认可驱散 |
|---|---|---|---|---|---|---|---|---|---|---|
| 1 | **受击硬直 (Hitstun)** | `state.hitstun` | `NoMove + NoTurn + NoBasicAttack + NoCastActive` | 极短击退微移 | 被有定力(`Poise>0`)或霸体直接免疫 | 仅 `150~350ms` 动作打击感硬直，**不进 DR** | `AnimHitstun` + `HitstopMs` | 否 | **否** | 否 |
| 2 | **眩晕 (Stun)** | `state.cc.hard.stun` | `NoMove + NoTurn + NoBasicAttack + NoCastActive + NoUseItem + BreakChannel` | — | — | 标准硬控 | `AnimStun` + 晕星 | 是 | 是 (`DR.Stun`) | 是 (`CC.Hard`) |
| 3 | **定身/缠绕 (Root)** | `state.cc.soft.root` | `NoMove + NoCastMovement` | — | — | **允许转身、普攻与非位移施法** | 脚底藤蔓 | 是 | 是 (`DR.Root`) | 是 (`CC.Soft`) |
| 4 | **封轻功/禁跳 (NoJump)** | `state.cc.soft.no_jump` | `ActionNoJump` | — | — | 允许地面走位，禁跳跃/轻功起飞 | 脚踝锁链光环 | 是 | 否 | 是 (`CC.Soft`) |
| 5 | **缚足 (Grounded)** | `state.cc.soft.ground` | `ActionNoCastMovement` | — | — | 允许走路，禁闪现/冲锋/翻滚 | 脚底重力圈 | 是 | 否 | 是 (`CC.Soft`) |
| 6 | **沉默 (Silence)** | `state.cc.soft.silence` | `NoCastActive + BreakChannel` | — | — | 允许走位、普攻与喝药 | 头顶静音标志 | 是 | 是 (`DR.Silence`) | 是 (`Magic/CC`) |
| 7 | **缴械 (Disarm)** | `state.cc.soft.disarm` | `NoBasicAttack` | — | — | 允许走位与施法（亦用于振刀落刃） | 头顶断剑标志 | 是 | 否 | 是 (`CC.Soft`) |
| 8 | **致盲 (Blind)** | `state.cc.soft.blind` | — | — | `DefenseBlind` | 普攻必定 Miss，技能正常命中 | 头顶黑雾 | 是 | 否 | 是 (`Magic`) |
| 9 | **减速 (Slow)** | `state.cc.soft.slow` | — | — | `MoveSpeed SlowMax` | 多减速**取最强 + 保底移速** | 脚底寒霜 | 是 | 否 | 是 (`Magic/Slow`) |
| 10 | **冰冻 (Freeze)** | `state.cc.hard.freeze` | `NoMove + NoTurn + NoBasicAttack + NoCastActive + NoUseItem + BreakChannel` | — | 附带 `debuff.element.frost` + `status.frozen` | 可触发 `TagReaction` 碎冰/混沌，`OnExpire` 转减速 | **`AnimFreeze` + 冰块** | 是 | 是 (`DR.Stun`) | 是 (`Magic/CC`) |
| 11 | **石化 (Petrify)** | `state.cc.hard.petrify` | `NoMove + NoTurn + NoBasicAttack + NoCastActive + NoUseItem + BreakChannel` | — | 物理易伤 / 魔抗提升 | 石像材质差异化于冰冻 | **`AnimPetrify` + 石化** | 是 | 是 (`DR.Stun`) | 是 (`Curse/CC`) |
| 12 | **睡眠 (Sleep)** | `state.cc.hard.sleep` | `NoMove + NoTurn + NoBasicAttack + NoCastActive + NoUseItem + BreakChannel` | `BehaviorSleep` | — | **`OnTakeDamage(RawDamage>0)` 惊醒（打在盾上同样惊醒）** | `AnimSleep` + `Zzz` | 是 | 是 (`DR.Incap`) | 是 (`Magic/CC`) |
| 13 | **击飞 (Knockup)** | `state.cc.displacement.knockup` | `NoMove + NoTurn + NoBasicAttack + NoCastActive + NoUseItem + BreakChannel` | **`MotionAirborne(v0, g)`** | 赋予 `status.airborne` 标签 | Z 轴抛物线可连招浮空；可被“击落”截击；`OnLand` 回调 | `AnimAirborne` | **否** | 是 (`DR.Disp`) | **否** |
| 14 | **击落 (Air Slam)** | `state.cc.displacement.slam` | `NoMove + NoTurn + NoBasicAttack + NoCastActive + NoUseItem + BreakChannel + NoJump` | **`MotionSlamDown(vz)`** | 优先对 `status.airborne` 增伤 | 强制中断浮空/轻功高速砸地 → `OnLand` 触发倒地 + 封轻功 + 下马 | **`AnimSlamDown` + 砸地裂纹** | **否** | 是 (`DR.Disp`) | **否** |
| 15 | **倒地 (Knockdown)** | `state.cc.hard.knockdown` | `NoMove + NoTurn + NoBasicAttack + NoCastActive + NoUseItem + BreakChannel` | **`MotionKnockdown`** | 连续倒地赋予 `DefenseGroundProtect` 扫地保护 | 倒地期间可消耗精力触发 **受身（Tech Roll）快速起身 + 0.4s 无敌** | `AnimKnockdown` | 是 | 是 (`DR.Disp`) | 否 |
| 16 | **击退 (Knockback)** | `state.cc.displacement.knockback` | `NoMove + NoTurn + NoBasicAttack + NoCastActive + NoUseItem + BreakChannel` | **`MotionKnockback(dir, spd)`** | — | 受 NavMesh 阻挡；可配 **`OnWallCollide` → 壁咚眩晕** | `AnimKnockback` + 烟尘 | **否** | 是 (`DR.Disp`) | **否** |
| 17 | **牵引/聚怪 (Pull/Vortex)** | `state.cc.displacement.pull` | 瞬拉禁移动并打断引导；持续漩涡不封技能 | **`MotionPull(center, force)`** | — | 持续漩涡走**矢量叠加**，可交位移逃生 | 引力漩涡特效 | **否** | 否 | 否 |
| 18 | **嘲讽 (Taunt)** | `state.cc.hard.taunt` | `NoMove + NoTurn + NoCastActive + NoUseItem + BreakChannel` | **`BehaviorTaunt(source)`** | 瞬时复制第一仇恨 + 10% | 强制追击并普攻施法者；施法者死亡/不可选中即解除 | 怒火连线 | 是 | 是 (`DR.Incap`) | 是 (`CC.Hard`) |
| 19 | **恐惧 (Fear)** | `state.cc.hard.fear` | `NoMove + NoTurn + NoBasicAttack + NoCastActive + NoUseItem + BreakChannel` | **`BehaviorFear(source)`** | 常配 `SlowMax 25%` | 强制远离施法者逃跑 | 紫色惊恐头标 | 是 | 是 (`DR.Incap`) | 是 (`Magic/CC`) |
| 20 | **魅惑 (Charm)** | `state.cc.hard.charm` | `NoMove + NoTurn + NoBasicAttack + NoCastActive + NoUseItem + BreakChannel` | **`BehaviorCharm(source)`** | 常配 `SlowMax 40%` | 强制缓慢走向施法者，无法攻防 | 粉色魅惑特效 | 是 | 是 (`DR.Incap`) | 是 (`Magic/CC`) |
| 21 | **压制 (Suppression)** | `state.cc.suppress` | `NoMove + NoTurn + NoBasicAttack + NoCastActive + NoCastCleanse + NoUseItem + BreakChannel` | 可选 `MotionAttach` | `BypassUnstoppable` 可破普通霸体 | **不吃韧性 + 封锁常规解控技能** | 压制锁链特效 | **否** | 否 | **否** |
| 22 | **变形 (Polymorph)** | `state.cc.hard.polymorph` | `NoBasicAttack + NoCastActive + NoUseItem + BreakChannel` | `BehaviorPolymorph` | `MoveSpeed Override(低速)` | 变身小动物且禁攻禁施法 | 替换动物模型 | 是 | 是 (`DR.Incap`) | 是 (`Magic/Curse`) |
| 23 | **破防/失衡喘息 (Broken/Winded)** | `state.broken` | `NoMove + NoTurn + NoBasicAttack + NoCastActive + BreakChannel` | — | 赋予 `status.executable` + 承伤加深 `PctMul(1.3)` | 定力打空或格挡空精自动触发；开放处决变招（Boss 走 `OpenStagger`） | `AnimBroken` + 碎盾特效 | **否** | **否** | **否** |
| 24 | **混沌 (Confusion)** | `debuff.confusion` | — | — | 承伤加深 `PctMul(1.35)` + 精力/定力回复归零 | 由 `TagReaction` 自动触发（同时挂 2 种不同属性异常） | 黑紫混沌气场 | 否 | 否 | 是 (`Curse`) |
| 25 | **精准弹反/打铁 (Parry)** | `state.buff.parry` | — | — | `DefensePerfectParry`（网游 `250~350ms` + RTT 校准） | `OnParrySuccess` → 0 伤 + 暴削攻方定力 + **重置弹反 CD** + 高亮反击变招 | 弹反架势 + 火星/叮声 + `Hitstop` | — | — | 不可驱散 |
| 26 | **闪避无敌帧 (Dodge I-Frame)** | `state.buff.evade` | — | `MotionDash` + 耗精力 | `DefenseEvade`（`250~300ms`） | `OnEvadeHit`（极限闪避/鬼步）→ 返还精力 + 瞬移绕背/加速 + 反击变招 | 残影特效 | — | — | 不可驱散 |
| 27 | **霸体 (Unstoppable)** | `state.buff.unstoppable` | — | — | `DefenseUnstoppable` | **完全免疫硬控与强制位移（直接拒绝挂入）**，正常吃伤害 | 金色描边 + 霸体字样 | — | — | 不可被敌驱散 |
| 28 | **金身/凝滞 (Stasis)** | `state.stasis` | `NoMove + NoTurn + NoBasicAttack + NoCastActive + NoCastCleanse + NoUseItem + BreakChannel` | 冻结运动 | `DefenseUntargetable + DefenseInvulnerable` | 完全免伤免控且自身无法行动 | **`AnimStasis` + 黄金材质** | — | — | 不可驱散 |
| 29 | **援护转伤 (Guard Link)** | `buff.guard_link` | — | — | 标记 `RedirectTarget=T, Ratio=50%` | 队友承伤 50% 转移给 T（走 T 自身防御与减伤），超距自动断开 | 守护连线特效 | — | — | 不可被敌驱散 |
| 30 | **隐身 / 重伤禁疗 / 下马** | `state.buff.stealth` / `debuff.antiheal` | 禁骑乘 `ActionNoMount` | — | `DefenseStealth` / `DefenseHealBlock` / 瞬时 `Dismount` | 隐身攻击破隐、真视显形；重伤压制吸血/药水/Boss 自愈 | 半透明 / 碎心 / 落马特效 | — | — | 按类驱散 |

---

## 4. 动作博弈、结算管线、Buff、反应表与光环深度设计

### 4.1 动作博弈与「打铁」反应矩阵（`AttackForm` × 防御姿态）

每次攻击判定携带 1 个强类型 `AttackForm` 与可选 `BypassFlags`（`BypassBlock / BypassParry / BypassUnstoppable`），结算管线入口优先执行形态博弈（结合 500ms `RewindBuffer` 按客户端平滑 RTT 校准弹反与闪避帧时间戳）：

| 攻击形态 (`AttackForm`) | 视觉预警 | 普通格挡 (`Block`) | 精准弹反 (`Parry` 打铁) | 闪避无敌帧 (`Evade`) | 专属反制技 |
|---|---|---|---|---|---|
| **`Normal`（常规挥砍）** | 常规动作 | 耗精力减伤（正面有效，背刺穿透） | **完美弹反**：0 伤 + 暴削攻方定力 + 重置弹反 CD 连续拼刀 | 完美闪避触发极限反击 | — |
| **`Thrust`（突刺危招）** | 蓝/白锐光 | 可格挡（高耗精） | 可弹反（中削韧） | 可闪避 | **识破/踩刀 (`CounterThrust`)**：直接破招暴削巨额架势条 |
| **`Sweep`（下段横扫）** | 地面低位红弧 | **不可格挡** | **不可弹反** | **跳跃离地 `Z > 0` 自然完全免疫** | **空中踩头 (`CounterSweep`)**：暴削架势并接浮空/重击 |
| **`Grab`（抓投危招）** | 贴身红光 | **无视格挡** | **无视弹反**（可破普通霸体） | **必须靠闪避无敌帧/位移躲避** | 极限闪避触发鬼步绕背反打 |
| **`Burst`（蓄力大招红光）** | 全身红光蓄力 | 高耗精破防 | 不可普通弹反 | 可躲范围 | **妖反/破招技 (`CounterBurst`)** 或打断技强断并清空大量破防条 |

### 4.2 残心回精、双资源强化、架势切换与技能链

1. **通用精力（`Stamina`）与残心（Ki Pulse）**：
   - 翻滚、格挡、受身、轻功、重击统一消耗 `Stamina`（停止消耗 1s 后高速自动回复）；
   - 攻击耗精后开启 **`800ms` 残心回收窗**（记录 `PendingRecoverStamina`），玩家踩准节奏按“残心”或触发“闪避残心”时立即返还 50%~80% 消耗精力，并向周围发射 **`ZonePurge`** 净化带 `zone.corrupt` 标签的敌方地面污染法阵（常世/毒沼）。
2. **杀意/战意强化（`EmpowerCost`）**：
   - 职业可维护专属副资源（杀意/剑意/怒气），招式分产资源与耗资源；技能配置 `EmpowerCost` 时，资源达标自动激活强化效果列表 `EmpoweredHitEffectIds` 或切换高阶强化 Timeline。
3. **自由技能链（`SkillChain`）与招式替换（`SkillOverride`）**：
   - `PlayerActor.ISkill` 允许玩家把 2~4 个技能编排进同一个按键槽的 `ChainSlots`，连按顺次释放（无缝复用无 GCD 取消窗 + 200ms 预输入缓冲）；
   - **架势切换（上/中/下三段）** 本质为互斥 `Infinite` 姿态 Buff + `SkillOverride` 替换普攻/重击与属性加成；弹反成功、极限闪避或贴近 `status.executable` 虚弱目标时，亦通过 `SkillOverride` 将指定槽位临时高亮替换为 **反击技 / 处决技**。
4. **多人副本处决双模式（`FinisherMode`）**：
   - `FinisherFullLock`：适用于小怪与 1v1 PvP，通过 `MotionAttach` 锁位演出处决；
   - `FinisherOpenStagger`：适用于多人副本 Boss，Boss 失衡后倒地进入 `3s` 开放虚弱窗口，全队同步倾泻爆发或终结技，**绝不因单人处决演出令 Boss 无敌坑队友**。

### 4.3 标准化伤害/护盾/援护/破定/仇恨/进战管线

```mermaid
flowchart LR
    S1["1. 免疫与形态克制<br/>Invulnerable / AttackForm(弹反/识破/跳踩/闪避)"] --> S2["2. 朝向与命中圆桌<br/>FromBehind背刺破格挡 / Blind闪避 → 暴击 → 正面格挡"]
    S2 --> S3["3. 防御与减伤<br/>护甲抗性 + 增伤 + DamageReduceMax(取最高) + Split分摊"]
    S3 --> S4["4. 援护转伤与护盾<br/>GuardLink分流给T → 护盾按最快到期吸收 → 产出 RawDamage/ShieldAbsorbed"]
    S4 --> S5["5. 扣血、破定与锁血<br/>DefenseUndying钳制≥1 → 扣Poise触发Broken/Executable → HPLoss"]
    S5 --> S6["6. 进战与纯伤害仇恨<br/>刷新 InCombat(5s) + ThreatDelta × ThreatMul（无奶妈分摊）"]
    S6 --> S7["7. 事件总线与 TagReaction<br/>OnTakeDamage(打盾惊醒睡眠)/OnBreak/OnInterrupt/混沌反应"]
```

- **打断成功反制（`OnInterruptSuccess`）**：仅当技能精准打断目标正在进行的读条/引导时触发（可挂接 **SchoolLockout 封系 4s** + 巨额削韧），空放不触发惩罚；
- **临时物理路障与弹道交互**：
  - `SpawnObstacle` 在 `Region` 动态生成带血量与碰撞体的限时墙体（冰墙/盾墙，挡移动、挡 LOS 视线、挡弹道，可被打破，极大丰富帮战堵门玩法）；
  - `SpatialProjectile` 携带 `ProjectileTags` 与 `Interceptable` 标记，风墙/斩矢技能可触发 **`InterceptProjectile`（摧毁弹道）** 或 **`ReflectProjectile`（改写归属并反向弹回原施法者）**；
- **瞬时空间奇术算子**：`Blink`（瞬移，受 NavMesh 校验）、`Shadowstep`（瞬移至目标背后接背刺）、`SwapPosition`（位置互换）、`Recall`（回溯 3 秒前锚点坐标与状态）、`Dismount`（强制下马）；
- **无奶妈副本核心操作原语（FF14 风格 `Gaze` 与 `Tether`）**：
  - **看眼判定（`Gaze`）**：复用朝向计算，在 `TargetFilter` 中声明 `RequireTargetFacingSource`（仅当目标朝向正对施法者 ±90° 时生效石化/致盲/恐惧，玩家手动转身背对即可零伤害规避）；
  - **双端连线（`Tether`）**：`EffectDef` 可附带 `TetherDef{BreakDistanceCm, Interceptable, OnBreakEffectIds, OnHoldExpireEffectIds}`——两单位间维持距离监测连线，拉远至 `BreakDistanceCm` 即可扯断消除威胁；若 `Interceptable == true`，队友（如 T）步行穿过连线线段时自动将连线锚点抢断转移到自己身上，用走位替脆皮挡灾。

### 4.4 Buff 生命周期、动态改写、`TagReaction` 状态反应与一等公民光环

1. **Buff 叠层与掉层**：支持 `StackScopeByCaster / StackScopeByTarget`、6 种叠层策略（`Independent / RefreshDuration / StackAndRefresh / StackIndependentTimer / ExtendDuration / HighestMagnitudeWins` 含 `Suppressed` 挂起无缝顶替）、`ExpireAll / DecayOne`、`Snapshot / Dynamic` 属性捕获、10s 同类型三档 DR（仅 Boss 与 PvP 玩家）、韧性与驱散等级矩阵。
2. **动态技能改写（`SkillModifier`）**：天赋、装备词条、套装、架势 Buff 可按 `TargetSkillID` 或 `TargetAbilityTag` 动态改写冷却、射程、消耗、倍率、削韧系数、附加命中/自身 `EffectID` 乃至替换 `Delivery`。
3. **状态反应与跨职业领域联携（`TagReaction`：`UnitTags` + `Zone × Delivery`）**：
   - 统一由 `table/状态反应.xlsx` 驱动，支持两种触发模式（均带 ICD 防连发）：
     - **单位异常反应（`UnitTags`）**：目标同时持有配方 Tag 组合时自动触发（如任意 2 种 `debuff.element.*` → **混沌 `Effect.Confusion`**；`status.frozen` + 重击 → **碎冰**；潮湿 + 雷电 → **感电麻痹**）；
     - **跨职业领域 × 终结技联携（`Zone × Delivery`，GW2 经典）**：当带 `finisher.*` 标签的投送体（`Projectile` 穿过、`Blast` 爆炸、`Whirl` 旋风、`Leap` 跃击）经过带 `field.*` 标签的 `GroundZone`（如火圈 `field.fire`、烟雾圈 `field.smoke`、冰圈 `field.ice`）时自动触发组合效果——例如箭矢穿火圈自动附魔成**火焰灼烧箭**、爆炸技落入烟雾圈给友军挂**群体隐身**、旋风斩在冰圈内向四周甩出**冰霜飞刃**！
4. **一等公民光环（Aura Emitter + Child Buff + Linger）**：

```mermaid
stateDiagram-v2
    [*] --> Outside: 目标在光环范围外
    Outside --> Active: 命中范围且满足筛选\n挂载 Infinite ChildEffect(SourceAuraID)
    Active --> Active: 持续处于范围内\n(0重复触发、0多余同步包)
    Active --> Lingering: 离开范围或临时不满足条件\n启动 Linger 粘滞宽限(默认 500ms)
    Lingering --> Active: 宽限期内重新入圈\n取消宽限，无缝保留原 Buff
    Lingering --> Outside: 宽限期满仍未入圈\n正式卸载 ChildEffect
    Active --> Outside: 光环源死亡/移除/被破坏禁用\n顺着 Members 名单同一帧全部卸载
```

- **团战性能与渲染治理**：
  - **小队/团队光环直连优化**：`Party / Raid` 光环跳过空间扫描，直接 O(N) 遍历队友算距离平方；
  - **Buff 三级同步裁剪（`SyncScope`）**：`SelfOnly`（0 广播）/ `TargetAndParty`（本人+队友+选中者）/ `AOIAll`（关键控场与模型特效），外加始终同步的 `ActionMask` + `DefenseMask` 两个 `uint64` 位掩码；
  - **百人同屏客户端 `GameplayCue` 分级渲染预算**：Tier 1（本人 + 小队 + 当前目标）全量渲染；Tier 2（其他同屏玩家）屏蔽常规小技能粒子与次要飘字，仅保留地面致命红圈预警、大招与硬控/霸体轮廓。

---

## 5. 策划友好型配置体系与零代码实战示例

### 5.1 三层降维配置法（接入 `table/*.xlsx` + `I07` 热更）

1. **基础层（低频维护）**：
   - `table/状态预设.xlsx`：集中维护 30 种标准预设（含击落/倒地/受击硬直/封轻功/破防喘息/混沌/精准弹反/闪避无敌帧/援护转伤等）；
   - `table/状态反应.xlsx`：声明 `TagReaction` 组合反应配方（如双属性异常 → 混沌、冰冻 + 重击 → 碎冰），含 ICD 与是否消耗源 Tag；
   - `table/别名.xlsx`：扩展中文枚举别名，加载期自动转强类型并全量外键 + 环路强校验（Fail-Fast）。
2. **日常组合层（策划 90% 工作量仅编辑这 3 张表）**：
   - `table/技能.xlsx`：无 GCD 时间轴（前摇/取消窗/残心窗/后摇）、`AttackForm` 与 `BypassFlags`、`IgnoreStates` 解控白名单、`StaminaCost / EmpowerCost / PoiseDamage`、投送与过滤（默认 AOE 上限 `10`、支持 `Split` 分摊与朝向判定）、`hitEffectIds / selfEffectIds / empoweredHitEffectIds`、`HitstopMs`；
   - `table/战斗效果.xlsx`：统一瞬时/Buff/Debuff/被动/光环/架势/技能改写载体；
   - `table/光环.xlsx`：半径、扫描间隔、500ms 粘滞、过滤模式（含 `Party/Raid` 直连）、互斥组与优先级。
3. **高级动作层（可选 `table/timelines/*.json`）**：复杂多段连招与 Boss 机制引用时间轴 JSON，共同接入 `I07` SHA-256 校验与 etcd 热更。

### 5.2 六个典型技能与动作机制零代码配置示例

#### 示例 1：空战截击——「惊鸿击落」（击落空中目标 + 砸地倒地 + 封轻功 5s + 强制下马）
```yaml
skill:
  id: 1030101
  name: 惊鸿击落
  attackForm: Normal
  cooldownMs: 10000
  rangeCm: 1400
  poiseDamage: 180
  hitstopMs: 65
  delivery: { type: Projectile, speedCmPerSec: 2600, interceptable: true, filter: Enemy }
  hitEffectIds: [50401, 50402]

effects:
  - id: 50401 # 瞬时伤害 + 强制下马
    durationType: Instant
    instantOp: { kind: Damage, school: Physical, base: 150, scaleAttr: Attack, scaleBps: 13000, dismount: true }

  - id: 50402 # 击落砸地 → 落地触发倒地(50403) + 封轻功5s(50404)
    durationType: Duration
    durationMs: 600
    preset: AIR_SLAM
    drGroup: DR.Disp
    syncScope: AOIAll
    motion: { type: SlamDown, speedZCmPerSec: -2400 }
    triggers:
      - { event: OnLand, target: Self, subEffectIds: [50403, 50404] }

  - id: 50403 # 倒地 1.2s（允许耗精力受身翻滚起身）
    durationType: Duration
    durationMs: 1200
    preset: KNOCKDOWN
    syncScope: AOIAll
    instantOp: { kind: Damage, school: Physical, base: 110 }

  - id: 50404 # 封轻功 5s（允许地面走位，禁跳/轻功）
    durationType: Duration
    durationMs: 5000
    preset: NO_JUMP
    syncScope: TargetAndParty
```

#### 示例 2：打铁弹反——「卸势拼刀」（280ms 弹反窗 + RTT 校准 + 成功重置 CD + 暴削定力 + 高亮反击变招）
```yaml
skill:
  id: 1010002
  name: 卸势弹反
  cooldownMs: 300                   # 空挥走 300ms 惩罚冷却
  staminaCost: 12
  selfEffectIds: [50501]

effects:
  - id: 50501 # 精准弹反窗（280ms，结合 RewindBuffer 按 RTT 校准）
    durationType: Duration
    durationMs: 280
    preset: PARRY
    syncScope: AOIAll
    triggers:
      - { event: OnParrySuccess, target: Self, subEffectIds: [50502] }
      - { event: OnParrySuccess, target: Attacker, subEffectIds: [50503] }

  - id: 50502 # 弹反成功：立即重置弹反 CD 迎接下一刀 + 返还精力 + 2s 内普攻槽替换为“反击斩”
    durationType: Duration
    durationMs: 2000
    syncScope: SelfOnly
    instantOp: { kind: ResetCooldownAndStamina, skillIds: [1010002], staminaRestore: 15 }
    skillOverrides: [{ slotSkillId: 1010001, overrideSkillId: 1010099 }]

  - id: 50503 # 暴削攻击方定力/架势条（打空自动触发 Broken/Executable）
    durationType: Instant
    instantOp: { kind: PoiseDamage, base: 320 }
```

#### 示例 3：烈焰冲锋（自身霸体 + 突进 + 路径击退 + 撞墙壁咚眩晕 + 灼烧 DoT）
```yaml
skill:
  id: 1010101
  name: 烈焰冲锋
  abilityTags: [ability.movement, ability.element.fire]
  cooldownMs: 12000
  rangeCm: 1000
  cancelWindowMs: 420
  empowerCost: 1                    # 满杀意/战意自动追加强化爆燃效果
  selfEffectIds: [50001, 50002]
  empoweredHitEffectIds: [50006]

effects:
  - id: 50001 # 霸体 0.6s（完全免疫硬控与强制位移）
    durationType: Duration
    durationMs: 600
    preset: UNSTOPPABLE
    syncScope: AOIAll

  - id: 50002 # 直线冲锋位移，路径扫到最多 10 名敌人触发 50003 + 50004
    durationType: Duration
    durationMs: 500
    syncScope: AOIAll
    motion: { type: Dash, distanceCm: 900, speedCmPerSec: 1800, stopOnWall: true }
    deliveryOnPath: { shape: Circle, radiusCm: 180, filter: Enemy, maxTargets: 10, hitOncePerTarget: true, effectIds: [50003, 50004] }

  - id: 50003 # 伤害 + 击退 + 撞墙触发壁咚晕眩(50005)
    durationType: Duration
    durationMs: 350
    preset: KNOCKBACK
    syncScope: AOIAll
    instantOp: { kind: Damage, school: Physical, base: 120, scaleAttr: Attack, scaleBps: 14000 }
    motion: { type: Knockback, dir: AwayFromCaster, distanceCm: 450, speedCmPerSec: 1300 }
    triggers:
      - { event: OnWallCollide, target: Self, subEffectIds: [50005] }

  - id: 50004 # 灼烧 DoT（带 debuff.element.fire，与冰/雷叠加自动触发混沌反应）
    durationType: Duration
    durationMs: 6000
    tickPeriodMs: 1000
    grantedTags: [debuff.burn, debuff.element.fire]
    stackScope: ByCaster
    stackPolicy: StackAndRefresh
    maxStacks: 3
    dispelCategory: Magic
    syncScope: TargetAndParty
    instantOp: { kind: Damage, school: Fire, base: 30, scaleAttr: Attack, scaleBps: 2500, capture: Snapshot }

  - id: 50005 # 壁咚眩晕（仅 Boss/PvP 纳入 10s 同组 DR.Stun）
    durationType: Duration
    durationMs: 1500
    preset: STUN
    drGroup: DR.Stun
    affectedByTenacity: true
    syncScope: AOIAll
    instantOp: { kind: Damage, school: Physical, base: 150 }
```

#### 示例 4：极寒新星 + 混沌反应 + GW2 领域联携（`Zone × Delivery`）
```yaml
skill:
  id: 1020102
  name: 极寒新星
  cooldownMs: 10000
  delivery: { type: CircleAOE, origin: Caster, radiusCm: 600, filter: Enemy, maxTargets: 10 }
  hitEffectIds: [50101, 50102]

tagReaction: # 配置在 table/状态反应.xlsx 中，全局生效
  - id: 70001
    name: 混沌
    triggerType: UnitTags
    requireDistinctTagPrefix: debuff.element
    requireDistinctCount: 2         # 任意 2 种属性异常同时存在即触发
    icdMs: 12000
    resultEffectId: 50801           # 混沌：承伤 +35%、精力与定力回复停滞 8s

  - id: 70002
    name: 烈焰附魔箭（火圈 × 弹道终结技）
    triggerType: ZoneDelivery
    zoneFieldTag: field.fire        # A 职业铺设的烈焰法阵
    deliveryFinisherTag: finisher.projectile # B 职业射出的箭矢/飞镖穿过火圈
    icdMs: 200
    appendHitEffectIds: [50004]     # 弹道命中时自动附加灼烧 DoT

  - id: 70003
    name: 烟雾群隐（烟雾圈 × 爆发终结技）
    triggerType: ZoneDelivery
    zoneFieldTag: field.smoke
    deliveryFinisherTag: finisher.blast
    icdMs: 3000
    areaResultEffectId: 50810       # 为圈内最多 10 名友军赋予 3s 群体隐身
```

#### 示例 5：T 定位守护光环与援护（去奶妈化：护甲+25% + 最高减伤 15% + 小队直连 + 援护转伤）
```yaml
aura:
  id: 60001
  auraGroup: aura.holy_protection
  radiusCm: 1000
  scanIntervalMs: 250
  lingerMs: 500
  includeSelf: true
  filter: Party                     # 小队直连 O(N) 跳过全图空间扫描
  maxTargets: 10
  disableOnOwnerDead: true
  disableOnBreak: true
  childEffectId: 50202              # Defense +25% & DamageReduceMax 15%（无群体刷血）
```

#### 示例 6：天赋/装备动态改写（`SkillModifier` —— 不复制技能 ID 直接增强烈焰冲锋）
```yaml
effect:
  id: 50901
  name: 天赋：炽热突袭
  durationType: Infinite
  syncScope: SelfOnly
  skillModifiers:
    - targetSkillId: 1010101
      cooldownDeltaMs: -2500
      rangeDeltaCm: 300
      damagePctAddBps: 2000
      extraHitEffectIds: [50103]    # 命中额外附带 3s 40% 最强减速
```

---

## 6. 与 `grain_game` 架构的无缝融合与落地蓝图

### 6.1 跨服务职责与零锁 Actor 边界

| 服务 / Actor | 状态所有权与职责 | 并发与协作边界 |
|---|---|---|
| **`apps/shared/table` & `apps/shared/combat`** | 静态只读目录编译产物（`SkillCatalog / EffectCatalog / AuraCatalog / StatePresetCatalog / ReactionCatalog`）与统一无锁 `combat.Engine` | `atomic.Pointer` 无锁热更（接入 `I07` etcd 广播）；启动/热更期强校验外键与触发环 |
| **`Game / PlayerActor`（新增 `ISkill` 模块）** | 嵌入 `iface.BasePlayerModule[model.CharSkills]`，独占持久化子模型 `CharSkills`（已学技能/等级、天赋被动、自定义技能链 `SkillChain`、快捷栏配置、长 CD 持久化） | 单写者无锁；登录/学技能/调整技能链时下发 `SkillProfileSnapshot` 给 `World / CombatActor` |
| **`World / CombatActor`** | 私有独占 `combat.Engine`：属性管线、`UnitStateTable`（6 层原子状态）、`Stamina/Poise/Empower` 资源与残心回收窗、`BuffStack`、`TagReaction` 引擎、`SkillModifier/Override`、`InputBuffer`（200ms 预输入）、`AuraManager`（含小队直连）、`MotionController`、`DRTracker`、`InCombat/Threat`、500ms `RewindBuffer`（支撑弹反 RTT 校准与延迟补偿）、本地事件总线 | 20Hz 固定 Tick（`CombatGASEngineTick`）；零业务锁；`CombatSnapshot` 完整序列化活跃 Buff/独立层数计时/光环成员与粘滞期/强制运动/定力精力/DR/进战状态以支撑 **E02 无损热移交** |
| **`World / RegionActor`** | 空间与碰撞权威：承载可拦截/反弹弹道、可被 `ZonePurge` 净化的地面法阵与 `SpawnObstacle` 动态实体墙（跨区交接复用版本号防重结算）、保留战斗区角色碰撞体支持战术堵门、对强制位移执行 3D NavMesh 碰撞裁决并返回 `WallHit/Land` 回调 | 单写者无锁；确保跨区移动/击飞/击落/路障权威一致 |
| **`Gate` + `Godot 4`** | 下行增量同步 `ActionMask`/`DefenseMask`（`uint64`）、按 `SyncScope` 裁剪的 Buff 摘要、定力/精力同步、强制运动权威参数与 `GameplayCue` | 契合 E03 位压缩预算；Godot 客户端实现受控置灰/解控与反击处决高亮、200ms 预输入缓冲、主动冲锋预测校正、被动击飞/击落/击退快进插值、客户端 `HitstopMs` 顿帧卡肉与百人同屏 `GameplayCue` 分级渲染预算 |

### 6.2 基于现有代码的全量分解与重构蓝图（无历史兼容包袱）

严格对照仓库现有代码进行逐文件盘点与手术式分解，彻底消灭双轨残留与胖文件（[apps/shared/combat/combat.go](../apps/shared/combat/combat.go) 当前 683 行、[gas.go](../apps/shared/combat/gas.go) 424 行），保持全业务零锁与单一数据源：

#### ① 现有模块与文件处置总表

| 现有文件 / 模块 | 现状问题诊断 | 重构处置方式 |
|---|---|---|
| [apps/shared/combat/combat.go](../apps/shared/combat/combat.go) (683 行) | 混杂怪物表、旧扁平 `SkillDef`、旧 `ActiveBuff`、硬编码 NPC 反击、道具 `ApplyItemEffect` 与复活逻辑 | **拆解重构并删除旧文件**：剥离怪物表至 `monster_catalog.go`；彻底删除旧 `ActiveBuff` 与 `SkillDef` 扁平伤害/治疗/加攻字段；道具效果合流至 `ApplyEffectByID` |
| [apps/shared/combat/gas.go](../apps/shared/combat/gas.go) (424 行) | 将 Tag、EffectDef、ActiveEffect、Dispel、BeginCast、TickGAS 揉在单文件且与 `combat.go` 双轨并存 | **拆解为高内聚单责文件**：`tags.go` / `state_table.go` / `effect_def.go` / `effect_runtime.go` / `timeline.go` / `reaction.go` |
| [apps/shared/combat/rewind.go](../apps/shared/combat/rewind.go) (173 行) | 已非常纯粹（500ms 12 帧定长环 + EWMA RTT + 250ms 钳制） | **保留并增强**：新增 `CalibrateDefensiveWindow` 支持弹反打铁/闪避帧 RTT 校准 |
| [apps/shared/combat/snapshot.go](../apps/shared/combat/snapshot.go) (204 行) | 序列化旧双轨 `buffs` + `gas_effects`，缺少定力/精力/运动/光环/DR/连线/进战 | **重构为单轨全态快照**：废除 `CombatBuffSnapshot`，覆盖全部新增运行态以维持 E02 无损热移交 |
| [apps/world/internal/scene/combat_actor.go](../apps/world/internal/scene/combat_actor.go) (406 行) | 硬编码 `defaultPlayerSkillIDs`；无技能档案同步、无高频动作输入（弹反/闪避/残心/受身）、无空间投送与增量推送 | **重构为薄调度壳**：接收 `CombatSyncSkillProfile`、承载高频动作指令、20Hz 驱动 `Engine.Tick` 并路由空间/增量推送与击杀回流 |
| [apps/world/internal/scene/region.go](../apps/world/internal/scene/region.go) / [behavior.go](../apps/world/internal/scene/behavior.go) / [npc_ai.go](../apps/world/internal/scene/npc_ai.go) | 无通用弹道/法阵/动态墙体实体；`behavior` 未同步 Z/Yaw 与状态掩码；`NPCAgent` 仅有简单扣血仇恨 | ① 新增 `scene/spatial_effect.go` 统一承载可拦截/反弹弹道、可净化法阵与 `SpawnObstacle` 实体墙跨区交接；② `behavior` 同步 `Z`/`Yaw` 并用 `ActionMask`/`DefenseMask` 门禁移动、跳跃与穿人；③ `NPCAgent` 对接统一 `ThreatOp`（嘲讽复制第一仇恨 +10%、脱战清仇）与 `InCombat` |
| [apps/game/internal/player_model/character.model.go](../apps/game/internal/player_model/character.model.go) | 仅有 7 个子模型，缺少 `CharSkills`；玩家技能学习未持久化，重启丢失 | 新增 `CharSkills` 嵌套子模型（`learned`/`talents`/`chains`/`longCooldowns`），执行 `make model` 自动接入增量 `$set` 落盘 |
| [apps/game/internal/iface/](../apps/game/internal/iface/) & [impl/](../apps/game/internal/impl/) & [gameplay_dispatch.go](../apps/game/internal/gameplay_dispatch.go) | 缺少 `ISkill` 模块；`gameplay_dispatch.go` 代理所有战斗 RPC；[use_handlers.go](../apps/game/internal/impl/bag/use_handlers.go) 硬编码传 `HealAmount/BuffAttackBonus` | ① 新增 `iface/iskill.go` + `impl/skill/`（`BasePlayerModule[model.CharSkills]`）承接学习/天赋/技能链持久化与 RPC；② 消耗品改为经 `CombatEffectID` 走统一 `CombatApplyEffectByID`；③ `gameplay_dispatch.go` 瘦身，剥离养成 RPC 归位 `impl/skill` |
| [apps/shared/table/skill_table.go](../apps/shared/table/skill_table.go) & [2table.go](../apps/shared/table/2table.go) | 仅旧扁平 `技能.xlsx` 与道具 `效果.xlsx` | 升级 `技能.xlsx`，新增 `状态预设.xlsx` / `战斗效果.xlsx` / `光环.xlsx` / `状态反应.xlsx`，`make table` 生成并在 `check()` 强校验外键、环路与去奶妈红线 |
| [proto/file/ret/combat.proto](../proto/file/ret/combat.proto) / [move.proto](../proto/file/ret/move.proto) / [inner/world.proto](../proto/file/inner/world.proto) | `CastSkill` 仅单目标无朝向/时间戳；全部战斗 RPC 绕道 `ROUTE_PLAYER`；无增量推送与状态掩码 | 按 `10700..10799` 号段分离“低频养成 `ROUTE_PLAYER`”与“高频动作战斗 `ROUTE_AVATAR`”，补全 `CombatAction`、`CombatEventPush` 与单轨 `CombatSnapshot`，执行 `make proto` |

#### ② `apps/shared/combat/` 17 文件高内聚分解目录（单文件职责纯粹 < 350 行）

```text
apps/shared/combat/
├── types.go              # 全量强类型枚举与常量（ActionFlag/DefenseFlag/AttackForm/BypassFlag/SyncScope/FinisherMode/DRGroup/DispelCategory 等，零魔法值）
├── tags.go               # 层级 GameplayTag 常量、前缀匹配与引用计数 TagContainer
├── state_table.go        # UnitStateTable（64位 ActionMask/DefenseMask 引用计数、行为接管优先级槽、CueAnimOverride 槽、单标签免疫查询）
├── attr_pipeline.go      # AttrPipeline（通用分层公式、SlowMax 最强减速+保底移速、DamageReduceMax 最高减伤、护盾按最快到期优先消耗）
├── resources.go          # Stamina 精力与 800ms 残心回收窗、Poise 定力/破防条与 Broken/Executable 状态机、EmpowerResource 杀意/战意多档资源
├── motion.go             # MotionController（7通道强制运动：Attach/SlamDown/Dash/Airborne/Knockback/Knockdown+TechRoll/Pull矢量和、NavMesh碰撞与回调）
├── effect_def.go         # SkillDef/EffectDef/AuraDef/DeliveryDef/SkillModifierDef/TagReactionDef/StatePresetDef 只读结构与 atomic.Pointer 热更 Catalog
├── effect_runtime.go     # ActiveEffect 运行态：6种叠层（含独立层计时队列 & HighestMagnitudeWins 挂起顶替）、2种掉层、10s同组三档DR、韧性、驱散、SkillModifier/Override 聚合
├── reaction.go           # 本地无锁 CombatEventBus（MaxTriggerDepth=8 熔断，noReflect 守卫）+ TagReaction（UnitTags 混沌/碎冰 + ZoneDelivery 领域终结技联携）
├── aura.go               # AuraManager（空间 Diff 扫描 + Party/Raid O(N) 直连短路 + 500ms 粘滞 + 同类高优顶替 + 宿主死亡秒收）
├── delivery.go           # TargetSelector（默认AOE上限10、Split分摊、FromBehind背刺、Gaze看眼）+ ShapeAOE/Chain/SpatialProjectile(拦截反弹)/GroundZone(净化)/Obstacle/Tether
├── pipeline.go           # 统一结算管线：AttackForm形态克制（打铁+RTT校准/识破/跳踩/闪避）→ 圆桌/朝向/格挡 → 减伤/援护转伤/护盾 → 扣血/破定/锁血 → InCombat/纯伤害仇恨 → 事件与反应
├── timeline.go           # 无 GCD 施法状态机（Windup/Impact/Channel/CancelWindow/Recovery）+ 200ms 单槽 InputBuffer 预输入 + 技能链推演
├── engine.go             # Engine 薄门面（单位生命周期、20Hz Tick、Cast/ActionInput/ApplyEffectByID/Respawn 入口装配）
├── monster_catalog.go    # 野外怪物/Boss 默认配置与 table.MonsterTable 查询（从原 combat.go 剥离）
├── rewind.go             # 500ms 12帧定长环形历史 + EWMA RTT + 防御动作（弹反/闪避）RTT 窗口校准
└── snapshot.go           # 单轨 CombatSnapshot 导入导出（全状态无损适配 E02 Live Handover）
```

#### ③ 跨服务路由切分与道具合流设计

```mermaid
flowchart LR
    Client["Godot 4 / Robot"] -->|"低频养成 RPC (ROUTE_PLAYER)<br/>10700 LearnSkill / 10705 SaveSkillChain<br/>10706 SetTalents / 10707 GetSkillProfile"| Gate["Gate (SessionActor)"]
    Client -->|"高频战斗 RPC (ROUTE_AVATAR)<br/>10701 SelectTarget / 10702 CastSkill<br/>10708 CombatAction / 10703 Respawn"| Gate
    Gate -->|"低频养成"| Player["Game / PlayerActor<br/>impl/skill (CharSkills gsgen)"]
    Player -->|"CombatSyncSkillProfile (Tell)"| Combat["World / CombatActor<br/>无锁 combat.Engine (20Hz)"]
    Player -->|"消耗品 UseItem → CombatApplyEffectByID"| Combat
    Gate -->|"高频直连 (带 conn_gen 校验)"| Avatar["World / AvatarActor"]
    Avatar -->|"同 World 零跨服转发"| Combat
    Combat -->|"位移/弹道/法阵/墙体/碰撞裁决"| Region["World / RegionActor"]
    Combat -->|"CombatEventPush (按 SyncScope 裁剪)"| Gate
    Combat -->|"异步 CombatPlayerEvent (击杀/死亡)"| Player
```

- **高频零绕路**：将 `CastSkill`、`CombatAction`（弹反/格挡/闪避/残心/受身/取消读条）与 `SelectTarget` 按 [server-design.md](server-design.md#请求路由与属性同步) 既定目标从 `ROUTE_PLAYER` 迁至 `ROUTE_AVATAR` 直达同 World `CombatActor`，消灭高频打铁跨 `Game` 的多余网络跳；击杀掉落/任务/赛季榜通过异步 `CombatPlayerEvent` 回流 `PlayerActor`；
- **消耗品彻底合流**：[table/效果.xlsx](../table/效果.xlsx) 为药水/药剂配置 `combatEffectId`（指向 `table/战斗效果.xlsx`），[use_handlers.go](../apps/game/internal/impl/bag/use_handlers.go) 改调 `CombatApplyEffectByID`，彻底删除旧 `CombatApplyItemEffect` 专用结构，自动继承禁物、禁疗、叠层、热移交与状态同步。

#### ④ 持久化模型（`CharSkills`）与 Protobuf / 配表边界

1. **`Character` 新增 `CharSkills` 嵌套子模型**（[character.model.go](../apps/game/internal/player_model/character.model.go)）：
   - `learned *gsmodel.DMap[uint32, uint32]`（`skillID -> level`）；
   - `talents *gsmodel.DMap[uint32, bool]`（激活的天赋/铭文 `EffectID` 集合）；
   - `chains *gsmodel.DMap[uint32, *CharSkillChain]`（玩家自定义技能链槽位 `slot -> skillIDs`）；
   - `longCooldowns *gsmodel.DMap[uint32, int64]`（大招等长 CD 持久化到期 UnixMs，防重登刷 CD）；
   - 遵循 `AGENTS.md` 数据独占修改红线：仅 `impl/skill` 可经 `m.Data()` 写入 `CharSkills`，`iface.ISkill` 对外仅暴露只读值快照 `SkillProfileSnapshot`。
2. **Protobuf 契约增量**（`CombatService` 号段 `10700..10799`）：
   - `CastSkill.Request` 扩充 `aim_x`、`aim_y`、`aim_yaw`、`charge_ms`、`client_ts_ms`、`chain_slot`；
   - 新增 `CombatAction`（`10708`：`action_type` 覆盖 `Parry / BlockStart / BlockEnd / Dodge / KiPulse / TechRoll / CancelCast` + `aim_yaw` + `client_ts_ms`）；
   - 新增 `CombatEventPush`（`10709`，`is_push: true`：批量下发多目标受击/破防/弹反叮声/顿帧 `hitstop_ms`/裁剪 Buff 列表/强制运动参数/Cue 事件）；
   - `SpatialBody` 与 `Move.Nearby` 新增 `z`、`yaw`、`action_mask`、`defense_mask`、`poise`/`max_poise`、`stamina`/`max_stamina`。
3. **Excel 配表加载期静态强校验（`table.Reload` Fail-Fast）**：
   - `SkillTable` 引用的全部效果 ID 必存在于 `CombatEffectTable`；
   - `CombatEffectTable` 引用的 `preset` 必存在于 `StatePresetTable`、`auraId` 必存在于 `AuraTable`、`triggers.subEffectIds` 必存在且拒绝 `0-ICD` 必触发静态死环；
   - `AuraTable` 引用的 `childEffectId` 必为 `DurationTypeInfinite`；
   - **去奶妈规则静态守卫**：`check()` 校验玩家主动/光环技能不得对友方目标配置常规群体 `Heal` 算子（仅允许自身自愈、消耗品药水或显式标记的副本场景机关），从配表源头守住设计红线。

### 6.3 核心 Go 数据结构草案

```go
type ActionFlag uint64

const (
	ActionNoMove ActionFlag = 1 << iota
	ActionNoTurn
	ActionNoJump  // 封轻功 / 禁跳
	ActionNoMount // 禁骑乘
	ActionNoBasicAttack
	ActionNoCastActive
	ActionNoCastMovement
	ActionNoCastCleanse
	ActionNoUseItem
	ActionNoPassive
	ActionBreakChannel
)

type DefenseFlag uint64

const (
	DefenseUntargetable DefenseFlag = 1 << iota
	DefenseInvulnerable
	DefenseEvade        // 闪避无敌帧（触发 OnEvadeHit）
	DefensePerfectParry // 精准弹反打铁窗（触发 OnParrySuccess）
	DefenseBlocking     // 普通举盾格挡
	DefenseUnstoppable  // 霸体（完全免疫硬控与强制位移）
	DefenseImmuneCC     // 全免控
	DefenseImmunePhysical
	DefenseImmuneMagic
	DefenseImmuneTrue
	DefenseStealth
	DefenseTrueSight
	DefenseUndying
	DefenseNoUnitCollision // 穿人破堵门
	DefenseIgnoreTerrain
	DefenseHealBlock
	DefenseBlind
	DefenseGroundProtect // 倒地扫地保护
)

type AttackForm uint8

const (
	AttackFormNormal AttackForm = iota
	AttackFormThrust // 突刺危招（可识破）
	AttackFormSweep  // 下段横扫（跳跃离地免疫、可踩头）
	AttackFormGrab   // 抓投危招（破格挡/弹反，须闪避）
	AttackFormBurst  // 蓄力红光（可妖反/打断）
)

type SyncScope uint8

const (
	SyncScopeSelfOnly SyncScope = iota
	SyncScopeTargetAndParty
	SyncScopeAOIAll
)

type FinisherMode uint8

const (
	FinisherFullLock    FinisherMode = iota // 1v1 / 小怪锁位处决演出
	FinisherOpenStagger                     // Boss 战开放倒地失衡窗口，不无敌防坑队友
)
```

### 6.4 分阶段重构实施、验证命令与验收路线（对应 Roadmap S01–S04）

| 编号 | 精确改造范围 | 必跑验证与核心验收标准 |
|---|---|---|
| **S01（已完成）** | **拆解重构 `apps/shared/combat/` 核心引擎**：将 `combat.go`+`gas.go` 拆分为 `types.go`/`tags.go`/`state_table.go`/`attr_pipeline.go`/`resources.go`/`motion.go`/`effect_def.go`/`effect_runtime.go`/`reaction.go`/`pipeline.go`/`timeline.go`/`engine.go`/`monster_catalog.go` 并增强 `rewind.go` 与单轨 `snapshot.go`；彻底删除旧 `ActiveBuff` 与 `SkillDef` 扁平字段 | `go build ./apps/...`、`go vet -structtag=false ./apps/... ./tools/rpcgen/...`、`go test -race -count=1 ./apps/... ./tools/rpcgen/...` 与 0 业务锁审计全部通过（见 [s01_engine_test.go](../apps/shared/combat/s01_engine_test.go)） |
| **S02（已完成）** | **投送层、空间载体、光环引擎与 E02 无损热移交**：落地 [delivery.go](../apps/shared/combat/delivery.go)、[aura.go](../apps/shared/combat/aura.go)、单轨全态 [snapshot.go](../apps/shared/combat/snapshot.go)（彻底废除旧 `CombatBuffSnapshot`）与 [spatial_effect.go](../apps/world/internal/scene/spatial_effect.go)；改造 [world.proto](../proto/file/inner/world.proto)/[scene.go](../apps/world/internal/scene/scene.go)/[behavior.go](../apps/world/internal/scene/behavior.go)/[npc_ai.go](../apps/world/internal/scene/npc_ai.go)/[combat_actor.go](../apps/world/internal/scene/combat_actor.go) 接入 `TargetSelector`（AOE 默认 10 人/`Split`/`Gaze`）、弹道拦截反弹、领域联携、`Tether` 连线、实体墙、小队直连光环、`SyncScope` 裁剪、移动门禁与统一仇恨 | `make proto`、`go build ./apps/...`、`go vet -structtag=false ./apps/... ./tools/rpcgen/...`、全仓 44+ 包 `go test -race -count=1` 与 0 业务锁审计全部通过（见 [s02_delivery_aura_test.go](../apps/shared/combat/s02_delivery_aura_test.go) 与 [spatial_effect_test.go](../apps/world/internal/scene/spatial_effect_test.go)） |
| **S03（已完成）** | **三层配表、`PlayerActor.ISkill` 与消耗品合流**：新增 [状态预设.xlsx](../table/状态预设.xlsx)/[状态反应.xlsx](../table/状态反应.xlsx)/[战斗效果.xlsx](../table/战斗效果.xlsx)/[光环.xlsx](../table/光环.xlsx) 并升级 [技能.xlsx](../table/技能.xlsx)/[效果.xlsx](../table/效果.xlsx) 与 `apps/shared/table/*`；落地无锁 `atomic.Pointer` 目录编译器 [catalog.go](../apps/shared/combat/catalog.go)；在 [character.model.go](../apps/game/internal/player_model/character.model.go) 新增 `CharSkills` 并落地 [iskill.go](../apps/game/internal/iface/iskill.go) + [impl/skill/skill.go](../apps/game/internal/impl/skill/skill.go)；[use_handlers.go](../apps/game/internal/impl/bag/use_handlers.go) 消耗品合流至 `CombatApplyEffectByID`；[gameplay_dispatch.go](../apps/game/internal/gameplay_dispatch.go) 完成技能养成同步并配置 6 个零代码示范技能/反应/天赋 | `make model && make table && make proto` + `go build ./apps/...` + `go vet -structtag=false ./apps/... ./tools/rpcgen/...` + 全仓 44+ 包 `go test -race -count=1` 与 0 业务锁审计全部通过（见 [table_test.go](../apps/shared/table/table_test.go)、[s03_catalog_test.go](../apps/shared/combat/s03_catalog_test.go) 与 [skill_module_test.go](../apps/game/internal/skill_module_test.go)） |
| **S04（已完成）** | **高频直连路由、协议增量推送与 Godot 4 客户端闭环**：切分 `CombatService` 低频 `ROUTE_PLAYER` 与高频 `ROUTE_AVATAR`（[session.go](../apps/gate/internal/session.go)/[behavior.go](../apps/world/internal/scene/behavior.go) 严格复验 `conn_gen` 代次，异步 `CombatPlayerEvent` 回流 [player_impl.go](../apps/game/internal/player_impl.go)）；落地 `CombatAction`（`10708`）与按 `SyncScope` 裁剪的 `CombatEventPush`（`10709`）及 `SpatialBody`/`Move.Nearby` 状态掩码扩展；更新 [client/wire.gd](../client/wire.gd)/[network.gd](../client/network.gd)/[main.gd](../client/main.gd)/[wire_test.gd](../client/wire_test.gd) 落地精力定力条、受控置灰/弹反与处决高亮、200ms 预输入、主动冲锋预测、被动击飞/击落/击退快进插值、`HitstopMs` 顿帧与百人同屏 Cue 分级渲染预算 | `make proto` + `go build ./apps/...` + `go vet -structtag=false ./apps/... ./tools/rpcgen/...` + 全仓 44+ 包 `go test -race -count=1`（含 [direct_combat_test.go](../apps/gate/internal/direct_combat_test.go) 与 [s04_combat_push_test.go](../apps/world/internal/scene/s04_combat_push_test.go)）+ 0 业务锁审计与 GDScript 静态符号校验全部通过（宿主机 Windows Godot `--check-only` / `wire_test.gd` 待宿主机运行复核） |
