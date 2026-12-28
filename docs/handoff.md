# grain_game 开发交接

本项目用 Go、Grain 和 Godot 4 GDScript 验证无缝世界 MMORPG 的服务端设计。与用户用中文沟通。本文提供接手入口，进度只在 [Roadmap](roadmap.md) 维护。

## 接手前十分钟

1. 读 [AGENTS.md](../AGENTS.md)、[实施清单](roadmap.md) 和 [目标架构](server-design.md)。用户明确指定的工作优先。用户只说“继续”时，按清单优先级选择首个依赖已验收、可执行的未完成任务。
2. 查看 git status --short、git diff --stat 和 git diff --cached --stat。可能存在大量已暂存的前序工作，保留这些改动。根目录有 .codegraph 时按 AGENTS.md 先查 CodeGraph。
3. 用 Go 1.27 运行下面的检查，确认工作区状态。所有配置键须先在 [base.toml](../config/base.toml) 声明（敏感凭据与私有拓扑保持 `""` 占位），再在 `dev.toml` / `release.toml` 覆盖非敏感差异、`secret.toml` 或环境变量注入凭据（由 `TestAllConfigFilesAreSubsetOfBaseTomlAndContainNoSecrets` 自动校验）。不要把 config/secret.toml、游客密钥、数据库连接串或认证票据放进日志、聊天和提交。测试优先使用独立本地库。

```bash
go version
go tool gsgen_tools version
go build ./apps/...
go test ./...
go test -race ./apps/...
```

4. 需要联机时按[运行手册](operations.md)准备 etcd、MongoDB 和 Redis。先运行 bash tools/small-world.sh，等 Ready 后在第二个终端运行 bash tools/baseline.sh。保持出生点为空，测试会写签到和排行榜。收到两条 PEER OK 和 Baseline OK 后，在第一个终端按 Ctrl+C。手动调试前重启小世界。详见 [Godot 客户端](client.md)。

## 从哪里读代码

| 要改的行为 | 优先阅读 | 当前边界 |
|---|---|---|
| 接入与身份 | [Gate](../apps/gate/internal/gate.go)、[连接处理](../apps/gate/internal/handler.go)（`github.com/chenxyzl/aconn`）、[会话路由](../apps/gate/internal/session.go)、[Auth 发现](../apps/auth/internal/directory.go) | `GateServer`（`common.GateKind`）通过单个 `aconn.Server` 同时承载 WSS（含 `/readyz`）、TCP+TLS 与 KCP/UDP+AES-256，Gate 内部零底层 Socket/WS/HTTP 代码与零连接写锁；对外路由完全由 `rpcgen` 生成的 [rpcmeta](../apps/shared/rpcmeta/routes.gen.go) 驱动，支持 `OpsRuntimeConfig.disabled_rpc_ids` 无锁热熔断；Robot 直接使用 `aconn.DialWS/DialTCP/DialKCP`；Auth 默认 `etcd` 随机分发（支持 `static` SLB 模式），`/v1/servers` 隐藏地址、`/v1/tickets` 按需下发单一端点并绑定协议 |
| 玩家数据 | [Player](../apps/game/internal/player_impl.go)、[背包设计](inventory.md)、[离线收件箱](../apps/game/internal/offline_inbox.go)、[邮件服务](../apps/game/internal/mail_service.go)、[游客](../apps/game/internal/guest.go)、[角色](../apps/game/internal/character.go)、[63位发号器](../apps/shared/idgen/idgen.go) | Game 连接玩家库。player 与 character 隔离，禁止凭 UID 认领。正式角色仅有内部存储接口；道具唯一 ID 统一使用 63 位正整型 Snowflake（`identity.ItemUID` / `int64`，兼容 MongoDB BSON `Int64` 与 Godot `int`，HTTP JSON/审计流水输出 `,string` 防 JS 53 位精度丢失）；背包支持分包（主包/材料袋/任务袋）、完整道具分类与可插拔 `UseRegistry` 处理器注册表；离线正向发奖与邮件零激活落盘 `mail`/`offline_inbox`（登录 `PlayerPrepare` 崩溃安全消费），`ClaimMail` 采用先持久化角色再原子标已领两阶段防丢奖 |
| 模型存储 | [角色模型](../apps/game/internal/player_model)、[家园/交易/社交模型](../apps/housing/internal/housing_model)、[玩家模块接口](../apps/game/internal/iface/1.base.go)、[自动绑定](../apps/game/internal/iface/model_binder.go)、[缓存与刷盘](../apps/game/internal/player_cache.go)、[增量写入](../apps/shared/mongo_helper/dirty.go) | 修改源模型后执行 `make model`（覆盖 `player_model`/`housing_model`/`trade_model`/`social_model`）。`PlayerActor` 采用 `BaseEntity + iface/impl`（15 个无锁 `IPlayerModule` 统一嵌入 `BasePlayerModule[M]`：10 个持久化模块自动绑定归属嵌套子模型与容器、`m.Data()` 零反射直连，纯内存/纯行为模块传 `iface.NoModel`；`IPlayer` 收口防越界，仅归属模块可修改自身数据），`SaveMode` 统一存盘（`SaveDirty=1` 错峰节流/高价值资产/下线，`SaveAll=0` 用于 `PreStop` 整文档 `ReplaceOne` 兜底），空闲/显式下线主动 `Poison` 回收内存；全集群业务代码实现 0 锁（`SeasonRankActor` 复用 `arank v1.0.1` Redis 实时榜并接入 `SchedulerActor` 每周定时结算；`CombatActor`/`RaidActor`/`BattlefieldActor`/`AccountActor` 私有状态 + `ScheduleOnce`）；`Housing`/`Trade`/`Social` 均已收敛为单一 `gsgen` 内存模型（无影子双写副本）并支持可选 MongoDB 增量持久化 |
| 移动与同步 | [World 启动](../apps/world/cmd/main.go)、[场景](../apps/world/internal/scene)、[动态网格控制面](../apps/shared/meshctrl/controller.go)、[无位面主城](../apps/shared/world/city.go)、[世界设计](world.md) | Gate → Avatar → Region/MeshCell；支持 `meshSlot` 动态网格与 `Region`/`CombatActor` 无损热移交（零停服 World 滚动替换）及无位面主城三层疏导（去人碰高容 + 多主城自由传送 + 溢出卫星城镇动态开放业务）。变更批次发往 Gate |
| 协议与客户端 | [对外协议](../proto/file/ret)、[对内协议](../proto/file/inner)、[rpcgen](../tools/rpcgen/main.go)、[RPC 全链路图](architecture.md#对外-rpc-全链路调用图与路由分发)、[路由元数据](../apps/shared/rpcmeta/routes.gen.go)、[生成服务契约](../apps/shared/rpcx/services.gen.go)、[泛型分发器](../apps/shared/rpcx/dispatcher.go)、[网络](../client/network.gd)、[生成常量](../client/rpc_ids.gen.gd)、[编码](../client/wire.gd)、[Robot](../apps/robot) | 对外协议按业务域拆分并通过 `option (ret.service)` 声明独占 100 步长模块号段（`10000..11499`）与 `option (ret.rpc)` 声明路由/鉴权/重试/落盘元数据（`rpcgen` 生成期强校验号段无重叠、不越界、全仓唯一），对内协议按服务域拆分为 `common`/`gate`/`game`/`world`/`admin`；执行 `make proto` 一步生成 Go pb、`ret.Rpc_Id`、`rpcmeta` 路由表、`rpcx` `*ServiceServer[C]` 接口 + `Bind*Service`/`BindAuto` 与 Godot `client/rpc_ids.gen.gd`；`PlayerActor` 模块在 `RegisterModule` 自动经 `rpcx.BindAuto` 绑定，各服务实现生成的 `*ServiceServer` 接口（全仓生产代码零手工逐条注册） |
| 管理与运维后台 | [Admin 入口](../apps/admin/cmd/main.go)、[RBAC/安全](../apps/admin/internal/rbac.go)、[控制台 API](../apps/admin/internal/server.go)、[独立 JSONL 流水](../apps/shared/eventlog/eventlog.go)、[Vue 3 前端](../web/admin)、[Game 管理 Actor](../apps/game/internal/admin_actor.go) | 生产级实名制 GM · Ops · 安全治理平台（Vue 3 + Element Plus 经 `go:embed` 内嵌，0 业务锁）：一次性 Bootstrap 超管 + Argon2id + RFC 6238 TOTP MFA + Redis 有状态会话/CSRF + 14 项原子权限 RBAC/区服隔离 + Scoped API Key + 高危操作 Maker-Checker 双人审批 + 宿主机 `--reset-superadmin` 应急 CLI；实名审计与 Game 道具/货币流水输出至独立轮转 JSONL 文件（`[eventlog]` 配置，供 ELK/Filebeat 采集） |

## 本轮之后的工作

已完成 **P0（A01–A14）**、**P1（B01–B10）**、**P2 开放世界家园（C01–C03）**、**P3 玩法模块（D01–D05）**、**P3.5/P3.6（G01–G12、H01–H05）**、**P3.8 生产级基础设施与大区解耦（I01–I10）**、**P4 前沿无缝大世界演进（E01–E06）**、**P5 技能/原子效果/Buff/光环与动作打铁体系（S01–S04）** 以及 **P6 核心玩法全套四项（M01 门派双武器多心法实时切武/剑三式奇穴/门派日常、M02 5/10/20 人 × 普通/英雄去奶妈机制团本与多阶段 Boss AI、M03 装备打造/强化祝福值保底/随机词条与复式账本零和校验、M04 50v50 帮会战与阵营据点攻防战）** —— **全部单机可开发研发任务已 100% 收口**。

### 当前单机可随时执行的复核项

- **宿主机 Windows Godot 实机复核**：`godot_console.exe --check-only`（全量 21 份 `.gd`，含 `asset_catalog.gd` / `entity_rig.gd` / `vfx_manager.gd` / `ui/combat_hud.gd`）与 `client/wire_test.gd`（11 组往返断言）均已在 Godot 4.8.stable 实测通过；图形窗口联机目检 `K`/`X`/`P`/`N`/`U` 面板及放入 VRM/Mixamo 资产按 [国风武侠美术与动作接入指南](client-wuxia-assets.md) 执行。

### 终期事项：WSL 单机环境暂无法执行的事项（最后执行）

以下 **5 项（`C04`、`C05`、`C06`、`C07`、`D06`）** 均已在 [roadmap.md](roadmap.md#终期事项多物理机与云端生产验收wsl-单机环境暂无法执行最后执行) 单独归口并标记为**最后执行**（单机 9 进程实盘已由 `tools/local-acceptance.sh` 与 `tools/mesh-hot-upgrade.sh` 跑通，真机集群级验收待全部单机研发项完工且具备多机/云端环境后再统一执行）：

1. **多物理机故障演练（`C04`、`C05`）**：跨物理机部署双 World / Housing，验证真实跨机断网、节点强杀 RTO、跨机弹道与庄园一致性（需多台物理机/云服务器）。
2. **多机阶梯万人压测与跨机扩缩容（`C06`、`C07`）**：独立压测机群运行 `bin/robot -ramp 100,500,2000,10000` 实测万人规模瓶颈，并验证多机热点隔离与 Dynamic Server Meshing 跨机 `Drain`/`Split`/`Merge` 扩缩容（WSL 单机硬件无法承载）。
3. **生产 K8s 与云端灾备演练（`D06`）**：真实 `docker build` + K8s 集群部署、Prometheus/Alertmanager 真实告警、生产滚动热升级以及云端托管 MongoDB PITR/快照恢复实测 RTO（需真实 K8s 集群与云数据库）。

## 版本与已知限制

- gsgen 根标签 v1.3.0 对应 5cbf5f6c0e92。go.mod 同时锁定运行库和工具，正常开发不需要同级 gsgen 仓库。不要用旧的全局生成器。升级检查与历史列表兼容见[模型验证](operations.md#gsgen-模型生成及验证)。
- `go test` 需要真实 `etcd`（`GRAIN_TEST_ETCD_ENDPOINTS`，默认 `127.0.0.1:2379`）以运行 Gate/Game/World 集群测试、真实 `Redis`（`GRAIN_TEST_REDIS_ADDR`）以运行 `arank` 赛季榜与 Auth 限流/票据集成测试、真实 `MongoDB`（`GRAIN_TEST_MONGO_URI`）以运行隔离库测试；未配置或未启动对应依赖时相应测试会自动跳过。CI（`.github/workflows/ci.yml`）已同时拉起 `etcd` 与 `redis` 容器。
- 榜单依赖已切换为 `github.com/chenxyzl/arank v1.0.1` 并移除旧 `rank` `replace`。本轮 go vet ./apps/... 报告 shared/config 与 shared/table 中私有字段 JSON 标签告警。
- 同机双 World 通过回归不代表已验证跨物理机容错、万人持续移动或正式认证。规划和已实现内容分别见[目标设计](server-design.md)与[当前架构](architecture.md)。
