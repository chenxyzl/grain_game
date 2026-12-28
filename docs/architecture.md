# 服务端架构与实现

本文记录当前实现。[Game](../apps/game/cmd/main.go) 注册 Player，[World](../apps/world/cmd/main.go) 注册 Avatar、NPC 和 Region。后续规划见[目标设计](server-design.md)。

## 目标与部署单元

这个示例是完整的生产级多人无缝开放世界 MMORPG 服务端与 Godot 4 客户端参考实现：覆盖正式 HTTPS 账号认证、多协议接入（WSS/TCP+TLS/KCP 无感迁移）、Dynamic Server Meshing 热移交与无位面主城疏导、Ghost 滞回无锁跨界、SoA 零分配空间引擎、P5 六层原子效果与动作打铁体系，以及 P6 门派双武器奇穴、5/10/20 人机制团本、打造词条与复式账本、50v50 帮会战与据点攻防战（全集群业务代码 0 锁，100 个对外 RPC / 19 服务）。

```mermaid
flowchart LR
    C[客户端或 Robot] <-->|二进制 WebSocket| G[Gate / Session]
    G -->|Ask| P[Game / Player]
    P -->|SceneMove| A[Avatar]
    P --> M[(MongoDB)]
    P --> R[(Redis / rank)]
    A --> E[东区 Region]
    A --> W[西区 Region]
    N[NPC] --> E
    E <-->|边界镜像| W
    E -->|RegionBatch| B[Grain EventStream]
    W -->|RegionBatch| B
    B --> V[Gate 视野副本]
    V --> G
    G -.-> D[(etcd)]
    P -.-> D
```

Gate、Game 和 World 使用相同 app、version 和 etcd 发现集群成员。每个进程独立创建 Grain System，注册不同 Kind。World 可以同时承载所有分区，也可按东西区部署。跨区时迁移空间实体，行为 Actor 继续以原身份寻址。单节点模式也依赖 etcd。

## 模块及写入边界

| 模块和入口 | 维护的状态 | 协作与释放 |
|---|---|---|
| [启动器](../apps/shared/runner/runner.go) | 配置文件顺序、日志、退出信号 | 配置加载成功后启动，收到 SIGTERM 或 SIGINT 时关闭 System |
| [Gate](../apps/gate/internal/gate.go) | 本机连接、只读空间副本 | 托管单个多协议 `aconn.Server`，通过统一 `ConnectionHandler` 创建 Session，退出时一键 `Shutdown` 释放全部协议监听与连接 |
| [Session](../apps/gate/internal/session.go) | 玩家逻辑引用 | 每条连接依次处理请求，心跳本地返回，其他业务请求调用 Player |
| [Player](../apps/game/internal/player_impl.go) | 玩家身份、基础速度来源 | UID 对应一个 Player，移动交给同名 Avatar，资料、签到和榜单委托 Services |
| [Services](../apps/game/internal/services.go) | Mongo 客户端、Redis 池、榜单 | Game 启动时检查依赖，关停后释放连接 |
| [行为 Actor](../apps/world/internal/scene/behavior.go) | 当前位置提示、最新属性、在途标志 | 同一实体只允许一条移动在途，重入时拒绝并发修改 |
| [Region](../apps/world/internal/scene/region.go) | 本区权威实体、空间索引、限入区、变更日志和租约 | 通过邮箱串行修改，跨区交接见[世界设计](world.md) |
| [世界基础类型](../apps/shared/world/world.go) | ID、坐标、网格方法 | 由拥有索引的调用方负责并发控制 |
| [Robot](../apps/robot/main.go) | 游客密钥、请求序号、AOI 序号 | 校验请求类型与流水号，负载模式支持多 Gate |
| [指标](../apps/shared/metrics/metrics.go) | 进程级聚合指标 | 按环境变量启用独立 HTTP 监听，无玩家标签 |

玩家身份来自 32 字节游客密钥的 SHA-256 前 64 位右移一位。NPC 和玩家可以共用数字 ID，所有空间索引还需携带 NPC 标记。密钥代表游客身份，不能记入日志或写入公开配置。当前允许同一密钥建立多个连接，没有顶号机制。

## 功能与协议

[协议源文件](../proto/file/ret)定义二进制 ReqPack 和 ReplyPack。普通请求使用非零 sn，并保持 rpcId 和 sn 对应。客户端应先检查 code，再按 rpcId 解码 data。读超时 30 秒，写超时 3 秒。外层读取使用 65,537 字节有限流，含帧开销，客户端应让完整帧小于此限制。非法外层协议或非二进制消息断开连接。

| ID | 功能 | 执行语义 |
|---|---|---|
| 10000 | Heartbeat | 空请求，维持连接，不延长角色存活 |
| 10001 | GetUserInfo | 读取或创建玩家并返回 UID、名称 |
| 10004 | CheckIn | 按 UTC 日期更新累计天数，随后写入榜单 |
| 10005 | GetRank | 返回累计签到榜前十 |
| 10006 | Move | 相对位移，首次使用零位移加入，返回权威位置、限入结果和附近对象 |
| 10007 | WatchArea | 加入后开启或关闭本连接订阅，重新开启重置序号 |
| 10008 | AreaDelta | 仅服务端推送，sn 为 0 |

邮件系统（`10500..10508`）由正式角色路径 [mail_service.go](../apps/game/internal/mail_service.go) 承载（见下文[正式版邮件系统、离线收件箱与全链路服务接线](#正式版邮件系统离线收件箱与全链路服务接线)）。400 表示参数异常，404 表示未实现，500 表示内部编码错误，503 表示依赖或 Actor 暂时不可用。blocked 是成功处理后的移动结果，与请求失败分开统计。

### 签到与榜单

MongoDB 使用 app 同名库下的 player 集合，以 UID 为 _id，base.name 缺省 Guest。首次访问插入 gsgen 模型，签到按原 lastDay 条件增量写回，冲突时重新加载。日期使用 UTC 的 YYYY-MM-DD，lastDay 只前进。榜单使用 `github.com/chenxyzl/arank v1.0.1`，键前缀为 app 加上 `:rank`，榜 ID 为 1，global 分组保留 100 名。Redis 写入失败时仍返回已保存的天数及 rank_pending。再次签到按绝对值补写，尚无后台对账或跨存储事务。

### 移动与空间交接

```mermaid
sequenceDiagram
    participant A as Avatar 或 NPC
    participant S as 源 Region
    participant T as 相邻 Region
    A->>S: FRAME 等待 50 ms 帧边界
    alt 内区且无活动租约
        S-->>A: 本区提交及结果
    else 边界或加入
        A->>S: 按坐标顺序申请所需分区
        A->>T: LOCK
        A->>S: SOLVE 输入与邻区列表
        S->>T: SYNC 请求边界变化
        T-->>S: 基线或增量
        S-->>A: 候选位置和受影响的限入状态
        A->>T: APPLY
        A->>S: APPLY
        A->>S: RELEASE 所有参与者
    end
```

图中两个参与者用于示意。实际加锁和提交按坐标顺序进行，最多四区。不涉及实体变更且前后均无关闭区域的邻区省略 APPLY。失败时向已尝试提交的区域恢复之前的快照。持有租约期间禁止广播半提交状态。租约、回滚和回复均可能受节点故障影响，未提供分布式原子提交。

### AOI 内存和广播

[Nearest](../apps/shared/world/nearest.go) 在固定数组内按距离平方、数字 ID 和类型二分插入，至多保留 32 项。只为最终入选对象构造协议数据，避免为全部候选创建切片再排序。Scene 和 Gate 共用该实现。

1. [Region 广播器](../apps/world/internal/scene/broadcast.go) 在有实体或待发送删除时预约 100 ms（`2 * framePeriod`，10Hz）后的刷新。持锁时延迟至释放。首次和每约 2 秒使用完整基线，其余读取 512 项日志并合并同一实体的连续变化。无变化可跳过本轮。
2. Grain PublishGlobal 将 RegionBatch 发布给集群内订阅者。所有 Gate 接收所有区域，当前未按 Gate 的实际订阅区域裁剪。该通道允许丢包，权威模拟不读取 Gate 副本。
3. [Gate 缓存](../apps/gate/internal/cache.go) 按区域启动时间、代号和版本判断先后，单实体更新优先按跨区单调 `Epoch` 再按时间戳去旧，防止跨区旧包回拉闪现。缺口等待下一份完整基线。删除前核对当前归属，防止迁出事件清除新区域的实体。每秒清理超过 6 秒未刷新的副本。
4. 每个连接每 100 ms（10Hz，与 World 广播同频消除拍频抖动）从本地索引选取附近实体。[差异计算](../apps/gate/internal/area.go) 对比上一份视野，输出进入、属性变化和离开。写锁串行化应答和推送。断开连接或退订会取消采样并等待退出。

订阅前不保证 Gate 已收到本区基线。采样可能漏掉短暂出现的对象，也可能短暂看到各区不同时间的状态。首次基线延迟受发布周期、租约和集群收敛影响。客户端重订阅后以新的 initial 为准。

## 代码变更与验证

协议分为 **对外协议平面（[proto/file/ret/](../proto/file/ret)）** 与 **对内协议平面（[proto/file/inner/](../proto/file/inner)）**：
- **对外协议**：按业务域拆分为 `wire`/`options`/`auth`/`character`/`player`/`checkin`/`move`/`mail`/`inventory`/`combat`/`quest`/`progression`/`housing`/`social`/`match`/`trade`，所有 `service` 均通过 `option (ret.service)` 声明独占的 100 步长模块号段（`10000..11499`），所有客户端接口均通过 `option (ret.rpc)` 声明唯一 `id`、目标路由（`target`/`actor_name`）、鉴权级别（`auth`）、安全重试（`retryable`）与立即增量落盘（`immediate_flush`）策略；`tools/rpcgen` 在生成期强校验号段无重叠、方法 ID 不越界、全仓 ID 与方法名全局唯一；
- **对内协议**：按被调服务域拆分为 `common`/`gate`/`game`/`world`/`admin`（已清理历史 `home`/`cms` 废弃文件），直接走 Grain 强类型 Protobuf 消息与 `giface.Router`；
- **代码生成与强类型分发**：执行 `make proto` 自动调用 `protoc` + [tools/rpcgen](../tools/rpcgen/main.go) 生成 Go pb、[rpc_id.gen.go](../proto/gen/ret/rpc_id.gen.go)、Gate/Game 共享路由表 [apps/shared/rpcmeta/routes.gen.go](../apps/shared/rpcmeta/routes.gen.go)、**gRPC 风格 `*ServiceServer[C]` 接口与零反射 `Bind*Service`/`BindAuto`**（[apps/shared/rpcx/services.gen.go](../apps/shared/rpcx/services.gen.go)）以及 Godot 常量 [client/rpc_ids.gen.gd](../client/rpc_ids.gen.gd)；Gate 查表路由并支持 `OpsRuntimeConfig.disabled_rpc_ids` 无锁热熔断；`PlayerActor` 注册模块时由 `Player.RegisterModule` 自动调用 `rpcx.BindAuto` 零手动逐条注册，`AccountService`、`MailService`、`GameplayHub` 与 `Housing`/`Social`/`Match`/`Trade` 全量实现生成的 `*ServiceServer` 接口并通过 [apps/shared/rpcx](../apps/shared/rpcx/dispatcher.go) 无锁分发（编译期强制防漏配，全仓生产代码 0 处手工 `rpcx.Handle`）。

### 对外 RPC 全链路调用图与路由分发

#### 1. 生成期与启动期（零反射自动绑定）

```mermaid
flowchart LR
    IDL["proto/file/ret/*.proto (option ret.service 号段 + option ret.rpc 元数据)"] --> GEN["make proto (protoc + tools/rpcgen)"]
    GEN --> ID["proto/gen/ret/rpc_id.gen.go (ret.Rpc_Id 常量表)"]
    GEN --> META["apps/shared/rpcmeta/routes.gen.go (Gate/Game 共享路由与策略表)"]
    GEN --> SVC["apps/shared/rpcx/services.gen.go (*ServiceServer[C] + Bind*Service + BindAuto)"]
    GEN --> GD["client/rpc_ids.gen.gd (Godot 客户端 RpcIDs 常量)"]

    META --> GATE["Gate SessionActor (rpcmeta.Lookup 查表路由)"]
    META --> FLUSH["Game PlayerActor (rpcmeta.IsImmediateFlush 即时落盘判定)"]
    SVC --> PMOD["Player.RegisterModule (rpcx.BindAuto 自动绑定 IPlayerModule)"]
    SVC --> BIZ["Account/Mail/CheckIn/GameplayHub/Housing/Social/Match/Trade (Bind*Service)"]
```

#### 2. 运行期全链路时序（从客户端入口到业务执行与回包）

```mermaid
sequenceDiagram
    autonumber
    participant C as "Client (Godot / Robot)"
    participant H as "Gate aconn / handler.go"
    participant S as "Gate SessionActor (session.go)"
    participant P as "Game PlayerActor (player_impl.go)"
    participant D as "rpcx.Dispatcher (dispatcher.go)"
    participant M as "IPlayerModule (如 impl/equip)"
    participant O as "Account / World Avatar / 外围服务 Actor"

    C->>H: "WSS / TCP+TLS / KCP 二进制帧 (ret.ReqPack)"
    Note over H: "首帧 AuthHandshake 后 Spawn SessionActor; WatchArea/LeaveWorld 本地处理"
    H->>S: "grain.Ask(*ret.ReqPack)"
    Note over S: "1) Heartbeat 秒回; 2) disabled_rpc_ids 热熔断 (503); 3) rpcmeta.Lookup 校验 AuthScope"

    alt "ROUTE_PLAYER (如 EquipItem = 10601)"
        S->>P: "ClusterRef(player, c:<charID>) Ask(*pbi.CharacterRPC)"
        Note over P: "校验身份/ConnGen/租约, TouchActive, ensureLoaded 绑定子模型, 组装 ClientCall"
        P->>D: "p.DispatchClientRPC(ctx, call, env.Req)"
        Note over D: "O(1) 查找 handlers[rpcId], 栈上分配 Request 并 proto.Unmarshal (失败 400)"
        D->>M: "调用 (*Equip).EquipItem(ctx, call, req)"
        Note over M: "无锁修改归属 gsgen 子模型 (自动标脏), 必要时推送 AttrSnapshot 至 Avatar"
        M-->>D: "(*ret.EquipItem_Reply, error)"
        Note over D: "*rpcx.Error 映射状态码, 普通 err 默认 409; 成功则 proto.Marshal(Reply)"
        D-->>P: "*ret.ReplyPack"
        Note over P: "金币变动或 IsImmediateFlush==true 时同步执行 p.Save(SaveDirty) 增量落库"
        P-->>S: "*ret.ReplyPack"
    else "ROUTE_ACCOUNT / ROUTE_AVATAR / ROUTE_ESTATE|SOCIAL|TRADE|MATCH"
        S->>O: "AccountRPC / SceneMove (直达 Avatar) / ServiceRPC"
        Note over O: "Account 与外围服务经 Bind*Service 分发; Avatar 经 Region 模拟并异步 MoveSync"
        O-->>S: "AccountRPCReply / Move_Reply / ReplyPack"
    end

    S-->>H: "*ret.ReplyPack"
    H-->>C: "st.sock.send(reply) 经原长连接返回"
```

#### 3. 链路关键阶段与源码入口

| 阶段 | 源码入口 | 核心职责与约束 |
|---|---|---|
| 协议定义与号段校验 | [proto/file/ret/options.proto](../proto/file/ret/options.proto)、[tools/rpcgen/main.go](../tools/rpcgen/main.go) | 每个 `service` 声明独占 100 步长 `option (ret.service)` 号段（`10000..11499`）；`make proto` 强校验无重叠、不越界、全仓 ID 与方法名唯一 |
| 网关连接接入 | [apps/gate/internal/handler.go](../apps/gate/internal/handler.go) | `aconn.Server` 统一承接 WSS / TCP+TLS / KCP；首帧票据认证后创建 `SessionActor`；Gate 仅解外层 `ReqPack`，不解业务 `req.Data` |
| 查表路由与热熔断 | [apps/gate/internal/session.go](../apps/gate/internal/session.go)、[apps/shared/rpcmeta/routes.gen.go](../apps/shared/rpcmeta/routes.gen.go) | 无锁读取 `disabledRPCs` 热熔断（返回 `503`）；查表校验 `AuthScope`；支持 `retryable` 读请求 `503` 退避重试与 `Move` 直达 World `AvatarActor` |
| 角色入口与即时落盘 | [apps/game/internal/player_impl.go](../apps/game/internal/player_impl.go)、[apps/game/internal/player_actor.go](../apps/game/internal/player_actor.go) | 单角色串行执行；校验 `ConnGen`/租约（`401`）；`RegisterModule` 阶段由 `BindAuto` 自动绑定模块 RPC；命中金币变化或 `immediate_flush` 同步执行 `SaveDirty` |
| 泛型无锁分发器 | [apps/shared/rpcx/dispatcher.go](../apps/shared/rpcx/dispatcher.go)、[apps/shared/rpcx/services.gen.go](../apps/shared/rpcx/services.gen.go) | 零反射反序列化请求体与序列化应答；统一错误映射（`*rpcx.Error` 精确状态码、普通 `error` 默认 `409`）；全仓生产代码 0 处手工 `rpcx.Handle` |
| 外围独立服务入口 | [housing/rpc.go](../apps/housing/internal/rpc.go)、[social/rpc.go](../apps/social/internal/rpc.go)、[match/rpc.go](../apps/match/internal/rpc.go)、[trade/rpc.go](../apps/trade/internal/rpc.go) | 接收 Gate 投递的 `*pbi.ServiceRPC`，统一通过 `rpcx.DispatchServiceRPC` 校验 `CharacterId > 0`（否则 `403`）并路由到对应的 `*ServiceServer[rpcx.ServiceCall]` |

修改协议从仓库根执行下列命令：

```sh
make proto
go test -race ./apps/shared/rpcmeta ./apps/shared/rpcx ./apps/gate/internal ./apps/game/internal ./apps/world/internal/scene
go vet ./apps/shared/rpcmeta ./apps/shared/rpcx ./apps/gate/... ./apps/game/... ./apps/world/... ./apps/housing/... ./apps/social/... ./apps/match/... ./apps/trade/... ./apps/admin/...
```

涉及内部协议升级时同步更新所有 Gate、Game 和 World。测试方法、监控面板和异常演练见[运行手册](operations.md)。

## 3D 调试入口

[Godot 客户端实现与启动](client.md)说明了坐标映射、WebSocket 状态机、视野订阅和双节点验证。小世界脚本为两个 World 设置 GRAIN_SMALL_WORLD=1，未启用时仍使用原地图。

## Home 拆分前依赖清单

| 注册 Kind | 实现和依赖 | 目标进程 |
|---|---|---|
| player | home/internal 的 Player 和 Services，使用 MongoDB 存档、Redis 排行榜，通过 inner.SceneMove 请求 Avatar | Game |
| avatar、npc | scene 行为 Actor，使用共享空间类型、RegionOp 与 RegionView，巡逻数量由 GRAIN_PATROL_COUNT 控制 | World |
| region_east、region_west | scene 分区、镜像与事件流，按 GRAIN_REGION_SIDE 选择注册，使用 GRAIN_CELL_CAP 和 GRAIN_SMALL_WORLD | World |

Gate 保留 ws_server 和 session。各节点共享集群发现配置和 apps/shared/common 的 Kind，坐标及身份在 apps/shared/world，内外协议分别来自 proto/file/inner 和 proto/file/ret。旧版两个 Home 都要加载数据库配置。拆分后只有 Game 需要这些玩家存储凭据。验收见[基线](operations.md#a01-拆分前基线)。

A02 保留已有共享的 world.Point、world.ID 和 Protobuf 契约。Region 路由与启动统一使用 [RegionName 和 ParseRegionName](../apps/shared/world/region.go)，参数是分区索引，保持 world-1-X-Y 格式，拒绝尾随数据。[兼容测试](../apps/shared/world/contract_test.go)固定了 SceneMove 的字段编码和负坐标往返。Player 实现与 scene 互不导入，现由独立进程注册，Gate 找不到 Player 时返回 HTTP 503。

## A06 身份与存档隔离

[共享身份类型](../apps/shared/identity/identity.go)将账号和角色定义成不同的正 int64 类型，SessionID 为登录标识，不能用作登录凭据。world.ID 是 EntityID 的别名，沿用数字和 NPC 标记。以后由 Auth 确认账号与会话，Game 从可信会话取账号。当前 Gate、Godot、排行榜和移动仍走原游客路径。

[Game 内部角色存储](../apps/game/internal/character.go)使用同库独立 character 集合。创建时由服务端生成随机正 63 位 _id，唯一键冲突最多尝试三次。每个文档含 accountId、name、schemaVersion（当前为 1）。同一账号可拥有多个角色。查询必须同时匹配角色和账号，缺失或未授权统一返回无记录，未知版本拒绝加载。没有按 UID 转移所有权的接口。

游客 player 集合保持原结构，不回填版本、不自动导入。旧版回退时保留 character，旧代码继续读取 player。两集合即使数字相同也互不回退。此阶段仅提供内部存储方法，A09 再接入角色列表、创角幂等和选角。正式角色进入世界前还需隔离游客与正式角色的运行时身份。

## gsgen 持久化

[Player 和 Character](../apps/game/internal/player_model) 分别映射原 player 和 character 集合。只修改 *.model.go，运行 make model 生成访问器、父子脏标记、BSON 和克隆方法。业务层继续校验账号归属和版本。共享模型用于物品等可复用数据，网络消息、运行时空间索引和密钥配置不参与此生成。

1. [mongo_helper](../apps/shared/mongo_helper/mongo.go) 的 FindOne、FindMany 在解码成功后递归 CleanDirty，批量邮件查询也走这条路径。生成的反序列化通过 setter 赋值，直接 Decode 时需自行清理。
2. 新档构造后通过类型化 InsertOne 写入，成功后清理。gsgen v1.3.0 使用 ProxyBSON，子模型和容器显式声明 omitempty，沿用省略空指针的存档行为。列表按 BSON 数组编码。
3. 已有档案通过 setter 修改。生成器使用 ReplaceChild 和 uint64 位掩码，子字段修改逐层传播。替换子对象时写入整个新值，旧对象解绑。调用 [SaveDirty](../apps/shared/mongo_helper/dirty.go) 前由调用方独占模型，提供 _id 和必要的归属、版本或旧值条件。BuildBson 生成 $set 和 $unset，禁止修改 _id，无变更不访问数据库，也不验证归属。仅成功匹配一条记录才清理。失败保留脏标记，冲突应重读并重新执行业务。
4. [游客签到](../apps/game/internal/guest.go) 仍按请求加载，固定本次 UTC 日期。首次插入遇重复键或条件更新未命中时，在四秒超时内重读。更新只覆盖变更字段，保留未建模数据。相比原单次管道，首次签到需要读、写两次交互。未引入 Actor 缓存或定时刷盘。

## A07 Auth 认证服务

[Auth 入口](../apps/auth/cmd/main.go) 是独立 HTTPS 进程，负责账号唯一性、凭据安全存储、登录限流、封禁、登出与会话撤销，不接入游戏帧循环，也不修改角色档案。

- **状态所有权**：MongoDB 同库 `account` 集合保存账号（`usernameLower` 唯一索引、随机正 63 位 `_id`、Argon2id PHC 密码摘要、封禁状态/到期时间、`tokenVersion`），`auth_session` 集合保存会话（`tokenHash` 与 `sessionId` 唯一索引、`expiresAt` TTL 索引、撤销标记）。原始口令与原始会话令牌不落库，也不进入任何 JSON、`String()` 或日志。
- **配置与日志脱敏**：`[auth]` 配置与 `GRAIN_AUTH_*` 环境变量位于 [私有配置](../apps/shared/config/database.go)，不进入 `config.Get()`。[日志脱敏包装器](../apps/auth/internal/password.go) 拦截含 `password`、`token`、`ticket`、`secret`、`authorization`、`key` 等键的属性并替换为 `[REDACTED]`，同时 HTTP 层拒绝在 URL 查询参数中传入敏感字段。
- **接口与故障语义**：提供 `GET /healthz`、`POST /v1/accounts`、`POST /v1/login`、`POST /v1/logout`、`GET /v1/session` 及由 `X-Admin-Token` 鉴权的封禁/解封/会话撤销接口。登录对不存在账号执行等开销虚拟 Argon2id 校验，返回统一 401；按 IP 与账号双维度限流（Redis Lua 固定窗口）返回 429 与 `Retry-After`；MongoDB 或 Redis 不可用时全部失败关闭返回 503，绝不回退游客。
- **限制**：当前阶段完成账号与登录会话，一次性入服票据与 Gate 握手接入见 A08，在线顶号与宽限期见 A11。MongoDB 集成测试需外部独立实例（`GRAIN_TEST_MONGO_URI`）。

## A08 一次性票据与 Gate WSS 首帧认证

- **协议扩展**：[1rpc.proto](../proto/file/ret/1rpc.proto) 与 [auth.proto](../proto/file/ret/auth.proto) 新增 `AuthHandshake = 10009`，请求体携带一次性票据，应答返回 `account_id`、`session_id`、`conn_gen` 与 `expires_at_unix`。
- **Auth 票据签发与原子消费**：[Auth 票据存储](../apps/auth/internal/ticket.go) 仅保存票据的 SHA-256 摘要（默认 TTL 30 秒），通过 `POST /v1/tickets`（Bearer 会话）签发并由 `POST /v1/internal/tickets/consume`（`X-Internal-Token` 鉴权）经 Redis Lua `GET+DEL` 原子单次消费。消费时校验目标 `serverId`、封禁状态、会话撤销与 `tokenVersion`，并递增账号连接代次 `connGen`。错服或重复消费立即拒绝且不保留票据。
- **Gate WSS 与首帧校验**：[Gate 认证逻辑](../apps/gate/internal/auth.go) 与 [WebsocketServer](../apps/gate/internal/ws.go) 通过 [共享 HTTPS 客户端](../apps/shared/authclient/client.go) 调用 Auth。配置 `GRAIN_GATE_TLS_CERT`/`GRAIN_GATE_TLS_KEY` 时启用 TLS 1.2+ WSS。Gate 拒绝 URL 查询参数中的 `ticket`（HTTP 400）；未认证连接在 `GRAIN_GATE_HANDSHAKE_TIMEOUT`（默认 5 秒）内仅接受 `AuthHandshake` 首帧，超时或发送其他 RPC 返回 401 并关闭。Auth 或票据存储不可用返回 503，配置 Auth 后默认关闭游客入口（`GRAIN_GATE_ALLOW_GUEST=false`），绝不回退到游客。

## A09 角色生命周期与进出世界

- **协议与模型**：[1rpc.proto](../proto/file/ret/1rpc.proto) 与 [character.proto](../proto/file/ret/character.proto) 新增 `ListCharacters (10010)`、`CreateCharacter (10011)`、`SelectCharacter (10012)` 与 `LeaveWorld (10013)`；[scene.proto](../proto/file/inner/scene.proto) 新增 `AccountRPC`/`AccountRPCReply`、`CharacterRPC` 与 `SceneLeave`。[Character 模型](../apps/game/internal/player_model/character.model.go) 增加 `serverId` 与 `requestId` 并通过 `make model` 重新生成，MongoDB 集合建立 `(accountId, requestId)` 唯一部分索引以保证创角重试幂等。
- **身份隔离与归属校验**：Game 新增 `AccountKind` 承载选角阶段操作，正式角色 `Player` 与 `Avatar` 均以 `"c:<characterId>"` 命名，与遗留游客纯数字 Actor 隔离且绝不读取 `player` 集合。Gate 通过 `AccountRPC` 与 `CharacterRPC` 传入经服务端校验的 `account_id`、`character_id` 与 `server_id`，客户端无法伪造操作者。跨账号或错服选角统一返回 403，复用 `request_id` 但参数不同返回 409。
- **出生失败清理与退世界**：`SelectCharacter` 校验归属后调用 `Avatar` 零位移入场；若出生失败、限入拒绝或绑定失败，立即向 `Avatar` 发送 `SceneLeave` 从 Region 移除实体并保持未选角状态以供重试。`LeaveWorld` 或断线时停掉 `WatchArea` 并移除空间实体。

## A11 单在线角色、顶号、租约与重连宽限期

- **连接代次与顶号**：[OnlineSessionManager](../apps/game/internal/online.go) 维护账号维度的唯一在线角色、连接代次 `connGen`、租约到期时间与断线宽限期。高代次接入时触发本机及跨 Gate 的 `SessionKick` 关闭旧连接；若切换角色先对旧角色执行 `SceneLeave` 再出生新角色。
- **防旧连接污染**：Game `Player` 在处理每条 `CharacterRPC` 前调用 `CheckWrite`，World `Avatar` 在 `SceneMove` / `SceneLeave` 上独立校验 `conn_gen` 单调不降（与 Region 迁移 `epoch` 相互独立）。旧代次写入、退世界与延迟断线通知均被拒绝或忽略，不会清除新连接绑定。
- **宽限期与全量视野恢复**：活跃连接断线发送 `SessionDisconnect` 进入重连宽限期（默认 30 秒），宽限期内重连同角色复用已有 `Avatar` 避免重复实体，重新 `WatchArea` 重置序号下发 `initial=true` 全量视野；宽限期或租约到期后由 `SweepExpired` 释放空间实体。

## A12 角色位置、地图与存档版本持久化

- **模型与乐观锁**：[Character 模型](../apps/game/internal/player_model/character.model.go) 增加 `mapId`、`sceneId`、`posX`、`posY` 与单调递增的 `saveVersion`（由 `make model` 重新生成）。[持久化辅助](../apps/game/internal/character_persist.go) 与 `CharacterStore.SaveLocation` 以 `{"_id", "accountId", "saveVersion"}` 条件更新推进版本，旧版本写入返回 `errSaveVersionConflict`，防止旧存档或延迟刷盘覆盖新版位置。
- **恢复与安全回退**：角色移动成功后按当前版本写回位置；断线、重启或跨区中断后重新选角时，Game 校验 `SafeSpawnPoint` 并将合法落点经 `SceneMove.has_spawn/spawn_x/spawn_y` 传给 World。[Scene.spawnAt](../apps/world/internal/scene/scene.go) 在坐标合法、未占满且未阻塞时恢复原位置，遇非法地图、越界或被占点自动回退至安全出生点。

## A13 版本化属性快照与重同步

- **协议与状态**：[scene.proto](../proto/file/inner/scene.proto) 新增 `AttrSnapshot`、`AttrSyncReply` 与 `AttrPullRequest`，`SpatialBody` 与 `Move.Nearby` 增加 `weapon_model` 字段以传递可见外观变化。
- **单调版本与血量保护**：[AvatarStats](../apps/world/internal/scene/stats.go) 仅应用 `revision` 严格递增的快照，忽略乱序旧版本和重复快照；首次快照初始化当前血量为 `max_hp`，后续属性更新不重置当前血量（仅在 `max_hp` 降低时钳制）。
- **重试与重建拉取**：[impl/attr](../apps/game/internal/impl/attr/attr.go)（`iface.IAttr`）在推送失败时按最新 `revision` 自动退避重试，跳过中途已过时的版本；World `Avatar` 重建后 `NeedsResync()` 为真，自动向 `Player` 拉取全量属性快照。

## A14 Gate 移动直达 Avatar

- **高频直连与低频保留**：正式会话绑定角色后，[Gate Session](../apps/gate/internal/session.go) 默认将 `Move` 直接路由至 World `AvatarKind`（`"c:<charID>"`），携带经校验的 `conn_gen`；`GetUserInfo`、`GetRank`、`List/Create/SelectCharacter`、`LeaveWorld` 等低频业务继续经 `Game` 处理。
- **失效路由与回退**：直达 `Ask` 失败时立即清空缓存的 `avatar` 引用并在零位移重试或下次请求重新 `ClusterRef` 寻址。回退方法：在 Gate 设置 `GRAIN_GATE_DIRECT_MOVE=false`（或 `0`）并重启 Gate，即可恢复 `Gate -> Player -> Avatar` 路径，无需改动 Game 或 World。

## C01 至 C03 开放世界家园（Housing）

- **模块与归属**：[apps/housing](../apps/housing/internal/housing.go) 维护 `Plot`、`Estate`、归属索引与 ACL 权限，并提供独立入口 [housing/cmd](../apps/housing/cmd/main.go) 注册 `EstateKind`。多人争地通过原子锁保证仅一人成功；业主离线后地产保持在线，按公开开关与访问/编辑授权处理访问与建造。
- **建造与蓝图**：支持建筑与家具的预览、放置、移动、拆除及相对坐标蓝图导出/应用，严格校验地块越界与矩形重叠，并可序列化恢复保持重登布局一致。Godot 客户端支持 `B` 键开关建造预览层。
- **跨区占地与投影**：[CrossRegionHousingCoordinator](../apps/housing/internal/projection.go) 对跨 Region 建筑执行预留 → 提交权威 Estate → 投影至受影响 Region 的静态碰撞与 AOI；任一区域预留失败自动补偿释放；区域重启后通过 `SyncEstateProjections` 按最新提交版本重建碰撞与可见数据。

## P3 扩展模块（D01 至 D05）

- **成长与赛季榜（Game）**：[impl/wallet](../apps/game/internal/impl/wallet/wallet.go)、[impl/mount](../apps/game/internal/impl/mount/mount.go) 与 [impl/achievement](../apps/game/internal/impl/achievement/achievement.go) 作为 `IPlayerModule` 实现多币种幂等账本、坐骑速度属性同步与仅解锁一次的成就解锁；[season_rank.go](../apps/game/internal/season_rank.go) 的无锁单例 `SeasonRankActor` 直接复用 `github.com/chenxyzl/arank v1.0.1`（Redis ZSET，`seasonBoard=2`）实现 `reportID` 幂等上报与实时榜单查询（暂不开启结算，`ClaimSeasonReward` 返回 501）。
- **社交（Social）**：[apps/social/internal](../apps/social/internal/actors.go) 按 Actor 粒度彻底拆分为三个独立无锁领域对象与 Actor——`FriendActor`（[friend.go](../apps/social/internal/friend.go) `FriendBook`）、`PartyActor`（[party.go](../apps/social/internal/party.go) `PartyState`，退队自动移交队长与即刻停投）与 `GuildActor`（[guild.go](../apps/social/internal/guild.go) `GuildState`，分级权限与 `uniq_guild_name_lower` 跨 Actor 唯一校验），按在线 `gateID` 或 `DirectPush` 跨 Gate 投递，[social/cmd](../apps/social/cmd/main.go) 仅保留启动装配。
- **匹配（Match）**：[apps/match/internal](../apps/match/internal/actor.go) 提供 `MatchPoolActor` 与 `MatchService`，支持副本与竞技场排队、取消、超时清理、掉线退出、调用 `world.InstanceManager` 创建隔离实例、单次结算及全员离线/结算后自动回收。
- **交易与拍卖（Trade）**：[apps/trade/internal](../apps/trade/internal/actors.go) 按 Actor 粒度拆分为 `AuctionShardActor`（[auction.go](../apps/trade/internal/auction.go) `AuctionShard`，托管挂单、撤单、并发一口价单赢家成交与合服冻结）与 `TradeSessionActor`（[direct_trade.go](../apps/trade/internal/direct_trade.go) `TradeSession`，双人原子互换），共享轻量无锁 `accountBook` 并直连 `economy.LedgerService` 写入复式账本保证全服货币/物品严格守恒，[trade/cmd](../apps/trade/cmd/main.go) 仅保留启动装配。

## 正式版邮件系统、离线收件箱与全链路服务接线

- **正式版邮件系统**：[mail_service.go](../apps/game/internal/mail_service.go) 与 [mail_store_mongo.go](../apps/game/internal/mail_store_mongo.go)（以及 [impl/mail](../apps/game/internal/impl/mail/mail.go)）提供完整商业化邮件语义：
  - 支持系统/GM 邮件、玩家间带金币原子转账邮件（频率限流、禁止自发、失败自动退款）、全服广播邮件（`global_mail` + 角色水位线 `lastGlobalMailId` 懒拉取，支持服 ID 与真实 `Character.createdAt` 创建时间窗口筛选）。
  - 幂等投递（`(toUid, idempotencyKey)` 唯一部分索引）、30 天默认 TTL 与到期清理、邮箱容量上限（默认 100 封，优先淘汰最旧已读无未领附件邮件，系统补偿不丢弃）。
  - **两阶段崩溃安全领奖**：`ClaimMail` / `ClaimAllMails` 领取前先校验分包与堆叠空位（背包满跳过不丢件），随后**先持久化角色资产与幂等键（`CharBag.seenGrantTx`/`CharWallet.seenTx` + `p.Save(SaveDirty)`），再原子 CAS 标记 `mail.claimed=true`**；即使进程在两阶段间硬崩，重启重放也能自动跳过已入账道具/货币（哪怕背包之后已满）并完成标记，做到零丢奖、零双发。
  - **安全删除与离线零冗余读库推送**：禁止删除含未领附件的未过期邮件，`DeleteReadMails` 一键清理已读可删邮件；在线红点推送（`DirectPush -> NewMail 10501`）接入无锁在线状态判定 `IsRecipientOnline` 与轻量投影查询 `CountBadges`，收件人离线时 **0 DB 读、0 推送广播**，且 `ListHeaders` 拉取全服邮件时不再逐封触发冗余红点查询。
- **离线指令收件箱（`offline_inbox`）与离线零激活治理**：
  - [offline_inbox.go](../apps/game/internal/offline_inbox.go) 与 [offline_inbox_mongo.go](../apps/game/internal/offline_inbox_mongo.go) 提供 MongoDB 独立集合 `offline_inbox`（索引：`{charId, status, createdAt, _id}`、唯一部分幂等键 `{charId, idempotencyKey}` 与 TTL 索引），承载无需拉起离线 `PlayerActor` 的延迟发奖/资产指令（`grant_item`/`revoke_item`/`adjust_gold`/`adjust_gems`）。
  - 玩家真实登录进入 `PlayerPrepare`（或在线收到 `PlayerDrainOfflineInbox`）时，由归属 `PlayerActor` 串行消费全部 `pending` 指令：遵循 `SaveDirty`（含幂等键）先于 `MarkConsumed` 的崩溃安全顺序，背包满自动转系统邮件（`fallback_mail`），不可重试业务错误标记 `failed` 防止登录死循环。
  - **GM 离线分层路由与轻量回收（[admin_actor.go](../apps/game/internal/admin_actor.go)、[player_impl.go](../apps/game/internal/player_impl.go)）**：
    - 离线 `get_character` 直接经 `CharacterStore` 只读 getter 返回快照（含邮件与 `pendingOfflineOps` 计数），不唤醒 `PlayerActor`；
    - 显式 `viaMail=true` 发道具直接走 `MailService`，离线正向 `grant_item` 与 `adjust_gold(+delta)` 直接写入 `offline_inbox`，彻底避免批量发奖拉起离线 `PlayerActor` 引发冷启动与内存雪崩；
    - 仅离线强制扣款（`adjust_gold(-delta)`）、强制回收道具（`revoke_item`）与软注销（`delete_character`）经 `PlayerAdminOp` 的轻量 `loadModeAdmin` 串行处理——**不注册 World `CombatActor`**，并切为短空闲超时（`defaultEphemeralAdminTTL = 10s`）快速回收内存（干净文档在 `PreStop` 跳过冗余 `SaveAll`）；同时 `PlayerPrepare` 与 `AdminActor.execPlayerOp` 接入 `askPlayerWithReactivationRetry` 消除 `PlayerActor` 刚 `Poison` 退出瞬间重连/再操作触发的 `actor stopped` 竞态窗口。
- **全链路协议与进程接线**：
  - [mail.proto](../proto/file/ret/mail.proto)、[gameplay.proto](../proto/file/ret/gameplay.proto) 等 14 个对外协议文件定义全部外网 RPC，`PlayerActor` 集成写回缓存 [CharacterCache](../apps/game/internal/player_cache.go) 与 [GameplayHub](../apps/game/internal/gameplay_dispatch.go)，`AccountActor` 通过 `ScheduleOnce` 驱动宽限期/租约超时并经 `common.AdminSingletonName` 同步在线状态。
  - `Housing`、`Social`、`Match`、`Trade` 均已提供独立 `cmd/main.go` 与 `ServiceRPC` 分发，Gate 按 `rpcmeta` 路由并订阅 `DirectPush` 实现跨 Gate 实时推送（新邮件 `10501`、聊天推送）与定期租约/撤销复核。
  - World 在 `GRAIN_STATIC_COLLISION=1` 时自动挂载 `DefaultStaticMap()` 静态碰撞，并支持 `world:scene:x:y` 多实例区域地址解析。

## Gate 多协议统一接入（WebSocket / TCP+TLS / KCP）

为同时适配 Web（WSS）、PC 桌面端（TCP+TLS）与移动端弱网（KCP/UDP），单个 Gate 进程基于统一 `PacketConn` 抽象同时监听三类协议并复用同一套会话、首帧认证、AOI、顶号与推送逻辑：

- **独立无锁连接库 `github.com/chenxyzl/aconn`**：已移除原内部 `apps/shared/netframe` 与 Gate 全部底层网络/Socket/HTTP 监听代码（`ws.go`/`transport.go`/`wsConnAdapter`/`http.Server`/`lnMu`/`gobwas/ws` 依赖全部删除），由独立库 `github.com/chenxyzl/aconn` 统一提供同时支持 **WebSocket（WS/WSS + `WithWSRoute("/readyz")` + `WithWSUpgradeHook`）+ TCP（/TLS）+ KCP（/UDP+AES-256+FEC）** 的用户态零锁连接层（单写者有界通道 `writeLoop` + TCP/KCP `writev` 批量写出 + `context.AfterFunc` 优雅关闭 + 对称 `Dial`）。
- **Gate 彻底去连接层化**：
  - [gate.go](../apps/gate/internal/gate.go)（`GateServer`，集群 Kind 为 `common.GateKind`）仅负责集群 Actor 职责（AOI `areaCache`、顶号 `SessionKick`、`DirectPush`、`OpsRuntimeConfig`、etcd `gate_endpoints` 注册），在 `Started()` 中启动**单个** `aconn.Server` 同时承载 WS/WSS + TCP/TLS + KCP，`PreStop()` 一行 `Shutdown` 全量回收，移除 `lnMu`。
  - [handler.go](../apps/gate/internal/handler.go) 提供唯一 `ConnectionHandler()`（`aconn.Handler`），经 `wsUpgradeHook` + 首帧鉴权统一处理正式 WS/TCP/KCP 与游客 WS 连接，Gate 包本身不再直接依赖 `gobwas/ws` 或 `kcp-go`。
  - [apps/robot](../apps/robot/auth.go) 正式与游客路径及单测均统一使用 `aconn.DialWS` / `aconn.DialTCP` / `aconn.DialKCP`、`*aconn.ClientConn` 与 `aconn.NewServer`，全仓移除对 `github.com/gobwas/ws` 的直接依赖。
- **跨协议一致性与连接数统计**：三种传输均进入同一 `ConnectionHandler` 管道，共享首帧 `AuthHandshake (10009)`、单账号 `connGen` 跨协议顶号（如移动端 KCP 登录可即时踢下 PC TCP 连接，Web WSS 登录可即时踢下 KCP 连接）、周期租约与撤销复核、`WatchArea` AOI 增量与 `DirectPush`（新邮件 `10501`、聊天推送）。`GateServer.ConnectionStats()` 直接复用底层 `aconn.Server.Stats()`（不再重复维护按协议原子计数器、冗余 `sessions` `RWMap`、旧 `wsSubKey` 或裸统计协程，由 Actor `AreaFlush` Tick 周期触发 `gate connection stats` 日志输出），Prometheus `grain_connections` 随 `onConnOpen`/`onConnClose` 维护。
- **Gate 地址发现与最小暴露面下发**：
  - Gate 启动后将其实际启用的协议对外地址（`GateEndpointRecord`，可选 `GRAIN_GATE_PUBLIC_HOST` 覆盖公网主机）写入 Grain `SetNodeExtData("gate_endpoints", ...)`，绑定节点 etcd 租约随节点退出自动失效。
  - Auth 通过 [directory.go](../apps/auth/internal/directory.go) 支持两种来源（`auth.gateSource` / `GRAIN_AUTH_GATE_SOURCE`，默认 `etcd`）：`etcd` 模式监听 `/<app>/member_ext/gate_endpoints/` 动态发现存活 Gate 并**随机**选择；公网走 SLB / 固定入口域名时切换为 `static` 模式读取 `GRAIN_AUTH_SERVERS`。
  - `GET /v1/servers` 仅返回区服元数据（`serverId`、`status`、`transports`），**不暴露任何 Gate IP/端口/URL**；登录鉴权后 `POST /v1/tickets` 按客户端请求的 `transport`（`ws`/`tcp`/`kcp`）仅下发唯一匹配的 `transport` + `endpoint`（不可用时自动降级并明示），并将 `transport` 绑定至一次性票据，Gate 消费时强校验协议一致（不匹配返回 403 且票据作废）。

## GM 游戏管理后台与 Ops 游戏运维后台（apps/admin）

[apps/admin](../apps/admin/cmd/main.go) 是独立的管理、运维与安全治理控制台进程（默认监听 `127.0.0.1:8450`，支持 TLS，依赖 MongoDB + Redis，全服务 0 业务锁）。前端采用 **Vue 3 + TypeScript + Vite + Element Plus**（源码在 [web/admin](../web/admin)，构建产物通过 `go:embed all:ui/dist` 打包进 `bin/admin`，开发模式支持 `npm run dev` 热重载代理 `/api` 到 `:8450`）。彻底废除静态共享 `gmToken`/`opsToken`，采用生产级**人机分离认证 + 细粒度 RBAC + Maker-Checker 双人复核 + 实名审计**：

- **认证、会话与安全治理（[rbac.go](../apps/admin/internal/rbac.go)、[crypto.go](../apps/admin/internal/crypto.go)、[handlers_governance.go](../apps/admin/internal/handlers_governance.go)）**：
  - **一次性冷启动引导与 Break-Glass CLI**：`config/secret.toml` 仅配置 `bootstrapUsername`/`bootstrapPassword`/`sessionSecret`；仅当 MongoDB `admin_users` 为空时创建首个 `super_admin`（Argon2id 哈希、`mustChangePassword=true`），已有账号时重启绝不覆盖；宿主机支持 `--reset-superadmin` CLI 应急恢复。
  - **人类实名会话（Argon2id + RFC 6238 TOTP MFA + Redis 会话 + CSRF）**：登录按 IP/用户名双维度 Redis 限流，抽象 `IdentityProvider` 预留企业 OIDC SSO 接入；登录后签发 HMAC 签名 `HttpOnly` Cookie + Redis 有状态会话（`sessionIdleTTL` / `sessionMaxTTL`），写请求强制校验 `X-CSRF-Token`；支持首次登录强制改密门禁与 `requireMfa` 强制绑定 TOTP；改角色/禁用/改密自动递增 `permVersion` 并秒级吊销全部在线会话。
  - **机器 Scoped API Key（`/api/admin/api-keys`）**：供 CI/巡检脚本使用，绑定最小原子权限 `scopes`、区服范围 `allowedServers` 与有效期，MongoDB 仅存 SHA-256 哈希，支持随时一键吊销，经 `Authorization: Bearer gak_...` 调用并审计为 `svc:<name>`。
  - **细粒度 RBAC 与区服隔离（`/api/admin/users`、`/api/admin/roles`）**：14 项原子权限（`player:*`、`mail:*`、`ops:*`、`audit:read`、`admin:*`）与 6 个内置角色（`super_admin`、`viewer`、`gm_junior`、`gm_senior`、`ops_operator`、`approver`），支持自定义角色与 `allowedServers` 区服范围约束。
  - **Maker-Checker 高危双人复核（`/api/admin/approvals`）**：全服广播邮件、角色软注销、单次金币变更/附件邮件 `≥ approvalGoldThreshold`、切换区服进入 `maintenance` 与全服清场踢人自动进入 `pending` 审批队列（返回 `202 Accepted`）；MongoDB 条件更新原子抢占执行权并硬约束 `approverId != requesterId`（禁止自审、防并发重复执行）。
- **GM 游戏管理后台（`/api/gm/*`）**：
  - **账号管控**：通过 Auth HTTPS 管理接口实现账号按用户名/ID 脱敏查询（`player:read`）、**锁定/封禁**（定时或永久，并自动通过 Grain `SessionKick` 踢下线）、**解锁/解封**与**强制踢下线/撤销会话**（`player:moderate`）。
  - **角色管理与注销**：通过 Game `AdminKind`（[admin_actor.go](../apps/game/internal/admin_actor.go)）查询账号名下角色与角色详情（在线状态、坐标、金币、背包/装备、邮箱计数）；**角色注销**（`player:delete` + 双人审批）对 `Character` 执行软删除（`deleted=true`、`deletedAt`），将其从选角列表移除并即时触发 `SessionKick` + World `SceneLeave` 清理空间实体。
  - **道具、金币与邮件**：支持发放道具（背包满自动转邮件附件）、按 UID 或模板 ID 回收道具、增减金币（`player:asset_grant`）、定向发送 GM 邮件与删除邮件（`mail:send_direct`）、全服广播邮件（`mail:send_broadcast` + 双人审批）。
- **Ops 游戏运维后台（`/api/ops/*`）**：
  - **集群与端点总览（`ops:cluster_read`）**：通过 `GrainClusterBackend` 复用 `grain.System.Members()` 与 `grain.System.WatchNodeExtData("gate_endpoints", ...)` 实时展示存活成员与多协议 Gate 端点（不再新建第二条 etcd 客户端），并与 `apps/auth` 共享 [apps/shared/security](../apps/shared/security/security.go)（Argon2id / SHA-256 / 恒定时间比对 / Redis Lua 限流 / Redis 连接池）及 `mongo_helper.Connect`。
  - **区服维护、全服广播清人与热参数调控**：动态切换 `online` / `busy` / `maintenance`（`ops:maintenance`，切维护需审批）、全服系统广播、全服优雅清场（需审批）与 `OpsRuntimeConfig` 免重启热调节 Gate `allowGuest` / World `cellCap` / `safeCap`（`ops:runtime_config`）。
- **独立 JSONL 审计与流水日志（[apps/shared/eventlog](../apps/shared/eventlog/eventlog.go)）**：所有审计、道具流水、货币流水与行为打点统一按主题写入独立轮转 JSONL 文件（`[eventlog]` 配置，默认 `./logs/events/{audit,item,currency,behavior}.log`，由 `lumberjack` 按大小/天数轮转），供本机 Filebeat / Vector / FluentBit 上报至 ELK / ClickHouse。`apps/admin` 每条操作记录真实 `operatorType`/`operatorId`/`operator`/`roles`/`remoteIp`/`reason`/`approvalId`/`approver`（`/api/audit` 支持多维筛选且禁止任何 API 篡改删除）；`apps/game` 的 `impl/bag` 与 `impl/wallet` 输出含 `before`/`after`/`delta`/`txId` 对账字段的 `item.log` 与 `currency.log`。
- **后续前沿演进**：面向万级/十万级 CCU 的 Ghost 无锁跨界、Dynamic Server Meshing、Gate 按区订阅与 LOD 分级 AOI、延迟补偿与 SoA/ECS 等规划详见 [前沿无缝大世界演进规划](future-architecture.md)。

## P3.6 可玩 3D MMO 体验闭环（H01 至 H05）

- **阵营持久化与 PvP/反击规则**：`Character` gsgen 模型新增 `faction` 字段（`1 = Dawn` 守望联盟、`2 = Ember` 灰烬部落，缺省 `1`；NPC 固定 `3 = Hostile`）；`CreateCharacter` 与 `CharacterSummary` 透传阵营。[combat.Engine](../apps/shared/combat/combat.go) 在 `CastSkill` 校验同阵营禁友伤（`ErrFriendlyTarget`）、安全区禁玩家 PvP（`ErrSafeZoneNoPvP`）与实距判定；野外敌对巡逻 NPC 存活受击后立即反击，扣减施法者血量并在归零时触发死亡与 `Respawn` 复活流程。
- **战斗与移动实时同步**：[GameplayHub](../apps/game/internal/gameplay_dispatch.go) 默认为角色解锁三项技能（`1` 斩击、`2` 战吼、`3` 治疗）并注册巡逻 NPC `1..8`；`PlayerActor` 每次 `Move` 将权威坐标、`NonCombat` 安全区标记及视野内巡逻 NPC 实时位置同步至战斗引擎，并将角色当前移速、武器、坐骑、阵营与血量随 `SceneMove`/`AttrSnapshot` 写入 World。NPC 每次受击掉血实时通过 `NPCSync` 推给 World NPC Actor 广播至全视野玩家；NPC 血量归零后立即通知 World 执行 `leave` 从场景消失，进入 **3 秒等待复活** 状态（期间拒绝攻击且暂停巡逻），到期自动满血重新刷新入场。
- **外观、阵营与血量全链路 AOI 传播**：`AttrSnapshot -> AvatarStats -> SceneMove -> SpatialBody -> RegionBatch -> Gate areaCache -> Move.Nearby` 透传 `weapon_model`、`faction`、`hp`、`max_hp`、`mount_id`；装备穿脱、上下坐骑或血量变化时，`World` 行为 Actor 若处于静止在世状态会立刻触发零位移刷新，使周边客户端无需等待目标移动即可实时更新 3D 武器、战马、阵营色与血条。

## G06 统一角色增量持久化与 PlayerActor 单写者收口

- **全量角色状态统一纳入 gsgen 脏模型**：[Character 模型](../apps/game/internal/player_model/character.model.go) 扩展了 `gems`、`activeMount`、`starterInit` 及结构化嵌套容器 `bag`、`equipped`、`quests`、`seenKills`、`ownedMounts`、`achievements`、`seenWalletTx`（经 `make model` 重新生成）。[MongoCharacterStore.SaveCharacterDirty](../apps/game/internal/character.go) 直接将内存脏字段以 `{"_id", "saveVersion"}` 条件更新写回 MongoDB，去掉了 `SaveLocation` 原先每次存盘前的额外查库开销，无脏字段时零写库、写失败保留脏状态、旧版本脑裂写返回 `errSaveVersionConflict`。
- **分层存盘策略（高频实时态与持久化态解耦）**：
  - **常规成长态与定时位置同步**：移动/战斗权威态仍在 World，坐标经 `MoveSync`/移动响应更新至 `CharacterCache` 标脏；[Player.onTick](../apps/game/internal/player_life.go) 在所有模块 `OnTickFun` 之后的**最后一步**按 `saveInterval`（默认 5 秒）调用 `onFlush(SaveDirty)` 触发增量存盘（出错不推进计时、下个 Tick 自动重试；无脏字段零写库）。
  - **高价值资产立即存盘**：在 [PlayerActor](../apps/game/internal/player_impl.go) 处理 `CharacterRPC` 后，只要货币（金币/钻石）发生变化或命中高价值资产 RPC（邮件领附件/发钱邮件、任务领奖、赛季领奖、装备穿脱），立即同步执行 `cache.Save(ctx, SaveDirty)` 落盘。
  - **下线立即增量刷盘与 Actor 移除全量兜底**：统一通过 `SaveMode` 枚举区分存盘方式（`SaveAll = 0` 全量 `ReplaceOne`、`SaveDirty = 1` 脏字段增量 `UpdateOne`，不再使用 `force` 布尔开关）：`LeaveWorld`（[account_actor.go](../apps/game/internal/account_actor.go)）、宽限期/租约超时清理（[services.go](../apps/game/internal/services.go)）与 GM 踢人（[admin_actor.go](../apps/game/internal/admin_actor.go)）发送 `PlayerFlush` 触发 `SaveDirty`；`Player.PreStop`（[player_actor.go](../apps/game/internal/player_actor.go)）调用 `onFlush(SaveAll)` 触发 `CharacterStore.SaveCharacterFull`（整文档 `ReplaceOne` + `saveVersion` 乐观锁）执行全量兜底存盘，并记录错误日志。
- **严格单写者 Actor 路由与 `BaseEntity + iface/impl` 模块化收口**：新增内部消息 `PlayerPrepare`、`PlayerFlush`、`PlayerAdminOp`（[scene.proto](../proto/file/inner/scene.proto)）。选角恢复（`SelectCharacter -> PlayerPrepare`）、下线落盘（`LeaveWorld/SweepExpired/Kick -> PlayerFlush`）、单角色 GM 读写/改金币/发回收道具/软注销（`AdminActor -> PlayerAdminOp`）以及 PvP 受击刷新（`notifyPlayerDamaged -> AttrPullRequest`）一律通过消息路由唤醒归属 `PlayerActor` 串行处理。`PlayerActor` 统一拆分为 9 个无锁 `IPlayerModule`（[iface](../apps/game/internal/iface/1.base.go)、[model_binder](../apps/game/internal/iface/model_binder.go) + `impl/{base,bag,equip,wallet,quest,mount,achievement,attr,mail}`）：所有模块统一嵌入泛型 `iface.BasePlayerModule[M]`（7 个持久化模块传 `model.CharXxx`，`Attr`/`Mails` 纯内存模块传空模型 `iface.NoModel`），启动期通过一次反射扫描构建全局只读子模型绑定表，`Player.RegisterModule` 时立即校验类型绑定，`BindCharacter` 自动注入归属子模型与 `EnsureContainers()` 初始化容器（保留 `gsgen` `parentLink` 且不误标脏干净文档），业务热路径直接调用 `m.Data()` 零反射强类型读写（`IPlayer` 收口不暴露根 `*model.Character`，且严格遵守“仅归属模块自身可修改子模型数据、禁止经 `iface` 泄漏可变指针”的 Review 红线），跨模块一律经 `giface.GetMust[iface.IXxx]` 调用，严格遵守 `OnInit -> OnStarted -> BindData -> OnLoad` 生命周期保证（禁止冗余 `ensureInit`），随 Actor 回收自动释放；同时保留 `saveVersion` 乐观锁防御节点假死/脑裂覆盖。Actor 模块化分级标准与契约详见 [server-design.md](server-design.md#actor-模块化分级与-iplayermodule-设计约束)。
- **全集群 Actor 无锁化边界（G09）**：除 `PlayerActor`（9 个 `IPlayerModule`）与 `MailService`（发信限流已迁至发送者 `IMails.CheckSendRate`）外，`World`（`CombatEngine`/`RegionProjectileManager`/`RegionShardCoordinator`）与 `Housing`/`Trade`/`Match`/`Social` 四个独立服务均已收归各自 Actor `Started()` 私有持有并移除全部业务锁。

## G10 至 G12 全集群零业务锁、离线回收与扩展服务持久化

- **PlayerActor 离线回收、存盘错峰与邮箱模块合流（G10）**：
  - [player_actor.go](../apps/game/internal/player_actor.go) / [player_life.go](../apps/game/internal/player_life.go) 引入 `lastActiveAt` 与 `TouchActive()`，仅真实业务消息刷新活跃时间，内部 1s `Tick` 不再阻止离线角色回收；空闲超过 5 分钟或收到显式下线 `PlayerFlush`（`leave_world`/`session_expired`/`gm_kick`/`kick_all`）时调用 `RequestStop()` 取消 Tick 并通过 `System().Poison(Self())` 优雅停止，触发 `PreStop()` 执行 `SaveAll` 全量兜底并释放内存。
  - 定时存盘周期增加随机抖动（`5s + rand(0..3s)`）防止大规模玩家同时刷盘产生 MongoDB 写入尖峰；新手欢迎邮件仅在 `isNew == true` 首次创角加载时发放一次；[impl/mail](../apps/game/internal/impl/mail/mail.go) 移除历史内存邮箱残留，仅保留无锁发信频率限流。
- **全集群业务代码 0 锁收口（G11）**：
  - 新增 `common.SeasonRankKind`（[season_rank.go](../apps/game/internal/season_rank.go) 的无锁单例 `SeasonRankActor`）与 `common.CombatKind`（[combat_actor.go](../apps/world/internal/scene/combat_actor.go) 的无锁 World `CombatActor`，承接战斗结算、场景实例切换与 `ScheduleOnce` NPC 定时复活，彻底消除 `shared/combat` 锁、`GameplayHub.mu` 及 `time.AfterFunc` 后台定时器）。
  - [online.go](../apps/game/internal/online.go) 与 [account_actor.go](../apps/game/internal/account_actor.go) 将在线会话状态机下沉为每个 `AccountActor` 私有无锁状态，用 `ScheduleOnce` 驱动租约与宽限期超时（彻底移除后台 `StartSweeper` goroutine），经 `PlayerSessionSync` 同步至 `PlayerActor`、经 `OnlinePresenceUpdate` 同步至 `AdminActor` 私有在线视图，GM 踢人/注销通过 `AccountForceEvict` 路由至归属 `AccountActor`。
  - [terrain.go](../apps/shared/world/terrain.go) 与 [instance.go](../apps/shared/world/instance.go) 移除 `StaticMap`、`SceneInstance`、`InstanceManager` 锁。至此全集群业务代码锁数为 **0**（全仓仅余网络/HTTP 传输基础设施锁与测试内存 Mock 锁）。
- **Housing / Trade / Social 单一 `gsgen` 内存模型与增量持久化（G12）**：
  - [housing_model](../apps/housing/internal/housing_model/estate.model.go)、[trade_model](../apps/trade/internal/trade_model/trade.model.go)、[social_model](../apps/social/internal/social_model/social.model.go) 三套 `gsgen` 脏追踪模型纳入 `Makefile` `make model` 统一生成与验证。
  - 三服务遵循 `PlayerActor` 单一内存模型模式，直接以 `*model.EstateDoc`、`*model.AccountLedgerDoc`/`*model.ListingDoc`、`*model.FriendListDoc`/`*model.GuildDoc` 作为唯一权威内存源（彻底删除旧 plain struct 影子双写副本），对外仅返回不可变快照视图；接入 [mongo_helper.ConnectOptional](../apps/shared/mongo_helper/connect.go) 与三服务 `Mongo*Store`，配置 MongoDB URI 时在 Actor `Started()` 自动恢复、变更即时 `SaveDirty` 增量落盘、`PreStop()` 兜底 `Flush`。
- **生产零测试旁路与无缝大世界 NPC AI 接线**：
  - 严格清理 Gate（`dispatchLocalFormal`/`LocalHandler`/`Revalidator`）、Game `GameplayHub`（`sys == nil` 单机降级）、`AdminHandler`（`execPlayerOp == nil` 单机降级）与 `TradeService`（`failBuyoutDelivery`）全部测试旁路，相关单测统一通过 [apps/shared/testkit](../apps/shared/testkit/etcd.go) 在真实 `etcd` + `Grain` 集群上运行（并同步修复 `VerifiedSession.CharacterID` 并发读写竞态为 `atomic.Int64`）。
  - 将 [NPCAgent](../apps/world/internal/scene/npc_ai.go) 正式接入活体 World `NPCKind` 行为 Actor（[behavior.go](../apps/world/internal/scene/behavior.go)、[patrol.go](../apps/world/internal/scene/patrol.go)），驱动野外 NPC 航点巡逻、静态避障、玩家仇恨跨区追击、脱战回位与战斗复活同步；移除未接线的非配置表原型（`world/reconcile.go`、`housing/projection.go`、`world/scene/{sharding,projectile}.go`），保留 `apps/shared/table/`。

## 生产级背包与道具系统（分包、分类与可插拔使用注册表）

详细设计、算法与扩展指南见专题文档 [背包与道具系统设计](inventory.md)。

- **结构化模板 ID（`CC_SS_NNNN`）与逻辑分包**：[item_id.go](../apps/shared/table/item_id.go) 与 [item_types.go](../apps/game/internal/iface/item_types.go) 采用 `100万位大类 + 万位细分类 + 4位子ID` 编码（`1_xx_xxxx` 装备、`2_xx_xxxx` 消耗品、`3_xx_xxxx` 材料、`4_xx_xxxx` 任务、`5_xx_xxxx` 货币预留），支持 O(1) 零查表反推 `ItemCategoryOf`/`ItemSubTypeOf` 并在 Excel 加载期强校验号段合法性，配表省去冗余 `category`/`subType` 列；同时配套 `ItemQuality`、`ItemBindType`（`BindOnPickup`/`BindOnEquip`）、`ItemFlags`、`ItemExpireType` 与三逻辑分包（`BagMain`/`BagMaterial`/`BagQuest`）。
- **三级可插拔道具使用注册表**：[use_registry.go](../apps/game/internal/impl/bag/use_registry.go) 与 [use_handlers.go](../apps/game/internal/impl/bag/use_handlers.go) 按 `UseEffect.Type`（特例覆盖）→ `ItemSubType`（细分类主力，如 `201` 药水 / `204` 宝箱）→ `ItemCategory`（大类兜底，如 `1` 装备全子类）分发至无状态两阶段 `ItemUseHandler`（`Validate -> Execute`，支持 `SelfConsumes` 与失败原子回滚）；内置 7 类处理器并支持通过 `RegisterCategoryHandler` / `RegisterSubTypeHandler` / `RegisterUseHandler` 零侵入扩展。
- **精准堆叠、整理、拆分、加锁与过期巡检**：[bag.go](../apps/game/internal/impl/bag/bag.go) 引入 `(BagType, TemplateID, Bound, ExpireAt)` 合堆兼容键与 `CanAddBatchWithFreed` 原子容量预检（同步接入 `MailService.ClaimMail` 与开宝箱防丢物）、跨格自动填满与超上限拆堆、确定性整理合堆（`SortBag`）、堆叠拆分（`SplitItem`）、物品加锁（`LockItem`）、可丢弃校验（`DiscardItem`）、持久化冷却组（`CharBag.cooldowns`）及 Lazy + 10s `OnTickFun` 过期清理；`InventoryService`（`10600..10607`）由 `impl/bag` 统一承载，`impl/equip` 专注装备槽位与 `BindOnEquip`。
- **Excel 配置表驱动与无锁热更（[apps/shared/table](../apps/shared/table/1load.go)）**：[table/别名.xlsx](../table/别名.xlsx)、[table/物品.xlsx](../table/物品.xlsx)（`物品-装备/消耗品/材料/任务` 自动分表合并）、[table/效果.xlsx](../table/效果.xlsx) 与 [table/掉落包.xlsx](../table/掉落包.xlsx) 在 `Game` 启动时经 `table.Reload(config.TableDir())` 加载并执行别名替换与跨表外键校验（`make table` 生成表结构体访问器）；[item_catalog.go](../apps/game/internal/iface/item_catalog.go) 以 `atomic.Pointer` 缓存编译后的模板表，`Bag` 零锁 O(1) 读取且支持运行期 `table.Reload` 不停服热更。

## I01 角色内部无锁强类型领域事件总线

- **通用底座（[event_bus.go](../apps/shared/giface/event_bus.go)、[ibase_entity.go](../apps/shared/giface/ibase_entity.go)、[ibase_module.go](../apps/shared/giface/ibase_module.go)）**：`giface.BaseEntity` 内置单 Actor 独占、零业务锁的强类型泛型 `EventBus`，所有挂载模块通过 `m.Subscribe(func(ev E))` / `m.Emit(ev)`（或实体级 `giface.Subscribe` / `giface.Emit`）按注册顺序同步派发领域事件；`Player.InitModules()` 在全部模块 `OnInit -> OnStarted` 完成后立即调用 `EventBus().Freeze()` 锁死订阅表防止运行期动态订阅泄漏，同时内置最大同步递归深度守卫（`DefaultMaxEventDepth = 8`）与单监听器 panic 隔离钩子（异常仅记录日志，不阻断同级监听器执行）。
- **标准领域事件与模块解耦（[events.go](../apps/game/internal/iface/events.go)）**：定义 11 类不可变值对象领域事件（`EventLogin`、`EventDailyReset`/`EventWeeklyReset`、`EventItemChanged`、`EventCurrencyChanged`、`EventEquipChanged`、`EventMountChanged`、`EventMonsterKilled`、`EventQuestCompleted`、`EventQuestClaimed`、`EventAchievementUnlocked`），严禁经事件传递可变 `gsgen` 子模型指针。
- **生产接线**：`Equip` 穿脱自动派发 `EventEquipChanged`，`Achievement` 在 `OnStarted()` 订阅后自动解锁 `AchievementFirstEquip`（彻底移除 `Bag` 及其 `ItemUseContext` 对 `IAchievement` 的冗余依赖）；战斗击杀 NPC 在 [gameplay_dispatch.go](../apps/game/internal/gameplay_dispatch.go) 统一派发 `EventMonsterKilled`，由 `Quest`、`Achievement` 与 `SeasonRank` 各自订阅响应，解除战斗与外围成长模块的硬耦合。

## I02 统一逻辑时钟、跨天/跨周重置与集群定时调度

- **统一逻辑时钟（[apps/shared/gameclock](../apps/shared/gameclock/clock.go)、[base.toml](../config/base.toml) `[clock]`）**：无锁全局原子时钟，支持区服 IANA 时区（默认 `Asia/Shanghai`）、每日逻辑日切点（默认 `05:00`）、每周逻辑周切日（ISO 1..7，默认周一 `05:00`），提供单调递增的 `LogicDayKey`（`YYYYMMDD`）、`LogicWeekKey`（`YYYYWW`）与 `NextDailyReset`/`NextWeeklyReset`；生产配置默认关闭 `allowTimeOffset`，仅开发环境允许通过 `SetOffset`/`Advance` 模拟跨天跨周。
- **角色跨期重置双触发（[base.go](../apps/game/internal/impl/base/base.go)、[player_actor.go](../apps/game/internal/player_actor.go)、[player_life.go](../apps/game/internal/player_life.go)）**：`CharBase` 持久化 `lastDailyResetDay`/`lastWeeklyResetWeek` 水位；在线玩家在 `Player.onTick()` 准点检测跨日/跨周，离线跨多天/多周玩家在登录 `BindCharacter`/`PlayerPrepare` 惰性触发单次重置，自动通知所有实现 `iface.IDailyResettable`/`iface.IWeeklyResettable` 的模块并在事件总线派发 `EventDailyReset`/`EventWeeklyReset`；同日重复 Tick 保持零脏写。
- **集群级无锁定时调度器与赛季榜定时结算（[scheduler.go](../apps/game/internal/scheduler.go)、[scheduler_mongo.go](../apps/game/internal/scheduler_mongo.go)、[season_rank.go](../apps/game/internal/season_rank.go)）**：新增单例 Actor `common.SchedulerKind`（`SchedulerSingletonName = "singleton"`），完全由 Grain `ScheduleOnce` 驱动（0 业务锁、0 后台野 goroutine），配合 MongoDB `scheduler_runs` 唯一 `_id = taskName:cycleKey` 实现跨重启严格一次执行（仅 `failed` 状态允许原子抢占重试，`completed` 永久锁定）；内置每周定时任务 `season_weekly_settle`，触发 `SeasonRankActor` `SeasonSettle` 按阶梯奖励经 `MailService.SendSystemMail`（带 `season_settle:<cycle>:char:<id>` 幂等键）向榜单玩家发奖。

## I03 通用条件引擎、原子资产管线、结构化错误码与红点框架

- **全量策划配表接入（[apps/shared/table](../apps/shared/table/2table.go)）**：新增 [condition_table.go](../apps/shared/table/condition_table.go)、[const_table.go](../apps/shared/table/const_table.go)、[mail_table.go](../apps/shared/table/mail_table.go) 并完善 [table/条件.xlsx](../table/条件.xlsx)、[table/常量.xlsx](../table/常量.xlsx)、[table/邮件.xlsx](../table/邮件.xlsx)，与 `物品`/`效果`/`掉落包` 共计 6 张配表经 `make table` 生成并纳入 `table.Reload` 原子快照与跨表外键/条件环路 DFS 强校验。
- **结构化业务错误码（[apps/shared/errcode](../apps/shared/errcode/errcode.go)、[wire.proto](../proto/file/ret/wire.proto)、[dispatcher.go](../apps/shared/rpcx/dispatcher.go)）**：保留 `0` 与 `400..503` 传输/鉴权码，新增 `100000+` 分域业务错误码与 `BizError.WithParams` 本地化参数；`ReplyPack` 增量追加 `err_params = 6`，`rpcx.Dispatcher` 自动映射 `*errcode.BizError`。
- **无锁条件引擎与原子资产管线（[condition_engine.go](../apps/game/internal/condition_engine.go)、[asset_pipeline.go](../apps/game/internal/asset_pipeline.go)）**：`ConditionEngine` 内置 10 类条件与 `all`/`any` 组合树及递归深度守卫；`ConsumeAssets` 执行两阶段预检（含锁定/过期校验）与失败逆序回滚；`GrantAssets` 支持 `DropTable` 展开、`txID` 严格幂等以及 `OverflowDeny`/`OverflowFallbackMail`（背包满自动按 `邮件.xlsx` 模板补发带幂等键的系统邮件）。
- **通用红点聚合与增量推送（[reddot.proto](../proto/file/ret/reddot.proto)、[impl/reddot](../apps/game/internal/impl/reddot/reddot.go)）**：新增 `RedDotService`（`11500..11501`）与第 10 个无锁 `IPlayerModule`（`impl/reddot`，纯内存 `iface.NoModel` + `BindAuto` 自动绑定），订阅领域事件并在 RPC/Tick 末尾合并下发增量 `RedDotNotify` 推送。

## I04 敏感词过滤与名称唯一性治理

- **无锁可热更 AC 自动机（[apps/shared/wordfilter](../apps/shared/wordfilter/wordfilter.go)）**：基于不可变 Aho-Corasick 自动机与 `atomic.Pointer` 全局快照，零锁并发读取并支持 `Reload`/`ReloadFromReader` 运行期热更；内置全角转半角、大小写折叠与干扰符（空格/标点/符号）跳过，提供 `Contains`（创角/建会拦截模式）、`Mask`（跨干扰符精确替换为 `*` 的聊天/邮件打码模式）与 `NormalizeName` 规范化函数。
- **全大区名称唯一部分索引与内容过滤**：`CharBase`（[character.model.go](../apps/game/internal/player_model/character.model.go)）与 `GuildDoc`（[social.model.go](../apps/social/internal/social_model/social.model.go)）均持久化 `nameLower`，在 MongoDB 建立 `uniq_char_name_lower`（过滤条件 `deleted != true`，软注销自动释放名称）与 `uniq_guild_name_lower` 唯一部分索引，从源头避免转服重名冲突；角色创建（[character.go](../apps/game/internal/character.go)）、公会创建（[social.go](../apps/social/internal/social.go)）遇到敏感词或重名返回结构化错误码（`101002`/`101003`/`112001..112003`），私聊/队聊/公会聊与玩家邮件（[mail_service.go](../apps/game/internal/mail_service.go)）自动打码。

## I05 Gate 流量防护、登录排队与优雅摘流

- **单连接无锁令牌桶与最大连接数熔断（[ratelimit.go](../apps/gate/internal/ratelimit.go)、[gate.go](../apps/gate/internal/gate.go)、[handler.go](../apps/gate/internal/handler.go)）**：每条连接由读循环独占无锁 `connRateLimiter`（默认 `30 req/s`、突发 `60`、敏感写 RPC 如创角/发信/一键领奖/建会/拍卖一口价 `200ms` 独立冷却），轻度超限返回 `429`，5 秒内累计超限 `5` 次直接踢断连并记 `grain_gate_rate_limited_total`；`maxConnections`（默认 `5000`）经原子 CAS 熔断新连接并记 `grain_gate_conn_rejected_total`。
- **有序优雅摘流与停机超时兜底（[gate.go](../apps/gate/internal/gate.go)、[runner.go](../apps/shared/runner/runner.go)）**：`GateServer.PreStop()` 先执行 `Drain()`：标记 `draining` 使 `/readyz` 立即返回 `503` 并拒绝新连接 → 清除 etcd `gate_endpoints` 注册 → 广播系统切线重连通知 → 最多等待 `drainTimeout`（默认 `10s`）直至 `inFlightRPCs == 0` → 再关闭底层 `aconn.Server`；[runner.go](../apps/shared/runner/runner.go) `WaitStop` 统一设置 `GRAIN_SHUTDOWN_TIMEOUT`（默认 `30s`）停机上限并在超时时输出滞留 Actor/PendingAsk 诊断。
- **Auth Redis FIFO 登录排队队列（[queue.go](../apps/auth/internal/queue.go)、[http.go](../apps/auth/internal/http.go)）**：新增 `RedisLoginQueue`（Redis ZSET FIFO + 准入凭证 TTL，0 业务锁）与 `POST/GET/DELETE /v1/queue` 接口；当配置 `[auth].queueMaxOnline > 0` 且区服满载时，`POST /v1/tickets` 自动将账号入队并返回 `429 server_queue_required`（附位次与前方人数），经 `AdmitNext` 按 FIFO 顺序放行后凭一次性准入凭证正常换取 Gate 入服票据。

## I06 全链路可观测性与诊断底座

- **全链路 `TraceID` 透传（[apps/shared/traceid](../apps/shared/traceid/traceid.go)）**：Gate `session` 为每条客户端请求生成 W3C 32 位十六进制 `TraceID`，经 `AccountRPC`/`CharacterRPC`/`ServiceRPC` 透传至 `ClientCall`/`ServiceCall`、业务 `context.Context` 与 `eventlog` 流水，并内置 `SpanHook`（预留 OpenTelemetry OTLP 采样导出）与慢调用阈值告警（默认 `200ms`）。
- **受控内网管理口与全服务探针（[metrics.go](../apps/shared/metrics/metrics.go)）**：全部 9 类服务均可通过 `GRAIN_METRICS_ADDR` 暴露统一的 `/metrics`、`/healthz`（进程存活）、`/readyz`（探测 MongoDB/Redis 等关键依赖）与 `/debug/pprof/*`（支持 `GRAIN_PPROF_ENABLED=false` 关闭）；新增 `grain_rpc_requests_total`、`grain_rpc_duration_seconds`、`grain_db_ops_total`、`grain_db_duration_seconds`、`grain_player_save_total` 与 `grain_online_players` 细粒度指标，同步更新 [prometheus.yml](../deploy/monitoring/prometheus.yml) 全量采集与 [alerts.yml](../deploy/monitoring/alerts.yml) 告警规则。
- **动态日志级别与容器日志适配（[runner.go](../apps/shared/runner/runner.go)、[base.toml](../config/base.toml) `[log]`）**：基于无锁 `slog.LevelVar` 支持通过 `runner.SetLogLevel` 及 `OpsRuntimeConfig.has_log_level` 运行期免重启调整日志级别；支持 `output = "stdout"` + `format = "json"` 容器日志模式与指定目录（默认 `./logs`）`lumberjack` 轮转文件模式。

## I07 集群级配表热更中心与文档 Schema 惰性在线迁移链

- **确定性配表摘要与校验热更（[release.go](../apps/shared/table/release.go)）**：`table.ComputeDirDigest(dir)` 按 `Table` 结构声明的托管 Excel 文件与 `别名.xlsx` 排序计算确定性 SHA-256 摘要；`table.ReloadVerified(dir, version, expectedSHA256)` 先校验摘要再执行原子 `Reload` 并更新无锁 `ActiveRelease()` 快照；若摘要不匹配、Excel 解析异常或跨表外键/环路校验失败，旧快照指针与旧 `ActiveRelease()` 保持完全不变。
- **每节点本地运维代理与 etcd 版本 ACK（[apps/shared/opsagent](../apps/shared/opsagent/agent.go)、[admin.proto](../proto/file/inner/admin.proto)、[kind_def.go](../apps/shared/common/kind_def.go)）**：每个 Game（启用配表热更）与 World 节点启动时本地挂载无锁 `opsagent.Agent` Actor，订阅全局 `*pbi.OpsRuntimeConfig` 广播（支持 `target = game|world|gate|all`）；执行热更后将 `TableNodeAckRecord{NodeID, Role, Version, SHA256, FileCount, LoadedAtUnix, LastError}` 经 `SetNodeExtData` 写入 etcd `table_release`（随节点租约自动续期/摘除，热更失败时保留旧版本/摘要并上报 `lastError`）。
- **Admin Ops 广播与节点版本观测（[grain_backend.go](../apps/admin/internal/grain_backend.go)、[handlers_gm_ops.go](../apps/admin/internal/handlers_gm_ops.go)、[server.go](../apps/admin/internal/server.go)）**：`GrainClusterBackend` 复用 `WatchNodeExtData` 实时汇聚全集群节点配表 ACK；新增 `POST /api/ops/tables/reload`（`ops:runtime_config`，自动补算本地摘要、经 Grain 广播并写入审计日志）、`GET /api/ops/tables/versions`（`ops:cluster_read`），并在 `POST /api/ops/runtime-config` 支持热调 `logLevel`。
- **文档 `schemaVersion` 惰性在线迁移链（[apps/shared/migration](../apps/shared/migration/migrator.go)、[character.go](../apps/game/internal/character.go)）**：提供泛型无锁 `migration.Chain[T]`，在启动期校验 `minVersion..currentVersion` 连续步骤完整性；接入 `CharacterStore`（`ListByAccount`/`FindOwned`/`FindByID`）后，旧版本角色文档在加载时按 `v -> v+1` 顺序惰性升级并置脏，经 `Player.BindCharacter` 保留脏位随下一次增量 `SaveCharacterDirty` 原子落盘；当前版本零写无脏，高于二进制支持版本的文档（如代码回滚场景）严格 Fail-Closed 返回 `errCharacterSchema` 防止老代码覆盖新字段。

## I08 多 World 寻址与外围服务去 `"global"` 单点分片

- **多 `worldId` 空间隔离（[routing.go](../apps/shared/common/routing.go)、[base.toml](../config/base.toml) `[world]`、[world.proto](../proto/file/inner/world.proto)）**：
  - `World` 节点通过 `[world].worldId`（`GRAIN_WORLD_ID` 覆盖，空值默认同 Gate 取 `app` 名）注册 `common.WorldScopedKind(worldID, baseKind)`（`<worldId>:avatar` / `npc` / `region_east` / `region_west` / `combat`），内部 `RegionActor` 全面使用 `world.RegionAddress`（`<worldId>:overworld:x:y`）并在 `RegionBatch.world_id` 携带归属世界标识；
  - `Game`（`AccountActor`、`PlayerActor`、`GameplayHub`、`AdminActor`）按 `Character.serverId` 精准路由至对应 `World`；`Gate` 的 `/readyz` 按本节点 `serverId` 校验对应 World Kind 就绪并自动丢弃异服 `RegionBatch`，实现同一共享数据平面集群安全挂载多个并行 `World`。
- **外围服务去 `"global"` 单点分片（[options.proto](../proto/file/ret/options.proto)、[service_route.go](../apps/gate/internal/service_route.go)）**：
  - 彻底移除 `routes.gen.go` 中全部 `actor_name: "global"`（[routes_test.go](../apps/shared/rpcmeta/routes_test.go) 强约束），升级 `RouteTarget` 为 7 个分片目标并由 Gate 无锁 `resolveServiceRoute` 按载荷键精准分发：
    - **Housing（`EstateKind`）**：按 `<worldId>:<plotId>` 单地皮路由至独立 `EstateActor`，通过 `EstateStore.LoadByID` 实现 O(1) 单文档惰性加载；
    - **Social**：拆分为 `FriendKind`（`c:<charId>`，单角色好友文档 `LoadFriendByID`）、`PartyKind`（`party:<partyId>`）与 `GuildKind`（`guild:<guildId>`，`LoadGuildByID` + MongoDB `uniq_guild_name_lower` 全局唯一索引），聊天经 `SendChat.channel` + `group_id` 分流并走全局 `DirectPush`；
    - **Match（`MatchPoolKind`）**：按玩法池路由至 `pool:<mode>`，`MatchID` 编码 `<mode>_<seq>` 供 `SettleMatch` O(1) 直达原池；
    - **Trade**：拆分为 `AuctionShardKind`（`<scope>:shard:<N>`，挂单 ID 编码 `<scope>|s<N>|auc_<seq>`，按主键前缀范围扫描仅加载本分片挂单，原生预留按服/全大区 `scopeId`）与对称 `TradeSessionKind`（`ts:<minChar>_<maxChar>`，2 分钟空闲自动回收）。

## I09 统一角色转服状态机与批量软合服

- **四阶段崩溃安全幂等状态机（[transfer.go](../apps/game/internal/transfer.go)、[transfer_mongo.go](../apps/game/internal/transfer_mongo.go)）**：
  - 个人转服（`TransferModeSelfService`）与官方批量软合服（`TransferModeSoftMerge`）共用同一套无锁 `TransferSaga`（持久化至 MongoDB `character_transfer`，对活跃转服角色建立 `uniq_active_char_transfer` 唯一部分索引防并发冲突），按 **`Lock → Settle → Switch → Unlock`** 四阶段推进，每子步记录独立完成位支持任意阶段崩溃重入且零重复退费：
    1. **Lock**：个人转服校验 7 天冷却（`ErrTransferCooldown`）、周榜结算前 2h 防偷榜窗口（`ErrTransferSettleWindow`）与交易零托管（`ErrTransferOpenEscrow`）；随后经 `saveVersion` CAS 置 `Character.transferring = true`（`AccountService.SelectCharacter` 立即拦截返回 `101020`），踢下线、刷盘并离开旧 World `Avatar`。
    2. **Settle**：
       - **开放世界家园**：调用 [HousingService.ReclaimForTransfer](../apps/housing/internal/housing.go) 导出相对蓝图并按地皮+建筑数全额退费、释放旧服地皮，经幂等键 `transfer_housing:<transferId>` 发系统邮件；
       - **交易行**：软合服先冻结源服交易域（[TradeService.SetScopeFrozen](../apps/trade/internal/trade.go)）再调用 `ForceCancelSellerListings` 强制撤单退货，经 `transfer_trade:<transferId>` 发邮件退回；个人转服再次确认零在途挂单；
       - **排行榜**：调用 [SeasonRankService.RemoveCharacter](../apps/game/internal/season_rank.go)（`arank.DeleteRankItems`）清除旧服榜单幽灵条目并持久化 `Character.seasonScore`，角色登录目标主服时由 `PlayerActor` 自动重入主服榜；
       - **旧服全服邮件**：先拉清源服未领全服广播邮件。
    3. **Switch**：调用 [MailService.AdvanceGlobalMailWatermark](../apps/game/internal/mail_service.go) 将 `lastGlobalMailId` 推进至目标服最新水位（防止重复领取目标服历史全服补偿），重置安全出生点为目标主服原点，经 CAS 原子更新 `Character.serverId`。
    4. **Unlock**：解除 `transferring` 锁、标记 `completed` 并写入实名审计流水。
- **客服转服申请页（支持付费订单）与后台单条/批量审批（[transfer_applications.go](../apps/admin/internal/transfer_applications.go)、[handlers_transfer.go](../apps/admin/internal/handlers_transfer.go)、[TransferView.vue](../web/admin/src/views/ops/TransferView.vue)）**：
  - 新增 `transfer:apply`（客服/外部付费门户 Scoped API Key 提交与查询转服申请）与 `transfer:review`（后台单条同意/驳回/失败重试与勾选批量审批执行）两项 RBAC 原子权限；
  - 申请单持久化于 MongoDB `admin_transfer_applications`（对活跃角色与 `orderId` 建唯一部分索引，防重复提单与付费订单重放），携带 `paymentStatus`（`free`/`unpaid`/`paid`/`refunded`）、`orderId`、`feeCents`、`currency`；未支付申请审批时强制返回 `402 Payment Required`，审批通过原子抢占 `executing` 驱动 `TransferSaga` 并记录实名审计；
  - 提供 `POST/GET /api/transfer/applications`、`POST /api/transfer/applications/{id}/cancel`、`POST /api/ops/transfer/applications/{id}/approve|reject`、`POST /api/ops/transfer/applications/batch-approve` 及内嵌 Vue 3 SPA `TransferView.vue`（含客服/代玩家提单、审批队列/批量执行、内部手动转服与官方软合服三页签）。
- **内部手动转服、批量软合服与双人审批（[handlers_gm_ops.go](../apps/admin/internal/handlers_gm_ops.go)、[handlers_governance.go](../apps/admin/internal/handlers_governance.go)）**：Admin 新增 `POST /api/ops/transfer/character` 与 `POST /api/ops/transfer/soft-merge`（强制走 Maker-Checker 双人审批）；软合服审批通过后自动先通过 Auth 将源服切为 `maintenance`，再驱动 `TransferSaga.BatchSoftMerge` 按速控批量迁移源服全部存活角色并隔离单角色异常。

## I10 容器化交付、TLS 证书热轮转与 CI 全量质量门禁

- **无锁 TLS 证书零停机热轮转（[tls_reloader.go](../apps/shared/security/tls_reloader.go)、[tls_reloader_test.go](../apps/shared/security/tls_reloader_test.go)）**：
  - `security.CertReloader` 使用 `atomic.Pointer[tls.Certificate]` 托管当前证书快照（零 `sync.Mutex`），启动时同步加载校验证书与私钥对，后台定时轮询（默认 `DefaultCertReloadInterval = 30s`）按文件字节 SHA-256 哈希比对变更，兼容 cert-manager / K8s Secret 卷挂载同秒原子软链切换（`..data`）；文件损坏或半写入时保留上一份有效证书并记录错误日志，不中断 TLS 握手。
  - 已全量接入 [Auth HTTPS](../apps/auth/cmd/main.go)、[Admin HTTPS](../apps/admin/cmd/main.go) 与 [Gate WSS + TCP+TLS](../apps/gate/internal/gate.go)（`TLSConfig()` 强制 TLS 1.2+ 并注入 `GetCertificate`，服务优雅停机时释放轮询 context）。
- **多阶段生产镜像与 K8s 编排（[Dockerfile](../deploy/docker/Dockerfile)、[.dockerignore](../.dockerignore)、[namespace-config.yaml](../deploy/k8s/namespace-config.yaml)、[services.yaml](../deploy/k8s/services.yaml)、[deploy/k8s/README.md](../deploy/k8s/README.md)）**：
  - 单份参数化三阶段 `Dockerfile`（`--build-arg SERVICE=<auth|gate|game|world|housing|social|match|trade|admin>`）：`ui-builder`（Node 22 Alpine）仅在 `SERVICE=admin` 时构建 Vue 3 后台并嵌入，`go-builder`（Go 1.27 Alpine）静态编译（`CGO_ENABLED=0`），`runtime`（Alpine 3.21）以非 root 用户 `grain`（uid `10001`）运行，仅打包二进制、`config/base.toml`、`config/release.toml` 与 `table/`，严格禁止任何 `secret.toml` 或私钥进镜像。
  - K8s 清单覆盖全部 9 类服务（含双 World 东西区 `world-s1-east`/`world-s1-west` 多 `worldId` 配置），统一配置 `readinessProbe: /readyz`、`livenessProbe: /healthz`、`PodDisruptionBudget`、`terminationGracePeriodSeconds: 45`、容器标准输出 JSON 日志及空占位 `Secret` 模板。
- **CI 全量质量门禁（[.github/workflows/ci.yml](../.github/workflows/ci.yml)）**：
  - 新增 `web-admin-build` 独立前端构建作业（Node 22 `npm ci && npm run build`）；
  - `build-and-test` 作业补齐 `mongo:7` 服务容器并注入 `GRAIN_TEST_MONGO_URI`，与 `etcd`、`redis:7-alpine` 一同在每次 PR/push 跑通全量集成与 `-race` 测试；
  - 新增生成物漂移守卫：执行 `make model`、`make config`、`make table`，结合 `git diff --exit-code --ignore-cr-at-eol -I'^// generate time: '` 与未跟踪生成文件检测，防止改模型/配表后漏提交生成物。

## 公共基础设施层收口（`apps/shared/`）

为消除跨服务重复样板与职责错位，全部 9 类服务与 `robot` 统一复用以下公共原语（0 业务锁、无冗余透传壳）：

- **统一 TLS 与凭据脱敏（[tls_reloader.go](../apps/shared/security/tls_reloader.go)、[redact.go](../apps/shared/security/redact.go)）**：
  - `security.StartServerTLS` 一步完成 `CertReloader` 校验加载、后台轮转启动与幂等停止回调（Auth、Admin、Gate 共用）；
  - `security.ClientTLSConfig` 统一构建 TLS 1.2+ 客户端配置与自定义 PEM CA 信任池（`authclient`、`robot` 共用）；
  - `security.NewRedactedLogger` 与 `security.IsSensitiveKey` 上提至公共安全包，统一保护 Auth、Admin 等服务的日志与 Query 参数不泄漏凭据。
- **对称数据库接入层（[mongo_helper](../apps/shared/mongo_helper/connect.go)、[redis_helper](../apps/shared/redis_helper/connect.go)）**：新增 `redis_helper.Connect`/`Dial` 与 `mongo_helper.Connect` 对称，Auth、Admin 与 Game 全部统一接入（彻底移除原挂在 `security` 下的 `OpenRedisPool` 及 Game 内手写连接池代码）。
- **服务启停与集群引导（[runner.go](../apps/shared/runner/runner.go)、[http.go](../apps/shared/runner/http.go)）**：
  - `runner.StartSystem` 收口 8 个集群节点的 `grain.NewSystem` + `MemberLease` + `etcd` + `Start` 公共启动逻辑；
  - `runner.ServeHTTP`/`ServeHTTPContext` 收口 Auth 与 Admin 的安全超时、`security.StartServerTLS` 热轮转、信号监听与有界优雅停机（删除原 `auth/internal.NewTLSHTTPServer` 冗余壳）。
- **配置与事件日志公共入口**：[config.ParseDurationOr](../apps/shared/config/database.go) 统一替代多处时长字符串解析；[eventlog.OpenFromConfig](../apps/shared/eventlog/eventlog.go) 统一替代 Game/Admin 手工组装配置；`housing`/`match`/`trade` 删除单行透传 `DispatchServiceRPC` 壳，直接调用 `rpcx.DispatchServiceRPC`。

## E02 动态网格切分（Dynamic Server Meshing）、World 零停服状态热移交与无位面主城疏导

为打通全集群最后一块不停服热升级拼图（`World` 节点），同时在不引入破坏沉浸感的主城位面（Layering）前提下承载主城人流，落地以下三层无锁架构（0 业务锁、无跨应用 `internal/` 引用）：

- **动态网格控制面与显式槽位托管（[mesh.go](../apps/shared/world/mesh.go)、[controller.go](../apps/shared/meshctrl/controller.go)、[routing.go](../apps/shared/common/routing.go)）**：
  - `World` 节点配置 `[world].meshSlot`（`GRAIN_WORLD_MESH_SLOT`）后，不再参与共享的静态东西区哈希，而是注册槽位独占 Kind（`<worldID>:mesh:<slotID>:mesh_region` 与 `<worldID>:mesh:<slotID>:mesh_combat`）并向 `Game` 托管的无锁单例 Actor `common.MeshControllerKind` 注册；新 `World` 节点启动加入集群时对既有节点 **0 哈希抖动、0 误 `Poison`**。
  - `MeshTopology` 维护轴对齐矩形 `MeshCell`（`[MinX, MaxX) × [MinY, MaxY)`，最小对齐粒度 `3200cm`）→ `SlotID` 显式归属与单调 `TopologyEpoch`/`CellEpoch`，由 `MeshController` 广播至所有节点的 `opsagent.Agent` 与 `GateServer`，经 `atomic.Pointer` 无锁发布至 `world.ActiveMeshTopology(worldID)`；Gate `/readyz` 自动兼容静态东西区与 `mesh_region` 槽位模式。
- **World 零停服状态热移交与动态 BSP 分裂/合并（[region_handover.go](../apps/world/internal/scene/region_handover.go)、[route.go](../apps/world/internal/scene/route.go)、[combat_actor.go](../apps/world/internal/scene/combat_actor.go)、[snapshot.go](../apps/shared/combat/snapshot.go)）**：
  - **Region 热移交**：遵循 `Freeze/Export → Import → Atomic Cutover → Commit/Abort` 状态机——源 `regionActor` 在帧边界刷新队列、等待在途跨区租约释放后冻结并导出全量或按子网格边界精确切分的 `RegionSnapshot`（`bodies`、`zones`、`journal.version`、`feed.started`）；目标槽位导入（合并支持 `MergeAppend`）后，控制面推进 `TopologyEpoch` 全局广播，再 `Commit` 源节点将挂起请求回复 `errMeshRedirect` 并 `Poison`；任一失败立即 `Abort` 原位恢复挂起请求。`behavior.route` 识别 `errMeshRedirect` 后毫秒级透明重路由（最多 6 次、15ms 退避）。
  - **CombatActor 热移交**：`combat.Engine.ExportSnapshot`/`ImportSnapshot` 无损迁移全部单位（HP/MaxHP/攻防/阵营/位置/安全区/已学技能/目标/冷却/Buff/已执行 `castID` 去重集/死亡态与 NPC 剩余复活截止时间）及 `InstanceManager` 活跃实例；目标 `combatActor` 自动按剩余倒计时重设 `ScheduleOnce` 复活定时器，Game 侧通过 `meshctrl.AskCombatWithMeshRetry` 在切流瞬间透明重试。
  - **Admin/Ops 一键管控（[handlers_mesh.go](../apps/admin/internal/handlers_mesh.go)）**：新增 `GET /api/ops/mesh/topology`、`POST /api/ops/mesh/drain`（一键排空指定老槽位全部 Region 与 CombatActor 至新版槽位）、`POST /api/ops/mesh/split`（BSP 动态分裂）、`POST /api/ops/mesh/merge`（相邻网格合并）与 `GET /api/ops/cities/status`，全量走 RBAC + CSRF + 独立 JSONL 实名审计。
- **无位面主城三层疏导体系（[city.go](../apps/shared/world/city.go)、[hot.go](../apps/world/internal/scene/hot.go)、[scene.go](../apps/world/internal/scene/scene.go)、[broadcast.go](../apps/world/internal/scene/broadcast.go)、[city.proto](../proto/file/ret/city.proto)、[gameplay_dispatch.go](../apps/game/internal/gameplay_dispatch.go)）**：
  1. **主城无战斗高容量**：在多主城安全区（默认 `2x` 容量）内，配置 `[world].cityNoPlayerCollision = true` 关闭玩家间动态圆形碰撞（保留静态地形/建筑碰撞，防堵门且降求解耗时），并由 `regionActor.broadcastInterval()` 对纯主城区域自动降频至 `200ms (5Hz)`（含野外玩家自动恢复 `100ms (10Hz)`）。
  2. **多主城自由传送**：内置三座跨区域主城（`city_dawn` 守望王都、`city_ember` 灰烬要塞、`city_harbor` 自由商港）与对应卫星城镇（`town_morningbreeze` 晨风镇、`town_forge_outpost` 熔炉哨站、`town_tide_village` 潮汐村），依托 `I08` 全大区共享经济/社交零割裂；新增 `CityService`（`11600..11699`）提供 `ListCities`（实时负载与推荐空闲主城）与 `TeleportCity`（支持爆满 `auto_fallback` 自动导流至开放中的卫星城镇或最空闲主城）。
  3. **满载溢出动态开放卫星城镇业务**：`regionActor` 周期向 `MeshController` 上报主城人口，`CityOverflowTracker` 按滞回阈值（默认 `>= 85%` 激活 `active`，`<= 70%` 进入 `5m` `closing` 倒计时，反弹自动取消关闭，到期回 `idle`）全集群广播 `CityOverflowUpdate`；服务端通过无锁 `world.IsCityServiceAvailableAt(worldID, pos, svc)` 统一校验拍卖/邮件/仓库/传送/任务等主城专属服务权限。

## E01 幽灵镜像（Ghost Entity）与滞回带无锁跨界

与 `E02` 动态网格协同，从高频移动热路径移除多区分布式锁（`LOCK → SYNC → APPLY → RELEASE`），彻底消除边界聚集排队与跨界横跳抖动（全业务 0 锁）：

- **配置与指标（[base.toml](../config/base.toml) `[world]`、[metrics.go](../apps/shared/metrics/metrics.go)）**：
  - `[world].ghostOverlapCm = 1500`（`GRAIN_WORLD_GHOST_OVERLAP_CM`，默认 15m 重叠带）、`[world].hysteresisCm = 300`（`GRAIN_WORLD_HYSTERESIS_CM`，默认 3m 滞回带）与 `[world].lockFreeCrossing = true`（`GRAIN_WORLD_LOCKFREE_CROSSING`，支持一键回退旧租约路径）。
  - 新增 `grain_ghost_syncs_total`、`grain_ghost_handovers_total` 与 `grain_hysteresis_suppressed_total` 指标。
- **异步只读幽灵镜像（[ghost_handover.go](../apps/world/internal/scene/ghost_handover.go)、[index.go](../apps/world/internal/scene/index.go)、[world.proto](../proto/file/inner/world.proto)）**：
  - 实体进入本区（或动态 `MeshCell`）边界 `±(ghostOverlapCm + hysteresisCm)` 重叠带时，源 `regionActor` 异步单向 `Tell` 推送 `*pbi.GhostSync` 至相邻 Region/MeshCell；实体移出重叠带、下线或迁出时自动按 `pushedGhosts` 差集精确撤销，同时内置 10s 过期清扫防宕机残留。
  - 邻区将收到的只读 Ghost 写入本地 `Scene.putGhost`（参与碰撞与 `Nearby` 视野可见性，**不占用本区限入配额、不污染权威 `a.bodies` 与 `RegionBatch` 广播**，并按 `Epoch`/时间戳去旧）。
- **滞回带防抖与单向无锁切权（[frame.go](../apps/world/internal/scene/frame.go)、[route.go](../apps/world/internal/scene/route.go)、[behavior.go](../apps/world/internal/scene/behavior.go)）**：
  - 实体越过几何边界（如 `X=0` 或动态 BSP 切分线）但仍在 `+hysteresisCm` 滞回带内时，所有权保留在原 Region、`Epoch` 不增长、不触发迁移（彻底消除边界横跳）；`behavior` 维护当前权威宿主 `ownerCellID`/`ownerRegion` 精准路由。
  - 实体真正走出 `+hysteresisCm` 后，源 Region 递增 `Epoch` 并发送单跳无锁 `*pbi.GhostHandoverReq` 移交目标 Region（目标 Region 按单调 `Epoch` 幂等接管、校验热点限入并立刻向旧区回推只读 Ghost）；切权成功后源 Region 当即降级为只读 Ghost 并在 `RegionView` 返回新权威宿主；若目标限入拒绝或暂不可达则原位无损回滚。

## E03 Gate 按区订阅裁剪、三级 LOD 频率、单连接带宽预算与位压缩快照

面向千人同屏与大规模多 Region 集群，从集群内部总线与客户端下行两个维度大幅削减 AOI 流量（全业务 0 锁）：

- **按需区域订阅与双重裁剪（[aoi_lod.go](../apps/gate/internal/aoi_lod.go)、[gate.go](../apps/gate/internal/gate.go)、[broadcast.go](../apps/world/internal/scene/broadcast.go)、[region.go](../apps/world/internal/scene/region.go)）**：
  - Gate 通过 `regionInterestTracker` 动态聚合本机所有在线观察者的活跃 `Region`（自动含 `3×3` 九宫格邻接区）及视野覆盖的动态 `MeshCell`，经 `*pbi.RegionInterestSync` 周期/变化上报至 World；
  - World `regionActor` 私有无锁追踪订阅 Gate 列表（6s TTL 自动清扫失联 Gate），在开启 `[world].regionInterestPruning = true` 且存在活跃 Gate 上报时，无订阅冷区 **0 推送**（计数至 `grain_area_batches_pruned_total`）；Gate 收到冷区批次时亦二次裁剪。
- **三级距离/社交 LOD 频率与单连接下行带宽预算（[aoi_lod.go](../apps/gate/internal/aoi_lod.go)、[area.go](../apps/gate/internal/area.go)、[cache.go](../apps/gate/internal/cache.go)）**：
  - 单连接独立无锁 `aoiScheduler` 以 `20Hz (50ms)` 驱动：
    - `Tier 0`（`0..15m` 或队友/战斗目标/Boss）：`20Hz` 高精度同步；
    - `Tier 1`（`15..40m`）：`5Hz` 常规同步；
    - `Tier 2`（`40..80m` 远景人群）：`2Hz` 仅同步位置与朝向；
  - 令牌桶式单连接下行预算（`[gate].aoiBudgetBytesPerSec = 24576`，支持 `GRAIN_GATE_AOI_BUDGET_BYTES_PER_SEC`）配合饥饿优先级累加器调度：`Left` 永远优先清除防幽灵，超预算更新延迟至后续帧并递增饥饿分确保公平收敛、绝不撑爆弱网缓冲区（计数至 `grain_aoi_budget_deferred_total`）。
- **相对原点量化、位打包与 zstd 压缩（[aoi_pack.go](../apps/shared/world/aoi_pack.go)、[move.proto](../proto/file/ret/move.proto)）**：
  - `WatchArea.Request.accept_packed = true` 时，Gate 将 `AreaDelta` 编码为紧凑 `packed_snapshot`（相对原点 `int16` 厘米定点数 + 超距自动 `svarint` 绝对坐标回退 + `uint8` 朝向 + 8-bit 实体属性掩码 + `Tier2Lite` 精简模式），并按 `WatchArea.Request.accept_zstd` 协商是否启用 `zstd`（Go/原生客户端设 `true` 在 `>= 96B` 时自动压至 `codec=2`；Godot 纯 GDScript 客户端设 `false` 直收 `codec=1` 原生位打包快照），120 实体批次实测较原生 Protobuf 降低 **74.6%** 下行带宽（统计至 `grain_aoi_packed_bytes_saved_total`）。

## E04 固定 Tick 500ms 延迟补偿、GAS 技能状态机与 3D NavMesh

为提升高延迟战斗手感、彻底消除隔墙施法与穿模问题，并建立数据驱动的现代技能/效果引擎，在 `apps/shared/combat` 与 `apps/shared/world` 落地三套纯 Go、0 业务锁核心组件：

- **500ms 固定 Tick 服务端延迟补偿（[rewind.go](../apps/shared/combat/rewind.go)、[combat.go](../apps/shared/combat/combat.go)）**：
  - `RewindBuffer` 按固定 20Hz（50ms）为每个战斗单位维护 12 帧定长环形 3D 坐标历史（覆盖 `>= 500ms`，零堆分配抖动），支持两帧间线性插值回溯；
  - 内置 EWMA 平滑 RTT 追踪并将单向回溯窗口严格钳制在 `MaxLagCompensationWindow = 250ms`（防外挂伪造超大 RTT 回溯）；`CastSkillWithLagComp` 对指向/远程攻击自动回溯目标历史位置参与射程与 3D LOS 校验。
- **GAS 数据驱动技能与 GameplayTag 状态机（[gas.go](../apps/shared/combat/gas.go)）**：
  - 强类型层级 `GameplayTag`（支持如 `state.cc` 匹配 `state.cc.stunned`/`state.cc.silenced`）与引用计数 `TagContainer`；
  - 数据驱动 `GameplayEffectDef` 支持叠层策略（`StackPolicyNone`/`Refresh`/`Add` + `MaxStacks`）、免疫拦阻（`BlockedByImm`）、互斥自动驱散（`CancelTags`）、显式驱散（`DispelByTag`）与周期性 DoT/HoT 跳伤；
  - `BeginCast` / `TickGAS` 实现完整的 `Windup（前摇）→ Impact（判定帧）→ Recovery（后摇）` 状态机，支持移动打断（`InterruptibleByMove`）与受控打断（`InterruptibleByCC`）。
- **纯 Go 3D 多层 NavMesh 与 3D LOS 视线检测（[navmesh.go](../apps/shared/world/navmesh.go)、[npc_ai.go](../apps/world/internal/scene/npc_ai.go)）**：
  - 支持多垂直层凸多边形（高架桥、多层建筑楼层、斜坡 `NavPortal` 互不串层）、A\* 走廊寻路与路径平滑（`FindPath`），`NPCAgent.StepAlongNavMesh` 可沿 3D 路径绕障与跨层追击；
  - `HasLineOfSight` 对 3D 建筑盒（`Box3D`）与山体地形高度（`TerrainHeightCm`）执行射线遮挡检测，防隔墙/穿山施法；`ValidatePoint3D` 校验非法悬空与穿墙供反作弊复用。

## E05 Region SoA/ECS 紧凑布局、跨服 Outbox/Ledger 账本与不停服规则沙箱

聚焦热点区域 CPU Cache 性能、跨服务经济最终一致性与活动逻辑安全热更新（全业务 0 锁）：

- **Region SoA/ECS 紧凑空间布局与 Flat Spatial Hash（[soa.go](../apps/shared/world/soa.go)、[scene.go](../apps/world/internal/scene/scene.go)、[admission.go](../apps/world/internal/scene/admission.go)、[index.go](../apps/world/internal/scene/index.go)）**：
  - 将高频坐标、速度、血量、Epoch、标记收纳为平行密集数组（`PosX[]`/`PosY[]`/`VelX[]`/`HP[]`/`Flags[]`），采用 O(1) `SwapRemove` 紧缩删除保持 100% 连续无空洞；
  - 内置固定桶侵入式扁平空间哈希（`head[1024]` + `next[]` 数组，零指针节点、零 GC 扫描开销），并直接接入 `Scene.free()` 高频碰撞检测路径；实测 500 实体碰撞基准仅 **291 ns/op、0 B/op、0 allocs/op**。
- **跨服复式资产账本与事务 Outbox（[ledger.go](../apps/shared/economy/ledger.go)、[ledger_mongo.go](../apps/shared/economy/ledger_mongo.go)）**：
  - `LedgerTx` 强制执行全币种借贷零和守恒不变量（玩家/托管账户 + `system:faucet` 发行 + `system:sink` 回收），任何失衡写入在入库前拒绝；
  - `MongoStore.CommitTxAndOutbox` 在同一事务中落盘账本与 `OutboxEvent`（唯一 `idempotencyKey`），由 `LedgerService.PumpOutbox` 按指数退避可靠投递与死信升级；`Reconcile()` 提供全服总量对账审计报告（精确核验 `PlayerAndEscrow == Faucet - Sink`）。
- **无锁安全规则热更沙箱（[sandbox.go](../apps/shared/hotscript/sandbox.go)）**：
  - 与 `I07` 配表热更中心协同，新增 `hotscript.Engine`（`atomic.Pointer[CompiledBundle]` 零锁原子切换 + SHA-256 校验 + 编译失败保留旧快照），支持声明式活动/掉落/折扣规则 AST 在严格预算边界（`MaxEvalSteps = 256`、`MaxEvalDepth = 16`、零 I/O）内不停服热重载。

## E06 KCP 无感连接迁移、OpenTelemetry OTLP 追踪与反作弊行为风控

面向移动端弱网无缝切换、全链路分布式诊断与外挂/刷金安全防护（业务代码 0 锁）：

- **QUIC 风格 KCP/UDP Wi-Fi↔5G 无感连接迁移（[kcp_migration.go](../apps/shared/security/kcp_migration.go)、[gate.go](../apps/gate/internal/gate.go)）**：
  - `MigratingPacketConn` 在 KCP 报文外层封装 36B 认证头（`SessionID + 64-bit Seq + 128-bit HMAC-SHA256`），内置 64-bit 滑动防重放窗口；
  - 向上层 KCP 会话暴露稳定的逻辑地址 `VirtualSessionAddr{SessionID}`，当客户端从 Wi-Fi 切至 5G 导致真实 UDP 源 IP/端口变更时，校验 HMAC 与序号后自动原子刷新真实对端路由（计数至 `grain_kcp_migrations_total`），上层 KCP ARQ 零断线、零重连；伪造 HMAC 或重放报文直接静默丢弃。
  - `bin/gate` 已支持通过 `[gate].kcpMigratePort`（`GRAIN_GATE_KCP_MIGRATE_PORT`）直接开启独立迁移监听端口，配合 `bin/robot -kcp-migrate` 完成端到端源端口切换验证。
- **OpenTelemetry OTLP/HTTP 全链路追踪导出器（[otel.go](../apps/shared/traceid/otel.go)、[runner.go](../apps/shared/runner/runner.go)、[base.toml](../config/base.toml) `[telemetry]`）**：
  - 支持标准 W3C `traceparent`（`00-<traceId>-<spanId>-01`）编解码与异步无阻塞 `OTLPExporter`（有界队列、满载丢弃不阻塞 Actor、批量 POST 标准 `ExportTraceServiceRequest` JSON 至 `/v1/traces`）；
  - 已在 `runner.RunWithSetup` 全局集成，配置 `[telemetry].otlpEndpoint`（或 `GRAIN_OTLP_ENDPOINT`）即可零代码改动自动贯通全集群 9 类服务 Span 导出并统计 `grain_otlp_spans_exported_total`。
- **反作弊行为风控评分与确定性回放审计（[detector.go](../apps/shared/anticheat/detector.go)、[behavior.go](../apps/world/internal/scene/behavior.go)）**：
  - 无锁单角色 `CharacterDetector` 覆盖移动反作弊（超速、瞬移、联动 E04 `NavMesh.ValidatePoint3D` 的 3D 悬空/穿墙）与经济风控（滑动窗口刷金爆发、高频交易洗钱循环），按半衰期衰减风险分并分级处置（`None → AuditLog → Throttle → Kick`）；
  - 内置 128 帧定长环形确定性行为回放缓冲，触发告警时由 World `behavior` 自动写入 `eventlog.CategoryBehavior`（`anticheat_alert`），供 Admin 高级治理后台实时检索与导出 JSON 证据流复核。

## 全量内容配表、异常内存抛弃与高级治理控制台收口

- **`PlayerActor` 内存异常抛弃停机（[player_actor.go](../apps/game/internal/player_actor.go)、[player_life.go](../apps/game/internal/player_life.go)、[admin_actor.go](../apps/game/internal/admin_actor.go)）**：`Player` 新增 `discardOnStop` 与 `EvictDiscardMemory(reason)`；当 `onTick` 捕获未预期模块 panic 或收到 GM `evict_discard_memory`（`POST /api/gm/characters/{id}/evict-discard`）时，立即踢下线并 `Poison` 退出且在 `PreStop()` 跳过 `SaveAll`，彻底阻断异常内存覆盖 MongoDB 权威档。
- **核心玩法全量 Excel 配表化与 World 热更接入（[skill_table.go](../apps/shared/table/skill_table.go)、[monster_table.go](../apps/shared/table/monster_table.go)、[city_table.go](../apps/shared/table/city_table.go)、[apps/world/cmd/main.go](../apps/world/cmd/main.go)）**：新增 [table/技能.xlsx](../table/技能.xlsx)、[table/怪物.xlsx](../table/怪物.xlsx)、[table/主城.xlsx](../table/主城.xlsx)（全仓共 9 张业务配表 + `别名.xlsx`），接入 `combat.NewDefaultEngine()` 与 `world.DefaultCityCatalog()`，并在 `bin/world` 启动期加载配表且开启 `opsagent` `EnableTableReload: true` 与 `DefaultTableDir`。
- **Admin E05/E06 高级治理接口与 Vue 3 面板（[handlers_advanced.go](../apps/admin/internal/handlers_advanced.go)、[AdvancedGovernanceView.vue](../web/admin/src/views/ops/AdvancedGovernanceView.vue)）**：新增 `GET /api/ops/hotscript/status`、`POST /api/ops/hotscript/reload`（集群广播 `OpsRuntimeConfig.has_reload_hotscript`）、`GET /api/ops/economy/reconcile`（复用 MongoDB `economy.LedgerService` 实时双式账本对账）、`GET /api/ops/anticheat/alerts`（检索 `anticheat_alert` 与 128 帧回放流）及 `POST /api/gm/characters/{id}/evict-discard`，并在 Vue 3 后台新增「高级治理（HotScript / 账本 / 反作弊）」页面与玩家管理紧急回档按钮。

## P5/P6 动作战斗、核心玩法闭环与端到端验收收口（S01–S04、M01–M04）

- **P5 技能、原子效果、光环与动作打铁引擎（[apps/shared/combat](../apps/shared/combat/engine.go)、[skill-system.md](skill-system.md)）**：拆解为 17 个高内聚无锁文件，实现 6 大正交原子层、32 种预设状态、无 GCD 取消窗 + 200ms 预输入、精力/残心回精净化常世、定力破防与 RTT 校准连续打铁弹反、小队光环 O(N) 直连短路 + `SyncScope` 三级 Buff 裁剪，以及 `ROUTE_AVATAR` 高频直连路由（`CastSkill`/`CombatAction`/`SwitchWeapon`）与 E02 单轨全态热移交快照。
- **P6 四大核心玩法系统（[p6-gameplay-design.md](p6-gameplay-design.md)）**：
  - **门派双武器与剑三式奇穴（`M01`）**：`PlayerActor` 第 12 模块 `ISect`（自动绑定 `CharSect`，`SectService 11700..11708`），支持同武器多门派不同心法、战斗中锁定奇穴与 `ROUTE_AVATAR SwitchWeapon` 原子热换心法/奇穴/外观。
  - **5/10/20 人 × 普通/英雄去奶妈机制团本（`M02`）**：`World / RaidActor`（`RaidInstanceState`，按需 20Hz 停拍支持 `15m IdleTimeout`）与 `PlayerActor` 第 13 模块 `IRaid`（自动绑定 `CharRaidProgress` + `IWeeklyResettable`，`RaidService 11800..11807`），落盘多阶段 Boss AI（红光弹反、看眼、连线抢断、分摊、常世残心净化、护盾屏障与显式 `isSceneMechanism` 场景机关）与全团灭重置。
  - **装备打造、祝福保底强化与词条 `SkillModifier`（`M03`）**：`CharItem` 扩展 `enhanceLevel`/`enhanceBlessing`/`affixEffects`，`PlayerActor` 第 14 模块 `IForge`（纯行为 `NoModel`，`ForgeService 11900..11903`），强化失败不碎装不掉级且祝福值满 100 必成；前置 `IWallet.HasTx` 防重放刷金并全量写入 `E05 economy.LedgerService`（`system:sink` 零和对账）；穿戴词条通过 `CombatSyncLoadout.affix_effect_ids` 实时改写技能。
  - **50v50 帮会战与阵营据点攻防战（`M04`）**：`World / BattlefieldActor`（`BattlefieldState`）与 `PlayerActor` 第 15 模块 `IBattlefield`（`BattlefieldService 12000..12004`），落地 3 据点 + 2.8m 狭窄城门 Liang-Barsky 实体墙与双 T 碰撞体堵门及 `DefenseNoUnitCollision` 潜行破阵；统一**副本与安全区玩家无碰撞、野外与战场保留碰撞体堵门**分区规则（[scene.go](../apps/world/internal/scene/scene.go)）。
- **端到端实盘验收（[p6_check.go](../apps/robot/p6_check.go)、[local-acceptance.sh](../tools/local-acceptance.sh)）**：`bin/robot -p6-check` 覆盖 S04 动作指令 + M01 拜师/奇穴/切武 + M02 建团/机关 + M03 锻造目录/守卫 + M04 参战/穿步推进全链路，并已接入 `tools/local-acceptance.sh` Phase 1。
