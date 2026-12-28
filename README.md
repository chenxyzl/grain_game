# grain_game

基于 Go 1.27、Grain v1.4.1 与 Godot 4 的多人无缝开放世界 MMORPG 完整示例：
- **Auth**：HTTPS 账号注册/登录、限流、封禁与维护模式，一次性入服票据按协议绑定，支持 `etcd`（默认随机选 Gate）与 `static`（SLB/固定域名）双模式发现；`/v1/servers` 零地址暴露。
- **Gate**：单进程统一帧层同时承载 **WebSocket/WSS（Web）**、**TCP+TLS（PC）** 与 **KCP/UDP+AES-256（移动端，支持 QUIC 风格 SessionID+HMAC 的 Wi-Fi↔5G 无感连接迁移）**，支持首帧票据认证、跨协议即时顶号、DirectPush 实时推送、按活跃 Region/MeshCell 订阅裁剪、三级距离/社交 LOD 频率调度、单连接下行带宽预算与相对量化 `zstd` 位压缩快照（实测节省 74.6% AOI 带宽）。
- **Game / World / Housing / Social / Match / Trade**：全集群 0 业务锁、100 个对外 RPC（19 服务）；`PlayerActor` 采用 15 个无锁 `IPlayerModule`（10 个 `gsgen` 嵌套子模型自动绑定），涵盖正式版邮件（MongoDB、附件原子领取、转账退款、全服广播）、角色生命周期与软注销、背包分包/装备、**P5 六层原子效果动作战斗体系**（去奶妈仅设 T/D、无 GCD 动作节奏 + 200ms 预输入、定力破防与 RTT 校准连续打铁弹反、残心回精净化常世、光环小队直连与 `SyncScope` 三级裁剪、500ms 延迟补偿、GAS 层级 Tag 与纯 Go 3D 多层 NavMesh/LOS）、**P6 核心玩法全套**（门派归属/同武器多心法战中实时 `ROUTE_AVATAR` 易武切武/剑三式奇穴、5/10/20 人 × 普通/英雄去奶妈机制团本与多阶段 Boss AI、装备打造/祝福值保底不碎装强化/随机词条 `SkillModifier` 与复式账本零和校验、50v50 帮会战与阵营据点攻防战——安全区与副本玩家无碰撞、野外与帮战保留碰撞体堵门及 `NoUnitCollision` 潜行破阵）、**Dynamic Server Meshing（显式 `meshSlot` 网格控制面、BSP 动态分裂/合并、Ghost 幽灵镜像滞回无锁跨界、SoA 零分配空间引擎与无位面主城三层疏导）**、复式资产账本 + 事务 Outbox 与反作弊行为风控、开放世界家园、跨 Gate 聊天/好友/组队/公会、副本匹配与交易拍卖行。
- **全链路不停服线上修复与滚动热替换（核心特点）**：覆盖全部 9 类服务与运营热控——单接口 `disabled_rpc_ids` 秒级无锁熔断、Excel 配表 SHA-256 校验全集群热更、TLS 证书无感热轮转、日志级别免重启切换；`Auth`/`Admin` 无状态零中断滚动，`Game`/外围服务依托 Grain Rendezvous 自动迁出 + `PreStop` 全量存盘 + etcd 唯一锁不断线热替换，`Gate` 优雅摘流 + 30s 宽限期自动无感重连，**`World` 依托 `MeshController` + `Region`/`CombatActor` 内存状态热移交协议（`Freeze/Export → Import → Cutover → Commit/Abort`）经 `POST /api/ops/mesh/drain` 一键排空老节点，实现新版 `World` 启新停老期间玩家不断线、不瞬移、战斗与 NPC 复活状态零丢失**（详见 [线上不停服修复流程](docs/operations.md#线上-bug-不停服修复与滚动替换流程)）。
- **Admin（GM · Ops · 安全治理后台）**：基于 **Vue 3 + TypeScript + Vite + Element Plus**（源码位于 [web/admin](web/admin)，打包后通过 `go:embed` 嵌入单二进制 `bin/admin`，0 业务锁），实现一次性 Bootstrap 超管、实名账号密码（Argon2id + RFC 6238 TOTP MFA + Redis 有状态会话与 CSRF 防护）、14 项原子权限 RBAC 与区服隔离、Scoped M2M API Key、高危操作 Maker-Checker 双人审批流、宿主机 `--reset-superadmin` 应急恢复 CLI 及不可篡改 JSONL 实名审计；覆盖玩家账号封禁/踢人/异常内存抛弃回档、角色软注销、道具/金币/定向与全服邮件、集群与多协议 Gate 总览、区服维护开关、动态网格/主城调控、HotScript 规则热更、复式账本对账与反作弊 128 帧回放审计。
- **Godot 4 3D 客户端（21 份模块化 GDScript）**：正式登录/选服/选角、PC TCP+TLS / Web WSS 切换、原生 BitPack v1 AOI 量化解包、**国风武侠 3D 骨骼模型与动作框架**（[asset_catalog.gd](client/asset_catalog.gd) + [entity_rig.gd](client/entity_rig.gd) 自动发现 VRoid `.vrm` + Mixamo `AnimationLibrary` + `BoneAttachment3D` 武器挂点与战马坐骑动画，支持 `HitstopMs` 骨骼定格顿帧与无资产程序化分型兜底）、动作打铁与精力定力条（`E` 弹反/`Shift` 闪避/`C` 残心/`V` 受身/`X` 战中易武动态变招技能栏）、门派双武器奇穴（`K`）、5/10/20 人机制团本大厅（`P`）、装备打造/强化保底/洗练（`N`）、50v50 帮会战与据点攻防（`U`）、多主城自由传送（`T`）、左下角实时聊天框（`Enter`）、邮箱收发与寄金币（`M`）、背包/装备（`I`）、任务/坐骑/家园与 F3 调试层。

![Godot 联机演示](docs/images/frontier.png)

## 快速启动正式多协议完整集群（推荐）

1. 启动本地基础设施（etcd、MongoDB、Redis），可使用随库提供的一键 Compose：
   ```bash
   docker compose -f deploy/dev-deps/compose.yaml up -d
   ```
2. 初始化本地私有配置（首次运行）：
   ```bash
   cp config/secret.example.toml config/secret.toml && chmod 600 config/secret.toml
   # 填写本地 MongoDB (mongodb://127.0.0.1:27017) 与 Redis (127.0.0.1:6379)
   ```
3. 一键构建并启动全部 9 类服务（Auth + Gate WSS/TCP/KCP + Game + 东西 World + Housing/Social/Match/Trade + GM/Ops 控制台）：
   ```bash
   bash tools/formal-world.sh
   ```
4. 体验与验收：
   - **打开 GM & Ops 后台**：浏览器访问 `http://127.0.0.1:8450/`
   - **一键多协议端到端验收**：`bash tools/formal-baseline.sh`
   - **Godot 4 PC 客户端（TCP+TLS）**：导入 [client/project.godot](client/project.godot) 并传入 `-- --auth=https://127.0.0.1:8443 --transport=tcp --insecure-tls`

> 如需本地免登录游客快速联调，仍可使用 `bash tools/small-world.sh` + `bash tools/baseline.sh`。

## 文档导航

| 任务 | 阅读入口 |
|---|---|
| 新 AI 接手项目、定位代码及复现验证 | [开发交接](docs/handoff.md) |
| 按优先级实施、验收与追踪进度 | [实施清单](docs/roadmap.md) |
| 理解进程、模块、GM/Ops 后台、多协议与调用链 | [架构与实现](docs/architecture.md) |
| 理解背包分包、道具分类与可插拔使用注册表 | [背包与道具系统设计](docs/inventory.md) |
| 理解技能、原子效果拆解、Buff 与光环系统设计 | [技能、原子效果、Buff 与光环系统设计](docs/skill-system.md) |
| 理解 P6 核心玩法（门派双武器心法/奇穴、5/10/20 人团本、打造词条与帮会战） | [P6 核心玩法演进设计](docs/p6-gameplay-design.md) |
| 规划登录授权、角色归属与服务拆分 | [Auth、Game、World 与 Housing 设计](docs/server-design.md) |
| 通用基础设施标准、大区解耦与角色转服设计 | [基础设施与大区解耦演进设计](docs/infrastructure-design.md) |
| 面向万级/十万级 CCU 的前沿演进蓝图 | [前沿无缝大世界演进规划](docs/future-architecture.md) |
| Actor 深度优化、无状态本地 Worker 与 `Ask` 重入备忘 | [Actor 模型演进与优化备忘](docs/actor-optimization-notes.md) |
| 操作 3D 客户端（聊天/邮箱/背包/TCP+TLS） | [Godot 客户端](docs/client.md) |
| 为客户端接入免费国风武侠 3D 模型与 Mixamo 动捕 | [国风武侠美术与动作接入指南](docs/client-wuxia-assets.md) |
| 理解空间索引、模拟、热点、迁移和协议 | [开放世界](docs/world.md) |
| 部署、配置分层、监控、不停服修复与滚动替换 | [运行与验证手册](docs/operations.md)（含 [不停服修复流程](docs/operations.md#线上-bug-不停服修复与滚动替换流程)） |
| 生产容器镜像构建与 Kubernetes 编排部署 | [K8s 生产部署指南](deploy/k8s/README.md) |
| 修改代码与配置分层协作规则 | [协作约定](AGENTS.md) |

## 配置分层原则

所有配置键均先在 [config/base.toml](config/base.toml) 声明（敏感凭据与私有拓扑保持 `""` 空值占位），非敏感环境差异在 [config/dev.toml](config/dev.toml) 与 [config/release.toml](config/release.toml) 分别覆盖，真实凭据与私有连接串仅通过未入库的 `config/secret.toml`（参照 [config/secret.example.toml](config/secret.example.toml)）或环境变量注入。模型开发参见 [gsgen 持久化](docs/architecture.md#gsgen-持久化)。
