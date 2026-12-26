# Actor 模型演进与架构优化思考备忘

本文记录当前仓库在完成“全集群 0 业务锁 + 外围服务纯粹 Actor 化（`Friend`/`Party`/`Guild`/`AuctionShard`/`TradeSession`/`Estate`/`MatchPool`）”之后，面向更高并发规模与更极致解耦的后续架构演进备选方案，便于后续按需评估与实施。

---

## 1. 无状态本地 Actor（Local Stateless Worker）替代同步 DB Service 与 `Ask` 重入

### 1.1 背景与痛点
- 当前 [PlayerActor](../apps/game/internal/player_actor.go) 在 `Receive` 内直接同步调用无状态存储门面（[MailService](../apps/game/internal/mail_service.go)、[OfflineInboxService](../apps/game/internal/offline_inbox.go)、[CharacterStore](../apps/game/internal/character.go)）。
- 当 MongoDB 出现短时抖动或慢查询（10~100ms）时，同步 I/O 会阻塞当前 `PlayerActor` 的邮箱消费，延迟同角色正在进行的 `MoveSync`、`AttrPullRequest`、`PlayerFlush` 或 `SessionKick`。

### 1.2 基于 `grain v1.4.1` 的推荐形态
利用 `grain v1.4.1` 的两项原生能力，可将慢 DB I/O 封装为**无状态本地 Worker Actor**：
1. **`BaseActor.AskContext` 原生支持重入（Reentry）**：`PlayerActor` 向本地无状态 Actor 发起 `p.AskContext(...)` 等待 DB 期间不会死锁，仍可响应发往该角色的其他低延迟消息。
2. **值类型 `grain.Context` 支持跨协程延迟 `ctx.Reply`**：切忌只 `Spawn` 单个同步本地 Actor（会把整节点 DB 请求串行成 1 条 goroutine 导致 P99 雪崩）；应采用以下两种架构之一：
   - **方案 A（推荐）：1 个本地调度 Actor + 有界 I/O Worker Pool + 异步 `ctx.Reply`**
     - 调度 Actor 的 `Receive` 只做非阻塞入队，将值拷贝的 `grain.Context` 与不可变 `proto.Message` 提交至固定大小（如 32~64）的有界 I/O 协程池执行 MongoDB 访问，完成后直接调用 `ctx.Reply`（绝不在子协程访问 Actor 自身字段或调用 `BaseActor.Ask`）。
   - **方案 B：N 个本地无状态 Actor 实例池（类 Orleans `[StatelessWorker]`）**
     - 启动期本地 `Spawn` 固定 `N` 个无状态 Actor，调用方按 `charID % N` 或原子轮询路由。

### 1.3 `Ask` 重入的原子性陷阱与防护铁律
重入是一把双刃剑——它在挂起等待期间**打破了单条消息对 Actor 内存的独占原子性**：
- **典型风险**：`ClaimMail(mailId=100)` 先检查背包空位 → `p.AskContext` 查库挂起 → 期间重入进第二条 `ClaimMail(mailId=100)` 或 `UseItem` 塞满背包，或 `PreStop()` 在中途触发，造成重复领奖或状态撕裂。
- **工程落地守卫**：
  1. **只读 / 无内存事务的慢 I/O 优先迁移**：`ListMailHeaders`、`ReadMail`、`SendSystemMail`（写库）、异步 `SaveDirty` 落盘，天然适合走无状态本地 Actor + 重入 `Ask`。
  2. **修改角色资产的写路径强制加细粒度重入锁位**：在 `PlayerActor` 私有状态（无锁）中维护 `inFlightAssetOp` / `inFlightMailClaims map[int64]bool`，同一资产操作在途时直接拒绝重入请求（返回 `ErrOperationInProgress`）；`PreStop()` 需等待在途关键写完成后再执行 `SaveAll`。
  3. **坚持“查库 → 回 Actor 重新校验并同步改内存 → 落盘”三段式**：任何跨 `AskContext` 恢复后的写逻辑必须重新校验余额与背包空位，绝不信任挂起前的检查结果。

### 1.4 明确**不建议**改成 Actor 的场景
- `apps/auth`、`apps/admin` 的无状态 HTTP 接口：直接由 `net/http` 协程并发访问 Redis/MongoDB，最简洁高效，套 Actor 只会平添序列化开销。
- `AccountActor` / `AdminActor` 对离线角色的只读快照查询：直连无状态存储层可保证零激活、零冷启动。

---

## 2. `CombatActor` 从按 World/槽位单例下沉至按 Region/MeshCell 分片

- **现状**：[combat_actor.go](../apps/world/internal/scene/combat_actor.go) 当前在静态模式下按 `WorldID` 单例、在 Dynamic Server Meshing 模式下按 `meshSlot` 单例，足以支撑千人规模。
- **万级 CCU 团战瓶颈**：若单 World 同时存在数千名玩家高频释放技能、触发 20Hz GAS Effect 与 500ms 延迟补偿回溯，单 `CombatActor` 邮箱将成为热点瓶颈。
- **演进方向**：
  - 将战斗结算下沉至与 `MeshCell` / `Region` 绑定的分片 `CombatCellActor`（甚至与 `regionActor` 同部署，共享本地只读空间快照以省去 `CombatSyncUnit` 跨 Actor 同步）；
  - 跨边界远程技能/AOE 复用 E01 Ghost 镜像只读投影 + 单跳 `AskContext` 伤害投递（按 `castID` 幂等去重）。

---

## 3. 复式账本 `Outbox` 全面贯通跨服异步资金流

- **现状**：[apps/shared/economy](../apps/shared/economy/ledger.go) 已落地复式账本与事务 `Outbox`，且 [apps/trade](../apps/trade/cmd/main.go) 与 [apps/admin](../apps/admin/internal/handlers_advanced.go) 已接入记账与实时对账；但跨服务结算仍以同步 `Ask` 为主，`LedgerService.PumpOutbox` 尚未接入集群定时驱动。
- **演进方向**：
  - 在 `Game` / `Trade` 节点通过 `SchedulerActor` 或专职本地 `OutboxPumperActor`（使用 `ScheduleRepeated`）定时驱动 `PumpOutbox`，把拍卖成交发款、玩家付费邮件转账、GM 补偿全部升级为“本地事务写账本 + Outbox 至少一次投递 + 消费端 `idempotencyKey` 幂等入账”的最终一致闭环。

---

## 4. 复杂非玩家 Actor 的模块化演进阈值（何时引入 `BaseEntity + Module`）

- **现状**：仅 `PlayerActor` 使用 [giface.BaseEntity](../apps/shared/giface/ibase_entity.go) + `iface/impl`（10 个 `IPlayerModule` + 子模型自动绑定 + 内部 `EventBus`）；其余 Actor 保持简洁 struct 组合。
- **演进准则**：不要为了形式统一提前强拆轻量 Actor；当且仅当某个非玩家聚合根（最典型为 [GuildActor](../apps/social/internal/actors.go)）未来持续膨胀出 **5 个以上独立持久化子系统**（如公会科技、公会仓库、公会战、公会任务、公会建筑、公会红包）且子系统间出现横切事件联动时，再将其升级为 `BaseEntity + IGuildModule + EventBus`。
