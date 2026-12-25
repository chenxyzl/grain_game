# 基础设施与大区解耦演进设计

本文档定义 `grain_game` 面向真实生产环境与持续业务迭代的**通用基础设施标准**与**大区解耦 / 角色转服架构规范**，作为后续实施任务（见 [实施清单](roadmap.md#p38-生产级基础设施与大区解耦i01-至-i10) 中的 **I01–I10**）的唯一设计基准。

> 面向万级至十万级 CCU 的空间模拟前沿架构（幽灵镜像、动态网格切分、Gate 按区 LOD 裁剪、延迟补偿与 SoA/ECS）继续归口于 [前沿无缝大世界演进规划](future-architecture.md)（E01–E06）。

---

## 1. 架构定调与云原生职责边界

### 1.1 云厂商托管边界（不重复造轮子）

本项目默认部署于成熟云基础设施（如阿里云 / AWS / Atlas），明确划分云底座与应用层的责任边界：

| 维度 | 云服务商负责 | 应用层必须守住的红线 |
|---|---|---|
| **MongoDB 定时备份与灾备** | 自动快照、多 AZ 高可用、Oplog 秒级 PITR（按时间点恢复）、硬件故障切换 | 上线前完成云端临时实例恢复与 RTO 核验；不自建定时 `mongodump` 轮子 |
| **局部逻辑回档** | 无法针对单玩家回档（云 PITR 为整库回滚） | 依靠 [eventlog](../apps/shared/eventlog/eventlog.go) 的 `item.log`/`currency.log`/`audit.log` 独立 JSONL 流水支持精准追回、人工补偿与资产守恒对账 |
| **MongoDB + Redis 一致性** | 两套云服务备份时间点天然无法精确对齐 | Redis 严格定位为**可丢弃或可从 MongoDB 重建的派生层**（短 TTL 票据/会话、`arank` 排序投影）；严禁将不可重建的唯一资产真相仅存于 Redis |

### 1.2 大区解耦与“转服替代合服”原则

项目**不建设高风险的传统停服合库（Merge DB）工具**，直接采用更简洁、云原生的 **“全大区共享数据平面 + 多独立 World + 角色转服状态机”** 架构：

1. **服务与大区解绑边界**：
   - **仅 `World`（及绑定开放世界物理坐标的 `Housing` 地皮）按服/大区实例隔离**；
   - **`Auth`、`Game (PlayerActor)`、`Social`、`Match`、`Admin` 全面与大区解绑**，按大区共享池化部署（`CharacterID` 与含 `ZoneID` 位段的 63 位 Snowflake `ItemUID` 已天然全局唯一）；
   - **`Trade` 与 `Rank`**：服务进程统一共享部署，数据键支持可配置 `scopeId`（既支持全大区通服生态，也支持按服隔离经济/榜单并在成熟期一键合并 `scopeId` 实现软互通）。
2. **个人转服 = 批量软合服**：
   - 单个玩家自助转服与官方低活跃服批量迁服**共用同一套幂等状态机（I09）**；
   - 批量将老服剩余角色迁移至目标主服并下线旧 `World`，即等价于零停机合服，且失败隔离在单角色粒度，可随时重试。

### 1.3 通用开发约束

以下全部基础设施模块均必须严格遵守 [AGENTS.md](../AGENTS.md)：
- **全业务 0 锁**：归属单 Actor 的基础设施（事件总线、逻辑时钟重置、条件/奖励执行器）严禁引入 `sync.Mutex`；只读配置/词库/错误码表使用 `atomic.Pointer` 无锁发布；
- **禁止魔法数字与魔法字符串**：所有事件名、错误码、状态枚举、重置类型、限流策略键均定义为强类型枚举或命名常量；
- **测试 Mock 物理隔离**：生产路径不得注入内存 Mock 兜底；
- **配置分层**：全部新增配置项先在 [config/base.toml](../config/base.toml) 声明安全默认值（凭据留空 `""` 占位），非敏感差异放 `dev.toml`/`release.toml`，凭据仅由 `secret.toml` 或环境变量注入。

---

## 2. 业务开发底座标准（I01–I04）

### I01 角色内部领域事件总线（Intra-Player Event Bus）

- **目标**：解耦 `PlayerActor` 下各 `IPlayerModule` 的横向联动（如打怪/消耗/穿装/登录同时驱动任务、成就、活动、红点、埋点），避免模块间 `giface.GetMust` 网状硬调用爆炸。
- **设计标准**：
  - 在 `apps/shared/giface`（或 `apps/game/internal/iface`）提供单 Actor 独占、零锁、强类型泛型事件总线：
    - `Subscribe[E DomainEvent](bus, fn func(E))`：仅允许在模块 `OnStarted()` 阶段注册；
    - `Emit[E DomainEvent](bus, ev E)`：同步按注册顺序派发，避免异步乱序与协程泄露；
  - **防递归死循环守卫**：维护同步派发嵌套深度计数器（如最大深度 `maxEventDepth = 8`），超限立即记错拦截，禁止隐式无限递归；
  - **异常隔离**：单订阅者返回错误或 panic 经 `utils.Recover` 记录结构化日志，不破坏其他模块状态，不吞核心资产事务错误；
  - **首批标准领域事件**：`EventLogin`、`EventDailyReset`、`EventWeeklyReset`、`EventItemChanged`、`EventCurrencyChanged`、`EventEquipChanged`、`EventMonsterKilled`、`EventQuestCompleted`。

### I02 统一逻辑时钟、跨天/跨周重置与集群定时调度

- **目标**：消除散落各处的 `time.Now()` / UTC 写死逻辑及 [player_life.go](../apps/game/internal/player_life.go) 的跨天/跨周 TODO，支撑运营日切、活动周期与赛季榜定时结算。
- **设计标准**：
  1. **逻辑时钟（`apps/shared/gameclock`）**：
     - 统一配置区服时区（如 `Asia/Shanghai`）与游戏逻辑日切偏移（如每日 `05:00`、每周一 `05:00`），通过 `[clock]` 配置段声明在 `base.toml`；
     - 提供 `Now()`、`LogicDayKey(t)`、`LogicWeekKey(t)`、`NextDailyReset(t)`、`NextWeeklyReset(t)`；
     - 仅在非生产环境开关允许下支持 `TimeOffset` 逻辑时间偏移，用于 QA/自动化测试验证跨天跨周与赛季切换。
  2. **角色跨期重置契约**：
     - 在 `Character.base` 持久化 `lastDailyResetDay`（`int32`，如 `20261225`）与 `lastWeeklyResetWeek`（`int32`，如 `202652`）；
     - 扩展 `IPlayerModule` 可选接口（或由 `I01` 领域事件派发）：`OnDailyReset(prevDay, curDay int32)`、`OnWeeklyReset(prevWeek, curWeek int32)`；
     - **双触发保证**：在线玩家在 `Player.onTick()` 检测到 `LogicDayKey(now) > lastDailyResetDay` 时准点触发；离线跨多天重登玩家在 `BindCharacter` / `PlayerPrepare` 时惰性补触发一次（防止离线漏重置，且多天只触发一次标准重置并推进水位）。
  3. **集群级定时任务调度器（`SchedulerKind`）**：
     - 基于 Grain 单例 Actor + `ScheduleOnce` + MongoDB 持久化执行记录（幂等防重跑），驱动全局定时任务（赛季榜定时冻结与发奖结算、定时系统公告、全服活动开关）。

### I03 通用条件引擎、原子消耗/发奖管线、结构化错误码与红点框架

- **目标**：将业务高频重复基础设施收口为配表驱动的统一中台，同时让客户端获得精准的多语言错误与红点协议。
- **设计标准**：
  1. **补齐配表加载**：将 `table/` 中已有的 `条件.xlsx`、`常量.xlsx`、`邮件.xlsx` 接入 `apps/shared/table`，保持与 `物品`/`效果`/`掉落包` 一致的跨表外键 `check` 强校验与 `atomic.Pointer` 无锁读取。
  2. **通用条件评估器（`ConditionEngine`）**：
     - 无锁只读注册表按 `ConditionType` 路由（如角色等级、阵营、持有物品、前置任务、货币余额、开服天数、时间窗口），支持 AND/OR 组合条件树；
     - 供装备穿戴、商店购买、任务接取、副本准入统一复用。
  3. **原子消耗与发奖管线（`AssetPipeline`）**：
     - 统一模型 `AssetBundle`（货币列表 + 道具列表 + 掉落包列表）；
     - **扣费（`Consume`）**：严格执行两阶段——先全量预检（货币足够 + 背包道具足够且未锁定未过期）→ 再统一扣除 → 任一步异常按逆序补偿回滚 → 统一写 `eventlog` 与 `SaveDirty`；
     - **发奖（`Grant`）**：结合幂等键 `txID`、展开 `掉落包.xlsx`、调用 `IBag.CanAddBatchWithFreed` 预检，按策略选择“拒绝（背包满）”或“超额道具自动转系统邮件”，统一输出带 `before`/`after`/`delta`/`txId` 的对账流水。
  4. **结构化业务错误码体系（`apps/shared/errcode`）**：
     - 保留 `0` 成功与 `400..503` 传输/鉴权通用码，业务错误码按模块号段统一分配（如 `100000+`，与 `proto` 服务号段对齐），在 `ReplyPack` 中透传错误码及可选参数列表，客户端按错误码映射本地化文案，彻底告别依赖英文 `err.Error()` 弹窗。
  5. **统一红点与模块状态推送**：
     - 定义通用红点枚举与聚合推送协议（`RedDotPush`），模块通过标记脏位在当前 RPC/Tick 末尾合并下发给客户端，替代各模块零散定义独立推送包。

### I04 敏感词过滤与名称唯一性治理

- **目标**：覆盖聊天、角色名、公会名、邮件标题正文的合规风控与重名治理。
- **设计标准**：
  - 新增 `apps/shared/wordfilter`：基于不可变双数组/AC 自动机（通过 `atomic.Pointer` 支持运行期词库热更），提供 `Contains(text) bool`（角色/公会创建拦截）与 `Mask(text) string`（聊天/邮件替换打码），内置全角转半角、大小写折叠与常见干扰符跳过；
  - 角色名与公会名在 MongoDB 建立标准化唯一部分索引（`nameLower` + `deleted != true`），配合转服/大区共享时的重名策略（同大区全局唯一，天然杜绝转服重名冲突）。

---

## 3. 公网防护与线上可观测底座标准（I05–I07）

### I05 Gate 流量防护、登录排队与优雅摘流

- **目标**：确保公网恶意流量、开服瞬时洪峰与滚动发版期间系统不崩溃、玩家不丢档。
- **设计标准**：
  1. **Gate 接入限流（无锁单连接令牌桶）**：
     - 在 [handler.go](../apps/gate/internal/handler.go) 连接上下文（每条连接读循环天然串行，零锁）中维护两级令牌桶：连接级总 QPS 上限（如 `30 req/s`，突发 `60`）与敏感 RPC 级限流（如 `CreateCharacter`/`SendMail`/`ClaimMail` 独立冷却）；
     - 触发轻度超限返回 `429 Too Many Requests`，连续恶意洪泛（如 5 秒内连续超限 N 次）记录审计告警并主动断连。
  2. **最大连接熔断与登录排队（Login Queue）**：
     - Gate 配置 `maxConnections` 软硬阈值；接近满载时由 Auth/Queue 服务签发排队令牌（Redis ZSET FIFO），客户端轮询或长连接接收排队位置，有空位时按序放行签发正式入服票据，避免开服雪崩。
  3. **优雅摘流与有序停机（Graceful Drain）**：
     - 收到 `SIGTERM` 时执行标准摘流步骤：
       1. Gate 立即撤销 etcd `gate_endpoints` 注册并将 `/readyz` 置为 `503`（阻止新连接进入）；
       2. 向在线连接广播系统维护/切线重连提示，并给与可配置宽限期（如 `10s`）等待在途 RPC 应答完成；
       3. 关闭连接并通知 `AccountActor`/`PlayerActor` 立即落盘；
     - [runner.go](../apps/shared/runner/runner.go) `WaitStop` 增加硬上限停机超时（如 `30s`），超时强制退出并输出滞留 Actor 诊断信息，防止 K8s `SIGKILL` 粗暴截断存盘。

### I06 全链路可观测性与诊断底座

- **目标**：让线上任意一次慢请求、503、内存暴涨或存盘冲突都能在分钟级定位根因。
- **设计标准**：
  1. **全链路 `TraceID` 贯通**：
     - Gate 在收到每个客户端 `ReqPack` 时生成唯一 `TraceID`（或继承请求透传），经 `pbi.*RPC` 头部透传至 `Account`/`Player`/`World`/`Housing`/`Social`/`Trade`/`Match` 以及 MongoDB/Redis 上下文；
     - `slog` 与 `eventlog` 统一附带 `traceId`/`charId`/`rpcId`，并预留 OpenTelemetry OTLP 慢调用采样导出开关（`[telemetry]` 配置，默认关闭避免无谓开销，线上按采样率如 `1%` 或耗时 `> 200ms` 全采开启）。
  2. **受控 `pprof` 与全服务健康探针**：
     - 在 [metrics.go](../apps/shared/metrics/metrics.go) 的独立内网管理监听地址（`GRAIN_METRICS_ADDR`，严禁公网暴露）统一挂载 `/debug/pprof/*`、`/healthz`（进程存活）与 `/readyz`（探测 etcd + 必需 MongoDB/Redis 连通性及集群依赖 Kind 就绪）；
     - 全部 9 类服务（`Auth`/`Gate`/`Game`/`World`/`Housing`/`Social`/`Match`/`Trade`/`Admin`）统一启用。
  3. **细粒度 Prometheus 指标与全量采集**：
     - 补全 [prometheus.yml](../deploy/monitoring/prometheus.yml) 覆盖全部 9 类服务，并新增核心指标：
       - `grain_rpc_requests_total{service,rpc_id,code}` 与 `grain_rpc_duration_seconds{service,rpc_id}`（无玩家标签，严格防高基数）；
       - `grain_db_ops_total{store,op,status}` 与 `grain_db_duration_seconds{store,op}`；
       - `grain_player_save_total{mode,status}`（含 `SaveDirty`/`SaveAll`/乐观锁冲突计数）；
       - `grain_online_players`（当前在线角色数）与 `grain_actor_mailbox_depth`；
     - 配套补齐 [alerts.yml](../deploy/monitoring/alerts.yml) 存盘失败/冲突激增、RPC P99 飙升、DB 超时告警及 Alertmanager 通知模板。
  4. **动态日志级别与容器日志适配**：
     - [runner.go](../apps/shared/runner/runner.go) 改用 `slog.LevelVar`，支持通过 Admin/Ops `OpsRuntimeConfig` 运行期动态切换某类服务的日志级别（`info <-> debug`）免重启排障；
     - 配置支持 `stdout` JSON 输出（供 K8s/Docker 日志驱动直接采集）或统一目录轮转文件，不再将日志散落至工作目录根路径。

### I07 集群级配表热更中心与 Schema 在线迁移框架

- **目标**：实现运营不停服发配表、全集群版本强一致校验，以及数据结构平滑演进。
- **设计标准**：
  1. **集群配表热更闭环**：
     - Admin/Ops 控制台上传或指定配表版本包（含版本号 + SHA256 清单），校验通过后写入 etcd `/<app>/table_release` 并通过 `OpsRuntimeConfig` 广播重载指令；
     - 各节点调用 [table.Reload](../apps/shared/table/1load.go) 预加载并执行跨表 `check` 强校验：校验成功原子切换 `atomic.Pointer` 并向 etcd 上报本节点 `tableVersion`（供 Ops 面板展示全集群一致性）；任一校验失败自动保留旧快照并回传报错。
  2. **文档 Schema 惰性在线迁移链（`apps/shared/migration`）**：
     - 在 [character.go](../apps/game/internal/character.go) 与外围服务 Store 加载路径接入有序迁移链 `Migrator[T]`（`v1 -> v2 -> ... -> current`）；
     - 加载旧版本文档时按序执行幂等升级并标记脏位，随正常存盘回写新 `schemaVersion`；遇到高于当前二进制支持的版本（回滚场景）仍严格 Fail-Closed 拒绝加载，杜绝低版本破坏新结构。

---

## 4. 大区解耦、角色转服与服务分片标准（I08–I10）

### I08 多 World 寻址与外围服务去 `"global"` 单点分片

- **目标**：支撑一套共享的 `Game`/`Social`/`Trade`/`Match` 集群同时挂载多个独立 `World`，并消除大区共享后的单点 Actor 瓶颈。
- **设计标准**：
  1. **多 World 寻址**：
     - 将 [instance.go](../apps/shared/world/instance.go) 的 `worldId` 正式贯通至 World 启动参数、Region Kind/寻址与 Gate/Game 路由（不同 `World` 进程通过 `worldId` 区分各自空间，共享同一套 `Game`/`Account`/`Player` 集群）；
     - 玩家进入世界时由 `Character.serverId`（即目标 `worldId`）决定路由至对应 World 的 `Avatar`/`Region`/`Combat`。
  2. **外围服务去 `"global"` 单点分片**：
     - 逐步拆分 [routes.gen.go](../apps/shared/rpcmeta/routes.gen.go) 中绑定为 `"global"` 单例的外围服务，升级为按实体/分片寻址的独立 Kind：
       - `Housing`：按 `EstateID`（或 `worldId:plotId`）路由至独立 `EstateActor`；
       - `Social`：拆分为 `FriendActor`（按 `charId` 或并入 `PlayerActor`）、`PartyActor`（按 `partyId`）、`GuildActor`（按 `guildId`）；
       - `Trade`：按商品大类/分片键路由至 `AuctionShardActor`（如 `shard:<itemCategory>`），双人面对面交易按 `tradeId` 临时 Spawn `TradeSessionActor`；
       - `Match`：按玩法池路由至 `MatchPoolActor`（如 `pool:<modeId>`）。

### I09 角色转服状态机（个人转服 & 批量软合服统一引擎）

- **定位**：**单角色转服**与**低活跃服批量迁服（软合服）**严格共用同一套幂等状态机，以主服生态为准，不合并底层数据库。

#### 1. 跨服三大核心子系统处理标准

| 子系统 | 个人自助转服策略 | 批量迁服（软合服）策略 | 关键防刷 / 一致性守卫 |
|---|---|---|---|
| **开放世界家园（`Housing`）** | 回收迁出服地皮：导出房屋完整蓝图存至角色/邮件，全额退还购地费与附着物至 `offline_inbox`/邮件，释放旧 World 碰撞与归属 | **以目标主服地皮归属为主**，直接按左侧同流程回收被迁服所有地皮并发放搬家蓝图与补偿，主服玩家家园零变动 | 角色锁定后先释放地皮再切服；家园目前按 `CharacterID` 绑定，天然无多角色冲突（若未来改账号共享，保留主服、回收副服） |
| **交易行（`Trade`）** | 强校验零在途托管资产：若有挂单或竞拍中订单，提示玩家先在交易行点击“一键全部撤单”后再发起转服 | 服务端先冻结旧服交易行新挂单/新出价，统一强制撤单并将物品与竞拍押金退回邮件/`offline_inbox` | **角色先进入 `transferring` 锁定态**，拒绝一切新挂单、新出价、玩家交易与邮件寄金，待撤单确认零托管后再切服，杜绝并发双花；*(若未来交易行全大区通服则无需退货)* |
| **排行榜（`Rank`）** | 转出时对旧服 `arank` ZSET 执行 `ZREM` 清除幽灵名次；转入主服后由玩家登录重新触发 `UpdateScore` 入主服榜 | **以目标主服榜单为准**；旧服榜单下线，被迁入角色上线时自动按持久化分数入主服榜（可选批量重放旧服 Top N） | 角色持久化 `lastRankRewardCycle` 水位防同周期双领；自助转服设冷却期（如 7 天）及结算前短窗口禁转服防空降偷榜 |
| **全服广播邮件（`GlobalMail`）** | 切服前先拉清旧服未领全服邮件，切服瞬间将 `lastGlobalMailId` 推进至目标服当前最大 `globalId` | 同左侧 | 彻底防止转服后重复领取目标服历史全服补偿邮件 |

#### 2. 四阶段幂等状态机（`TransferSaga`）

在 `Character`（或独立 `character_transfer` 集合）持久化转服状态机记录 `{transferId, charId, fromServerId, toServerId, state, updatedAt}`，每一步均支持崩溃重放且幂等：

```mermaid
stateDiagram-v2
    [*] --> Idle
    Idle --> Locking: "发起转服 / 批量迁服任务"
    Locking --> Settling: "标记 transferring, 踢下线, PlayerActor 刷盘, 释放旧 Avatar"
    Settling --> Switching: "家园打包释放 + 交易撤单零托管确认 + 旧榜 ZREM + 拉清旧服全服邮件"
    Switching --> Unlocking: "推进目标服 lastGlobalMailId + 重置目标安全出生点 + 原子改 Character.serverId"
    Unlocking --> Idle: "解除 transferring + 写实名审计/行为流水（登录新服自动入榜）"
    Locking --> Idle: "前置校验失败（如自助转服仍有在途交易）回退"
```

- **强制防重入**：处于 `Locking`/`Settling`/`Switching` 状态的角色，Auth 签票、Gate 选角、Trade 交易、Mail 寄金及离线 GM 变更均返回明确的“角色转服中”错误码；
- **批量软合服编排**：Ops 后台选择 `sourceServerId -> targetServerId`（需经 Maker-Checker 双人审批）→ 先将 `sourceServerId` 切为 `maintenance` 维护态并冻结该服拍卖行 → 后台按批控速（如 `50 角色/秒`）对源服所有未删除角色驱动上述同一状态机 → 全部完成后优雅下线源服 `World` 进程。

### I10 容器化交付、TLS 证书热轮转与 CI 全量守卫

- **目标**：打通从代码提交到生产集群零停机交付的最后一公里。
- **设计标准**：
  1. **多阶段 `Dockerfile` 与编排清单**：
     - 在 `deploy/docker/` 提供统一多阶段 `Dockerfile`（支持按 `SERVICE` 构建参数产出最小化非 root 镜像，内嵌时区与 CA 根证书）；
     - 在 `deploy/k8s/`（或 Helm Chart）提供 9 类服务的 Deployment/StatefulSet 模板，统一接入 I06 的 `/healthz`、`/readyz`、`PodDisruptionBudget` 与 `terminationGracePeriodSeconds`（匹配 I05 优雅摘流窗口）。
  2. **TLS 证书热轮转**：
     - `Auth`、`Gate`（WSS + TCP+TLS）与 `Admin` 统一通过 `apps/shared/security` 的证书热加载器实现 `tls.Config.GetCertificate`，支持证书文件变更后无感轮转，免重启进程。
  3. **CI 全量质量门禁（[.github/workflows/ci.yml](../.github/workflows/ci.yml)）**：
     - 新增 `mongo:7` 服务容器并注入 `GRAIN_TEST_MONGO_URI`，确保全部 MongoDB 集成测试在每次 PR 自动执行；
     - 新增 `web/admin` 的 `npm ci && npm run build` 校验任务；
     - 新增 `proto`/`model`/`table` 生成物一致性校验（防止只改源文件漏跑生成命令）。

---

## 5. 推荐实施顺序与依赖关系

```mermaid
flowchart LR
    I01["I01 领域事件总线"] --> I02["I02 逻辑时钟/跨期重置/调度"]
    I01 --> I03["I03 条件/原子发奖/错误码/红点"]
    I02 --> I03
    I04["I04 敏感词与名称唯一性"]

    I05["I05 Gate限流/排队/优雅摘流"] --> I10["I10 容器化/证书热载/CI全守卫"]
    I06["I06 TraceID/pprof/探针/全指标"] --> I10
    I07["I07 集群配表热更/Schema迁移"]

    I08["I08 多World寻址/外围服务分片"] --> I09["I09 角色转服状态机(含软合服)"]
    I02 --> I09
    I03 --> I09
```

- **第一阶段（业务提效底座）**：`I01 → I02 → I03 → I04`，为所有后续玩法系统打通无耦合协作、跨期重置、原子资产流转与错误码规范；
- **第二阶段（公网稳定与排障底座）**：`I05 + I06 + I07`，确保上线抗刷包、可滚动摘流、可秒级定位慢调用/内存热点与不停服发布配表；
- **第三阶段（大区共享与生产交付）**：`I08 → I09 + I10`，落地全大区共享池化、个人转服/批量软合服闭环以及标准化容器交付与 CI 全量守卫。
