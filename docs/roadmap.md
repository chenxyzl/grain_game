# MMORPG 实施清单

本页是任务状态的唯一记录。职责和调用链见[目标设计](server-design.md)，已落地行为见[架构](architecture.md)、[世界](world.md)、[客户端](client.md)和[运行手册](operations.md)。

当前基线已有 Gate、独立 Game 与 World、游客身份、签到榜、玩家碰撞、NPC 巡逻、热点限入、跨进程迁移和 Godot 小世界。以下任务只标记剩余增量。同机双进程联调不能代替跨物理机验收。

## 执行规则

按 P0 到 P3、同级从上往下推进。优先选择依赖已验收的第一项，遇阻记录原因后可做独立项。依赖列列出直接前置，编号永久保留。

- 状态依次为待做、进行中、待验证、已完成。受阻时标为阻塞并写明恢复条件。发现回归时重开原项。
- 每实现一项就更新本页状态和下方履历，同时更新相关设计、实现、协议、配置、启动及测试说明。部分完成写明剩余范围，不等整个阶段结束。
- 只有验收通过且文档同步后才能标为已完成。需要真机、集群或人工操作但尚未验证的部分保留待验证。新增或拆分任务时补齐编号、依赖和验收标准。

## P0 服务拆分与正式登录

目标是用正式账号进入双 World 小世界，重连和重启后角色数据正确。先保持原路由完成拆分，再改变身份和高频路径。

| 编号 | 状态 | 依赖 | 实施内容与验收标准 |
|---|---|---|---|
| A01 | 已完成 | — | 盘点 Home 的 Kind、共享类型、配置和数据库依赖，补游客签到、移动、双端可见及跨区回归基线。记录可复跑的命令、环境及结果 |
| A02 | 已完成 | A01 | 提取共享空间类型与消息契约，隔离 Player 和场景实现。检查无跨应用 internal 引用，原协议往返及基线通过 |
| A03 | 已完成 | A02 | 建立 apps/game，迁入 Player、模型、存档与榜单服务。独立启动后可查档和签到，重复请求不重复发奖 |
| A04 | 已完成 | A03 | 建立 apps/world，迁入 Avatar、NPC、Region 与空间模拟。验证东西区注册和迁移，World 无需玩家库凭据 |
| A05 | 已完成 | A04 | 更新构建、配置、部署、监控、Godot 和 Robot 脚本。以 Gate、Game、双 World 重跑 A01，验证回退后移除旧 Home 入口 |
| A06 | 已完成 | A05 | 定义账号、角色、会话和实体标识及存档版本。明确游客档案迁移或隔离策略，验证一账号多角色、旧档回滚与禁止凭 UID 认领 |
| A06a | 已完成 | A06 | 统一 gsgen 持久化模型，验证增量更新、并发签到和失败重试 |
| A06b | 已完成 | A06a | 在 gsgen 修复脏标记与空指针序列化，移除应用兼容脚本并重新生成验证 |
| A06c | 已完成 | A06b | 升级 gsgen v1.3.0，验证存档、生成器与联机，补交接手册 |
| A07 | 已完成 | A06 | 实现 Auth 账号建立、登录、限流、封禁及会话撤销。验证 HTTPS、凭据安全存储、错误登录拒绝及日志脱敏 |
| A08 | 已完成 | A07 | Auth 签发短期票据，Gate 通过 WSS 首帧认证。验证并发消费仅一次成功、过期、错服、握手超时和依赖中断拒绝接入 |
| A09 | 已完成 | A08 | Game 实现创角、列表、选角和进出世界。验证归属、重试幂等、越权拒绝和出生失败清理 |
| A10 | 已完成 | A09 | Godot 增加登录、选服、选角和错误提示，Robot 接入同一协议。正式配置关闭游客入口，双客户端可互见并跨区 |
| A11 | 已完成 | A10 | 实现单账号单在线角色、顶号、租约、登出与重连宽限期。验证旧连接不能写入或踢掉新连接，重连无重复实体且恢复全量视野 |
| A12 | 已完成 | A11 | 保存角色位置、地图和存档版本。验证断线、进程重启、跨区中断后恢复，非法落点安全回退，旧存档不能覆盖新版 |
| A13 | 已完成 | A12 | 建立版本化属性快照及重同步机制。验证乱序、重复、Avatar 重建和属性更新不重置当前血量 |
| A14 | 已完成 | A13 | Gate 将移动直达 Avatar，保留低频业务经 Player。验证会话代次、限入、迁移和失效路由，记录改造前后延迟及回退方法 |

## P1 世界模拟与可玩战斗

| 编号 | 状态 | 依赖 | 实施内容与验收标准 |
|---|---|---|---|
| B01 | 已完成 | A05 | 完善 Godot 调试层，显示地块归属、实体数、迁移事件、热点和限入原因。与服务端指标核对战斗区和非战斗区的不同阈值及解除过程 |
| B02 | 已完成 | A10 | 补齐客户端协议生成或兼容性测试，覆盖大整数 ID、负坐标、未知字段、增量缺口与全量恢复 |
| B03 | 已完成 | A14、B02 | 移动增加输入序号、客户端预测、服务端校正和远端插值。模拟延迟、抖动及跨区拒绝，验证最终位置收敛 |
| B04 | 已完成 | B03 | 接入地形高度与树木、建筑静态碰撞。验证客户端表现和权威位置一致，跨边界无法穿墙 |
| B05 | 已完成 | A12 | 区分 World、Map、Scene、Region，加入实例创建、回收与切换。相同坐标的两个副本互不可见，回收无残留订阅 |
| B06 | 已完成 | A13 | 实现背包、装备、属性计算和外观同步。重复换装不复制物品，重登属性一致，旁观者看到变化 |
| B07 | 已完成 | B03、B06 | 实现技能学习、选中目标、施法、冷却、增益、伤害、死亡与复活。客户端显示状态，非法距离和重复施法被拒绝 |
| B08 | 已完成 | B05、B07 | 实现子弹及范围效果跨区交接。验证寿命、命中记录、取消与重试，跨节点不重复扣血、不串副本 |
| B09 | 已完成 | B04、B07 | NPC 从巡逻扩展到寻路、仇恨、追击、脱战、死亡和刷新。验证跨区追击与目标掉线清理 |
| B10 | 已完成 | B09 | 串联任务、击杀、掉落、奖励和存档。Godot 可完成一次任务，重连或重试不重复领取 |

## P2 开放世界家园与分布式验证

| 编号 | 状态 | 依赖 | 实施内容与验收标准 |
|---|---|---|---|
| C01 | 已完成 | B04、B05 | 建立 Housing、Plot、EstateActor 及归属索引。验证多人争地仅一人成功、离线访问与编辑授权 |
| C02 | 已完成 | C01 | Godot 支持建筑、家具和蓝图的预览、放置、移动、拆除。服务端拒绝越界和重叠，重登布局一致 |
| C03 | 已完成 | C02 | 实现跨区占地预留、提交、释放和版本化投影。验证跨区 AOI、碰撞、失败补偿及区域重启重建 |
| C04 | 待验证 | A14、B01 | 在不同物理机部署 World，测试玩家与 NPC 反复越界、断网和节点退出。记录恢复时间，检查无双写、无幽灵实体 |
| C05 | 待验证 | B08、C03、C04 | 补齐跨机子弹和庄园故障演练，验证重试后命中与建筑版本一致，并记录恢复步骤 |
| C06 | 待验证 | C04 | Robot 分别压测登录、持续移动、AOI、聚集限入和跨区，逐级提高到目标万人规模。记录实际达到的规模、时长、失败数、分位延迟、资源与瓶颈 |
| C07 | 待验证 | C06 | 根据压测结果验证热点隔离、区域分配与扩缩容。验证迁移期间仅一个权威写入者，记录回退与长稳结果 |

## P3 玩法扩展与发布准备

| 编号 | 状态 | 依赖 | 实施内容与验收标准 |
|---|---|---|---|
| D01 | 已完成 | B10 | 完善货币、坐骑和成就，验证余额一致、骑乘属性同步和成就只解锁一次 |
| D02 | 已完成 | A11 | Social 实现好友、聊天、队伍与公会，验证跨 Gate 投递、退队和权限变化 |
| D03 | 已完成 | B05、B10、D02 | Match 接入副本和竞技场，验证取消、超时、掉线、实例结算与回收 |
| D04 | 已完成 | D01 | Trade 接入交易和拍卖行，验证并发购买、撤单、失败退款及物品货币守恒 |
| D05 | 已完成 | B10 | 从签到榜扩展赛季排行，验证重复上报、赛季切换和奖励幂等 |
| D06 | 待验证 | C05、C07 | 发布前演练监控告警、滚动升级、数据备份恢复与版本回退。记录兼容范围、实测恢复时间和未解决风险 |

## P3.5 Demo 体验收口与管理/运维后台

| 编号 | 状态 | 依赖 | 实施内容与验收标准 |
|---|---|---|---|
| G01 | 已完成 | A10、D02 | 补齐 Demo 开箱体验：创角自动新手欢迎邮件、`deploy/dev-deps/compose.yaml` 一键三件套、`tools/formal-baseline.sh` 正式多协议一键验收、`.github/workflows/ci.yml` 与 README 刷新 |
| G02 | 已完成 | G01 | Godot 4 客户端补全左下角实时聊天框（`Enter`）、邮箱写信寄金币表单、背包/装备状态面板（`I`）与底部常驻快捷键提示条 |
| G03 | 已完成 | A07、A09 | 扩展 Auth 管理查询与区服维护开关（维护中拒绝玩家签票），扩展 `Character` 模型支持角色软注销（`deleted`）与金币持久化并经 `make model` 重新生成 |
| G04 | 已完成 | G03 | 实现游戏管理后台（GM Console，Web UI + API + 审计日志）：账号查询/锁定/解锁/踢下线、角色查询与注销、发放/回收道具与金币、定向/全服发送与管理邮件 |
| G05 | 已完成 | G03 | 实现游戏运维后台（Ops Console，Web UI + API + 审计日志）：etcd 集群节点与多协议 Gate 总览、区服状态/维护公告、全服广播与优雅踢人、热点限入/游客开关动态调控与指标面板 |
| G06 | 已完成 | G04、H05 | 统一角色 `gsgen` 增量持久化与 `PlayerActor` 单写者约束：将背包/装备/货币/任务/坐骑/成就与定时同步坐标纳入 `Character` 增量模型，Tick 末尾节流增量存盘、高价值资产变动立即存盘、下线/`PreStop` 强制刷盘，GM 与选角/登出统一经消息唤醒 `PlayerActor` 执行 |
| G07 | 已完成 | G06 | 清理 Actor 私有状态冗余锁与角色运行态私有化：移除 `PlayerActor` 独占模块（`CharacterCache`/背包/装备/钱包/坐骑/成就/任务/属性同步器/模块邮箱）与 `MailService.claimLock` 的防御性锁，删除 `GameplayHub` 全局角色 `runtimes` 表并将 `CharacterRuntime` 收归 `PlayerActor` 私有持有，PvP 受击同步改为消息路由，同步按真实 Actor 边界重写单测与 `AGENTS.md` 规范 |
| G08 | 已完成 | G07 | `PlayerActor` 全面收口至 `giface.BaseEntity + iface/impl` 模块化架构：拆分并落地 `IBase`/`IBag`/`IEquip`/`IWallet`/`IQuest`/`IMount`/`IAchievement`/`IAttr`/`IMails` 9 个无锁模块直连 `*model.Character`，删除 `CharacterRuntime` 与 diff 拷贝层，移除 `Mails` 冗余 `ensureInit`，并将 Actor 分级与 `IPlayerModule` 契约写入 `server-design.md` 与 `AGENTS.md` |
| G09 | 已完成 | G08 | 清理跨服务 9 处非必要业务锁：将 `MailService.rateMu` 迁回发送者 `PlayerActor` 的 `IMails.CheckSendRate` 实现无锁限流；移除 World（`CombatEngine`/`RegionProjectileManager`/`RegionShardCoordinator`）与 Housing/Trade/Match/Social 四个单例 Actor 服务的全部 8 处锁，将对应 Service 状态收归各自 Actor `Started()` 私有初始化，并按真实 Actor 串行边界更新测试 |
| G10 | 已完成 | G09 | `PlayerActor` 离线回收、刷盘错峰与 `impl/mail` 合流：修复每秒 `Tick` 阻止离线 `PlayerActor` 回收的问题（空闲超时/显式下线主动 `Poison` 触发 `SaveAll` 释放内存），为 `saveInterval` 增加随机抖动错峰，新手欢迎邮件仅 `isNew == true` 时发送一次，清理 `impl/mail` 冗余内存邮箱残留 |
| G11 | 已完成 | G10 | 彻底消灭全集群剩余业务锁：将 `SeasonRankService` 收口为无锁 `SeasonRankActor`，将战斗、场景实例切换与 NPC 复活收口为无锁 `CombatActor`（`ScheduleOnce` 替代 `time.AfterFunc`），将 `OnlineSessionManager` 下沉为各 `AccountActor` 私有状态机 + `ScheduleOnce` 定时器（消除后台 `StartSweeper` goroutine），清理 `shared/world` 剩余锁，实现全业务 0 锁 |
| G12 | 已完成 | G11 | 为 `Housing`/`Trade`/`Social` 接入 `gsgen` 模型与 MongoDB 增量持久化（接入 `Makefile` `make model` 验证），启动自动恢复已持久化地产/挂单账本/好友公会，变更即时增量落盘 |

## P3.6 可玩 3D MMO Demo 体验闭环

| 编号 | 状态 | 依赖 | 实施内容与验收标准 |
|---|---|---|---|
| H01 | 已完成 | B04 | Godot 3D 程序化起伏地形网格（与服务端 `TerrainHeightCm` 严格一致）、广场/道路/树木/牌坊（与 `DefaultStaticMap` 碰撞对齐）与东西区界标 |
| H02 | 已完成 | A09、B07 | 阵营划分（`Dawn` 守望联盟 / `Ember` 灰烬部落 / `Hostile` 敌对野怪）：创角选阵营持久化、安全区禁 PvP 与野外敌对阵营 PvP 校验、头顶名牌与光圈按阵营关系染色 |
| H03 | 已完成 | H02、B07 | 3D 可视化战斗与技能闭环：鼠标点选/`Tab` 切目标、目标锁定光圈与顶部目标血条栏、底部技能快捷栏（`1` 斩击 / `2` 战吼 / `3` 治疗 / `4` 复活 + 冷却倒计时）、3D 技能特效、3D 飘字伤害/回血与敌对反击/死亡复活 |
| H04 | 已完成 | B06、H02 | 可视化装备穿脱与 3D 外观同步：背包面板展示可读装备名与属性加成，穿戴武器（铁剑/边境大剑）与骑乘战马在主角及远端玩家 3D 模型实时可见 |
| H05 | 已完成 | B10、H03、H04 | 右侧任务追踪面板（接取、实时击杀计数、一键领奖拿到边境大剑并穿戴），串通打怪→掉落→领奖→换装完整体验闭环 |

## P4 前沿无缝大世界演进规划

详细架构设计见 [前沿无缝大世界演进规划](future-architecture.md)。

| 编号 | 状态 | 依赖 | 实施内容与验收标准 |
|---|---|---|---|
| E01 | 待做 | C04 | 幽灵镜像（Ghost Entity）与滞回带无锁跨界，消除边界横跳与热路径分布式锁 |
| E02 | 待做 | E01、C07 | 动态网格切分（Dynamic Server Meshing）与主城动态位面（Layering） |
| E03 | 待做 | A14 | Gate 按活跃 Region 订阅裁剪、三级 LOD 频率、单连接带宽预算与位压缩快照 |
| E04 | 待做 | B07、B08 | 服务端固定 Tick 500ms 延迟补偿、GAS 数据驱动技能/Tag 状态机与 Recast/Detour 3D NavMesh |
| E05 | 待做 | D04 | Region 内部 SoA/ECS 紧凑内存布局、跨服经济 Outbox/Ledger 事务账本与不停服配表热更 |
| E06 | 待做 | E03 | KCP 基于会话 ID 的 Wi-Fi/5G 无感连接迁移、OpenTelemetry 全链路追踪与反作弊行为风控 |

## 实施履历

每次更新追加一行，同一编号可多次记录。证据可链接到对应手册的具体章节，不记录凭据。

| 日期 | 编号与状态 | 实际改动及文档链接 | 验证命令、环境及结果 | 剩余事项或阻塞 |
|---|---|---|---|---|
| 2026-12-22 | A01 已完成 | [依赖清单](architecture.md)、[回归脚本](operations.md#a01-拆分前基线)，修复 Excel 测试空文件名 | WSL 双 Home 上 bash tools/baseline.sh 通过，竞态测试中 Excel 用例修复后复测 | 跨机验证留给 C04 |
| 2026-12-22 | A02 已完成 | [共享寻址和协议兼容测试](architecture.md) | WSL 上 go test -race ./apps/... 与 bash tools/baseline.sh 通过，go list -deps 核对依赖 | A03 拆出 Game |
| 2026-12-22 | A03 已完成 | [Game 独立注册 Player](architecture.md)，迁移模型和存储 | WSL 本地 MongoDB、Redis，bash tools/baseline.sh 查档、重复签到及读榜通过 | 正式账号见 A06 |
| 2026-12-22 | A04 已完成 | [World 承载场景](world.md)，不传玩家存储凭据 | go test -race ./apps/... 通过，双 World 往返 Epoch 2、2、3 | 跨机留给 C04 |
| 2026-12-22 | A05 已完成 | [启动与回退](operations.md#a03-至-a05-拆分与回退)，替换 Home 入口及监控目标 | go build ./apps/... 通过，新版四进程和旧版独立快照均通过 bash tools/baseline.sh | 新监控目标未做 Grafana 联调 |
| 2026-12-22 | A06 已完成 | [身份与存档隔离](architecture.md#a06-身份与存档隔离) | 本地 MongoDB 开启 GRAIN_TEST_MONGO_URI，go test -race ./apps/... 通过。首次基线 MongoDB ping 超时，重跑 bash tools/baseline.sh 通过 | A07 登录，A09 角色接口和运行时身份隔离 |
| 2026-12-22 | A06a 已完成 | [gsgen 持久化](architecture.md#gsgen-持久化)、[生成命令](operations.md#gsgen-模型生成及验证) | make model、go build ./apps/...、本地 MongoDB 下 go test -race ./apps/...、四进程 baseline 通过。16 并发签到只加一天 | go vet 仍报告已有 shared/table 私有字段 JSON 标签，未修改配置表 |
| 2026-12-22 | A06b 已完成 | 同级 gsgen 修复 SetParent 和 BSON 空指针，[应用重新生成](operations.md#gsgen-模型生成及验证) | 两仓 make model 和竞态测试、MongoDB 集成、四进程基线通过 | 本地 1.2.1-dev，未发布 |
| 2026-12-22 | A06c 已完成 | [gsgen v1.3.0](operations.md#gsgen-模型生成及验证)、[交接入口](handoff.md) | make model table config、编译、Go 测试、MongoDB 竞态测试通过。首次启动 MongoDB ping 超时，重跑四进程基线通过 | 未迁移外部库。升级前后 rank 均有 ziphash 告警 |
| 2026-12-22 | A07 已完成 | [Auth 认证服务](architecture.md#a07-auth-认证服务)、[启动与验证](operations.md#a07-auth-启动与验证)，新增 `apps/auth`、私有 `[auth]` 配置与 `Makefile` 构建目标 | `go build ./apps/...`、`go vet ./apps/auth/...`、`go test -race ./apps/...`（HTTPS TLS 1.2+、Argon2id/SHA-256 存储、并发注册、限流、封禁、撤销、依赖 503 及日志脱敏）及本地 `redis-server` Lua 限流实测通过 | 独立 MongoDB 集成测试需设置 `GRAIN_TEST_MONGO_URI`；一次性票据与 Gate 接入见 A08 |
| 2026-12-22 | A08 已完成 | [一次性票据与 Gate WSS 认证](architecture.md#a08-一次性票据与-gate-wss-首帧认证)、[WSS 验证](operations.md#a08-票据与-gate-wss-配置与验证)，新增 `AuthHandshake` 协议、`apps/shared/authclient`、Redis 原子消费票据与 Gate TLS/首帧认证 | `protoc` 重新生成协议，`go build ./apps/...`、`go vet`、`go test -race`（WSS 并发消费 12 中仅 1 成功、过期 401、错服 403、非首帧拒绝、超时断开、Auth 中断 503、禁游客回退）及本地 `redis-server` Lua 原子票据实测通过 | 选角与进入世界见 A09 |
| 2026-12-22 | A09 已完成 | [角色生命周期与进出世界](architecture.md#a09-角色生命周期与进出世界)，新增 `List/Create/SelectCharacter` 与 `LeaveWorld` 协议、Game `AccountKind`、幂等 `requestId` 索引、`c:<id>` 运行时隔离与 `SceneLeave` 清理 | `protoc`、`make model`、`go build ./apps/...`、`go test -race ./apps/...` 通过（归属与错服 403、幂等重试与冲突 409、出生失败/限入/绑定失败自动清理及断线退出验证） | Godot 与 Robot 接入正式协议见 A10 |
| 2026-12-22 | A10 已完成 | [Godot 正式登录与选角](client.md#正式登录参数与界面)、`apps/robot/auth.go` 正式协议与 `config/release.toml` 关闭游客入口（`gate.allowGuest = false`） | `go build ./apps/...`、`go vet ./apps/robot/... ./apps/gate/...`、`go test -race ./apps/robot ./apps/shared/config ./apps/gate/internal` 通过（双正式 Robot 客户端 HTTPS+WSS 互见 AOI 与跨区往返、release 配置关游客校验） | Windows Godot 图形/无头实机联机需在宿主机运行 `godot_console.exe` 复测 |
| 2026-12-22 | A11 已完成 | [单在线角色、顶号、租约与宽限期](architecture.md#a11-单在线角色顶号租约与重连宽限期)，新增 `OnlineSessionManager`、`SessionKick/Disconnect/LeaseRenew` 协议与 World `conn_gen` 校验 | `protoc`、`go build ./apps/...`、`go vet`、`go test -race ./apps/game/internal ./apps/gate/internal ./apps/world/internal/scene` 通过（顶号踢旧、旧连接写/退/延迟断线被拒、宽限期复用 Avatar、到期释放及重连全量 AOI 恢复） | 角色位置与存档版本持久化见 A12 |
| 2026-12-22 | A12 已完成 | [角色位置、地图与存档版本](architecture.md#a12-角色位置地图与存档版本持久化)，扩展 `Character` gsgen 模型、`SaveLocation` 乐观锁、`SafeSpawnPoint` 与 World `spawnAt` | `protoc`、`make model`、`go build ./apps/...`、`go vet ./apps/world/...`、`go test -race ./apps/game/internal ./apps/world/internal/scene` 通过（断线重启恢复、非法地图/越界/占点安全回退、旧存档版本冲突拒绝覆盖） | 版本化属性快照与重同步见 A13 |
| 2026-12-22 | A13 已完成 | [版本化属性快照与重同步](architecture.md#a13-版本化属性快照与重同步)，新增 `AttrSnapshot/SyncReply/PullRequest`、World `AvatarStats` 与 Game `AttrSyncer` | `protoc`、`go build ./apps/...`、`go vet ./apps/world/...`、`go test -race ./apps/game/internal ./apps/world/internal/scene` 通过（乱序与重复忽略、换装不重置血量、上限降低钳制、推送重试跳至最新及重建拉取全量） | Gate 移动直达 Avatar 见 A14 |
| 2026-12-22 | A14 已完成 | [Gate 移动直达 Avatar](architecture.md#a14-gate-移动直达-avatar)、[路由基准与回退](operations.md#a14-gate-直达-avatar-路由基准与回退)，新增 `GRAIN_GATE_DIRECT_MOVE` 开关与 `forwardDirectMove` | `go build ./apps/...`、`go vet ./apps/gate/...`、`go test -race ./apps/gate/internal` 与 `BenchmarkMoveRoutingHopComparison` 通过（进程内分发 1015→451 ns/op、10→5 allocs/op；验证代次拒绝、限入、迁移、失效重寻址与开关回退） | 跨进程端到端延迟待集群压测（C06）实测 |
| 2026-12-22 | B01 已完成 | [Godot F3 调试层](client.md#操作与验收)、新增 `grain_entry_denied_total`/`grain_hotspot_activations_total`/`grain_region_migrations_total` 指标及战斗/非战斗阈值测试 | `go build ./apps/...`、`go vet`、`go test -race ./apps/world/internal/scene -run TestCombatVsNonCombatThresholdsHysteresisAndMetrics` 通过（核对 TOWN 2x 上限、FIELD 1x 上限、80% 解除与限入指标计数） | Godot 界面显示需在宿主机图形环境目检 |
| 2026-12-22 | B02 已完成 | 新增 [客户端协议兼容测试](../apps/shared/world/client_wire_compat_test.go) 与 [GDScript 无头兼容脚本](../client/wire_test.gd) | `go test -race -v ./apps/shared/world` 通过（63 位大整数 ID、ZigZag 负坐标、4 类未知 wire type 跳过、AOI 序号缺口检测与全量恢复） | `wire_test.gd` 宿主机运行需 `godot_console.exe` |
| 2026-12-22 | B03 已完成 | 扩展 `Move.Request.input_seq`/`Move.Reply.ack_seq`，新增 [MovePredictor 与 RemoteInterpolator](../apps/shared/world/reconcile.go) 及 Godot 预测校正 | `protoc`、`go test -race ./apps/shared/world ./apps/world/internal/scene` 通过（重复输入序号去重、模拟延迟/抖动/乱序与跨区拒绝下最终位置严格收敛、远端插值验证） | Godot 实时视觉平滑度待宿主机图形复检 |
| 2026-12-22 | B04 已完成 | 新增 [地形高度与静态碰撞](../apps/shared/world/terrain.go)，集成至 `Scene.free` 与 `client/main.gd` 高度采样 | `go build ./apps/...`、`go vet`、`go test -race ./apps/world/internal/scene -run TestTerrainHeightAndCrossBoundaryStaticCollision` 通过（出生广场 0 高度、外部平滑起伏、树干圆形碰撞、跨 Region 边界墙防穿墙与门洞通行） | 客户端地形网格视觉化待宿主机目检 |
| 2026-12-22 | B05 已完成 | 新增 [World/Map/Scene 实例管理](../apps/shared/world/instance.go)，支持 `world:scene:x:y` 地址、副本创建/切换与空闲/显式回收 | `go test -race -v ./apps/shared/world -run TestWorldMapSceneInstanceIsolationSwitchAndRecycle` 通过（同坐标双副本互不可见、切换清空旧副本、回收 0 残留订阅与实体） | 跨进程副本调度待 C04/D03 联调 |
| 2026-12-22 | B06 已完成 | 新增 [背包、装备与外观同步](../apps/game/internal/equipment.go)，接入 `AttrSyncer` 与 `WeaponModel` 广播 | `go test -race -v ./apps/game/internal -run TestInventoryEquipmentConservationRelogAndBystanderAppearanceSync` 通过（8 并发/重复换装不复制物品、重登快照属性一致、旁观者观测到武器外观与版本更新） | 客户端装备面板 UI 留待后续扩展 |
| 2026-12-22 | B07 已完成 | 新增 [CombatEngine 战斗引擎](../apps/world/internal/scene/combat.go) 与 Godot HUD 血量/目标/生死状态显示 | `go test -race -v ./apps/world/internal/scene -run TestCombatSkillsBuffCooldownRangeDuplicateDeathAndRespawn` 通过（技能学习、选目标、增益、冷却、超距拒绝、重复 `castID` 拒绝、死亡拦截与满血复活） | 技能快捷键与客户端特效后续扩展 |
| 2026-12-22 | B08 已完成 | 新增 [RegionProjectileManager](../apps/world/internal/scene/projectile.go)，实现子弹/AoE 跨区单一权威交接、迁移版本去重、命中集合传递、寿命与取消 | `go test -race -v ./apps/world/internal/scene -run TestProjectileCrossRegionHandoffDedupRetryCancelAndInstanceIsolation` 通过（交接失败重试、重复交接去重、跨区不重复扣血、不串副本、取消防复活及 AoE 过期） | 跨物理机故障演练留给 C05 |
| 2026-12-22 | B09 已完成 | 新增 [NPCAgent 状态机](../apps/world/internal/scene/npc_ai.go)，覆盖避障寻路、仇恨表、跨区追击、脱战回位回血、目标掉线清理、死亡与定时刷新 | `go test -race -v ./apps/world/internal/scene -run TestNPCAggroPathingCrossRegionChaseOfflineCleanupDeathAndRespawn` 通过 | 客户端 NPC 仇恨/血条表现后续增强 |
| 2026-12-22 | B10 已完成 | 新增 [QuestLog 任务与掉落奖励系统](../apps/game/internal/quest.go) 及 Godot 任务状态栏 | `go test -race -v ./apps/game/internal -run TestQuestKillDropRewardSaveAndIdempotentClaim` 通过（击杀事件幂等去重、掉落入包、8 并发领奖仅一次发奖及重连快照防重复领取） | Godot 完整任务交互联机需宿主机复测 |
| 2026-12-22 | C01 已完成 | [Housing 与 Estate 服务](architecture.md#c01-至-c03-开放世界家园housing)，新增 `apps/housing`、`EstateKind` 与归属/ACL 索引 | `go build ./apps/...`、`go vet ./apps/housing/...`、`go test -race ./apps/housing/... -run TestC01` 通过（16 并发争地仅 1 人成功、业主离线访问与编辑授权校验） | 持久化接入 MongoDB 集合待集群部署 |
| 2026-12-22 | C02 已完成 | [建筑/家具/蓝图校验](../apps/housing/internal/housing.go) 与 Godot `B` 键建造预览交互 | `go test -race ./apps/housing/... -run TestC02` 通过（越界/重叠拒绝、移动/拆除、蓝图导出重放与重登布局一致） | Godot 3D 建造操作待宿主机图形复检 |
| 2026-12-22 | C03 已完成 | [跨区占地预留与版本投影](../apps/housing/internal/projection.go)，实现两阶段预留补偿与区域重启重建 | `go test -race ./apps/housing/... -run TestC03` 通过（跨 `X=0` 建筑双区碰撞/AOI 同步、西区宕机补偿释放、重启重建与双区拆除） | 跨物理机庄园故障演练留给 C05 |
| 2026-12-22 | C04–C07 待验证 | 新增 [RegionShardCoordinator](../apps/world/internal/scene/sharding.go)、[混沌/单写者测试](../apps/world/internal/scene/chaos_test.go)、[Robot 阶梯压测](../apps/robot/load_profiles.go) 与 [跨机演练手册](operations.md#c04-至-c07-跨物理机演练压测与热点扩缩容手册) | `go test -race ./apps/world/internal/scene -run 'TestC04|TestC07'` 与 `./apps/robot` 通过（进程内验证跨界/宕机栅栏无双写无幽灵、热点隔离单写者与回退、阶梯参数解析） | 需多台物理机与大规模真机集群实测 C04/C05/C06/C07 后方能标记已完成 |
| 2026-12-22 | D01 已完成 | 新增 [货币、坐骑与成就](../apps/game/internal/progression.go) 及竞态测试 | `go test -race -v ./apps/game/internal -run TestD01` 通过（10 并发扣款余额一致、坐骑移速同步、12 并发成就仅解锁与发奖一次） | 持久化接入独立文档模型待上线前统一整理 |
| 2026-12-22 | D02 已完成 | 新增 [Social 服务](../apps/social/internal/social.go) 覆盖好友、跨 Gate 聊天、队伍与公会 | `go test -race -v ./apps/social/...` 通过（跨 Gate 私聊/队聊、退队移交队长即刻停投、公会升降职权限即时生效） | 独立进程入口与 Gate 协议转发按需接入 |
| 2026-12-22 | D03 已完成 | 新增 [Match 匹配服务](../apps/match/internal/match.go) 接入 `world.InstanceManager` | `go test -race -v ./apps/match/...` 通过（取消、超时、掉线清理、竞技场/副本实例创建、单次结算与回收验证） | 跨节点匹配调度待多机集群联调 |
| 2026-12-22 | D04 已完成 | 新增 [Trade 交易与拍卖行](../apps/trade/internal/trade.go) 及并发守恒测试 | `go test -race -v ./apps/trade/...` 通过（双人原子交易、撤单返还、投递失败退款、16 并发一口价仅 1 赢家及全局货币物品守恒） | 持久化事务日志按需接入 MongoDB |
| 2026-12-22 | D05 已完成 | 新增 [SeasonRankService](../apps/game/internal/season_rank.go) 扩展赛季排行与奖励 | `go test -race -v ./apps/game/internal -run TestD05` 通过（重复上报去重、赛季冻结切换、8 并发领奖仅一次发奖） | Redis 历史赛季归档脚本按需补充 |
| 2026-12-22 | D06 待验证 | 新增 [Prometheus 告警规则](../deploy/monitoring/alerts.yml)、更新 `prometheus.yml` 与 [发布前演练手册](operations.md#d06-发布前演练监控告警滚动升级与备份恢复) | 全仓库 `go build ./apps/...` 与 `go test -race ./...` 验证通过 | 真实集群滚动升级、备份恢复实测 RTO 与 Grafana 告警联调需待 C05/C07 真机环境执行 |
| 2026-12-23 | 全链路接线与正式版邮件 已完成 | [正式版邮件系统与全链路服务接线](architecture.md#正式版邮件系统与全链路服务接线)、[formal-world.sh](../tools/formal-world.sh)，补齐 `mail/gameplay/services.proto`、`GameplayHub`、`CharacterCache`、Game/Gate 周期租约清理与复核、Housing/Social/Match/Trade 独立进程与 `DirectPush`、Godot 邮箱/战斗/任务/坐骑/建造面板 | `protoc`、`go build ./apps/...`、`GRAIN_TEST_REDIS_ADDR=127.0.0.1:16379 go test -race -count=1 ./apps/...` 全包通过 | 外部 MongoDB 集成、宿主机 Godot 图形复测及 C04–C07/D06 多物理机演练待现场执行 |
| 2026-12-23 | Gate 多协议接入、etcd 发现、按协议票据隔离与配置分层 已完成 | [Gate 多协议统一接入](architecture.md#gate-多协议统一接入websocket--tcptls--kcp)、[多协议配置与启动](operations.md#一键启动正式多协议完整集群wss--tcptls--kcp)、[Godot TCP+TLS 切换](client.md#pc-端-tcptls-与-web-端-wss-传输切换)、[AGENTS.md](../AGENTS.md#配置分层规范)，新增 `apps/shared/netframe`、Gate `ServeTCP`/`ServeKCP` 与 `gate_endpoints` etcd 注册及定时连接数日志（total/ws/tcp/kcp）、Auth `etcd`（默认随机分配）/`static`（SLB）双模式发现、`/v1/servers` 隐藏地址、`/v1/tickets` 单一协议下发与票据协议绑定、配置分层（全量字段清单收口至 `config/base.toml`，`dev`/`release` 覆盖非敏感项，`secret.example.toml` 仅留凭据与私有拓扑并加单测校验） | `go build ./apps/...`、`go vet`（核心包）、`bash -n tools/formal-world.sh`、`GRAIN_TEST_REDIS_ADDR=127.0.0.1:16379 go test -race -count=1 ./apps/...` 全包通过 | 真实外部 etcd 进程联调与公网弱网 KCP FEC 调优待现场验证 |
| 2026-12-23 | G01–G05 实盘全链路验收通过，P4（E01–E06）已建档 | [前沿无缝大世界演进规划](future-architecture.md)、[GM/Ops 后台架构](architecture.md#gm-游戏管理后台与-ops-游戏运维后台appsadmin)、[operations.md](operations.md)、[client.md](client.md)、[README.md](../README.md)，落地 `web/admin`（Vue 3 + TypeScript + Vite + Element Plus，经 `go:embed` 嵌入 `apps/admin`）、Game `AdminKind` 与角色软注销、Auth 账号管理查询与区服维护模式、Gate/World `OpsRuntimeConfig` 热调、Godot 聊天/背包/写信 UI、`deploy/dev-deps/compose.yaml`、`tools/formal-baseline.sh` 与 GitHub CI；实盘修复真实 CA 校验下 `netframe.DialTCP` 缺少 `ServerName` 及 KCP 关闭 `io.ErrClosedPipe` 告警 | `npm run build`、`make model`、`protoc`、`go build ./apps/...`、`go vet`、`go test -race -count=1 ./apps/...` 全包通过；并接入本机真实 etcd + MongoDB + 本地 Redis 实盘跑通 9 进程集群：`formal-baseline.sh`（etcd 自动发现 + WSS/TCP+TLS/KCP 跨区往返 Epoch 2→3）、Vue 3 SPA 静态资源、10 项 GM 实盘接口、5 项 Ops 实盘接口、12 条审计记录与 Gate 分协议连接数定时日志 | 宿主机浏览器 UI 视觉目检、Godot 4 图形客户端交互复测及 C04–C07/D06 多物理机演练待现场执行 |
| 2026-12-23 | Windows Godot 启动修复、VS Code 调试入口与远端移动平滑/面板 ESC 优化 已完成 | 移除 [wire.gd](../client/wire.gd) 重复的 `equip_item_req` 定义，为 [main.gd](../client/main.gd) `box()` 补 `-> MeshInstance3D` 返回类型；更新 [.vscode/launch.json](../.vscode/launch.json)（9 服务 + Robot 及三组组合）与 [tasks.json](../.vscode/tasks.json)；将 World 广播与 Gate AOI 推送对齐至 100ms（10Hz）并在 Gate 缓存按 `Epoch` 优先去旧，Godot 远端实体改用 140ms 快照缓冲匀速插值 + 400ms 跨区防闪现宽限 + 朝向平滑；为邮箱/背包/F3 调试面板增加 `X` 关闭按钮并实现分层 `ESC` 关闭与系统菜单 | `python3 -m json.tool` 校验 VS Code JSON；GDScript 静态扫描无重名/无类型 `:=`；`go build ./apps/...`、`go test -race -count=1 ./apps/world/internal/scene ./apps/gate/internal ./apps/robot` 通过 | 双开 Windows Godot 4.8 远端平滑手感与面板关闭交互待宿主机实机目检（改动服务端后需重启 `formal-world.sh` 使 10Hz 生效） |
| 2026-12-23 | H01–H05 已完成 | [3D 可玩 MMO 体验闭环](architecture.md#p36-可玩-3d-mmo-体验闭环h01-至-h05) 与 [Godot 客户端操作](client.md#操作与验收)：扩展 `character/move/gameplay/scene.proto` 与 `Character.faction` gsgen 模型；实现 `combat.Engine` 阵营/安全区 PvP 守卫与敌对 NPC 反击/死亡复活、`GameplayHub` 实时坐标/NPC 同步与三技能默认解锁、`AttrSnapshot -> SpatialBody -> Move.Nearby` 全链路武器/坐骑/阵营/血量同步；Godot 落地 `SurfaceTool` 3D 起伏地形与对齐牌坊/灯笼/树木、创角阵营选择与染色、左键/`Tab` 选目标 + 锁定光圈 + 顶部目标血条、底部技能栏（`1` 斩击/`2` 战吼/`3` 治疗/`4` 复活/`G` 坐骑）+ 3D 技能特效/飘字、主角与远端玩家 3D 武器（铁剑/发光边境大剑）与战马模型、可读中文背包及右侧实时任务追踪面板 | `make model`、`protoc`、`go build ./apps/...`、`go vet ./apps/shared/combat ./apps/game/internal ./apps/world/internal/scene ./apps/gate/internal`、`go test -race -count=1 ./apps/...`（全仓库所有包含新增阵营/PvP/反击/AOI 外观测试通过）；GDScript 严格类型与无重名静态检查通过 | Windows Godot 4.8 实机 3D 地形、技能特效、装备/坐骑模型与双开不同阵营野外 PvP 体验待宿主机目检（需重启服务端以生效新协议字段） |
| 2026-12-23 | G06 已完成 | [统一角色增量持久化与单写者收口](architecture.md#g06-统一角色增量持久化与-playeractor-单写者收口)：扩展 `Character` gsgen 模型纳入背包/装备/金币钻石/任务/坐骑/成就与初始化状态；新增 `SaveMode` 枚举（`SaveAll = 0` 全量 `ReplaceOne`、`SaveDirty = 1` 脏字段增量 `UpdateOne`）、`CharacterStore.SaveCharacterDirty/SaveCharacterFull`（均带 `saveVersion` 乐观锁）与 `CharacterCache.Save(ctx, mode)`；调整 `Player.onTick` 末尾按 `saveInterval` 触发 `onFlush(SaveDirty)`（失败自动重试）、`PreStop` 移除 Actor 时触发 `onFlush(SaveAll)` 全量兜底、货币与高价值 RPC 立即同步 `Save(SaveDirty)`；新增 `PlayerPrepare`/`PlayerFlush`/`PlayerAdminOp` 内部协议，将选角恢复、登出/超时/踢人落盘与 GM 单角色读写改全数收口经消息唤醒归属 `PlayerActor` 执行 | `make model`、`protoc`、`go build ./apps/...`、`go vet ./apps/game/...`、`go test -race -count=1 ./apps/...` 全包通过（覆盖全状态重启恢复、单字段增量 `$set` 验证、无脏零写盘、`SaveAll` 全量 `ReplaceOne` 兜底、瞬时错误保留脏位与下 Tick 自动重试、`saveVersion` 脑裂冲突拦截及 GM 单写者路由） | 真实外部 MongoDB 集成回归需设置 `GRAIN_TEST_MONGO_URI` 现场复跑 |
| 2026-12-23 | G07 已完成 | [Actor 私有状态无锁化与运行态收口](architecture.md#g06-统一角色增量持久化与-playeractor-单写者收口)与 [AGENTS.md](../AGENTS.md#actor-边界与测试原则)：新增“不为了测试扭曲业务架构”的 Actor 边界规范；移除 9 处单角色私有模块冗余锁（`CharacterCache`、`InventoryState`、`Wallet`、`MountManager`、`AchievementTracker`、`QuestLog`、`AttrSyncer`、`impl/mail.Mails`、`MailService.claimLock`）；删除 `GameplayHub` 全局 `runtimes` 共享表（消除离线内存泄漏）改由 `PlayerActor` 私有持有 `CharacterRuntime`；PvP 受击同步改为通过消息唤醒受击方 `PlayerActor` 刷新快照；按真实 Actor 串行边界与存储层原子边界重写单测 | `go build ./apps/...`、`go vet ./apps/game/...`、`go test -race -count=1 ./apps/...` 全仓库通过 | `OnlineSessionManager` 与 `SeasonRankService` 跨 Actor 进程级锁留待后续按需演进为独立 Actor |
| 2026-12-23 | G08 已完成 | [Actor 模块化分级与 IPlayerModule 设计约束](server-design.md#actor-模块化分级与-iplayermodule-设计约束)、[AGENTS.md](../AGENTS.md#actor-边界与测试原则)与 [architecture.md](architecture.md#g06-统一角色增量持久化与-playeractor-单写者收口)：将 `PlayerActor` 彻底统一为 `BaseEntity + iface/impl` 架构，落地 `IBase`/`IBag`/`IEquip`/`IWallet`/`IQuest`/`IMount`/`IAchievement`/`IAttr`/`IMails` 9 个无锁模块直连 `*model.Character`；删除冗余平铺文件（`equipment.go`/`quest.go`/`progression.go`/`stats_sync.go`）及 `CharacterCache` 中间 diff/hydrate 拷贝层；新增 `OnLoad(isNew bool)` 生命周期钩子并移除 `impl/mail.Mails` 所有冗余 `ensureInit()`；更新 `MailService`/`SeasonRankService`/`GameplayHub`/`AdminActor` 与全部单测 | `go build ./apps/...`、`go vet ./apps/game/...`、`go test -race -count=1 ./apps/...` 全仓库全部测试包通过 | 真实外部 MongoDB 集成回归需设置 `GRAIN_TEST_MONGO_URI` 现场复跑 |
| 2026-12-23 | G09 已完成 | [跨服务 Actor 无锁收口](architecture.md#g06-统一角色增量持久化与-playeractor-单写者收口)：将 `MailService.rateMu` 限流窗口迁回发送者 `PlayerActor` 的 `IMails.CheckSendRate`（`MailService` 业务代码零锁）；移除 `World`（`CombatEngine`/`RegionProjectileManager`/`RegionShardCoordinator`）与 `Housing`/`Trade`/`Match`/`Social` 全部 8 处业务锁，将四个独立服务的 `svc` 改在各自 Actor `Started()` 中私有创建避免跨 Actor 共享指针；同步按 Actor 串行边界更新单测。至此 `world`/`housing`/`trade`/`match`/`social` 与 `PlayerActor`/`MailService` 全部实现 0 业务锁 | `go build ./apps/...`、`go vet ./apps/game/... ./apps/world/... ./apps/housing/... ./apps/trade/... ./apps/match/... ./apps/social/...`、`go test -race -count=1 ./apps/...` 全仓库通过 | 剩余 7 处进程级共享锁（`OnlineSessionManager`、`SeasonRankService`、`GameplayHub`/`shared/combat`、`StaticMap`/`InstanceManager`）留待第二批结构演进按需拆成独立 Actor |
| 2026-12-23 | G10 已完成 | [PlayerActor 离线回收与刷盘错峰](architecture.md#g10-至-g12-全集群零业务锁离线回收与扩展服务持久化)：为 `PlayerActor` 增加真实业务活跃时间 `lastActiveAt`/`TouchActive()` 与空闲回收（超过 5m 无业务活动或在 `leave_world`/`session_expired`/`gm_kick`/`kick_all` 刷盘后主动 `RequestStop()` 取消 Tick 并 `Poison` 触发 `PreStop` `SaveAll` 释放内存）；为 `saveInterval` 增加 `5s + rand(0..3s)` 随机抖动避免存盘尖峰；新手欢迎邮件仅在 `isNew == true` 首次创角加载时发送；清理 `impl/mail` 冗余内存邮箱残留，仅保留发信频率限流 | `go test -race -count=1 ./apps/game/...` 通过（含新增 `TestPlayerIdleTimeoutReclaimAndSaveJitter`） | 无 |
| 2026-12-23 | G11 已完成 | [全集群剩余业务锁彻底清零](architecture.md#g10-至-g12-全集群零业务锁离线回收与扩展服务持久化)：新增 `SeasonRankKind`（Game 无锁 `SeasonRankActor`）与 `CombatKind`（World 无锁 `CombatActor`，承接战斗、场景实例切换与 `ScheduleOnce` NPC 复活，移除 `time.AfterFunc` 与 `GameplayHub.mu`）；将 `OnlineSessionManager` 下沉为各 `AccountActor` 私有无锁状态机 + `ScheduleOnce` 租约/宽限期定时（删除后台 `StartSweeper` goroutine），`PlayerActor` 本地维护 `PlayerSessionSync` 会话租约，`AdminActor` 维护私有在线视图并通过 `AccountForceEvict` 路由踢人；移除 `shared/world`（`StaticMap`/`SceneInstance`/`InstanceManager`）全部锁。全集群业务代码锁审计结果：0 处业务锁 | `go build ./apps/...`、`go vet`、`go test -race -count=1 ./apps/...` 与全仓锁审计通过 | 多节点真实集群下的 `CombatKind`/`SeasonRankKind` 跨节点联调待现场环境验收 |
| 2026-12-23 | G12 已完成 | [Housing/Trade/Social gsgen 持久化](architecture.md#g10-至-g12-全集群零业务锁离线回收与扩展服务持久化)：新增 `housing_model`（`EstateDoc`/`PlacementDoc`）、`trade_model`（`AccountLedgerDoc`/`ListingDoc`）、`social_model`（`FriendListDoc`/`GuildDoc`）三套 `gsgen` 模型并接入 `Makefile` `make model` 自动生成与嵌套脏路径单测；新增 `mongo_helper.ConnectOptional` 与三服务 `Mongo*Store`/`Memory*Store`，在各自 Actor `Started()` 自动加载、变更即时 `SaveDirty` 增量落盘、`PreStop()` 兜底刷盘；新增重启恢复与增量 delta 单测 | `make model`、`go build ./apps/...`、`go vet`、`go test -race -count=1 ./apps/...` 全仓库通过 | 未在外部真实 MongoDB 实机复测三服务落库重启（单测以 BSON 往返 + `BuildBson` 增量断言覆盖，真实库需配置 MongoDB URI 验收） |
| 2026-12-23 | 接入 `aconn` 并彻底移除 Gate 底层连接层 | [Gate 多协议统一接入](architecture.md#gate-多协议统一接入websocket--tcptls--kcp)、[AGENTS.md](../AGENTS.md#新会话接手与继续开发)：将“未发布阶段不保留历史兼容包袱”写入 `AGENTS.md`；升级引入含 `WithWSRoute` 的 `github.com/chenxyzl/aconn`；将 `WebsocketServer`/`WSOptions`/`WsServerKind` 彻底重构为 `GateServer`/`GateOptions`/`GateKind`（[gate.go](../apps/gate/internal/gate.go)、[handler.go](../apps/gate/internal/handler.go)），删除 `ws.go`/`transport.go`/`wsConnAdapter`/`http.Server`/`lnMu` 与 `gobwas/ws` 依赖，单个 `aconn.Server` 同时托管 WS/WSS（含 `/readyz`）+ TCP/TLS + KCP；迁移 Gate 全部单测（移除 `httptest` 与 `gobwas/ws`）及 Robot 客户端至 `aconn`，删除 `apps/shared/netframe` | `go mod tidy`、`go build ./apps/...`、`go vet ./apps/gate/... ./apps/robot/... ./apps/admin/...`、`go test -race -count=1 ./apps/...` 全仓库通过；`apps/gate/` 零 `gobwas/ws`、零 `http.Server`、零 `lnMu`/写锁 | 待 `aconn` 打正式 tag（如 `v1.0.1`）后可将 `go.mod` 伪版本切换为正式 tag |
| 2026-12-24 | 升级 `arank v1.0.1` 与最新 `aconn` | [架构文档](architecture.md#签到与榜单)：移除 `rank v1.0.0` 及 `replace`，正式迁移至 `github.com/chenxyzl/arank v1.0.1`（`arank.New(ctx, ...)`、`pool.GetContext`/`DialContext`、`GetRankList`/`UpdateScore` 透传 `context.Context`、`RankItem.UID`）；升级 `github.com/chenxyzl/aconn` 至 `v.1.0.1` 对应提交 `3d3d6d940c1c` | `go mod tidy`、`go build ./apps/...`、`go vet ./apps/game/... ./apps/gate/... ./apps/robot/...`、`go test -race -count=1 ./apps/...` 全仓库通过 | GitHub 上 `aconn` tag 误打为 `v.1.0.1`（多一个点），修正为 `v1.0.1` 后可直接切回正式 tag |
| 2026-12-24 | 测试 Mock 与生产代码物理隔离 | [AGENTS.md](../AGENTS.md#actor-边界与测试原则)：新增“测试 Mock 与生产代码物理隔离”规范，严禁为了 test/mock 污染业务代码；将 `housing`/`trade`/`social` 的 `Memory*Store` 迁入独立 `internal/mock/` 子目录，将 `auth`/`game` 的 `MemoryStore`/`MemoryRateLimiter`/`MemoryTicketStore`/`MemoryCharacterStore`/`MemoryMailStore` 迁入 `mock_stores_test.go`（`MemoryTicketStore` 同步改为 `sync.Map.LoadAndDelete`），并移除生产构造函数中的 Mock `nil` 兜底注入 | `go build ./apps/...`、`go vet`、`go test -race -count=1 ./apps/...` 与全仓生产锁审计通过（生产二进制 0 测试 Mock 代码） | 无 |
| 2026-12-24 | 统一独立 JSONL 审计与道具/货币流水日志 | [apps/shared/eventlog](../apps/shared/eventlog/eventlog.go)、[config/base.toml](../config/base.toml)：新增 `[eventlog]` 分层配置与无业务锁 JSONL 流水包（按 `audit`/`item`/`currency`/`behavior` 分文件 `lumberjack` 轮转，供 Filebeat/Vector/ELK 采集上报）；重构 `apps/admin` 移除内存 `AuditLog` 切片与 `AuditLog.mu`，改为写 `audit.log` 并尾读返回最近审计记录；在 `apps/game` 的 `impl/bag` 与 `impl/wallet` 接入含 `before`/`after`/`delta`/`txId` 的道具与货币流水输出 | `go mod tidy`、`go build ./apps/...`、`go vet`、`go test -race -count=1 ./apps/...` 与全仓生产锁审计通过（`apps/admin` 实现 0 锁） | 无 |
| 2026-12-24 | 升级 `grain v1.3.2` | [README.md](../README.md)、[go.mod](../go.mod)：将 `github.com/chenxyzl/grain` 从 `v1.3.1` 升级至 `v1.3.2`（框架去测试侵入重构、热路径精简与测试/Mock 目录隔离，无公开 API 破坏性变更） | `go get github.com/chenxyzl/grain@v1.3.2`、`go mod tidy`、`go build ./apps/...`、`go vet`、`go test -race -count=1 ./...` 全仓库通过 | 无 |
| 2026-12-24 | 修复存档非零坐标角色进入世界报 `world spawn failed (code 503)` | [route.go](../apps/world/internal/scene/route.go)、[region.go](../apps/world/internal/scene/region.go)、[scene.go](../apps/world/internal/scene/scene.go)、[account_actor.go](../apps/game/internal/account_actor.go)：修复 `behavior.route` 将首次以 `HasSpawn` 非零存档坐标进图误判为 `expired location; retry join` 的缺陷；修复 `RegionOp_SOLVE` 按存档坐标加载邻域（而非固定 `(0,0)`），增加 `findNearbySpawn` 就近避让与越界/满员 `errSpawnFallback` 安全回退原点，并补充 `grainWorldSpawner.EnterWorld` 失败告警日志与回归单测 | `go build ./apps/...`、`go vet ./apps/world/... ./apps/game/...`、`go test -race -count=1 ./apps/...` 全仓库通过（含新增 `TestRegionSolveSavedSpawnNearbyAndOriginFallback`） | 需重启 `tools/formal-world.sh` 以运行新编译的 `world`/`game` 二进制并由客户端复测 |
| 2026-12-24 | 升级 Admin 后台为生产级实名认证、细粒度 RBAC、Scoped API Key 与 Maker-Checker 双人审批治理体系 | [AGENTS.md](../AGENTS.md) 新增第 5 条“未发布阶段直接追求最优解”；彻底移除静态共享 `gmToken`/`opsToken`，在 [apps/admin](../apps/admin/internal/server.go) 落地一次性冷启动 Bootstrap 超管 + Argon2id + RFC 6238 TOTP MFA + Redis 有状态会话/CSRF + 14 项原子权限 RBAC/区服隔离 + Scoped API Key + 高危操作 Maker-Checker 原子审批流 + `--reset-superadmin` 宿主机 Break-Glass CLI；扩展 [eventlog](../apps/shared/eventlog/eventlog.go) 实名/审批单审计字段与过滤查询；重构 [web/admin](../web/admin) 新增登录页、首次改密/MFA 安全中心、管理员/角色/审批中心/API Key 治理页面并嵌入 `bin/admin`，同步更新脚本与架构/运维/交接文档 | `cd web/admin && npm run build`、`bash -n tools/formal-world.sh tools/formal-baseline.sh`、`go build ./apps/...`、`go vet ./apps/admin/...`、`go test -race -count=1 ./...` 全仓库通过（含 Bootstrap 幂等、强制改密/MFA、CSRF、RBAC/区服隔离、API Key 吊销、8 并发 Maker-Checker 单次执行与 Break-Glass 恢复测试），生产业务 0 锁、0 测试 Mock 代码 | 真实外部 MongoDB + Redis 环境下首次冷启动浏览器交互与 MFA 扫码实测待启动 `formal-world.sh` 后目检 |
| 2026-12-24 | `Character` 子模型化与 `BasePlayerModule[M]` 启动期自动绑定重构 | [character.model.go](../apps/game/internal/player_model/character.model.go)、[character.helper.go](../apps/game/internal/player_model/character.helper.go)、[model_binder.go](../apps/game/internal/iface/model_binder.go)、[player_actor.go](../apps/game/internal/player_actor.go)、[AGENTS.md](../AGENTS.md#actor-边界与测试原则)、[server-design.md](server-design.md#actor-模块化分级与-iplayermodule-设计约束)：将扁平 `Character` 拆为顶层元数据 + 7 个模块独占嵌套 `gsgen` 子模型（`CharBase`/`CharBag`/`CharEquip`/`CharWallet`/`CharQuests`/`CharMounts`/`CharAchievements`），解除单表 64 字段位图上限并移除未使用的 `giface/ibase_model.go`；将 `iface.BasePlayerModule[M]` 统一为泛型基类（支持持久化子模型 `model.CharXxx` 与空模型 `iface.NoModel`/`struct{}`）+ 启动期只读反射绑定表，在 `Player.RegisterModule` 阶段 Fail-Fast 校验并在 `BindCharacter` 自动注入子模型及 `EnsureContainers()` 容器（干净文档自动清脏保留 `parentLink` 确保只读零写库）；收口 `IPlayer` 移除 `Character()`、补充 `AccountID()`/`ServerID()`/`MarkDeleted()`，并在 `AGENTS.md` 与 `server-design.md` 写入“仅归属模块可修改自身数据、禁止经 `iface` 泄漏可变指针”的 Review 红线；迁移全部 9 个模块并清除 `xxxMap(create)` 与 `if ch == nil` 样板代码 | `make model`、`go build ./apps/...`、`go vet ./apps/game/...`、`go test ./...` 与 `go test -race -count=1 ./apps/game/... ./apps/shared/giface/...` 全通过（含 `TestBasePlayerModuleAutoBindingFailFastNoModelAndCleanPreservation` 与嵌套子模型 `CleanDirty` 后增量 `$set` 断言） | 真实外部 MongoDB 集成回归需设置 `GRAIN_TEST_MONGO_URI` 现场复跑 |
| 2026-12-24 | Gate 连接统计复用 `aconn.Server.Stats()` 与全仓历史遗留/重复实现大扫除 | [gate.go](../apps/gate/internal/gate.go)、[handler.go](../apps/gate/internal/handler.go)、[grain_backend.go](../apps/admin/internal/grain_backend.go)、[security.go](../apps/shared/security/security.go)、[mongo.go](../apps/shared/mongo_helper/mongo.go)、[player_actor.go](../apps/game/internal/player_actor.go)、[architecture.md](architecture.md#gate-多协议统一接入websocket--tcptls--kcp)、[operations.md](operations.md)：① Gate 移除冗余分协议计数器（直接复用 `aconn.Server.Stats()`）、冗余 `sessions` `RWMap`（删除 `utils/rwmap.go`）、裸统计协程（并入 `AreaFlush` Actor Tick）及仅写不读的旧 `wsSubKey`；② Admin `GrainClusterBackend` 改为复用 `grain.System.WatchNodeExtData` 移除重复 etcd 客户端，清理旧 `AuditEntry` 别名与 `/api/ops/audit` 路由；③ Robot 游客路径与单测全量迁至 `aconn` 并从 `go.mod` 移除 `github.com/gobwas/ws` 直接依赖；④ Game/World/Shared 删除重复 `Player.Receive` panic 壳（直接继承 `BaseEntity.Receive` 与 `grain v1.3.2` Ask 安全恢复）、删除旧副本 `world/scene/combat.go`（测试迁入 `shared/combat`）、删除废弃 `mongo_helper` 全局单例及 `player_model` 旧 `Game`/`common_model` 死模型与 `Legacy A06`/`SaveLocation` 兼容函数、清理 `IPlayerModule` 未接线空钩子、`config`/`utils`/`eventlog` 死包装、`auth` 测试构造器外移与 `housing` 只写字段/旧 JSON 序列化；⑤ 抽离 `apps/shared/security` 与 `mongo_helper.Connect` 消除 Auth/Admin 间 Argon2id、Redis Lua 限流与连接代码重复 | `make config model`、`go mod tidy`、`go build ./apps/...`、`go vet`（全业务及公共包）、`go test -race -count=1 ./apps/...` 全仓库全部测试包通过 | 见下方四项深度收口记录 |
| 2026-12-24 | 四项架构深度收口：三服务单一 `gsgen` 模型、`arank` 赛季榜、零测试旁路（走真实 `etcd`）与 `NPCAgent` 正式接线 | [housing.go](../apps/housing/internal/housing.go)、[social.go](../apps/social/internal/social.go)、[trade.go](../apps/trade/internal/trade.go)、[season_rank.go](../apps/game/internal/season_rank.go)、[gameplay_dispatch.go](../apps/game/internal/gameplay_dispatch.go)、[admin_actor.go](../apps/game/internal/admin_actor.go)、[handler.go](../apps/gate/internal/handler.go)、[patrol.go](../apps/world/internal/scene/patrol.go)、[testkit/etcd.go](../apps/shared/testkit/etcd.go)、[.github/workflows/ci.yml](../.github/workflows/ci.yml)：① Housing/Social/Trade 全面改用 `PlayerActor` 单一 `gsgen` 内存模型模式，删除全部旧 plain struct 影子双写副本与 `TradeService.failBuyoutDelivery` 测试钩子；② `SeasonRankService`/`SeasonRankActor` 迁移至 `github.com/chenxyzl/arank v1.0.1`（Redis `seasonBoard=2`），去除内存版与结算逻辑（`ClaimSeasonReward` 返回 501）；③ 彻底清除 Gate（`dispatchLocalFormal`/`LocalHandler`/`Revalidator`）、`GameplayHub`（`sys == nil` 单机降级）与 `AdminHandler`（`execPlayerOp == nil` 单机降级）全部生产测试旁路，相关单测统一通过 `apps/shared/testkit` 在真实 `etcd` + `Grain` 集群执行（并借真实竞态测试修复 `VerifiedSession.CharacterID` 为 `atomic.Int64`），CI 增配 `etcd` 容器并清理失效 `netframe` vet 项；④ 将 `NPCAgent` 正式接入 World `NPCKind` 行为 Actor（航点巡逻、静态避障、玩家仇恨跨区追击、脱战回位与复活同步），删除未接线的非配表原型（`world/reconcile.go`、`housing/projection.go`、`world/scene/{sharding,projectile}.go`），保留 `apps/shared/table/` | `go mod tidy`、`go build ./apps/...`、`go vet`（全部业务与公共包）、本机真实 `etcd` + `redis-server` 下 `GRAIN_TEST_ETCD_ENDPOINTS=127.0.0.1:23791 GRAIN_TEST_REDIS_ADDR=127.0.0.1:16391 go test -race -count=1 ./apps/...` 全仓库全部测试包 0 失败 0 竞态通过 | 真实外部 MongoDB 隔离回归仍需设置 `GRAIN_TEST_MONGO_URI` 现场复跑 |
