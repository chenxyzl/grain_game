# MMORPG 背包与道具系统架构设计

本文记录 `grain_game` 背包与道具系统的完整领域架构、业界参考取舍、核心数据结构、可插拔道具使用注册表、堆叠与容错语义、持久化模型、RPC 协议及扩展指南。

## 1. 背景与业界主流设计取舍

早期原型版背包仅以 `map[uid]{uid, templateId, count}` 扁平存储，存在四类典型短板：
1. **无道具分类体系**：只能通过 `Slot != ""` 隐式猜测是否为装备，无法表达品质、子类、绑定策略、行为标志、冷却组和过期规则；
2. **无逻辑分包隔离**：装备、材料、任务道具挤在同一容量上限中，刷怪掉落材料易堵死主背包导致无法领奖或换装；
3. **无道具使用与策略扩展机制**：药水、宝箱、货币袋、扩容卷轴、坐骑契约缺少统一 `UseItem` 管线，若直接写 `switch templateID` 会导致背包模块随玩法膨胀失控；
4. **堆叠与批量容错隐患**：超 `MaxStack` 入包会突破单格堆叠上限，绑定/限时道具缺少合堆隔离，邮件批量领奖仅按“附件条数”粗略估算空位。

参考业界主流 MMORPG 服务端设计（TrinityCore/MaNGOS 的静态模板 + 实例分离、FFXIV/魔兽的逻辑分包与绑定/加锁标志、原神/主流 Go 游戏服的 Strategy Handler Registry 与单写者 Actor 无锁容器），本系统确立了以下架构原则：

| 设计维度 | 备选方案 | 本项目采用方案 | 决策理由 |
|---|---|---|---|
| **存储寻址** | 固定长度槽位数组 `[N]*Item` | **63 位 Snowflake `ItemUID` 原生 `int64` Map（`DMap[int64, *CharItem]`）+ 逻辑分包字段 `bagType`** | 消除槽位移动时的大量 BSON 全数组重写；`gsgen` 支持单条 `bag.items.<uid>` 细粒度增量 `$set`/`$unset`；客户端排序由服务端确定性规则输出，无“空洞碎片”维护负担 |
| **容器划分** | 物理多表 / 多集合 | **单 `CharBag` 子模型 + `BagType` 逻辑分包 + `capacities` 独立上限** | 保持单角色单 MongoDB 文档原子落盘（乐观锁 `saveVersion` 覆盖全部子包）；主背包/材料袋/任务袋互不挤压容量且支持按 `BagType` 永久扩容 |
| **道具使用分发** | 巨型 `switch category/templateId` | **三级策略注册表 `UseRegistry`（`EffectType` 特例覆盖 -> `SubType` 细分类主力 -> `Category` 大类兜底）+ 两阶段 `ItemUseHandler`** | 严格遵守开闭原则（OCP）：按 `CC_SS_NNNN` 模板 ID 直接反推大类与细分类，新增道具子类（如 `207_xxxx` 传送卷轴）只需注册 `ItemUseHandler`，零修改 `Bag` 核心代码 |
| **并发与所有权** | 背包级 `sync.RWMutex` | **`PlayerActor` 单写者无锁模块（`BasePlayerModule[model.CharBag]`）** | `Bag` 仅由归属 `PlayerActor` 串行访问，零业务锁；`IBag` 仅对外暴露不可变值快照 `BagItem`，严禁泄露 `*model.CharBag` 或 `*gsmodel.DMap` 指针 |
| **限时道具清理** | 每帧全量扫描 / 独立定时协程 | **Lazy 强校验 + `OnTickFun` 低频巡检（10s）+ `hasTimedItems` 短路标记** | 无限时道具时 `OnTickFun` 为 O(1) 零开销；存在限时道具时每 10 秒清理并落 `item_expire` 流水；使用/穿戴/整理瞬间亦强制校验防边界穿透 |

## 2. 模块边界与职责划分

```mermaid
flowchart LR
    Client["Godot / Robot / Admin"] -->|"InventoryService RPC (10600..10607)"| BagRPC["impl/bag (InventoryServiceServer)"]
    BagRPC --> BagCore["Bag Core (CharBag / 分包 / 堆叠 / 过期 / 冷却)"]
    BagCore --> Registry["UseRegistry (Effect -> Category)"]
    Registry --> HEquip["EquipItemHandler"]
    Registry --> HCombat["Heal / Buff Handler"]
    Registry --> HWallet["GrantCurrencyHandler"]
    Registry --> HLoot["LootBoxHandler"]
    Registry --> HMount["UnlockMountHandler"]
    Registry --> HExpand["ExpandBagHandler"]
    HEquip -->|"iface.IEquip"| EquipMod["impl/equip (CharEquip)"]
    HWallet -->|"iface.IWallet"| WalletMod["impl/wallet (CharWallet)"]
    HLoot -->|"iface.IBag + IWallet"| BagCore
    HMount -->|"iface.IMount"| MountMod["impl/mount (CharMounts)"]
    HCombat -->|"ClientCall.ApplyCombatEffect"| WorldCombat["World CombatActor"]
    BagCore -->|"item_add / item_use / item_discard / item_expire"| EventLog["eventlog (item.log JSONL)"]
```

- **[iface/item_types.go](../apps/game/internal/iface/item_types.go)** & **[iface/item_use.go](../apps/game/internal/iface/item_use.go)** & **[iface/ibag.go](../apps/game/internal/iface/ibag.go)**：定义道具分类枚举、只读模板结构、不可变快照 `BagItem`、错误码、`ItemUseHandler` 契约与 `IBag` 接口。
- **[impl/bag](../apps/game/internal/impl/bag/bag.go)**：独占 `CharBag` 子模型，负责分包容量、精准堆叠/拆堆、批量原子预检、整理/拆分/加锁/丢弃、定时过期清理、持久化冷却、可插拔 `UseRegistry`（[use_registry.go](../apps/game/internal/impl/bag/use_registry.go) / [use_handlers.go](../apps/game/internal/impl/bag/use_handlers.go)）以及全部 `InventoryServiceServer` RPC（[rpc.go](../apps/game/internal/impl/bag/rpc.go)）。
- **[impl/equip](../apps/game/internal/impl/equip/equip.go)**：纯粹聚焦 `CharEquip` 装备槽位状态机（穿戴、卸下、换装回包、穿戴绑定 `BindOnEquip`、属性汇总 `ComputeProfile`），仅通过 `iface.IBag` 协作。
- **[mail_service.go](../apps/game/internal/mail_service.go)**：领取邮件附件前调用 `IBag.CanAddBatch` 做精确分包与堆叠容量预检，再原子标记邮件已领并调用 `IBag.AddItemsBatch` 发放，彻底杜绝半途包满丢物。
- **[apps/shared/combat](../apps/shared/combat/combat.go)** & **[apps/world/internal/scene/combat_actor.go](../apps/world/internal/scene/combat_actor.go)**：处理消耗品 `CombatApplyItemEffect`（回血/加攻 Buff），支持死亡拦截与满血拒绝，确保药水不被白白消耗。

## 3. 结构化模板 ID（`CC_SS_NNNN`）与静态配表体系

静态道具定义（`iface.ItemTemplate`）在运行期只读，与玩家动态实例（`model.CharItem`）严格分离，采用**结构化十进制模板 ID** 统一编码大类与细分类（单一数据源位于 [item_id.go](../apps/shared/table/item_id.go)）：

```text
  CC       SS       NNNN
[大类]  [细分类]  [具体子ID]
100万位  万~十万位  个~千位（0001~9999）
```

- **`ItemCategoryOf(tid) = tid / 1_000_000`**：100 万位决定道具大类（`1..99`）；
- **`ItemSubTypeOf(tid) = tid / 10_000`**：全局唯一细分类编码（`CC*100 + SS`，避免不同大类子类碰撞）；
- **`ItemSeqOf(tid) = tid % 10_000`**：细分类内具体子 ID（`0001..9999`，每个细分类支持 9,999 种道具）；
- **零查表 O(1) 反推与加载期位数强校验**：拿到任意 `templateID` 无需查表即可直接识别大类、细分类与默认分包；`table.Reload()` 在 `afterLoad()` 自动调用 `ValidateItemTemplateID(id)` 强校验位数与合法区间（拒绝漏敲 0 等策划误填），并自动填充 `Category`/`SubType`，无需在 `物品.xlsx` 中重复维护这两列。

### 3.1 大类（`ItemCategory`）、细分类（`ItemSubType`）与默认分包（`BagType`）

| 号段 (`CC_SS_NNNN`) | `ItemCategory` | 全局 `ItemSubType` (`tid / 10_000`) | 默认逻辑分包 `BagType` | 默认容量 / 扩容上限 |
|---|---|---|---|---|
| `1_xx_xxxx` | `ItemCategoryEquipment(1)` | `101` 武器、`102` 防具、`103` 战靴、`104` 饰品 | `BagMain(1)` 主背包 | 40 / 120 |
| `2_xx_xxxx` | `ItemCategoryConsumable(2)` | `201` 生命药水、`202` 增益药剂、`203` 货币袋、`204` 宝箱、`205` 坐骑契约、`206` 扩容卷轴 | `BagMain(1)` 主背包 | 40 / 120 |
| `3_xx_xxxx` | `ItemCategoryMaterial(3)` | `301` 打造材料 | `BagMaterial(2)` 材料袋 | 60 / 200 |
| `4_xx_xxxx` | `ItemCategoryQuest(4)` | `401` 任务信物 | `BagQuest(3)` 任务袋 | 30 / 60 |
| `5_xx_xxxx` | `ItemCategoryCurrency(5)` | 预留大资产统一货币号段 | `BagMain(1)` 主背包 | 40 / 120 |

### 3.2 品质、绑定、行为位掩码与过期策略

- **品质 `ItemQuality`**：`Common(1)` 白 / `Uncommon(2)` 绿 / `Rare(3)` 蓝 / `Epic(4)` 紫 / `Legendary(5)` 橙，用于排序展示（高品质优先）与掉落规则。
- **绑定策略 `ItemBindType`**：
  - `BindNone(0)`：不绑定；
  - `BindOnPickup(1)`：拾取/发放进入背包瞬间自动置 `Bound = true`（如任务道具、宝箱、扩容卷轴）；
  - `BindOnEquip(2)`：穿戴进入 `CharEquip` 时置 `Bound = true`，卸下回包后仍保持绑定。
- **行为标志位 `ItemFlags`（bitmask）**：
  - `FlagTradeable`（可交易/拍卖/邮寄）、`FlagDiscardable`（可丢弃，任务道具不置此位）、`FlagSellable`（可售店）、`FlagBatchUsable`（允许 `UseItem` 传 `count > 1` 批量使用，如金币袋/补给箱/扩容卷轴；药水类不置此位防止误吞）、`FlagCombatUsable`（战斗中可用）。
- **过期模式 `ItemExpireType`**：
  - `ExpireNone(0)` 永不过期；
  - `ExpireDuration(1)` 按 `ObtainTime + ExpireDurationSec` 计算绝对过期 Unix 秒；
  - `ExpireFixedTime(2)` 使用配置表固定截止 Unix 秒。

### 3.3 Excel 配表驱动与热更（`table/*.xlsx` + `apps/shared/table`）

静态道具、使用效果与宝箱掉落包已全面接入仓库 `table/` 目录下的 Excel 配置表，遵循 [table/_模板.xlsx](../table/_模板.xlsx) 的前 6 行表头规范、`总表-分表` 自动合并规范及 `表名=Sheet名` 中文别名映射规范：

| Excel 文件 | Sheet 结构 | 职责与关联 |
|---|---|---|
| [table/别名.xlsx](../table/别名.xlsx) | `品质`、`分包类型`、`绑定类型`、`过期类型` | 策划可直接填写中文别名（如 `紫`、`主背包`、`装备绑定`、`不限时`），加载期自动翻译为对应枚举数值 |
| [table/物品.xlsx](../table/物品.xlsx) | `物品`（总表 Schema）+ `物品-装备`、`物品-消耗品`、`物品-材料`、`物品-任务` | 分表自动合并至 `ItemTable`，重复 ID 或非法号段立即报错；无需填写 `category`/`subType` 列（由 `CC_SS_NNNN` ID 自动推导）；`effectId` 强关联 `效果.xlsx` |
| [table/效果.xlsx](../table/效果.xlsx) | `效果` | 定义道具使用效果类型（`equip`/`heal`/`buff`/`grant_currency`/`expand_bag`/`loot_box`/`unlock_mount`）及数值/字符串参数；`loot_box` 的 `param1` 强关联 `掉落包.xlsx` |
| [table/掉落包.xlsx](../table/掉落包.xlsx) | `掉落包` | 定义宝箱奖励金币、钻石与物品列表（格式 `tid\|count\|bound&...`），加载期解析为 `DropEntry` 并校验每个 `tid` 在 `物品.xlsx` 中存在 |

- **加载与热更链路**：
  1. [config/base.toml](../config/base.toml) 声明 `tableDir = "table"`（支持 `GRAIN_TABLE_DIR` 覆盖，并自动兼容从 `bin/` 目录启动时按配置文件反推仓库根目录）；
  2. [apps/game/cmd/main.go](../apps/game/cmd/main.go) 启动时调用 `table.Reload(config.TableDir())`，依次执行 `load`（分表合并 + 别名解析 + `gsgen` `UnmarshalJSON`）→ `afterLoad`（时间格式与掉落串解析）→ `check`（跨表外键完整性校验，任一错误 Fail-Fast 拒绝启动且不覆盖旧快照）；
  3. [iface/item_catalog.go](../apps/game/internal/iface/item_catalog.go) 通过 `atomic.Pointer` 缓存当前 `*table.Table` 编译后的只读 `map[uint64]ItemTemplate`，`Bag` 运行期通过 `iface.ActiveItemTemplates()` 无锁 O(1) 读取；当运行期再次调用 `table.Reload(dir)` 时，所有在线 `PlayerActor` 的背包无需重启即可立即生效新表参数（单测未加载 Excel 时回退 `DefaultItemTemplates()`）。
- **表结构变更流程**：修改 `apps/shared/table/*_table.go` 后执行 `make table` 自动生成 `*.gen.go`。

### 3.4 内置道具目录（对应 `table/物品.xlsx`）

| 模板 ID (`CC_SS_NNNN`) | 常量名 | 名称 | 大类 / 细分类 | 分包 | 最大堆叠 | 路由处理器 / 效果参数 |
|---|---|---|---|---|---|---|
| `1010001` | `TplIronSword` | Iron Sword（铁剑） | 装备(1) / 武器(101) | `BagMain` | 1 | `Category(1)` → `EquipItemHandler`（ATK+30, WeaponModel=2, BoE） |
| `1010002` | `TplFrontierGreatsword` | Frontier Greatsword（边境大剑） | 装备(1) / 武器(101) | `BagMain` | 1 | `Category(1)` → `EquipItemHandler`（ATK+75, WeaponModel=5, BoE） |
| `1020001` | `TplScoutArmor` | Scout Armor（侦察护甲） | 装备(1) / 防具(102) | `BagMain` | 1 | `Category(1)` → `EquipItemHandler`（MaxHP+300, DEF+20, BoE） |
| `1030001` | `TplRangerBoots` | Ranger Boots（游侠战靴） | 装备(1) / 战靴(103) | `BagMain` | 1 | `Category(1)` → `EquipItemHandler`（SPD+80, BoE） |
| `1040001` | `TplGuardianRing` | Guardian Ring（守护之戒） | 装备(1) / 饰品(104) | `BagMain` | 1 | `Category(1)` → `EquipItemHandler`（MaxHP+150, ATK+20, DEF+15, BoE） |
| `2010001` | `TplHealthPotion` | Health Potion（生命药水） | 消耗品(2) / 药水(201) | `BagMain` | 20 | `SubType(201)` → `HealItemHandler`（HP+250，CD 组 `potion_hp` 3s） |
| `2020001` | `TplFuryElixir` | Fury Elixir（狂怒药剂） | 消耗品(2) / 药剂(202) | `BagMain` | 20 | `SubType(202)` → `BuffItemHandler`（ATK+35 持续 30s，CD 组 `elixir_atk` 10s） |
| `2030001` | `TplGoldPouch` | Gold Pouch（金币袋） | 消耗品(2) / 货币袋(203) | `BagMain` | 99 | `SubType(203)` → `GrantCurrencyHandler`（+100 Gold，支持批量使用） |
| `2040001` | `TplSupplyChest` | Frontier Supply Chest（边境补给箱） | 消耗品(2) / 宝箱(204) | `BagMain` | 20 | `SubType(204)` → `LootBoxHandler`（掉落包#1：2x生命药水 + 150 Gold，支持批量） |
| `2050001` | `TplWarhorseWhistle` | Warhorse Whistle（战马契约） | 消耗品(2) / 坐骑契约(205) | `BagMain` | 1 | `SubType(205)` → `UnlockMountHandler`（解锁 2 号坐骑重甲战马） |
| `2060001` | `TplBagExpansionScroll` | Bag Expansion Scroll（扩容卷轴） | 消耗品(2) / 扩容(206) | `BagMain` | 10 | `SubType(206)` → `ExpandBagHandler`（`BagMain` 永久 +8 格，上限 120，支持批量） |
| `3010001` | `TplWolfPelt` | Wolf Pelt（狼皮） | 材料(3) / 打造素材(301) | `BagMaterial` | 20 | 不可使用 |
| `4010001` | `TplPatrolOrders` | Frontier Patrol Orders（边境巡逻密令） | 任务(4) / 任务信物(401) | `BagQuest` | 1 | 拾取绑定、不可丢弃、不可使用 |

## 4. 可插拔道具使用注册表与两阶段执行管线

### 4.1 三级策略注册与查找规则（`UseRegistry`）

`UseRegistry` 维护三级无锁映射（[use_registry.go](../apps/game/internal/impl/bag/use_registry.go)）：
1. `byEffect map[ItemUseEffectType]ItemUseHandler`：可选特例效果覆盖（同一细分类中某个特殊道具需走独立逻辑时优先命中）；
2. `bySubType map[ItemSubType]ItemUseHandler`：**细分类主力映射**（按 `tid / 10_000` 匹配，如 `201` 药水 → `HealItemHandler`、`204` 宝箱 → `LootBoxHandler`）；
3. `byCategory map[ItemCategory]ItemUseHandler`：**大类兜底映射**（按 `tid / 1_000_000` 匹配，如 `1` 装备大类 → `EquipItemHandler`，覆盖全部武器/防具/战靴/饰品子类）。

查找顺序：`Resolve(tpl)` 依次检查 `UseEffect.Type` → `ResolvedSubType()` → `ResolvedCategory()`，均未命中返回 `ErrItemNotUsable`。

### 4.2 两阶段原子执行与失败回滚时序

```mermaid
sequenceDiagram
    participant C as Client
    participant B as Bag.Use
    participant R as UseRegistry
    participant H as ItemUseHandler
    participant W as World CombatActor / Sibling Module

    C->>B: UseItem(itemUid, count, targetId, param)
    B->>B: 1. 校验存在 / 过期(懒清理) / 未锁定 / 数量充足 / 批量标志 / 冷却就绪
    B->>R: 2. Resolve(template) -> handler
    B->>H: 3. Phase 1: Validate(ItemUseContext) [零修改]
    alt Validate 失败
        H-->>B: error (如包满 / 坐骑已拥有 / 扩容达上限)
        B-->>C: 返回错误（物品零扣减、不进冷却）
    else Validate 通过
        alt handler.SelfConsumes() == true (如装备穿戴)
            B->>H: 4a. Execute(ctx) -> IEquip.Equip(uid)
        else handler.SelfConsumes() == false (普通消耗品)
            B->>B: 4b. 快照原实例并预扣 count（满堆归零释放空位）
            B->>H: 5. Phase 2: Execute(ctx)
            H->>W: 执行跨模块/跨 Actor 效果（回血/加Buff/发币/开箱/解锁坐骑/扩容）
            alt Execute 失败（如 World 返回满血/死亡）
                W-->>H: error
                H-->>B: error
                B->>B: 6a. restoreExactItem(snapshot) 原子回滚数量与全部元数据
                B-->>C: 返回错误（不吞物品、不进冷却）
            else Execute 成功
                B->>B: 6b. 持久化冷却时间戳 + 写 item_use JSONL 流水
                B-->>C: 返回 ItemUseResult（结果明细 + 冷却截止时间）
            end
        end
    end
```

### 4.3 扩展新道具处理器指南

新增任意道具大类或细分类（例如 `207_xxxx` 回城卷轴、`208_xxxx` 改名卡）只需两步，**无需改动 `Bag` 核心代码**：
1. 实现 `iface.ItemUseHandler`（`SelfConsumes()`、`Validate(*ItemUseContext) error`、`Execute(*ItemUseContext) (*ItemUseResult, error)`）；
2. 在启动期（`NewDefaultUseRegistry()` 或归属模块的 `OnStarted()`）调用 `bagMod.RegisterSubTypeHandler(subType, handler)`（或 `RegisterCategoryHandler(cat, handler)` / `RegisterUseHandler(effectType, handler)`），并在 `table/物品.xlsx` 中按该细分类号段添加新道具行即可生效。

## 5. 精准堆叠、批量原子预检与整理/拆分算法

1. **合堆兼容性键（`stackKey`）**：`(BagType, TemplateID, Bound, ExpireAt)` 四元组完全一致且 `MaxStack > 1` 才允许合并堆叠。绑定与非绑定、永久与限时、不同过期时间的同模板物品严格隔离，避免玩家利用合堆洗掉绑定或延长限时道具寿命。
2. **精确容量预检（`CanAddBatchWithFreed`）**：
   - 扫描当前所有物品，按 `BagType` 统计已用格数，按 `stackKey` 统计已有半堆剩余可吸收总量；
   - 支持传入 `freedBag`/`freedSlots`（例如开宝箱消耗最后一个箱子时自动计入同时释放的 1 个空位）；
   - 对批量待入包物品依次扣减可吸收余量，剩余数量按 `ceil(remaining / maxStack)` 累加所需新格数并校验是否超出对应分包容量；
   - 预检阶段**零修改任何状态**，确保 `AddItemsBatch`、邮件 `ClaimMail` 与 `LootBoxHandler` 要么全成功、要么全失败。
3. **跨格自动填满与拆堆（`addItemsWithTx`）**：
   - 先按 UID 升序填满已有兼容半堆至 `MaxStack`；
   - 剩余数量按 `MaxStack` 自动拆分为多个新堆叠，每个新槽位分配独立的 63 位 Snowflake `ItemUID`；
   - 永远不会产生 `Count > MaxStack` 的非法堆叠。
4. **整理与合堆（`Sort`）**：
   - 先清理已过期物品；
   - 在目标分包内按 `(BagType, TemplateID, Bound, ExpireAt, Locked)` 分组合并碎片堆叠（**锁定物品不与未锁定物品混并**），释放空闲槽位并统计 `mergedStacks`；
   - 按 `BagType ASC -> Category ASC -> Quality DESC -> TemplateID ASC -> 限时优先(ExpireAt ASC) -> UID ASC` 输出稳定排序结果。
5. **拆分（`Split`）、加锁（`SetLocked`）与丢弃（`Discard`）**：
   - `Split` 校验未锁定、未过期、可堆叠、`1 <= splitCount < count` 且目标分包至少有 1 空位，新堆叠继承原 `BagType`/`Bound`/`ExpireAt`/`ObtainTime`（新堆叠默认不锁定）；
   - 加锁物品拒绝 `Use`、`Discard`、`Split`；
   - `Discard` 校验 `FlagDiscardable`（任务道具严格禁止丢弃），支持部分或整堆销毁并记录 `item_discard` 流水。

## 6. 持久化模型与增量落盘（`gsgen`）

模型定义位于 [character.model.go](../apps/game/internal/player_model/character.model.go) 与 [character.helper.go](../apps/game/internal/player_model/character.helper.go)，修改后必须执行 `make model` 重新生成：

```go
type CharItem struct {
    gsmodel.DirtyModel `bson:"-"`
    uid                int64  `bson:"uid"`
    templateId         uint64 `bson:"templateId"`
    count              int32  `bson:"count"`
    bagType            int32  `bson:"bagType,omitempty"`
    bound              bool   `bson:"bound,omitempty"`
    locked             bool   `bson:"locked,omitempty"`
    expireAt           int64  `bson:"expireAt,omitempty"`
    obtainTime         int64  `bson:"obtainTime,omitempty"`
}

type CharBag struct {
    gsmodel.DirtyModel `bson:"-"`
    items              *gsmodel.DMap[int64, *CharItem] `bson:"items,omitempty"`
    capacities         *gsmodel.DMap[int32, int32]     `bson:"capacities,omitempty"`
    cooldowns          *gsmodel.DMap[string, int64]    `bson:"cooldowns,omitempty"`
    seenGrantTx        *gsmodel.DMap[string, bool]     `bson:"seenGrantTx,omitempty"`
}
```

- **细粒度增量更新**：例如使用扩容卷轴修改 `BagMain` 容量时，仅产生单条 `$set: {"bag.capacities.1": 52}`；物品加锁仅更新该 `uid` 条目；冷却写入 `bag.cooldowns.<group>`（经 `EncodeBsonKey` 转义 `.`/`$`），防止玩家重登绕过冷却；
- **即时刷盘与幂等发奖**：`InventoryService` 中除只读 `GetInventory` 外，全部写操作（`10601..10607`）均在 proto 上标注 `immediate_flush: true`，成功后由 `PlayerActor` 立即触发 `SaveDirty` 增量落盘；GM 发放通过 `seenGrantTx` 保证非堆叠/可堆叠/邮件回退跨路径重试严格幂等；
- **对账流水**：`item_add`、`item_remove`、`item_use`、`item_discard`、`item_expire` 统一写入独立 JSONL 轮转日志 `item.log`（含 `before`/`after`/`delta`/`txId`/`itemUid`），其中 `ItemUID` 在 HTTP JSON 与日志中以十进制字符串输出防止 JS 53 位精度截断。

## 7. 对外协议一览（`InventoryService`，号段 `10600..10699`）

定义于 [proto/file/ret/inventory.proto](../proto/file/ret/inventory.proto)，执行 `make proto` 自动生成 Go pb、`rpcmeta`、`rpcx.InventoryServiceServer` 与 Godot `client/rpc_ids.gen.gd`：

| RPC ID | 方法名 | 立即落盘 | 说明 |
|---|---|---|---|
| `10600` | `GetInventory` | 否（`retryable: true`） | 查询背包（支持按 `bag_type` 过滤或全量）、已穿戴装备、各分包容积 `containers`、属性快照及活跃冷却表 `cooldowns_ms` |
| `10601` | `EquipItem` | 是 | 穿戴装备（触发 `BindOnEquip`、刷新属性快照同步至 World、解锁 `first_equip` 成就） |
| `10602` | `UnequipItem` | 是 | 卸下指定槽位装备回主背包（容量不足返回 `ErrBagFull`）并刷新属性快照 |
| `10603` | `UseItem` | 是 | 使用道具（经 `UseRegistry` 分发至对应 `ItemUseHandler`，支持批量使用、参数透传、冷却与失败原子回滚） |
| `10604` | `DiscardItem` | 是 | 丢弃指定数量或整堆道具（校验锁定状态与 `FlagDiscardable`） |
| `10605` | `SplitItem` | 是 | 从可堆叠物品拆分指定数量为新 `ItemUID` 堆叠 |
| `10606` | `LockItem` | 是 | 加锁/解锁物品，保护贵重物品防误用/误删/误拆 |
| `10607` | `SortBag` | 是 | 清理过期物品、合并碎片兼容堆叠并返回确定性排序后的背包列表与容量视图 |

## 8. 测试覆盖与后续演进方向

核心自动化回归位于 [bag_system_test.go](../apps/game/internal/bag_system_test.go)、[table_test.go](../apps/shared/table/table_test.go)、[equipment_test.go](../apps/game/internal/equipment_test.go)、[player_rpc_test.go](../apps/game/internal/player_rpc_test.go) 与 [mail_service_test.go](../apps/game/internal/mail_service_test.go)，覆盖真实 Excel 分表合并/别名映射/跨表外键校验/运行期热更、分包隔离、跨格拆堆、合堆键隔离、原子批量入包、全部 7 类内置 `ItemUseHandler`、自定义扩展处理器注册、满血喝药原子回滚、持久化分组冷却、拆分/整理/加锁/丢弃、限时过期 Lazy + Tick 巡检、`gsgen` 增量 `$set` 与重启恢复，以及 World `CombatActor` 实盘回血/加攻端到端闭环。

后续可基于当前设计无缝演进：
1. **GM/Ops 配表热更入口**：基于已就绪的 `table.Reload(dir)` 原子切换能力，后续可在 Ops 后台增加一键触发全集群 Game 节点热重载配置表；
2. **装备实例随机词条与强化**：在 `CharItem` 按需扩展嵌套强化等级/词条子结构，并在 `IEquip.ComputeProfile` 汇总；
3. **跨服仓库与公会银行**：复用相同的 `ItemTemplate`、`stackKey` 与 `CanAddBatch` 堆叠预检规则扩展账户共享仓库。
