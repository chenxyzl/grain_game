# MMORPG 目标架构与登录授权

实施顺序、前置依赖、验收条件和完成记录统一维护在[实施清单](roadmap.md)。本页的拆分顺序仅描述架构演进。

[Gate、Game、World](architecture.md) 已独立部署并保留游客身份。正式账号、会话授权、Housing 和高频直连仍属规划。

## 模块与状态所有权

| 模块 | 唯一写入职责 | 生命周期与协作 |
|---|---|---|
| Auth | 账号、认证凭据或外部身份绑定、封禁、登录会话和入服资格 | 签发与撤销会话，管理账号的有效连接代次。无需参与每帧移动 |
| Gate / SessionActor | 本机连接、已验证的身份绑定、订阅与协议顺序 | 一条连接一个 Session，断开时按代次解绑，释放订阅 |
| Game / PlayerActor | 角色档案、背包、装备、货币、任务、技能学习、坐骑、成就和家园引用 | 按 CharacterID 激活，保存长期状态，离线后可释放。Game 另维护账号到角色的归属索引 |
| World / AvatarActor | 当前目标、技能施放、冷却、战斗血量、临时效果、移动意图 | 进入地图时建立，持有属性快照与 Region 引用，离开时清理并交回需保存的状态 |
| World / RegionActor | 实体坐标、碰撞、空间索引、AOI、热点、飞行物、范围效果、迁移交接 | 每块区域串行修改权威空间状态，邻区只读镜像 |
| World / NPCActor | 巡逻、仇恨、追击、行为决策 | 通过 Region 更新实体位置 |
| Housing / EstateActor | 地块归属、房屋、家具、蓝图、访问和编辑权限 | 按 EstateID 寻址，业主离线后地产仍存在，可按需加载 |
| Robot | 测试角色及负载模型 | 模拟客户端，覆盖登录、重连和跨区 |

后续按需求增加 Social（好友、公会、聊天、队伍）、Trade（订单与拍卖）、Rank（榜单与赛季）、Match（副本与竞技场匹配）。当前签到榜仍由 Game 的 Services 调用。逻辑模块可以合并部署。

## 登录与授权流程

建议独立部署 Auth。Auth 决定账号能否进入指定服务器，Game 判断账号能否操作指定角色，World 校验行为是否合法，Housing 判断角色能否编辑地产。Gate 只从服务端已验证的会话取得调用者身份。

```mermaid
sequenceDiagram
    participant C as Godot
    participant A as Auth
    participant G as Gate
    participant P as Game
    participant W as World
    C->>A: HTTPS 登录并选择服务器
    A-->>C: 登录会话、Gate 地址、一次性入服票据
    C->>G: WSS 首帧提交票据
    G->>A: 消费票据并核对目标服务器
    A-->>G: AccountID、SessionID、连接代次、到期时间
    G->>P: 按账号列出或创建角色
    C->>G: 选择 CharacterID
    G->>P: 校验账号、角色归属和服务器
    P->>W: 建立 Avatar 并同步属性和出生点
    W-->>G: 经 Game 返回进入结果及初始视野信息
    G-->>C: 进入世界成功
```

1. Auth 验证账号、封禁状态和入服资格，对登录请求限流。账号凭据只交给 Auth。建议在 Redis 中保存短期随机票据的摘要、目标服务器和会话引用，设置过期时间。票据只放在认证消息体，禁止写入 URL、日志和指标。
2. 未认证连接仅接受握手，超时关闭。Auth 原子校验并消费票据，拒绝过期、重复、目标不符或已撤销的请求。Auth 或票据存储不可用时拒绝新登录，禁止回退到游客。消费结果丢失时重新申请票据。
3. 建议首版每账号只允许一个在线角色。成功接入时递增连接代次，通知旧 Gate 下线。Game 和 World 在替换绑定后拒绝旧代次操作，旧连接的延迟退出不得清除新绑定。连接代次与 Region 迁移 Epoch 独立。
4. AccountID 标识账号，CharacterID 标识角色。选角前只开放角色列表、创建和选择等接口。校验通过后由 Gate 绑定角色，后续消息不可自行指定操作者。进入失败时撤销本次临时绑定和已创建的空间实体，保持选角状态供重试。
5. 断线后用有效登录会话重新申请票据，重新核验角色并恢复视野全量快照。宽限期内复用已有 Avatar，超时后保存位置并释放。封禁或登出时 Auth 撤销会话并通知 Gate 断开，通知丢失由定期复核及租约到期兜底，无法续期则停止游戏操作。

## 请求路由与属性同步

当前普通业务经 Gate → Player，移动再由 Player 请求 Avatar。完成身份绑定和代次校验后，目标路由如下。

| 场景 | 调用链 |
|---|---|
| 装备、任务、技能学习 | Gate → Game / PlayerActor → 持久化 |
| 移动、施法 | Gate → World / AvatarActor → RegionActor |
| 视野更新 | Region 变更流 → Gate 视野副本 → 客户端 |
| 家园编辑 | Gate → Housing / EstateActor → 涉及的 Region |

换装时 Player 校验物品并持久化装备和递增版本，再向 Avatar 发送完整属性快照，包含版本、生命上限、攻防、移速、攻速、碰撞半径和武器模型。Avatar 忽略旧版本，只把碰撞、移动及外观所需字段交给 Region。Region 通过 AOI 广播可见变化。同步失败按版本重试，Avatar 重建时重新拉取全量。战斗中的当前血量由 Avatar 维护，换装不得意外回满。

## 地图层次与家园

World 管理世界运行环境。Map 定义可复用的地图资源，Scene 是某份 Map 的运行实例。一个世界可包含主大陆和多个使用相同资源的副本实例。Region 按 WorldID、SceneID 和地块坐标寻址，实体、订阅、镜像和迁移消息也要隔离实例。可选 SceneActor 仅处理实例生命周期、天气、昼夜和副本进度。高频模拟留在 Region。

玩家和 NPC 有行为 Actor，空间表现为 Entity。子弹和范围效果通常是 Region 持有的短期实体。跨界时源区传递实体 ID、所有者、位置、速度、剩余寿命及命中记录，目标区按迁移版本去重，交接期间只允许一个区域结算命中。

Plot 表示土地，Estate 表示地产，Building 和 Furniture 分别表示建筑与家具，Blueprint 表示蓝图。Player 只保存地产引用。建造时 EstateActor 校验权限和地块边界，向受影响的 Region 检查并预留占地，成功后持久化建筑及版本，分发各区碰撞与可见数据。预留失败释放已占部分，提交后投影失败按版本重试。区域重载时从已提交版本重建，拆除也要同步所有受影响区域。跨区庄园始终只有一份权威建筑记录。

## 拆分顺序与验收

1. 已完成进程拆分。将 apps/home 的 Player、home_model 和数据服务迁入 apps/game/internal，玩家模型归 player_model 包。将 apps/scene 迁入 apps/world/internal/scene，后续按 avatar、npc、region、entity、combat、projectile、collision、aoi、hotspot、migration 分工。共享坐标和标识可迁至 apps/shared/spatial。跨服务协议放在共享协议包，避免跨应用引用 Go internal。Game 和 World 各自通过 cmd 注册对应 Kind。
2. 将双 Home 脚本改为一个 Gate、一个 Game、东西两个 World。保持原调用链验证签到、NPC、碰撞、跨区与热点限入，再切换路由。检查 World 扩容不改变角色身份，Game 重启能恢复存档。
3. 新增 apps/auth，开发集群增加一个 Auth。配置认证地址、TLS、票据存储、票据有效期、握手超时、会话租约和重连宽限期。私密配置按服务隔离。正式环境关闭游客入口。同步修改 Godot 与 Robot，验证合法登录、票据并发消费仅一次成功、越权选角、顶号、旧连接延迟退出、封禁、Auth 中断和重连。
4. 现有游客 UID 与正式账号没有天然归属关系。已采用[独立集合隔离](architecture.md#a06-身份与存档隔离)，不自动迁移游客档案，禁止只凭客户端提供的 UID 认领。完成会话校验后再开放 Gate 到 Avatar 的直接路由，验证过期请求无副作用。
5. 开始家园功能时增加 apps/housing/internal 下的 estate、plot、building。验证业主离线访问、无权限编辑被拒、跨区建造和重启重建。按在线角色数、区域模拟耗时和地产访问量分别扩容 Game、World 和 Housing。

当前可执行程序及启动参数以[运行手册](operations.md)为准。
