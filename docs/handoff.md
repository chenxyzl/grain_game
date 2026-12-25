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
| 模型存储 | [角色模型](../apps/game/internal/player_model)、[家园/交易/社交模型](../apps/housing/internal/housing_model)、[玩家模块接口](../apps/game/internal/iface/1.base.go)、[自动绑定](../apps/game/internal/iface/model_binder.go)、[缓存与刷盘](../apps/game/internal/player_cache.go)、[增量写入](../apps/shared/mongo_helper/dirty.go) | 修改源模型后执行 `make model`（覆盖 `player_model`/`housing_model`/`trade_model`/`social_model`）。`PlayerActor` 采用 `BaseEntity + iface/impl`（10 个无锁 `IPlayerModule` 统一嵌入 `BasePlayerModule[M]`：7 个持久化模块自动绑定归属嵌套子模型与容器、`m.Data()` 零反射直连，纯内存模块传 `iface.NoModel`；`IPlayer` 收口防越界，仅归属模块可修改自身数据），`SaveMode` 统一存盘（`SaveDirty=1` 错峰节流/高价值资产/下线，`SaveAll=0` 用于 `PreStop` 整文档 `ReplaceOne` 兜底），空闲/显式下线主动 `Poison` 回收内存；全集群业务代码实现 0 锁（`SeasonRankActor` 复用 `arank v1.0.1` Redis 实时榜并接入 `SchedulerActor` 每周定时结算；`CombatActor`/`AccountActor` 私有会话 + `ScheduleOnce`）；`Housing`/`Trade`/`Social` 均已收敛为单一 `gsgen` 内存模型（无影子双写副本）并支持可选 MongoDB 增量持久化 |
| 移动与同步 | [World 启动](../apps/world/cmd/main.go)、[场景](../apps/world/internal/scene)、[世界设计](world.md) | Gate → Player → Avatar → Region。变更批次发往 Gate。当前 Home 已拆除，历史性能数据需区分部署拓扑 |
| 协议与客户端 | [对外协议](../proto/file/ret)、[对内协议](../proto/file/inner)、[rpcgen](../tools/rpcgen/main.go)、[RPC 全链路图](architecture.md#对外-rpc-全链路调用图与路由分发)、[路由元数据](../apps/shared/rpcmeta/routes.gen.go)、[生成服务契约](../apps/shared/rpcx/services.gen.go)、[泛型分发器](../apps/shared/rpcx/dispatcher.go)、[网络](../client/network.gd)、[生成常量](../client/rpc_ids.gen.gd)、[编码](../client/wire.gd)、[Robot](../apps/robot) | 对外协议按业务域拆分并通过 `option (ret.service)` 声明独占 100 步长模块号段（`10000..11499`）与 `option (ret.rpc)` 声明路由/鉴权/重试/落盘元数据（`rpcgen` 生成期强校验号段无重叠、不越界、全仓唯一），对内协议按服务域拆分为 `common`/`gate`/`game`/`world`/`admin`；执行 `make proto` 一步生成 Go pb、`ret.Rpc_Id`、`rpcmeta` 路由表、`rpcx` `*ServiceServer[C]` 接口 + `Bind*Service`/`BindAuto` 与 Godot `client/rpc_ids.gen.gd`；`PlayerActor` 模块在 `RegisterModule` 自动经 `rpcx.BindAuto` 绑定，各服务实现生成的 `*ServiceServer` 接口（全仓生产代码零手工逐条注册） |
| 管理与运维后台 | [Admin 入口](../apps/admin/cmd/main.go)、[RBAC/安全](../apps/admin/internal/rbac.go)、[控制台 API](../apps/admin/internal/server.go)、[独立 JSONL 流水](../apps/shared/eventlog/eventlog.go)、[Vue 3 前端](../web/admin)、[Game 管理 Actor](../apps/game/internal/admin_actor.go) | 生产级实名制 GM · Ops · 安全治理平台（Vue 3 + Element Plus 经 `go:embed` 内嵌，0 业务锁）：一次性 Bootstrap 超管 + Argon2id + RFC 6238 TOTP MFA + Redis 有状态会话/CSRF + 14 项原子权限 RBAC/区服隔离 + Scoped API Key + 高危操作 Maker-Checker 双人审批 + 宿主机 `--reset-superadmin` 应急 CLI；实名审计与 Game 道具/货币流水输出至独立轮转 JSONL 文件（`[eventlog]` 配置，供 ELK/Filebeat 采集） |

## 本轮之后的工作

已完成 P0（A07–A14）、P1（B01–B10）、P2 开放世界家园（C01–C03）、P3 全部玩法模块（D01–D05）、P3.5/P3.6 与 **P3.8 生产级基础设施与大区解耦（I01–I10）** 的代码实现与竞态验证。

### 下一阶段最高优先级研发任务

- **E02 动态网格切分（Dynamic Server Meshing）、World 无感热移交与无位面主城疏导**（[roadmap.md](roadmap.md#p4-前沿无缝大世界演进规划)、[future-architecture.md](future-architecture.md#e02-动态网格切分dynamic-server-meshingworld-无感热移交与无位面主城疏导最高优先级)）：补齐 [线上 Bug 不停服修复流程](operations.md#线上-bug-不停服修复与滚动替换流程) 中 `World` 无法无感滚动替换的最后一块短板，首先落地显式 `meshEpoch` 网格控制面与 `Region`/`Avatar`/`Combat` 内存状态热移交协议（`Drain→Snapshot→Restore→Cutover`），再演进动态分裂/合并与无位面主城三层疏导（无战斗高容去人碰降频 + 多主城自由传送 + 溢出时周边城镇动态开放主城业务）；**待全链路不停服修复能力完全实现并验收后，将该特性作为项目核心特点写入 [README.md](../README.md)**。

### 待真机集群现场验收任务（C04–C07、D06）

剩余 **C04、C05、C06、C07 与 D06** 已交付分片/混沌/压测/告警代码与手册，当前状态为**待验证**，需要多台物理机集群与真实 Prometheus/MongoDB/Godot 环境完成现场验收：

1. **宿主机一键正式集群复测**：在 WSL 运行 `bash tools/formal-world.sh` 启动完整 9 类服务（Auth HTTPS + Gate WSS/TCP/KCP + Game + 双 World + Housing/Social/Match/Trade + Admin），用 Godot 4 和 Robot 复测 `client/wire_test.gd`、登录/选服/选角、邮箱（`M`）、F3 调试层、B 键建造、战斗/任务/坐骑。
2. **多物理机演练（C04、C05）**：按[跨机演练手册](operations.md#c04-至-c07-跨物理机演练压测与热点扩缩容手册)在不同物理机部署双 World，实测跨界/断网/杀进程恢复耗时与跨机子弹/庄园故障一致性。
3. **阶梯压测与热点扩缩容（C06、C07）**：使用 `bin/robot -ramp 100,500,2000,10000` 记录真机各档规模、P50/P95/P99、失败数及资源瓶颈，实测热点隔离迁移与回退。
4. **发布前演练（D06）**：在集群环境用 `promtool` 与 Grafana 验证 [alerts.yml](../deploy/monitoring/alerts.yml)，执行滚动升级、云端 MongoDB 备份/PITR 恢复并记录实测 RTO 后将 C04–C07、D06 标为已完成。

## 版本与已知限制

- gsgen 根标签 v1.3.0 对应 5cbf5f6c0e92。go.mod 同时锁定运行库和工具，正常开发不需要同级 gsgen 仓库。不要用旧的全局生成器。升级检查与历史列表兼容见[模型验证](operations.md#gsgen-模型生成及验证)。
- `go test` 需要真实 `etcd`（`GRAIN_TEST_ETCD_ENDPOINTS`，默认 `127.0.0.1:2379`）以运行 Gate/Game/World 集群测试、真实 `Redis`（`GRAIN_TEST_REDIS_ADDR`）以运行 `arank` 赛季榜与 Auth 限流/票据集成测试、真实 `MongoDB`（`GRAIN_TEST_MONGO_URI`）以运行隔离库测试；未配置或未启动对应依赖时相应测试会自动跳过。CI（`.github/workflows/ci.yml`）已同时拉起 `etcd` 与 `redis` 容器。
- 榜单依赖已切换为 `github.com/chenxyzl/arank v1.0.1` 并移除旧 `rank` `replace`。本轮 go vet ./apps/... 报告 shared/config 与 shared/table 中私有字段 JSON 标签告警。
- 同机双 World 通过回归不代表已验证跨物理机容错、万人持续移动或正式认证。规划和已实现内容分别见[目标设计](server-design.md)与[当前架构](architecture.md)。
